package kuma

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"time"

	"golang.org/x/net/websocket"
)

// maxRecordedHandshake caps how much of the server's answer to a WebSocket
// handshake is kept for the error of a refused one.
const maxRecordedHandshake = 4 << 10

// maxUpgradeErrorBody caps how much of the body of a refused handshake an
// upgradeStatusError carries.
const maxUpgradeErrorBody = 256

// upgradeStatusError is a WebSocket handshake the server answered with a
// status other than 101 Switching Protocols. It unwraps to
// websocket.ErrBadStatus, which is all x/net/websocket reports of it.
type upgradeStatusError struct {
	status     int
	statusLine string
	body       string
}

func (e *upgradeStatusError) Error() string {
	if e.body == "" {
		return fmt.Sprintf("%s: %s", websocket.ErrBadStatus, e.statusLine)
	}

	return fmt.Sprintf("%s: %s: %q", websocket.ErrBadStatus, e.statusLine, e.body)
}

func (*upgradeStatusError) Unwrap() error {
	return websocket.ErrBadStatus
}

// sessionUnknown reports whether the server refused the handshake because it
// does not know the engine.io session it is for, which is what engine.io
// answers once it ended the session.
func (e *upgradeStatusError) sessionUnknown() bool {
	return e.status == http.StatusBadRequest && strings.Contains(e.body, "Session ID unknown")
}

// isUpgradeSessionUnknown reports whether err is a WebSocket handshake refused
// for a session the server does not know, see upgradeStatusError.
func isUpgradeSessionUnknown(err error) bool {
	statusErr, ok := errors.AsType[*upgradeStatusError](err)

	return ok && statusErr.sessionUnknown()
}

// dialWebSocket opens the WebSocket connection config describes, the way
// config.DialContext does, except that a handshake the server refuses is
// reported with its status and body, see upgradeStatusError.
func dialWebSocket(ctx context.Context, config *websocket.Config) (*websocket.Conn, error) {
	netConn, err := dialWebSocketTransport(ctx, config)
	if err != nil {
		return nil, err
	}

	recorder := &handshakeRecorder{Conn: netConn}

	// The handshake has no deadline of its own: the end of ctx ends it.
	stop := context.AfterFunc(ctx, func() {
		_ = netConn.SetDeadline(time.Now())
	})

	conn, err := websocket.NewClient(config, recorder)
	if !stop() {
		_ = netConn.Close()

		return nil, fmt.Errorf("websocket handshake: %w", context.Cause(ctx))
	}

	if err != nil {
		_ = netConn.Close()

		if errors.Is(err, websocket.ErrBadStatus) {
			return nil, recorder.statusError()
		}

		return nil, fmt.Errorf("websocket handshake: %w", err)
	}

	recorder.stop()

	return conn, nil
}

// dialWebSocketTransport opens the TCP connection, with TLS for a wss URL, a
// WebSocket handshake is made over.
func dialWebSocketTransport(ctx context.Context, config *websocket.Config) (net.Conn, error) {
	dialer := config.Dialer
	if dialer == nil {
		dialer = &net.Dialer{}
	}

	address := config.Location.Host

	switch config.Location.Scheme {
	case "ws":
		address = withDefaultPort(address, "80")

		conn, err := dialer.DialContext(ctx, "tcp", address)
		if err != nil {
			return nil, fmt.Errorf("dial: %w", err)
		}

		return conn, nil

	case "wss":
		address = withDefaultPort(address, "443")

		tlsDialer := &tls.Dialer{NetDialer: dialer, Config: config.TlsConfig}

		conn, err := tlsDialer.DialContext(ctx, "tcp", address)
		if err != nil {
			return nil, fmt.Errorf("dial: %w", err)
		}

		return conn, nil

	default:
		return nil, websocket.ErrBadScheme
	}
}

// withDefaultPort adds port to address, unless it has one.
func withDefaultPort(address string, port string) string {
	_, _, err := net.SplitHostPort(address)
	if err != nil {
		return net.JoinHostPort(address, port)
	}

	return address
}

// handshakeRecorder is the connection of a WebSocket handshake, which keeps
// what it reads of the server's answer until stop, up to maxRecordedHandshake.
type handshakeRecorder struct {
	net.Conn

	recorded []byte
	stopped  bool
}

// Read reads from the connection, and records what it read while the
// handshake is under way.
func (r *handshakeRecorder) Read(p []byte) (int, error) {
	n, err := r.Conn.Read(p)

	if !r.stopped && len(r.recorded) < maxRecordedHandshake {
		r.recorded = append(r.recorded, p[:min(n, maxRecordedHandshake-len(r.recorded))]...)
	}

	//nolint:wrapcheck // a connection passes its errors on as they are.
	return n, err
}

// stop ends the recording, once the handshake succeeded.
func (r *handshakeRecorder) stop() {
	r.stopped = true
	r.recorded = nil
}

// statusError returns the error of a handshake the server answered with a
// status other than 101, from what was recorded of that answer. The body is
// there too, up to maxRecordedHandshake: x/net/websocket closes the response
// it refuses, which reads the body to its end.
func (r *handshakeRecorder) statusError() error {
	resp, err := http.ReadResponse(bufio.NewReader(bytes.NewReader(r.recorded)), nil)
	if err != nil {
		return websocket.ErrBadStatus
	}

	defer resp.Body.Close()

	// A body cut short by the end of the recording is reported as far as it
	// goes.
	body, _ := io.ReadAll(io.LimitReader(resp.Body, maxUpgradeErrorBody))

	return &upgradeStatusError{
		status:     resp.StatusCode,
		statusLine: resp.Status,
		body:       strings.TrimSpace(strings.ToValidUTF8(string(body), "�")),
	}
}
