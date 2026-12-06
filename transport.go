package kuma

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	engineio "github.com/maldikhan/go.socket.io/engine.io/v4/client"
	enginepolling "github.com/maldikhan/go.socket.io/engine.io/v4/client/transport/polling"
	enginews "github.com/maldikhan/go.socket.io/engine.io/v4/client/transport/websocket"
	socketio "github.com/maldikhan/go.socket.io/socket.io/v5/client"
	"golang.org/x/net/websocket"
)

// errWebSocketNotConnected mirrors the sentinel the socket.io library's own
// WebSocket implementation reports for a connection that was never dialed.
var errWebSocketNotConnected = errors.New("socket connection is not initialized")

// defaultPollingInterval is the interval the socket.io library polls with until
// the server's handshake states its own.
const defaultPollingInterval = 10 * time.Second

// maxPollingPayloadSize caps the body of a long-polling response. The engine.io
// server flushes every packet it buffered into one body, the lists it sends
// after a login included, so the library's default of 4 MiB is too tight for
// a large instance. This is the limit cookieWebSocket has, see
// websocket.DefaultMaxPayloadBytes; the library's own WebSocket transport has
// 4 MiB too.
const maxPollingPayloadSize = websocket.DefaultMaxPayloadBytes

// socketIOPath is the path Uptime Kuma serves socket.io on.
const socketIOPath = "/socket.io/"

// httpBaseURL parses baseURL and normalizes it to what every request of the
// client is built from: a ws or wss scheme becomes http or https, and trailing
// slashes, the query and the fragment are removed. Uptime Kuma cannot be served
// under a sub-path, so a URL with any other path is rejected, and so is one
// with an @, encoded or not, in its query or fragment, which is likely part of
// a user name or password. A URL it rejects is a RequestConfigError that hides
// what may be a user name and password, see hideUserinfo.
func httpBaseURL(baseURL string) (*url.URL, error) {
	parsed, err := url.Parse(baseURL)
	if err != nil {
		message := fmt.Sprintf("parse base url: %s", err)

		// The cause quotes parts of the URL too, such as the start of a
		// password with a slash in it as an invalid port.
		if hidden := hideUserinfo(baseURL); hidden != baseURL {
			message = fmt.Sprintf(
				"parse base url: %q is not a valid URL; check its host and port, and, if it has a "+
					"user name and password, that special characters in them are percent-encoded "+
					"and the @ after them is not",
				hidden,
			)
		}

		return nil, &RequestConfigError{Option: RequestConfigBaseURL, message: message}
	}

	switch parsed.Scheme {
	case "ws":
		parsed.Scheme = "http"

	case "wss":
		parsed.Scheme = "https"

	case "http", "https":

	default:
		return nil, &RequestConfigError{
			Option:  RequestConfigBaseURL,
			message: fmt.Sprintf("base url %q: unsupported scheme %q", hideUserinfo(baseURL), parsed.Scheme),
		}
	}

	// Not Hostname: a host of just a port, such as ":3001", is dialed as the
	// local system.
	if parsed.Host == "" {
		return nil, &RequestConfigError{
			Option:  RequestConfigBaseURL,
			message: fmt.Sprintf("base url %q: no host", hideUserinfo(baseURL)),
		}
	}

	// The escaped path, so that an encoded slash is not taken for a trailing one.
	if strings.Trim(parsed.EscapedPath(), "/") != "" {
		hidden := hideUserinfo(baseURL)
		message := fmt.Sprintf(
			"base url %q: has a path, but Uptime Kuma cannot be served under a sub-path; remove the path",
			hidden,
		)

		// A slash in a password ends the host, and the rest becomes the path.
		if hidden != baseURL {
			message += ", or, if it is part of a user name or password, percent-encode the special characters in them"
		}

		return nil, &RequestConfigError{Option: RequestConfigBaseURL, message: message}
	}

	// So does a question mark or a hash, and the rest becomes the query or
	// fragment. Dropping that would leave the user name as the host.
	if start := strings.IndexAny(baseURL, "?#"); start >= 0 {
		ignored := baseURL[start:]

		if hideUserinfo(ignored) != ignored {
			return nil, &RequestConfigError{
				Option: RequestConfigBaseURL,
				message: fmt.Sprintf(
					"base url %q: has an @ in its query or fragment; remove the query and fragment, or, if it is "+
						"part of a user name or password, percent-encode the special characters in them",
					hideUserinfo(baseURL),
				),
			}
		}
	}

	parsed.Path = ""
	parsed.RawPath = ""
	parsed.RawQuery = ""
	parsed.ForceQuery = false
	parsed.Fragment = ""
	parsed.RawFragment = ""

	return parsed, nil
}

// hideUserinfo replaces everything up to the last @ in a rejected base URL, or
// up to the last %40, an encoded @, if it has no @. url.URL.Redacted is no help
// there: it takes a URL that parses, and finds no password in one such as
// "admin:password@host", whose scheme is missing. A URL with neither is
// returned as it is: in "http://admin:password", nothing tells the password
// from a mistyped port.
func hideUserinfo(baseURL string) string {
	at := strings.LastIndex(baseURL, "@")
	if at < 0 {
		at = strings.LastIndex(baseURL, "%40")
	}

	if at < 0 {
		return baseURL
	}

	return "xxxxx" + baseURL[at:]
}

// newSocketIOClient builds the socket.io client for the server at httpBase, the
// base URL as httpBaseURL returns it, with transports that carry the cookies in
// the jar of httpClient: the long-polling requests through httpClient itself,
// and the WebSocket handshake through webSocket, which has to hold the same
// jar.
//
// The library's own transports take neither a cookie jar nor a header, and an
// Uptime Kuma 3.x server authenticates a socket.io connection by the session
// cookie (or the API key, see WithAPIKey) on its handshake alone, see
// AuthSchemeHTTP. The headers WithHeaders configures reach the long-polling
// requests through the round tripper of httpClient, see headerRoundTripper,
// and the WebSocket handshake through cookieWebSocket. Both transports accept
// payloads of up to 32 MiB, see maxPollingPayloadSize, and the engine.io
// client does not reconnect on its own. Over long polling, a pong is sent
// without waiting for its answer, see asyncPongTransport.
//
// onClose is called when the connection drops for good: the server closed it,
// answered that it no longer holds the session, or stopped sending heartbeats.
// The engine.io client reports that, but the socket.io client built on it does
// not pass it on, so a command would otherwise be sent into the dead
// connection and wait for an ack that cannot come. It is not called for a
// close the client asked for itself.
//
// The onDialError of webSocket is called when the WebSocket connection cannot
// be opened. The engine.io client has stopped polling by then and does not
// resume it, so the connection never comes up, but it only logs the error. The
// call is made with a lock of the engine.io client held, so it must neither
// block nor call back into that client.
//
// onPollingError is called for the errors of the long-polling requests that
// keep a connection from coming up, but that the library only logs too: a
// packet that could not be sent, such as the socket.io CONNECT, which is not
// sent again. It is also called once the connection is up, must not block, and
// is not called for a request that was cancelled. A server certificate other
// than the pinned one, on any request, goes to the onMismatch of httpClient,
// which should be the same function.
func newSocketIOClient(
	httpBase *url.URL,
	logger socketio.Logger,
	httpClient *pollingHTTPClient,
	webSocket *cookieWebSocket,
	onPollingError func(err error),
	onClose func(),
) (*socketio.Client, error) {
	// Not JoinPath: on the empty path of httpBase it leaves out the leading
	// slash, and the jar then finds no cookie for the WebSocket handshake.
	socketURL := *httpBase
	socketURL.Path = socketIOPath

	wsTransport, err := enginews.NewTransport(
		enginews.WithLogger(logger),
		enginews.WithWebSocket(webSocket),
	)
	if err != nil {
		return nil, fmt.Errorf("create websocket transport: %w", err)
	}

	pollingTransport, err := enginepolling.NewTransport(
		enginepolling.WithLogger(logger),
		enginepolling.WithDefaultPinger(time.NewTicker(defaultPollingInterval)),
		enginepolling.WithHTTPClient(httpClient),
		enginepolling.WithMaxPayloadSize(maxPollingPayloadSize),
	)
	if err != nil {
		return nil, fmt.Errorf("create polling transport: %w", err)
	}

	engineClient, err := engineio.NewClient(
		engineio.WithURL(&socketURL),
		engineio.WithLogger(logger),
		engineio.WithSupportedTransports([]engineio.Transport{
			wsTransport,
			&asyncPongTransport{
				enginePollingTransport: pollingTransport,
				logger:                 logger,
				onSendError:            onPollingError,
			},
		}),
		// A connection the library re-established on its own would come up
		// without a login on a 2.x server and behind the back of the state
		// cache. Connecting again is Resync's job, see reconnectLocked.
		engineio.WithReconnect(false),
	)
	if err != nil {
		return nil, fmt.Errorf("create engine.io client: %w", err)
	}

	engineClient.On("close", func([]byte) { onClose() })

	client, err := socketio.NewClient(
		socketio.WithEngineIOClient(engineClient),
		socketio.WithLogger(logger),
	)
	if err != nil {
		return nil, fmt.Errorf("create socketio client: %w", err)
	}

	return client, nil
}

// pollingHTTPClient is the http.Client of the long-polling transport, except
// that it reports a server certificate other than the pinned one to
// onMismatch, and that it does not close a poll the transport cancels.
//
// The library retries a poll that failed and only logs why.
//
// The library cancels the pending poll when it upgrades to WebSocket, before
// it opens the WebSocket connection. An engine.io server takes a poll the
// client closes before it was answered for a transport error and ends the
// session, and then refuses the upgrade on it: "Session ID unknown". So a
// poll the transport cancels is given up on, but its request is left open
// until the server answers it, which it does with a noop once the WebSocket
// is probed, or until lifetime ends. The upgrade happens before the socket.io
// CONNECT, so that answer has no socket.io packet to lose.
type pollingHTTPClient struct {
	*http.Client

	onMismatch func(err error)
	lifetime   context.Context
	logger     socketio.Logger
}

// pollResult is the outcome of a poll's request.
type pollResult struct {
	resp *http.Response
	err  error
}

// Do sends req. A GET, which is a poll or the handshake, is left open when
// its context ends, see pollingHTTPClient.
func (c *pollingHTTPClient) Do(req *http.Request) (*http.Response, error) {
	if req.Method != http.MethodGet {
		return c.send(req)
	}

	ctx, cancel := context.WithCancel(c.lifetime)

	results := make(chan pollResult, 1)

	go func() {
		//nolint:bodyclose // closed by the caller of Do, or by discardPoll.
		resp, err := c.send(req.WithContext(ctx))
		results <- pollResult{resp: resp, err: err}
	}()

	select {
	case result := <-results:
		if result.err != nil {
			cancel()

			return nil, result.err
		}

		result.resp.Body = &cancelOnClose{ReadCloser: result.resp.Body, cancel: cancel}

		return result.resp, nil

	case <-req.Context().Done():
		go c.discardPoll(results, cancel)

		return nil, fmt.Errorf("poll: %w", context.Cause(req.Context()))
	}
}

// send sends req and reports a pinned certificate mismatch.
func (c *pollingHTTPClient) send(req *http.Request) (*http.Response, error) {
	resp, err := c.Client.Do(req)
	if errors.Is(err, ErrCertificateFingerprintMismatch) {
		c.onMismatch(err)
	}

	//nolint:wrapcheck // the transport gets the errors of the http.Client as they are.
	return resp, err
}

// noopPacket is the engine.io packet the server lets a poll go with.
const noopPacket = "6"

// discardPoll waits for the answer of a poll the transport gave up on and
// throws it away. An answer other than the noop it is expected to be is
// logged: a refusal says the server ended the session, and the packets of
// any other answer do not reach the client.
func (c *pollingHTTPClient) discardPoll(results <-chan pollResult, cancel context.CancelFunc) {
	defer cancel()

	result := <-results
	if result.err != nil {
		return
	}

	defer result.resp.Body.Close()

	if result.resp.StatusCode != http.StatusOK {
		c.logger.Warnf("a poll the transport gave up on was answered with %s", result.resp.Status)

		return
	}

	body, err := io.ReadAll(io.LimitReader(result.resp.Body, maxPollingPayloadSize))
	if err != nil || string(body) == noopPacket {
		return
	}

	// The packets may carry monitor data or credentials, so only their size
	// is logged.
	c.logger.Warnf("discarded the answer of a poll the transport gave up on: %d bytes", len(body))
}

// cancelOnClose is a response body that ends the context of its request when
// it is closed.
type cancelOnClose struct {
	io.ReadCloser

	cancel context.CancelFunc
}

// Close closes the body and ends the request's context.
func (b *cancelOnClose) Close() error {
	defer b.cancel()

	//nolint:wrapcheck // a response body passes its errors on as they are.
	return b.ReadCloser.Close()
}

// pongPacket is the engine.io packet a ping is answered with.
const pongPacket = "3"

// enginePollingTransport names the library's long-polling transport so that it
// can be embedded: under its own name, Transport, the embedded field would hide
// its method of the same name.
type enginePollingTransport = enginepolling.Transport

// asyncPongTransport is the socket.io library's long-polling transport, except
// that it sends a pong on a goroutine of its own.
//
// The engine.io client answers a ping on the goroutine that also watches the
// heartbeat, and over long polling the answer is an HTTP request without a
// deadline. A server that goes silent before it answers that request would
// keep the missed heartbeat from being noticed, and the connection from being
// reported lost. The request ends with the connection's context, which
// connectionLost and teardown cancel.
//
// Only one pong is in flight at a time, so a server that keeps pinging without
// answering cannot pile up goroutines and requests. The pings that arrive
// meanwhile are answered by one more pong once that request has ended; until
// then, none is sent. They cannot be ignored, because the server may have taken
// the pong in flight and pinged again before its answer arrived here.
type asyncPongTransport struct {
	*enginePollingTransport

	logger      socketio.Logger
	onSendError func(err error)

	mu sync.Mutex
	// sending is whether a pong is in flight, owed whether another one has to
	// follow it. Both are guarded by mu.
	sending bool
	owed    bool
}

// SendMessage sends message, and does not wait for it to be sent if it is a
// pong. A pong whose request fails is only logged, which is all the engine.io
// client does about it too. The library does not check the status of the
// response, so a pong the server rejects counts as sent. The error of any other
// message is reported to onSendError too, unless its request was cancelled.
func (t *asyncPongTransport) SendMessage(message []byte) error {
	if string(message) != pongPacket {
		err := t.enginePollingTransport.SendMessage(message)
		if err != nil && !errors.Is(err, context.Canceled) {
			t.onSendError(err)
		}

		//nolint:wrapcheck // a transport passes its errors on as they are.
		return err
	}

	t.mu.Lock()
	defer t.mu.Unlock()

	if t.sending {
		t.owed = true

		return nil
	}

	t.sending = true

	go t.sendPongs()

	return nil
}

// stopPollingHook, if set, is called before the long-polling transport is
// stopped. A test uses it to hold the upgrade to WebSocket until a poll is
// pending, see SetStopPollingHook.
//
//nolint:gochecknoglobals // a test seam, set by tests that do not run in parallel.
var stopPollingHook atomic.Pointer[func()]

// Stop stops the long-polling transport.
func (t *asyncPongTransport) Stop() error {
	hook := stopPollingHook.Load()
	if hook != nil {
		(*hook)()
	}

	//nolint:wrapcheck // a transport passes its errors on as they are.
	return t.enginePollingTransport.Stop()
}

// sendPongs sends a pong, and another one for as long as one is owed.
func (t *asyncPongTransport) sendPongs() {
	for {
		err := t.enginePollingTransport.SendMessage([]byte(pongPacket))
		if err != nil {
			t.logger.Errorf("send pong: %s", err)
		}

		if !t.nextPong() {
			return
		}
	}
}

// nextPong reports whether a pong is owed, and takes it. If none is, no pong is
// in flight anymore.
func (t *asyncPongTransport) nextPong() bool {
	t.mu.Lock()
	defer t.mu.Unlock()

	t.sending = t.owed
	t.owed = false

	return t.sending
}

// cookieWebSocket stands in for the socket.io library's WebSocket
// implementation. Its handshake uses the TLS configuration of WithTLSConfig and
// WithCertificateFingerprint, and carries the headers WithHeaders configured
// and the cookies the jar holds for the target, which is how the session cookie
// reaches the server on an upgraded connection. It leaves the payload limit at
// x/net's 32 MiB instead of the library's 4 MiB, see maxPollingPayloadSize, and
// reports a failed dial to onDialError, see newSocketIOClient.
type cookieWebSocket struct {
	jar         http.CookieJar
	headers     *requestHeaderSet
	tlsConfig   *tls.Config
	onDialError func(err error)
	conn        *websocket.Conn
}

// Dial opens the WebSocket connection with the jar's cookies and the
// configured headers on the handshake, the way headerRoundTripper adds them
// to the long-polling requests: only for the server's own origin, see
// requestHeaderSet. An error is reported to onDialError too.
func (w *cookieWebSocket) Dial(ctx context.Context, target *url.URL, origin *url.URL) error {
	err := w.open(ctx, target, origin)
	if err != nil {
		w.onDialError(err)
	}

	return err
}

// Send writes a message frame to the WebSocket connection.
func (w *cookieWebSocket) Send(v []byte) error {
	if w.conn == nil {
		return errWebSocketNotConnected
	}

	err := websocket.Message.Send(w.conn, string(v))
	if err != nil {
		return fmt.Errorf("send: %w", err)
	}

	return nil
}

// Receive reads the next message frame from the WebSocket connection.
func (w *cookieWebSocket) Receive(v *[]byte) error {
	if w.conn == nil {
		return errWebSocketNotConnected
	}

	err := websocket.Message.Receive(w.conn, v)
	if err != nil {
		return fmt.Errorf("receive: %w", err)
	}

	return nil
}

// Close closes the WebSocket connection.
func (w *cookieWebSocket) Close() error {
	if w.conn == nil {
		return nil
	}

	err := w.conn.Close()
	if err != nil {
		return fmt.Errorf("close: %w", err)
	}

	return nil
}

// open is Dial without the report to onDialError.
func (w *cookieWebSocket) open(ctx context.Context, target *url.URL, origin *url.URL) error {
	config, err := websocket.NewConfig(target.String(), origin.String())
	if err != nil {
		return fmt.Errorf("create websocket config: %w", err)
	}

	if w.tlsConfig != nil {
		config.TlsConfig = w.tlsConfig.Clone()

		// The handshake is HTTP/1.1, whatever the HTTP requests negotiate.
		config.TlsConfig.NextProtos = nil
	}

	if cookie := cookieHeader(w.jar, target); cookie != "" {
		config.Header.Set("Cookie", cookie)
	}

	w.headers.apply(config.Header, target)

	conn, err := dialWebSocket(ctx, config)
	if err != nil {
		return fmt.Errorf("dial websocket on %s: %w", target.Host, err)
	}

	w.conn = conn

	return nil
}

// cookieHeader renders the cookies jar holds for target as a Cookie header
// value. The jar indexes by the http scheme, so a ws or wss target is looked up
// under the scheme its handshake is actually made over.
func cookieHeader(jar http.CookieJar, target *url.URL) string {
	if jar == nil {
		return ""
	}

	lookup := *target

	switch lookup.Scheme {
	case "ws":
		lookup.Scheme = "http"

	case "wss":
		lookup.Scheme = "https"

	default:
	}

	cookies := jar.Cookies(&lookup)

	parts := make([]string, 0, len(cookies))
	for _, cookie := range cookies {
		parts = append(parts, cookie.Name+"="+cookie.Value)
	}

	return strings.Join(parts, "; ")
}
