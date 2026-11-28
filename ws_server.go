package main

import (
	"crypto/subtle"
	"errors"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	log "github.com/fangdingjun/go-log/v5"
	"github.com/gorilla/websocket"
)

// allowedOrigins holds explicitly permitted browser origins (scheme included).
var allowedOrigins = map[string]bool{}

func setAllowedOrigins(list []string) {
	m := make(map[string]bool, len(list))
	for _, o := range list {
		o = strings.TrimSpace(o)
		if o == "" {
			continue
		}
		m[o] = true
	}
	allowedOrigins = m
}

// checkOrigin rejects cross-origin browser requests unless the origin is
// explicitly allowed. Requests without an Origin header come from non-browser
// clients (the normal case for this tunnel) and are allowed; same-origin
// browser requests are allowed too.
func checkOrigin(r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if origin == "" {
		return true
	}
	if allowedOrigins[origin] {
		return true
	}
	u, err := url.Parse(origin)
	if err != nil || u.Host == "" {
		return false
	}
	// Same-origin browser request. Only the host is compared because TLS may
	// be terminated by a proxy in front of us, changing the observed scheme.
	return strings.EqualFold(u.Host, r.Host)
}

var upgrader = websocket.Upgrader{
	ReadBufferSize:  1024,
	WriteBufferSize: 1024,
	CheckOrigin:     checkOrigin,
}

var dialer = &websocket.Dialer{
	HandshakeTimeout: dialTimeout,
	NetDialContext: (&net.Dialer{
		Timeout:   dialTimeout,
		KeepAlive: 30 * time.Second,
	}).DialContext,
}

type forwardRule struct {
	local  string
	remote string
	token  string
}

type wsServer struct {
	addr string
	rule []forwardRule
}

func (wss *wsServer) hasPath(p string) bool {
	for _, r := range wss.rule {
		if r.local == p {
			return true
		}
	}
	return false
}

func (wss *wsServer) serve(l net.Listener) {
	srv := &http.Server{
		Handler:           wss,
		ReadHeaderTimeout: 10 * time.Second,
	}
	if err := srv.Serve(l); err != nil && !errors.Is(err, net.ErrClosed) {
		log.Errorln(err)
	}
}

func tokenEqual(got, want string) bool {
	return subtle.ConstantTimeCompare([]byte(got), []byte(want)) == 1
}

// clientIP returns the address used for logging. X-Real-IP is only honoured
// when the request comes from a configured trusted proxy, so clients cannot
// forge log entries.
func clientIP(r *http.Request) string {
	if isTrustedProxy(r.RemoteAddr) {
		if ip := strings.TrimSpace(r.Header.Get("X-Real-IP")); net.ParseIP(ip) != nil {
			return ip
		}
	}
	return r.RemoteAddr
}

func (wss *wsServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	p := r.URL.Path
	var rule *forwardRule
	for i := range wss.rule {
		if wss.rule[i].local == p {
			rule = &wss.rule[i]
			break
		}
	}

	if rule == nil {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	if rule.token != "" && !tokenEqual(r.URL.Query().Get("token"), rule.token) {
		log.Errorf("from %s, unauthorized request %s", clientIP(r), p)
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}

	ip := clientIP(r)

	log.Debugf("from %s, request %s, forward to %s", ip, p, rule.remote)

	defer func() {
		log.Debugf("from %s, request finished", ip)
	}()

	if !acquireConn() {
		log.Errorf("too many connections, drop request from %s", ip)
		http.Error(w, "too many connections", http.StatusServiceUnavailable)
		return
	}
	defer releaseConn()

	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		// Upgrade has already written an error response; do not write again.
		log.Errorln(err)
		return
	}
	defer conn.Close()
	conn.SetReadLimit(maxMessageSize)

	u, err := url.Parse(rule.remote)
	if err != nil {
		log.Errorf("parse remote %q: %v", rule.remote, err)
		return
	}

	if u.Scheme == "ws" || u.Scheme == "wss" {
		conn1, resp, err := dialer.Dial(rule.remote, nil)
		if err != nil {
			logDialError(rule.remote, resp, err)
			return
		}
		if resp == nil {
			log.Errorf("dial remote ws %s: empty response", rule.remote)
			return
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusSwitchingProtocols {
			log.Errorf("dial remote ws %s: unexpected status %d", rule.remote, resp.StatusCode)
			return
		}
		defer conn1.Close()
		conn1.SetReadLimit(maxMessageSize)

		forwardWS2WS(conn, conn1)
		return
	}

	if u.Scheme == "tcp" {
		conn1, err := net.DialTimeout("tcp", u.Host, dialTimeout)
		if err != nil {
			log.Errorln(err)
			return
		}
		defer conn1.Close()

		forwardWS2TCP(conn, conn1)
		return
	}

	log.Errorf("unsupported scheme %q", u.Scheme)
}
