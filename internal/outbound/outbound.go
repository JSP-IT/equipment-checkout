// Package outbound is the only way out of the application: every connection to another server, by HTTP or to the mail
// server, is made through its Gate, so that nothing can forget isolated mode (ISOLATED_MODE). A test of this package
// refuses HTTP clients and dialers made anywhere else.
package outbound

import (
	"context"
	"crypto/tls"
	"errors"
	"net"
	"net/http"
	"time"
)

// ErrClosed is the error of a connection that the gate refuses.
var ErrClosed = errors.New("isolated mode: outbound connections are off")

// Gate lets outbound connections through or, in isolated mode, refuses them before anything is opened. The zero Gate
// refuses: code that was not given the application's gate cannot connect.
type Gate struct{ open bool }

// New makes the application's gate.
func New(isolated bool) Gate { return Gate{open: !isolated} }

// Isolated tells whether the gate refuses every connection.
func (g Gate) Isolated() bool { return !g.open }

type transport struct {
	gate Gate
	base http.RoundTripper
}

func (t transport) RoundTrip(r *http.Request) (*http.Response, error) {
	if t.gate.Isolated() {
		if r.Body != nil {
			r.Body.Close()
		}
		return nil, ErrClosed
	}
	return t.base.RoundTrip(r)
}

// Transport puts the gate in front of base; nil is Go's default transport.
func (g Gate) Transport(base http.RoundTripper) http.RoundTripper {
	if base == nil {
		base = http.DefaultTransport
	}
	return transport{gate: g, base: base}
}

// Client is an HTTP client behind the gate, with a time limit for each request (0: none, the request's context has it).
func (g Gate) Client(timeout time.Duration) *http.Client {
	return &http.Client{Timeout: timeout, Transport: g.Transport(nil)}
}

// Direct is a Client that does not follow redirects, for requests with a person's token: it goes only to the
// configured address.
func (g Gate) Direct() *http.Client {
	c := g.Client(0)
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return c
}

// Dial opens a TCP connection for something else than HTTP (the mail server), with TLS from the start when config is
// given.
func (g Gate) Dial(ctx context.Context, address string, config *tls.Config) (net.Conn, error) {
	if g.Isolated() {
		return nil, ErrClosed
	}
	if config != nil {
		return (&tls.Dialer{Config: config}).DialContext(ctx, "tcp", address)
	}
	return (&net.Dialer{}).DialContext(ctx, "tcp", address)
}
