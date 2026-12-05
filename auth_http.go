package kuma

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// AuthScheme is the way an Uptime Kuma server authenticates a client, which
// changed between the major versions, see WithAuthScheme.
type AuthScheme int

const (
	// AuthSchemeAuto lets New detect the scheme, which is the default.
	AuthSchemeAuto AuthScheme = iota

	// AuthSchemeSocket is the login of Uptime Kuma 2.x: a login command on the
	// socket.io connection, answered with a session token that is presented
	// the same way.
	AuthSchemeSocket

	// AuthSchemeHTTP is the login of Uptime Kuma 3.x: a login over HTTP that
	// answers with a session cookie, which the socket.io connection then
	// carries on its handshake. The server authenticates the connection from
	// that cookie alone and has no login command any more.
	AuthSchemeHTTP
)

// String names the scheme.
func (s AuthScheme) String() string {
	switch s {
	case AuthSchemeAuto:
		return "auto"

	case AuthSchemeSocket:
		return "socket"

	case AuthSchemeHTTP:
		return "http"

	default:
		return "unknown"
	}
}

// WithAuthScheme pins the way the client authenticates instead of letting New
// detect it.
//
// New detects the scheme with one request to the server before it connects,
// see Client.AuthScheme, and the detection is right for every Uptime Kuma
// release. Pinning it is for a proxy in front of the server that answers that
// request itself, and for tests. A pinned scheme the server does not speak
// fails the login rather than the detection.
func WithAuthScheme(scheme AuthScheme) Option {
	return func(c *Client) {
		c.authScheme = scheme
	}
}

// settleAuthScheme sets the scheme the client authenticates with: the one
// WithAuthScheme pinned, or the one the server is detected to speak. A client
// with an API key fails here on any scheme but AuthSchemeHTTP, with the
// evidence the scheme was settled on, see ErrAPIKeyUnsupported.
func (c *Client) settleAuthScheme(ctx context.Context, creds credentials) error {
	c.scheme = c.authScheme
	evidence := "pinned with WithAuthScheme"

	if c.scheme == AuthSchemeAuto {
		var err error

		c.scheme, evidence, err = c.auth.detectAuthScheme(ctx)
		if err != nil {
			return err
		}
	}

	if creds.apiKey != "" && c.scheme != AuthSchemeHTTP {
		return fmt.Errorf("%w (auth scheme %s, %s)", ErrAPIKeyUnsupported, c.scheme, evidence)
	}

	return nil
}

// ErrTwoFactorLocked is returned when the server refuses to verify any further
// one-time codes because too many wrong ones were sent, see
// ErrInvalidTOTPCode. An Uptime Kuma 3.x server has two such limits:
//
//   - It ends a login after five wrong codes. The way out is a new login.
//   - It locks two-factor verification for the account for 15 minutes after ten
//     wrong codes in a row, across logins. A new login is refused as well until
//     the lock expires, even with a correct code. The server does not state the
//     remaining time.
var ErrTwoFactorLocked = errors.New("two-factor authentication locked after too many wrong codes")

// RateLimitedError is the error a login refused by the server's rate limiter
// is reported with. It wraps ErrRateLimited, so errors.Is keeps matching on
// that, and carries how long the server asked the client to wait where the
// server said so.
//
// An Uptime Kuma 3.x server allows three logins per ten seconds per client
// address and ten of any other authentication request per minute, and answers
// the ones beyond that with a Retry-After. It limits nothing when it runs in
// development mode. A 2.x server, see ErrRateLimited, states no wait.
type RateLimitedError struct {
	// RetryAfter is how long the server asked the client to wait before the
	// next attempt, or zero where it did not say.
	RetryAfter time.Duration
}

func (e *RateLimitedError) Error() string {
	if e.RetryAfter <= 0 {
		return ErrRateLimited.Error()
	}

	return fmt.Sprintf("%s, retry after %s", ErrRateLimited, e.RetryAfter)
}

func (*RateLimitedError) Unwrap() error {
	return ErrRateLimited
}

// sessionCookieName is the cookie an Uptime Kuma 3.x server hands out on a
// successful login and authenticates the socket.io connection from. It is
// better-auth's default, and the server configures no other.
const sessionCookieName = "better-auth.session_token"

// secureSessionCookieName is the name better-auth uses for the same cookie when
// it is configured for secure cookies, which an Uptime Kuma 3.x server is not,
// see WithSessionToken. A preset token is stored under both names, so a server
// that starts to use it does not refuse a token that is fine.
const secureSessionCookieName = "__Secure-" + sessionCookieName

// betterAuthProbeTimeout bounds the request that detects the auth scheme, on
// its own next to the caller's deadline, because New has not started the
// connect it could charge it to yet.
const betterAuthProbeTimeout = 15 * time.Second

// better-auth's error codes the login classifies, as its JSON error bodies
// name them.
const (
	betterAuthCodeInvalidCredentials = "INVALID_USERNAME_OR_PASSWORD"
	betterAuthCodeInvalidCode        = "INVALID_CODE"
	betterAuthCodeInvalidTwoFactor   = "INVALID_TWO_FACTOR_COOKIE"
	betterAuthCodeTooManyAttempts    = "TOO_MANY_ATTEMPTS_REQUEST_NEW_CODE"
	betterAuthCodeAccountLocked      = "ACCOUNT_TEMPORARILY_LOCKED"
	betterAuthCodeBannedUser         = "BANNED_USER"
)

// betterAuthClient speaks to the HTTP authentication endpoints of an Uptime
// Kuma 3.x server, see AuthSchemeHTTP. The cookies the server sets are kept
// in the jar the socket.io transports read, which is how a login here
// authenticates the connection made afterwards.
type betterAuthClient struct {
	base *url.URL
	http *http.Client
	jar  http.CookieJar
}

// betterAuthError is the JSON body better-auth answers a refused request with.
type betterAuthError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// signInResponse is the body of an accepted sign-in or one-time code.
type signInResponse struct {
	Token             string `json:"token"`
	TwoFactorRedirect bool   `json:"twoFactorRedirect"`
}

// sessionResponse is the body of a get-session, null when there is none.
type sessionResponse struct {
	User sessionUser `json:"user"`
}

// sessionUser is the account a session belongs to, as far as the client reads
// it.
type sessionUser struct {
	TwoFactorEnabled bool `json:"twoFactorEnabled"`
}

// setupResponse is the body of a setup, which the server answers like its
// socket.io acks.
type setupResponse struct {
	OK  bool   `json:"ok"`
	Msg string `json:"msg"`
}

// twoFactorEnableResponse is the body of a two-factor/enable.
type twoFactorEnableResponse struct {
	TOTPURI string `json:"totpURI"`
}

// detectAuthScheme asks the server how it authenticates, see AuthSchemeHTTP.
//
// The probe is better-auth's health endpoint, which a 3.x server answers with
// JSON. A 2.x server has no such route and answers the request with the
// single-page application its catch-all serves for any unknown path, as HTML
// and with a 200. The media type is therefore what tells them apart, with one
// exception: the better-auth of the early 3.0 nightlies answered a limited
// request with a 429 whose body is JSON but whose media type is text/plain
// (later versions say application/json, better-auth #11469), so the status
// settles that one. A 2.x server never rate limits the path, so a 429 is as
// much a 3.x answer as the 200, as long as it is better-auth's: its limiter
// states the wait in a header of its own, X-Retry-After, which a proxy in
// front of a 2.x server that limits the path does not send.
//
// The limited probe is not reported as a RateLimitedError: the limiter keeps a
// bucket per client address and path, so a probe over its limit says nothing
// about the sign-in, which reports its own refusal with the wait the server
// asked for.
//
// Neither line redirects the probe, so an answer from another URL, after a
// redirect within the server's origin (others are refused, see checkRedirect),
// comes from something in front of the server, such as an access proxy sending
// the client to its sign-in page, and is reported as an error. An answer after
// redirects that lead back to the probe's URL, such as those of a proxy that
// sets a cookie, is read like a direct one.
//
// The status is read before the media type. JSON on a 2xx (a 3.x server
// answers the probe with 200) means 3.x, and so does better-auth's 429, which
// X-Retry-After marks whatever its media type. JSON with any other status is
// what an access proxy or API gateway in front of the server answers
// (oauth2-proxy, Pomerium, a gateway's JSON 404), never the server itself, and
// is reported as an error. A non-JSON answer is read as 2.x
// only where a 2.x server, or a proxy in front of it, gives it: a 2xx (the
// catch-all, 200 on 2.5.x), a 404 and a 429 without better-auth's header.
// Anything else - an access proxy refusing the request with a 401 or 403, a
// redirect not followed, a 5xx - says nothing about the server behind it and
// is reported as an error rather than guessed. Every answer reported as an
// error is a ProbeError, a redirect net/http fails to follow included (a loop,
// an invalid Location), except for one that leaves the server's origin, which
// is a RedirectError.
//
// The second result is the evidence the scheme was settled on, for an error
// that depends on it, see ErrAPIKeyUnsupported.
func (a *betterAuthClient) detectAuthScheme(ctx context.Context) (AuthScheme, string, error) {
	ctx, cancel := context.WithTimeout(ctx, betterAuthProbeTimeout)
	defer cancel()

	probeURL := a.endpoint("/api/auth/ok")

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, probeURL, http.NoBody)
	if err != nil {
		return AuthSchemeAuto, "", fmt.Errorf("connect to server: detect auth scheme: %w", err)
	}

	recorder := &answerRecorder{base: a.http.Transport}
	client := *a.http
	client.Transport = recorder

	resp, err := client.Do(req)
	if err != nil {
		if recorder.answer == nil || errors.Is(err, ErrRedirectRefused) {
			return AuthSchemeAuto, "", fmt.Errorf("connect to server: detect auth scheme: %w", err)
		}

		probeErr := newProbeError(req.URL, recorder.answerURL, recorder.answer)
		probeErr.Err = err

		return AuthSchemeAuto, "", fmt.Errorf("connect to server: %w", probeErr)
	}

	defer func() { _ = resp.Body.Close() }()

	// The body is read so the connection can be reused, its content does not
	// matter.
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<16))

	shownURL := req.URL.Redacted()
	contentType := resp.Header.Get("Content-Type")

	probeErr := newProbeError(req.URL, resp.Request.URL, resp)
	if probeErr.Redirected {
		return AuthSchemeAuto, "", fmt.Errorf("connect to server: %w", probeErr)
	}

	evidence := fmt.Sprintf("detected from GET %s: status %d, Content-Type %q", shownURL, resp.StatusCode, contentType)

	success := resp.StatusCode >= 200 && resp.StatusCode < 300
	limitedByBetterAuth := resp.StatusCode == http.StatusTooManyRequests && resp.Header.Get("X-Retry-After") != ""
	jsonBody := isJSON(contentType)

	switch {
	case limitedByBetterAuth, success && jsonBody:
		return AuthSchemeHTTP, evidence, nil

	case !jsonBody && (success ||
		resp.StatusCode == http.StatusNotFound ||
		resp.StatusCode == http.StatusTooManyRequests):
		return AuthSchemeSocket, evidence, nil

	default:
		return AuthSchemeAuto, "", fmt.Errorf("connect to server: %w", probeErr)
	}
}

// newProbeError describes the answer final gave to the probe of probe.
func newProbeError(probe *url.URL, final *url.URL, answer *http.Response) *ProbeError {
	return &ProbeError{
		URL:         probe.Redacted(),
		FinalURL:    final.Redacted(),
		Redirected:  final.String() != probe.String(),
		StatusCode:  answer.StatusCode,
		ContentType: answer.Header.Get("Content-Type"),
	}
}

// answerRecorder keeps the answer to the last request sent through it, or nil
// if that request got none. An http.Client that fails with an answer recorded
// failed to follow the redirect in it, and does not always return that answer
// itself. It serves one request and its redirects, and not concurrent ones.
type answerRecorder struct {
	base      http.RoundTripper
	answer    *http.Response
	answerURL *url.URL
}

// RoundTrip sends req and records its answer.
func (r *answerRecorder) RoundTrip(req *http.Request) (*http.Response, error) {
	r.answer, r.answerURL = nil, req.URL

	resp, err := r.base.RoundTrip(req)
	if err != nil {
		return nil, err //nolint:wrapcheck // a transport passes its errors on as they are.
	}

	r.answer = resp

	return resp, nil
}

// isJSON reports whether a Content-Type names a JSON media type.
func isJSON(contentType string) bool {
	mediaType, _, err := mime.ParseMediaType(contentType)
	if err != nil {
		return false
	}

	return mediaType == "application/json" || strings.HasSuffix(mediaType, "+json")
}

// signIn logs in with a username and password and reports whether the server
// wants a one-time code before it hands out a session, see verifyTOTP. A
// session the server does hand out is in the jar afterwards.
func (a *betterAuthClient) signIn(ctx context.Context, username string, password string) (bool, error) {
	var response signInResponse

	err := a.post(ctx, "/api/auth/sign-in/username", map[string]any{
		"username":   username,
		"password":   password,
		"rememberMe": true,
	}, &response)
	if err != nil {
		return false, err
	}

	return response.TwoFactorRedirect, nil
}

// verifyTOTP answers the server's request for a one-time code. The sign-in
// that asked for it left a cookie in the jar that names the pending login.
func (a *betterAuthClient) verifyTOTP(ctx context.Context, code string) error {
	var response signInResponse

	return a.post(ctx, "/api/auth/two-factor/verify-totp", map[string]any{"code": code}, &response)
}

// getSession reports whether the session cookie in the jar names a session the
// server still accepts, and whether that session's account has two-factor
// authentication enabled.
func (a *betterAuthClient) getSession(ctx context.Context) (ok bool, twoFactor bool, err error) {
	body, err := a.do(ctx, http.MethodGet, "/api/auth/get-session", nil)
	if err != nil {
		return false, false, err
	}

	if bytes.Equal(bytes.TrimSpace(body), []byte("null")) || len(bytes.TrimSpace(body)) == 0 {
		return false, false, nil
	}

	var response sessionResponse

	err = json.Unmarshal(body, &response)
	if err != nil {
		return false, false, fmt.Errorf("get-session: parse response: %w", err)
	}

	return true, response.User.TwoFactorEnabled, nil
}

// setup creates the first user, which is what a server that announces setup
// asks for. It is answered like a socket.io ack, with an ok and a message.
func (a *betterAuthClient) setup(ctx context.Context, username string, password string) error {
	body, err := a.do(ctx, http.MethodPost, "/api/setup", map[string]any{
		"username": username,
		"password": password,
	})
	if err != nil {
		return fmt.Errorf("setup: %w", err)
	}

	var response setupResponse

	err = json.Unmarshal(body, &response)
	if err != nil {
		return fmt.Errorf("setup: parse response: %w", err)
	}

	if !response.OK {
		return fmt.Errorf("setup: %s", response.Msg)
	}

	return nil
}

// enableTwoFactor asks the server for a new two-factor secret and returns it.
// The server turns two-factor authentication on only once verifyTOTP confirmed
// a code for it.
func (a *betterAuthClient) enableTwoFactor(ctx context.Context, password string) (string, error) {
	var response twoFactorEnableResponse

	err := a.post(ctx, "/api/auth/two-factor/enable", map[string]any{"password": password}, &response)
	if err != nil {
		return "", err
	}

	uri, err := url.Parse(response.TOTPURI)
	if err != nil {
		return "", fmt.Errorf("two-factor/enable: parse otpauth uri: %w", err)
	}

	secret := uri.Query().Get("secret")
	if secret == "" {
		return "", errors.New("two-factor/enable: otpauth uri carries no secret")
	}

	return secret, nil
}

// disableTwoFactor turns two-factor authentication off for the logged in
// account.
func (a *betterAuthClient) disableTwoFactor(ctx context.Context, password string) error {
	return a.post(ctx, "/api/auth/two-factor/disable", map[string]any{"password": password}, nil)
}

// signOut revokes the session the session cookie in the jar names. The server
// answers with a cookie that clears it, but the caller drops it from the jar
// regardless, see clearSessionCookie.
func (a *betterAuthClient) signOut(ctx context.Context) error {
	return a.post(ctx, "/api/auth/sign-out", map[string]any{}, nil)
}

// sessionCookie returns the session cookie the jar holds for the server, or
// the empty string.
func (a *betterAuthClient) sessionCookie() string {
	var value string

	for _, cookie := range a.jar.Cookies(a.base) {
		switch cookie.Name {
		case secureSessionCookieName:
			return cookie.Value

		case sessionCookieName:
			value = cookie.Value

		default:
		}
	}

	return value
}

// presetSessionCookie puts a session token from an earlier login into the jar,
// see WithSessionToken.
func (a *betterAuthClient) presetSessionCookie(token string) {
	a.jar.SetCookies(a.base, sessionCookies(token, 0))
}

// clearSessionCookie drops the session cookie from the jar, for a token the
// server refused and a password login is about to replace.
func (a *betterAuthClient) clearSessionCookie() {
	a.jar.SetCookies(a.base, sessionCookies("", -1))
}

// sessionCookies builds the session cookie under both of its names, see
// secureSessionCookieName. The jar sends a cookie by name, path and host alone;
// the attributes are what the server would set, with Secure only where the
// name demands it.
func sessionCookies(token string, maxAge int) []*http.Cookie {
	plain := &http.Cookie{ //nolint:gosec // an http server sets the plain one without Secure.
		Name:     sessionCookieName,
		Value:    token,
		Path:     "/",
		MaxAge:   maxAge,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
	}

	secure := *plain //nolint:gosec // the copy gets the Secure attribute below.
	secure.Name = secureSessionCookieName
	secure.Secure = true

	return []*http.Cookie{plain, &secure}
}

// endpoint returns the URL of a path on the server.
func (a *betterAuthClient) endpoint(path string) string {
	return a.base.String() + path
}

// post sends a JSON body and decodes the JSON answer into response, which may
// be nil for a caller that only needs to know the request was accepted.
func (a *betterAuthClient) post(ctx context.Context, path string, body map[string]any, response any) error {
	data, err := a.do(ctx, http.MethodPost, path, body)
	if err != nil {
		return err
	}

	if response == nil || len(bytes.TrimSpace(data)) == 0 {
		return nil
	}

	err = json.Unmarshal(data, response)
	if err != nil {
		return fmt.Errorf("%s: parse response: %w", path, err)
	}

	return nil
}

// do performs a request against the server and returns the body of an
// accepted one. A refused request is reported as the package's sentinel
// errors where the server's answer is one the login classifies, see
// betterAuthStatusError.
func (a *betterAuthClient) do(ctx context.Context, method string, path string, body map[string]any) ([]byte, error) {
	var reader io.Reader = http.NoBody

	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			return nil, fmt.Errorf("%s: encode request: %w", path, err)
		}

		reader = bytes.NewReader(encoded)
	}

	req, err := http.NewRequestWithContext(ctx, method, a.endpoint(path), reader)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}

	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	req.Header.Set("Accept", "application/json")

	// better-auth refuses a state-changing request of a logged in session
	// without an Origin it trusts, which the server configures as any. A
	// browser sends its own; the client sends the server's.
	req.Header.Set("Origin", a.base.Scheme+"://"+a.base.Host)

	resp, err := a.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}

	defer func() { _ = resp.Body.Close() }()

	data, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, fmt.Errorf("%s: read response: %w", path, err)
	}

	if resp.StatusCode >= http.StatusOK && resp.StatusCode < http.StatusMultipleChoices {
		return data, nil
	}

	return nil, betterAuthStatusError(path, resp, data)
}

// betterAuthStatusError translates a refused request into one of the package's
// sentinel errors, so a caller can tell the cases apart with errors.Is instead
// of matching on the message.
//
// A 2.x server never answers these paths, so a refusal that is not JSON is
// what a proxy in front of the server, or a pinned scheme the server does not
// speak, produces, and is reported with the status alone.
func betterAuthStatusError(path string, resp *http.Response, data []byte) error {
	var body betterAuthError

	decoded := isJSON(resp.Header.Get("Content-Type")) && json.Unmarshal(data, &body) == nil

	// A locked account is refused with the rate limiter's status, so its code
	// has to be read first.
	if resp.StatusCode == http.StatusTooManyRequests && body.Code != betterAuthCodeAccountLocked {
		return &RateLimitedError{RetryAfter: retryAfter(resp.Header)}
	}

	if !decoded {
		return fmt.Errorf("%s: the server answered with status %d%s", path, resp.StatusCode, bodyExcerpt(data))
	}

	switch body.Code {
	case betterAuthCodeInvalidCredentials:
		return ErrInvalidCredentials

	case betterAuthCodeInvalidCode:
		return ErrInvalidTOTPCode

	case betterAuthCodeInvalidTwoFactor:
		return fmt.Errorf(
			"%w: the server no longer knows the login the code was for, it expires ten minutes after the login",
			ErrTwoFactorRequired,
		)

	case betterAuthCodeTooManyAttempts:
		return fmt.Errorf("%w: the server ended this login, start a new one", ErrTwoFactorLocked)

	case betterAuthCodeAccountLocked:
		return fmt.Errorf("%w: the account is temporarily locked, try again later", ErrTwoFactorLocked)

	case betterAuthCodeBannedUser:
		return ErrUserInactive

	default:
	}

	// The setup endpoint and anything the server itself throws answer with
	// the ok and msg of a socket.io ack rather than better-auth's code and
	// message.
	var ack setupResponse
	if json.Unmarshal(data, &ack) == nil && ack.Msg != "" {
		return fmt.Errorf("%s: %s", path, ack.Msg)
	}

	switch {
	case body.Code != "" && body.Message != "":
		return fmt.Errorf("%s: the server reported %s: %s", path, body.Code, body.Message)

	case body.Message != "":
		return fmt.Errorf("%s: %s", path, body.Message)

	default:
		return fmt.Errorf("%s: the server answered with status %d%s", path, resp.StatusCode, bodyExcerpt(data))
	}
}

// bodyExcerpt renders the start of a response body for an error message, or
// nothing for an empty one. Markup is left out: a page says nothing useful.
func bodyExcerpt(data []byte) string {
	const limit = 200

	text := strings.TrimSpace(string(data))
	if text == "" || strings.HasPrefix(text, "<") {
		return ""
	}

	if len(text) > limit {
		text = text[:limit] + "..."
	}

	return ": " + text
}

// retryAfter reads how long a rate limited request was asked to wait.
// better-auth states it in seconds, in a header of its own next to the
// standard one.
func retryAfter(header http.Header) time.Duration {
	for _, name := range []string{"X-Retry-After", "Retry-After"} {
		seconds, err := strconv.Atoi(strings.TrimSpace(header.Get(name)))
		if err == nil && seconds > 0 {
			return time.Duration(seconds) * time.Second
		}
	}

	return 0
}
