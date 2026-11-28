package main

import (
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	log "github.com/fangdingjun/go-log/v5"
	"github.com/gorilla/websocket"
)

const (
	// maxMessageSize caps a single websocket message read into memory.
	maxMessageSize = 32 * 1024 * 1024
	// defaultMaxConnections is used when max_connections is not configured.
	defaultMaxConnections = 1024
	// dialTimeout bounds connect/handshake to a remote peer.
	dialTimeout = 10 * time.Second
	// closeGrace bounds how long the second forwarding direction may keep
	// running after the first one has finished.
	closeGrace = 30 * time.Second
	// ioBufferSize is the read size used when forwarding tcp -> websocket.
	ioBufferSize = 32 * 1024
)

var connSem chan struct{}

func initConnSem(n int) {
	if n <= 0 {
		n = defaultMaxConnections
	}
	connSem = make(chan struct{}, n)
}

func acquireConn() bool {
	if connSem == nil {
		return true
	}
	select {
	case connSem <- struct{}{}:
		return true
	default:
		return false
	}
}

func releaseConn() {
	if connSem != nil {
		<-connSem
	}
}

// trustedProxies holds the networks whose X-Real-IP header is trusted.
var trustedProxies []*net.IPNet

func setTrustedProxies(list []string) error {
	var nets []*net.IPNet
	for _, s := range list {
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		if !strings.Contains(s, "/") {
			ip := net.ParseIP(s)
			if ip == nil {
				return fmt.Errorf("invalid trusted proxy %q", s)
			}
			bits := 32
			if ip.To4() == nil {
				bits = 128
			}
			s = fmt.Sprintf("%s/%d", ip.String(), bits)
		}
		_, n, err := net.ParseCIDR(s)
		if err != nil {
			return fmt.Errorf("invalid trusted proxy %q: %w", s, err)
		}
		nets = append(nets, n)
	}
	trustedProxies = nets
	return nil
}

// isTrustedProxy reports whether remoteAddr (host:port) belongs to a
// configured trusted proxy network.
func isTrustedProxy(remoteAddr string) bool {
	if len(trustedProxies) == 0 {
		return false
	}
	host, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		host = remoteAddr
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return false
	}
	for _, n := range trustedProxies {
		if n.Contains(ip) {
			return true
		}
	}
	return false
}

// writeAll writes all of p, handling short writes.
func writeAll(w io.Writer, p []byte) error {
	for len(p) > 0 {
		n, err := w.Write(p)
		if err != nil {
			return err
		}
		if n <= 0 {
			return io.ErrShortWrite
		}
		p = p[n:]
	}
	return nil
}

type closeWriter interface {
	CloseWrite() error
}

// closeWrite half-closes a tcp connection so the peer sees EOF while the
// opposite direction can still deliver in-flight data.
func closeWrite(c net.Conn) {
	if cw, ok := c.(closeWriter); ok {
		_ = cw.CloseWrite()
	}
}

func sendClose(c *websocket.Conn) {
	_ = c.WriteControl(websocket.CloseMessage,
		websocket.FormatCloseMessage(websocket.CloseNormalClosure, ""),
		time.Now().Add(time.Second))
}

func logWSReadError(err error) {
	if websocket.IsCloseError(err,
		websocket.CloseNormalClosure,
		websocket.CloseGoingAway,
		websocket.CloseAbnormalClosure,
		websocket.CloseNoStatusReceived) {
		log.Debugf("websocket closed: %v", err)
		return
	}
	log.Errorln(err)
}

// waitDirections waits for both forwarding directions to finish. After the
// first direction completes the second is given a grace period, so a peer that
// ignores the close notification cannot block forever.
func waitDirections(ch chan struct{}) {
	<-ch
	select {
	case <-ch:
	case <-time.After(closeGrace):
		log.Debugf("forward: peer did not finish within %s, aborting", closeGrace)
	}
}

func forwardWS2WS(conn1, conn2 *websocket.Conn) {
	ch := make(chan struct{}, 2)

	go func() {
		defer func() { ch <- struct{}{} }()
		for {
			t, data, err := conn1.ReadMessage()
			if err != nil {
				logWSReadError(err)
				sendClose(conn2)
				return
			}
			if err := conn2.WriteMessage(t, data); err != nil {
				log.Errorln(err)
				// Tear both sides down so the opposite direction does not
				// linger until the grace period expires.
				conn1.Close()
				conn2.Close()
				return
			}
		}
	}()

	go func() {
		defer func() { ch <- struct{}{} }()
		for {
			t, data, err := conn2.ReadMessage()
			if err != nil {
				logWSReadError(err)
				sendClose(conn1)
				return
			}
			if err := conn1.WriteMessage(t, data); err != nil {
				log.Errorln(err)
				conn1.Close()
				conn2.Close()
				return
			}
		}
	}()

	waitDirections(ch)
}

func forwardWS2TCP(conn1 *websocket.Conn, conn2 net.Conn) {
	ch := make(chan struct{}, 2)

	go func() {
		defer func() { ch <- struct{}{} }()
		for {
			_, data, err := conn1.ReadMessage()
			if err != nil {
				logWSReadError(err)
				closeWrite(conn2)
				return
			}
			if err := writeAll(conn2, data); err != nil {
				log.Errorln(err)
				conn1.Close()
				conn2.Close()
				return
			}
		}
	}()

	go func() {
		defer func() { ch <- struct{}{} }()
		buf := make([]byte, ioBufferSize)
		for {
			n, err := conn2.Read(buf)
			if n > 0 {
				if werr := conn1.WriteMessage(websocket.BinaryMessage, buf[:n]); werr != nil {
					log.Errorln(werr)
					conn1.Close()
					conn2.Close()
					return
				}
			}
			if err != nil {
				if err != io.EOF {
					log.Errorln(err)
				}
				sendClose(conn1)
				return
			}
		}
	}()

	waitDirections(ch)
}

func forwardTCP2TCP(c1, c2 net.Conn) {
	ch := make(chan struct{}, 2)

	go func() {
		defer func() { ch <- struct{}{} }()
		if _, err := io.Copy(c1, c2); err != nil {
			log.Errorln(err)
			c1.Close()
			c2.Close()
		}
		closeWrite(c1)
	}()

	go func() {
		defer func() { ch <- struct{}{} }()
		if _, err := io.Copy(c2, c1); err != nil {
			log.Errorln(err)
			c1.Close()
			c2.Close()
		}
		closeWrite(c2)
	}()

	waitDirections(ch)
}

// logDialError reports a failed websocket dial. gorilla returns a non-nil
// response on handshake failures; log the status so upstream errors are
// diagnosable.
func logDialError(addr string, resp *http.Response, err error) {
	if resp != nil {
		if resp.Body != nil {
			resp.Body.Close()
		}
		log.Errorf("dial %s failed: status %d: %v", addr, resp.StatusCode, err)
		return
	}
	log.Errorf("dial %s failed: %v", addr, err)
}

type servers struct {
	listeners []net.Listener
}

func (s *servers) Close() {
	for _, l := range s.listeners {
		l.Close()
	}
}

func validRemoteScheme(scheme string) bool {
	switch scheme {
	case "ws", "wss", "tcp":
		return true
	}
	return false
}

// makeServers validates the configuration, binds every listener and starts
// serving. Binding happens synchronously so configuration mistakes are
// reported at startup instead of leaving the process with no listener.
func makeServers(cfg conf) (*servers, error) {
	setAllowedOrigins(cfg.AllowedOrigins)
	if err := setTrustedProxies(cfg.TrustedProxies); err != nil {
		return nil, err
	}
	initConnSem(cfg.MaxConnections)

	if len(cfg.ProxyConfig) == 0 {
		return nil, fmt.Errorf("no proxy_config configured")
	}

	var wsservers []*wsServer
	var tcpservers []*tcpServer

	for _, c := range cfg.ProxyConfig {
		remote, err := url.Parse(c.Remote)
		if err != nil {
			return nil, fmt.Errorf("parse remote %q: %w", c.Remote, err)
		}
		if !validRemoteScheme(remote.Scheme) {
			return nil, fmt.Errorf("unsupported remote scheme %q in %q", remote.Scheme, c.Remote)
		}
		if remote.Host == "" {
			return nil, fmt.Errorf("remote %q has no host", c.Remote)
		}
		if remote.Scheme == "tcp" && remote.Port() == "" {
			return nil, fmt.Errorf("remote %q has no port", c.Remote)
		}

		u, err := url.Parse(c.Listen)
		if err != nil {
			return nil, fmt.Errorf("parse listen %q: %w", c.Listen, err)
		}
		if u.Host == "" {
			return nil, fmt.Errorf("listen %q has no address", c.Listen)
		}

		switch u.Scheme {
		case "ws":
			path := u.Path
			if path == "" {
				path = "/"
			}
			rule := forwardRule{local: path, remote: c.Remote, token: c.Token}
			merged := false
			for _, s := range wsservers {
				if s.addr == u.Host {
					if s.hasPath(path) {
						return nil, fmt.Errorf("duplicate listen %s%s", u.Host, path)
					}
					s.rule = append(s.rule, rule)
					merged = true
					break
				}
			}
			if !merged {
				wsservers = append(wsservers, &wsServer{addr: u.Host, rule: []forwardRule{rule}})
			}
		case "tcp":
			tcpservers = append(tcpservers, &tcpServer{addr: u.Host, remote: c.Remote})
		default:
			return nil, fmt.Errorf("unsupported listen scheme %q", u.Scheme)
		}
	}

	s := &servers{}
	for _, ws := range wsservers {
		l, err := net.Listen("tcp", ws.addr)
		if err != nil {
			s.Close()
			return nil, err
		}
		s.listeners = append(s.listeners, l)
		go ws.serve(l)
	}
	for _, ts := range tcpservers {
		l, err := net.Listen("tcp", ts.addr)
		if err != nil {
			s.Close()
			return nil, err
		}
		s.listeners = append(s.listeners, l)
		go ts.serve(l)
	}
	return s, nil
}
