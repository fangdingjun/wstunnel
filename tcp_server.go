package main

import (
	"errors"
	"net"
	"net/http"
	"net/url"
	"time"

	log "github.com/fangdingjun/go-log/v5"
)

type tcpServer struct {
	addr   string
	remote string
}

func (srv *tcpServer) serve(l net.Listener) {
	defer l.Close()

	var delay time.Duration
	for {
		conn, err := l.Accept()
		if err != nil {
			// A closed listener means shutdown: stop.
			if errors.Is(err, net.ErrClosed) {
				log.Debugf("listener %s closed", srv.addr)
				return
			}
			// Retry transient errors (e.g. EMFILE) with exponential
			// backoff instead of permanently killing the listener.
			if delay == 0 {
				delay = 5 * time.Millisecond
			} else {
				delay *= 2
			}
			if delay > time.Second {
				delay = time.Second
			}
			log.Errorf("accept error: %v; retrying in %v", err, delay)
			time.Sleep(delay)
			continue
		}
		delay = 0

		if !acquireConn() {
			log.Errorf("too many connections, drop %s", conn.RemoteAddr())
			conn.Close()
			continue
		}
		go func(c net.Conn) {
			defer releaseConn()
			srv.serveConn(c)
		}(conn)
	}
}

func (srv *tcpServer) serveConn(c net.Conn) {
	defer c.Close()

	log.Debugf("connected from %s, forward to %s", c.RemoteAddr(), srv.remote)

	defer func() {
		log.Debugf("from %s, finished", c.RemoteAddr())
	}()

	u, err := url.Parse(srv.remote)
	if err != nil {
		log.Errorf("parse remote %q: %v", srv.remote, err)
		return
	}

	switch u.Scheme {
	case "ws", "wss":
		conn1, resp, err := dialer.Dial(srv.remote, nil)
		if err != nil {
			logDialError(srv.remote, resp, err)
			return
		}
		if resp != nil && resp.Body != nil {
			resp.Body.Close()
		}
		if resp == nil || resp.StatusCode != http.StatusSwitchingProtocols {
			log.Errorf("dial remote ws %s: unexpected response", srv.remote)
			return
		}
		defer conn1.Close()
		conn1.SetReadLimit(maxMessageSize)

		forwardWS2TCP(conn1, c)

	case "tcp":
		conn1, err := net.DialTimeout("tcp", u.Host, dialTimeout)
		if err != nil {
			log.Errorln(err)
			return
		}
		defer conn1.Close()

		forwardTCP2TCP(c, conn1)

	default:
		log.Errorf("unsupported scheme %q", u.Scheme)
	}
}
