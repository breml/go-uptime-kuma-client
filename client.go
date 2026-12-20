package kuma

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	socketio "github.com/maldikhan/go.socket.io/socket.io/v5/client"
	"github.com/maldikhan/go.socket.io/socket.io/v5/client/emit"
	"github.com/maldikhan/go.socket.io/utils"
	"github.com/maniartech/signals"
	"golang.org/x/sync/semaphore"

	"github.com/breml/go-uptime-kuma-client/dockerhost"
	"github.com/breml/go-uptime-kuma-client/maintenance"
	"github.com/breml/go-uptime-kuma-client/monitor"
	"github.com/breml/go-uptime-kuma-client/notification"
	"github.com/breml/go-uptime-kuma-client/proxy"
	"github.com/breml/go-uptime-kuma-client/statuspage"
)

// ErrNotFound is returned when a requested resource is not found.
var ErrNotFound = errors.New("not found")

// ErrUpdateEventTimeout is returned when the server acknowledged a mutating
// command successfully, but the update event that carries the change did not
// arrive before the context was done or the connection was lost, see
// ErrConnectionLost. The write landed on the server; what is missing is only
// the broadcast.
//
// An error wrapping ErrUpdateEventTimeout also wraps the error that ended the
// wait, so errors.Is(err, context.DeadlineExceeded) still reports an expired
// deadline - the caller's own or the client's, see ErrOperationTimeout -
// errors.Is(err, context.Canceled) a cancelled context and
// errors.Is(err, ErrConnectionLost) a dropped connection. Use
// errors.Is(err, ErrUpdateEventTimeout) to tell the two cases apart: a plain
// context or connection-lost error means the server never confirmed the
// command and it may or may not have been applied, while ErrUpdateEventTimeout
// means it was applied.
//
// The Create methods return the ID the server assigned alongside such an error,
// so a caller can adopt the created resource instead of retrying and creating a
// duplicate. That ID is zero only if the ack carried none, which the server does
// not do for a command it reports as successful. Because the idiomatic way to
// propagate an error drops the values next to it, the ID is also carried by the
// error itself, see UpdateEventTimeoutError.
//
// The local state cache is refreshed from the update event, so on this path it
// is not up to date yet. The cache is maintained by the socket.io event
// handlers and not by the caller's context, so it catches up on its own once
// the event arrives; if the event is lost for good, the cache stays stale until
// the next broadcast for that resource. On a lost connection no event arrives
// anymore, and only Resync brings the cache back. Until then a getter that serves from
// the cache does not report the resource; Resync makes the server resend the
// lists instead of waiting for that broadcast.
var ErrUpdateEventTimeout = errors.New("update event not received")

// UpdateEventTimeoutError is the error the client returns for a command that
// the server acknowledged without the update event arriving, see
// ErrUpdateEventTimeout. It wraps both ErrUpdateEventTimeout and the error that
// ended the wait, so errors.Is keeps reporting either.
//
// It exists so that the ID of a created resource survives the way errors are
// usually propagated: a caller that writes the idiomatic
//
//	id, err := client.CreateNotification(ctx, notif)
//	if err != nil {
//		return 0, err
//	}
//
// discards the returned ID, and with it the only handle on a notification the
// server did create. Recovering the error keeps that handle:
//
//	var timeoutErr *kuma.UpdateEventTimeoutError
//	if errors.As(err, &timeoutErr) && timeoutErr.ID != 0 {
//		// The resource exists, adopt it instead of creating it again.
//	}
type UpdateEventTimeoutError struct {
	// Command is the socket.io command the server acknowledged.
	Command string

	// ID is the ID the server assigned to the created resource. It is zero for
	// a command that creates nothing, and for an ack that carried no ID.
	ID int64

	// Err describes what ended the wait for the update event: the cause of
	// the context when the client's own operation timeout expired, see
	// ErrOperationTimeout, ErrConnectionLost when the connection dropped, and
	// otherwise the context's Err(). Compare it with errors.Is rather than by
	// equality, which not every case satisfies.
	Err error
}

func (e *UpdateEventTimeoutError) Error() string {
	return fmt.Sprintf("%s: %s: %s", e.Command, ErrUpdateEventTimeout, e.Err)
}

func (e *UpdateEventTimeoutError) Unwrap() []error {
	return []error{ErrUpdateEventTimeout, e.Err}
}

// withCreatedID records id in the UpdateEventTimeoutError err is wrapping, if it
// is one, and returns err unchanged otherwise. The command layer knows which
// field of the ack carries the ID, the layer that builds the error does not.
func withCreatedID(err error, id int64) error {
	if timeoutErr, ok := errors.AsType[*UpdateEventTimeoutError](err); ok {
		timeoutErr.ID = id
	}

	return err
}

// ErrOperationTimeout is returned when a command exceeded the client's own
// per-operation budget, see WithOperationTimeout, rather than a deadline the
// caller set. The server did not answer in time: either the ack never arrived,
// or, together with ErrUpdateEventTimeout, the ack arrived but the write never
// became visible in the state cache.
//
// A lost ack says nothing about the server: the command was already on the
// wire when the budget expired, so it may well have been applied. Unlike an
// error wrapping ErrUpdateEventTimeout, this one carries no ID to adopt a
// created resource by, so re-read before retrying a create, and see Resync for
// a state cache that missed a broadcast.
//
// An error wrapping it also wraps context.DeadlineExceeded, so the context
// checks a caller already has keep reporting. Use errors.Is(err,
// ErrOperationTimeout) to tell a client-imposed expiry from the caller's own.
var ErrOperationTimeout = errors.New("operation timeout exceeded")

// ErrConnectionLost is returned by a command whose connection to the server
// dropped for good: the server closed it, answered that it no longer holds the
// session, as a restarted server does, or stopped sending heartbeats for longer
// than it said it would. The client does not reconnect on its own.
//
// A command that was in flight when the connection dropped may or may not have
// been applied, the same as one that ran into ErrOperationTimeout. A command
// that waits for an update event and whose ack was already in reports
// ErrUpdateEventTimeout alongside, because the server applied it. Resync
// connects again, see Resync.
var ErrConnectionLost = errors.New("connection to the server lost")

// operationTimeoutError is the cause recorded on a context derived by
// operationContext, which is its only construction site and always passes a
// positive budget. It names that budget, and wraps context.DeadlineExceeded so
// that replacing the plain context error with it changes what the message
// says, not what errors.Is reports.
//
// It stays unexported because the only thing it carries is the timeout the
// caller configured: ErrOperationTimeout is the whole public contract.
type operationTimeoutError struct {
	timeout time.Duration
}

func (e *operationTimeoutError) Error() string {
	return fmt.Sprintf("%s: %s", ErrOperationTimeout, e.timeout)
}

func (*operationTimeoutError) Unwrap() []error {
	return []error{ErrOperationTimeout, context.DeadlineExceeded}
}

// contextErr describes a done context: the operation timeout recorded by
// operationContext when that is what expired, and otherwise ctx.Err(). Call it
// only on a context that is done, as both call sites do; for a live one it
// returns nil like ctx.Err() does.
//
// It matches the client's own cause rather than any cause, because
// context.Cause reports the cause of the first cancelled ancestor: a caller
// that built its context with context.WithCancelCause would otherwise see its
// own error in place of context.Canceled, and the contract on
// ErrUpdateEventTimeout promises it stays reportable.
//
//nolint:wrapcheck // Both returns are the context's own error, which the callers wrap with the command they belong to.
func contextErr(ctx context.Context) error {
	if operationTimeout, ok := errors.AsType[*operationTimeoutError](context.Cause(ctx)); ok {
		return operationTimeout
	}

	return ctx.Err()
}

// Log level constants for configuring socket.io client logging verbosity.
const (
	LogLevelDebug = utils.DEBUG
	LogLevelInfo  = utils.INFO
	LogLevelWarn  = utils.WARN
	LogLevelError = utils.ERROR
	LogLevelNone  = utils.NONE
)

// LogLevel converts a string log level to its corresponding integer constant.
func LogLevel(level string) int {
	switch strings.ToUpper(level) {
	case "DEBUG":
		return LogLevelDebug

	case "INFO":
		return LogLevelInfo

	case "WARN":
		return LogLevelWarn

	case "ERROR":
		return LogLevelError

	default:
		return LogLevelNone
	}
}

//nolint:gochecknoglobals // empty is used as a placeholder value in maps to represent set membership.
var empty = struct{}{}

// knownReadyEvents lists all initial list events an Uptime Kuma server may emit
// after login. The subset a given server actually emits depends on its version
// and on any reverse proxy in front of it (older versions and some proxies never
// emit certain events), see also socketOnlyReadyEvents.
//
//nolint:gochecknoglobals // package-level constant list of the known ready events.
var knownReadyEvents = []string{
	"monitorList",
	"notificationList",
	"statusPageList",
	"maintenanceList",
	"proxyList",
	"dockerHostList",
	"apiKeyList",
}

// socketOnlyReadyEvents lists the known ready events only a 2.x server emits,
// see AuthSchemeSocket. A 3.x server returns the API keys in the ack of
// getAPIKeyList and never emits apiKeyList, so waiting for it there would cost
// every New the full ready grace period.
//
//nolint:gochecknoglobals // package-level constant list of the 2.x-only ready events.
var socketOnlyReadyEvents = []string{
	"apiKeyList",
}

// defaultReadyEvents is the set of events New waits for before returning. These
// are the primary entities this library manages and are emitted by all
// supported Uptime Kuma versions. The remaining knownReadyEvents are treated as
// best-effort: they are cached when they arrive, but never block New.
//
//nolint:gochecknoglobals // package-level default for the required ready events.
var defaultReadyEvents = []string{
	"monitorList",
	"notificationList",
	"statusPageList",
}

// defaultReadyGracePeriod bounds how long New waits for the best-effort
// (optional) ready events once all required events have been received. On a
// healthy server all events arrive within milliseconds, so this only elapses
// when an optional event is genuinely never sent.
const defaultReadyGracePeriod = 500 * time.Millisecond

// defaultOperationTimeout is the budget WithOperationTimeout applies when the
// caller configures none. Uptime Kuma answers the commands that only touch its
// own database in milliseconds, so a minute is far beyond any healthy round
// trip and elapses only when an ack or a broadcast is genuinely lost. The
// commands that drive an outbound request or restart every monitor instead are
// exempt rather than budgeted, see unboundedCommands. See WithOperationTimeout.
//
// It is a variable so the tests can shorten it and exercise the default that
// New applies, see export_test.go.
//
//nolint:gochecknoglobals // shortened by the tests, constant everywhere else.
var defaultOperationTimeout = 60 * time.Second

type entryPageResponse struct {
	Type string `json:"type"`
}

type dbConfig struct {
	Type string `json:"type"`
}

type setupDatabaseRequest struct {
	DBConfig dbConfig `json:"dbConfig"`
}

type setupDatabaseResponse struct {
	OK bool `json:"ok"`
}

type state struct {
	notifications []notification.Base
	monitors      []monitor.Base
	statusPages   map[int64]statuspage.StatusPage
	maintenances  []maintenance.Maintenance
	// maintenanceDecodeErrs are the entries of the last maintenanceList that
	// failed to decode and are missing from maintenances, keyed by the ID the
	// server sent them under, each with an error wrapping ErrMaintenanceDecode.
	// Nil when every entry decoded.
	maintenanceDecodeErrs map[string]error
	proxies               []proxy.Proxy
	dockerHosts           []dockerhost.DockerHost
}

// Client represents a connection to an Uptime Kuma server.
//
// A Client must be created by New. The zero value is not usable and its methods
// panic.
type Client struct {
	socketioClientConnectTimeout time.Duration
	socketioLogger               socketio.Logger
	autosetup                    bool
	readyEvents                  []string
	readyGracePeriod             time.Duration

	// httpBase is the base URL New was given, normalized by httpBaseURL, and
	// baseCtx the context: the socket.io client keeps reading from a
	// connection until that context is done, so every connection made for this
	// client - the first one in New, the next ones by a resync on a 3.x
	// server - is bound to it.
	httpBase *url.URL
	baseCtx  context.Context //nolint:containedctx // the lifetime of every connection, see above.

	// httpClient and jar are what the HTTP side of the login uses and what
	// the socket.io transports send their cookies from, see newSocketIOClient;
	// auth speaks to the authentication endpoints of a 3.x server over them.
	httpClient      *http.Client
	jar             *cookiejar.Jar
	tlsConfig       *tls.Config
	certFingerprint string
	auth            *betterAuthClient

	// authScheme is what WithAuthScheme configured, and scheme what New
	// settled on: the configured one, or the detected one for AuthSchemeAuto.
	// Set once in New, before any goroutine exists, and so read without the
	// lock.
	authScheme AuthScheme
	scheme     AuthScheme

	// connLock orders the commands on the connection against a reconnect, see
	// lockConn and lockConnExclusive. Created in New.
	connLock *semaphore.Weighted

	// operationTimeout is set once in New, before any goroutine exists, and so
	// is read without the lock. See WithOperationTimeout.
	operationTimeout time.Duration

	mu *sync.Mutex

	// conn is the connection the commands go out on. It is replaced by a
	// resync on a 3.x server, see reconnectLocked, and read by every command
	// under the shared side of connLock. Guarded by mu.
	conn *socketConn

	// closed records that Disconnect ran, after which no connection is
	// installed any more. Guarded by mu.
	closed bool

	// serverVersion is the version the server reported after the login, see
	// ServerVersion. Guarded by mu.
	serverVersion string

	// listLocks orders the commands on each list-replacing update event, see
	// wholeListUpdateEvents and lockList. One semaphore per event name,
	// created in New.
	listLocks map[string]*semaphore.Weighted
	updates   signals.Signal[string]
	state     state

	// sessionToken is the JWT the server handed out at login. It is what
	// Resync logs in with, see there.
	sessionToken string

	// sessionTokenPreset is the token WithSessionToken configured, which New
	// tries before the password login.
	sessionTokenPreset string

	// sessionTokenRejected records that the server refused sessionTokenPreset
	// and the password login took over, see Client.SessionTokenRejected.
	sessionTokenRejected bool

	// sessionTokenRejectedCallback is told about that fallback as it happens,
	// see WithSessionTokenRejectedCallback.
	sessionTokenRejectedCallback func(err error)

	// autoLoggedIn records that the server has authentication disabled and
	// logged the client in itself. Credentials given anyway are still used, so
	// this says nothing about whether there is a session token; what it is for
	// is telling a client that has none why, see Resync.
	autoLoggedIn bool

	// totpCode produces the one-time code for an account with two-factor
	// authentication enabled, and is nil for a client configured with neither
	// WithTOTPSecret nor WithTOTPCode. totpSources counts how many of the two
	// options set one, so New can reject a caller that used both, and totpErr
	// carries an option failure for New to report. Two failing options would
	// leave only the later error, but New rejects the two-source case before it
	// looks at totpErr, so at most one option's failure is ever reported.
	totpCode    func(ctx context.Context) (string, error)
	totpSources int
	totpErr     error

	// readyEventsMissing are the best-effort ready events the server did not
	// emit while New was connecting, see MissingReadyEvents.
	readyEventsMissing []string

	// headers, userAgent and apiKey are what WithHeaders, WithUserAgent and
	// WithAPIKey configured, and requestHeaderSet what New assembled from
	// them for every request, see requestHeaders.
	headers          http.Header
	userAgent        string
	apiKey           string
	requestHeaderSet *requestHeaderSet
}

// Option is a functional option for configuring a Client.
type Option func(c *Client)

// WithAutosetup enables automatic server setup during client connection. It
// creates the first user with the username and password given to New.
//
// An Uptime Kuma 3.x server accepts the setup only for ten minutes after it
// first checked whether one is needed, which the first connection makes it do.
// After that it refuses the setup until it is restarted and no longer asks for
// one, although it has no user. New then fails as it does for wrong
// credentials, with ErrInvalidCredentials.
//
// A 3.x server also refuses a first password found in a data breach, unless
// the check is turned off on the server with
// UPTIME_KUMA_DISABLE_LEAK_PWD_CHECK=1 or --disable-leak-pwd-check. Since
// 3.0.0-beta.2 the setup goes ahead if the server cannot reach the service
// behind the check.
//
// The alternative on 3.x is to have the server create the first user when it
// starts, from UK_INITIAL_ADMIN_USERNAME and UK_INITIAL_ADMIN_PASSWORD in its
// environment. No setup is needed then, and New takes those credentials.
func WithAutosetup() Option {
	return func(c *Client) {
		c.autosetup = true
	}
}

// WithLogLevel sets the socket.io client logging level.
func WithLogLevel(level int) Option {
	return func(c *Client) {
		if level >= utils.DEBUG && level <= utils.NONE {
			c.socketioLogger = &utils.DefaultLogger{Level: level}
		}
	}
}

// WithConnectTimeout sets the socket.io client connection timeout.
// This timeout defines the overall duration, which is allowed for establishing
// the connection to Uptime Kuma, in New and in a Resync that reconnects.
// In the case of autosetup with an uninitialized Uptime Kuma this timeout
// also includes the time required for the initial setup.
// It covers the login as well, including the wait for the server to state how
// it wants to be authenticated. When New connects to an Uptime Kuma 2.x
// server, one that states nothing is waited for with no more than half of the
// remaining budget, so the login still has time to run. Everywhere else the
// server has to state it, and is waited for until the timeout ends, for 15
// seconds at most.
func WithConnectTimeout(timeout time.Duration) Option {
	return func(c *Client) {
		c.socketioClientConnectTimeout = timeout
	}
}

// WithOperationTimeout bounds each individual command: the wait for the
// server's ack, and the wait for the update event that confirms the command
// reached the local state cache. Resync, which is a command and the lists it
// resends, is bounded as a whole. It defaults to one minute; a value of zero
// or less disables it, leaving every command bounded only by the caller's
// context.
//
// It exists because an ack the server never sends, or an update event lost on
// the way, would otherwise block the caller for as long as its context lives.
// Callers whose context has no deadline - a Terraform provider is handed one
// per RPC and Terraform sets none - would block forever.
//
// The bound is on the round trip, not on the call: a write that has to queue
// behind the other commands on the list it broadcasts, see lockList,
// spends no budget while it waits its turn, and is bounded there by the
// caller's context alone. A caller that wants a bound on the whole call sets
// its own deadline, which the queue honours.
//
// TestNotification, TestDockerHost and ClearStatistics are exempt, see
// unboundedCommands.
//
// WithConnectTimeout bounds establishing the connection as a whole; the login
// and setup it covers are commands, so this budget bounds them too. Either way
// a caller that passes its own deadline keeps it: the effective bound is
// whichever expires first.
func WithOperationTimeout(timeout time.Duration) Option {
	return func(c *Client) {
		c.operationTimeout = timeout
	}
}

// WithReadyEvents overrides the set of initial list events New waits for before
// returning. By default New waits for monitorList, notificationList and
// statusPageList; the remaining known events (e.g. maintenanceList, apiKeyList)
// are best-effort. Use this to widen or narrow the required set for servers or
// reverse proxies that emit a different subset of events.
//
// An optional event that never arrives (server never sends it, or a proxy
// drops it) leaves the corresponding client state (e.g. GetMaintenances,
// GetProxyList, GetDockerHostList) populated as empty, indistinguishable from
// a genuinely empty list on the server. MissingReadyEvents names those events,
// and a warning goes to the logger WithLogLevel configures, which is silent by
// default. Widen readyEvents to require an event if its state must be
// trustworthy.
//
// New rejects an event that is not one of the known ready events, rather than
// waiting out the connect timeout for something the server never emits. For
// the same reason it rejects apiKeyList against an Uptime Kuma 3.x server,
// which no longer emits it; without WithReadyEvents, New does not wait for it
// there.
func WithReadyEvents(events ...string) Option {
	return func(c *Client) {
		c.readyEvents = slices.Clone(events)
	}
}

// WithReadyGracePeriod sets how long New waits for the best-effort (optional)
// ready events after all required events have been received. A value of zero
// makes New return as soon as the required events arrive, without waiting for
// the optional ones.
func WithReadyGracePeriod(d time.Duration) Option {
	return func(c *Client) {
		c.readyGracePeriod = d
	}
}

// setupDatabase handles the database setup phase for Uptime Kuma v2.
// It checks if database setup is needed and configures SQLite if required.
// The function will wait for the server to restart after database configuration.
//
//nolint:revive // Complexity is necessary for complete database setup logic
func setupDatabase(ctx context.Context, httpClient *http.Client, httpBase *url.URL) error {
	// Check if database setup is needed
	entryPageURL := httpBase.String() + "/api/entry-page"

	var entryPage entryPageResponse

	// Check if parent context is already cancelled
	select {
	case <-ctx.Done():
		return fmt.Errorf("context cancelled: %w", ctx.Err())

	default:
	}

	// Check entry-page without retry - let the caller (pool.Retry) handle retries
	// Use a longer timeout for the HTTP request itself, independent of parent context
	httpCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(httpCtx, http.MethodGet, entryPageURL, http.NoBody)
	if err != nil {
		return fmt.Errorf("create entry-page request: %w", err)
	}

	resp, err := httpClient.Do(req)
	if err != nil {
		// Return connection errors as-is so caller can retry
		return fmt.Errorf("entry-page request failed: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("entry-page returned status %d", resp.StatusCode)
	}

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return fmt.Errorf("read entry-page response: %w", err)
	}

	err = json.Unmarshal(body, &entryPage)
	if err != nil {
		return fmt.Errorf("parse entry-page response: %w", err)
	}

	// If database setup is not needed, return early
	if entryPage.Type != "setup-database" {
		return nil
	}

	// Configure database with SQLite
	setupDBURL := httpBase.String() + "/setup-database"
	setupReq := setupDatabaseRequest{
		DBConfig: dbConfig{
			Type: "sqlite",
		},
	}

	reqBody, err := json.Marshal(setupReq)
	if err != nil {
		return fmt.Errorf("marshal setup request: %w", err)
	}

	httpCtx, cancel = context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	req, err = http.NewRequestWithContext(httpCtx, http.MethodPost, setupDBURL, bytes.NewReader(reqBody))
	if err != nil {
		return fmt.Errorf("create setup-database request: %w", err)
	}

	req.Header.Set("Content-Type", "application/json")

	resp, err = httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("setup database: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("setup-database returned status %d", resp.StatusCode)
	}

	body, err = io.ReadAll(resp.Body)
	if err != nil {
		return fmt.Errorf("read setup-database response: %w", err)
	}

	var setupResp setupDatabaseResponse
	err = json.Unmarshal(body, &setupResp)
	if err != nil {
		return fmt.Errorf("parse setup-database response: %w", err)
	}

	if !setupResp.OK {
		return errors.New("setup-database failed")
	}

	// Wait for server to restart by polling entry-page until it changes
	// The server should transition from "setup-database" to "setup" (user setup)
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()

	timeout := time.After(30 * time.Second)

	for {
		select {
		case <-ctx.Done():
			return fmt.Errorf("wait for server restart: %w", ctx.Err())

		case <-timeout:
			return errors.New("timeout waiting for server restart")

		case <-ticker.C:
			// Use a short timeout for each poll attempt
			pollCtx, pollCancel := context.WithTimeout(context.Background(), 2*time.Second)
			pollReq, err := http.NewRequestWithContext(pollCtx, http.MethodGet, entryPageURL, http.NoBody)
			if err != nil {
				pollCancel()
				continue
			}

			pollResp, err := httpClient.Do(pollReq)
			if err != nil {
				pollCancel()
				continue
			}

			pollBody, err := io.ReadAll(pollResp.Body)
			_ = pollResp.Body.Close()
			pollCancel()
			if err != nil {
				continue
			}

			var checkEntryPage entryPageResponse
			err = json.Unmarshal(pollBody, &checkEntryPage)
			if err != nil {
				continue
			}

			// If entry page type changed from "setup-database", server has restarted
			if checkEntryPage.Type != "setup-database" {
				return nil
			}
		}
	}
}

// New creates a new Client connected to an Uptime Kuma server.
//
// baseURL is the http, https, ws or wss URL of the server. Trailing slashes
// make no difference, and a query or fragment is ignored. Uptime Kuma cannot be
// served under a sub-path, so New rejects a URL with a path with a
// RequestConfigError. It also rejects one with an @, encoded or not, in its
// query or fragment: that is what a password with a ? or # that is not
// percent-encoded looks like.
//
// username and password have to be set together or both be empty. Passing
// neither is the way to connect to a server with authentication disabled, and
// to one that WithSessionToken or WithAPIKey authenticates instead; a server
// that does want a login answers a client with nothing to offer with
// ErrAuthRequired.
//
// The login it performs reports what the server refused through the package's
// sentinel errors, so a caller can tell the cases apart with errors.Is:
// ErrAuthRequired, ErrInvalidCredentials, ErrTwoFactorRequired,
// ErrInvalidTOTPCode, ErrInvalidSessionToken, ErrUserInactive and
// ErrRateLimited. Those are the rejections an Uptime Kuma 2.x server states;
// 1.x is not supported, see the package documentation. A 3.x server also
// refuses further one-time codes after too many wrong ones, which is
// ErrTwoFactorLocked. A client configured with WithAPIKey fails with
// ErrAPIKeyUnsupported against a 2.x server and with ErrAPIKeyRejected when a
// 3.x server refuses the key.
//
// What goes wrong before the login has typed errors too, for errors.Is and
// errors.As: ErrInvalidRequestConfig (RequestConfigError) for rejected
// headers, User-Agent, API key, TLS options or base URL, ErrRedirectRefused
// (RedirectError) for a redirect that leaves the base URL's origin, and
// ErrAuthSchemeProbe (ProbeError) for an answer to the auth scheme probe that
// no Uptime Kuma gives.
//
// ErrCertificateFingerprintMismatch is for a server that presents another
// certificate than the pinned one, on an HTTP request or on the WebSocket
// handshake, and so before or after the login.
//
//nolint:revive // Complexity is necessary for complete client initialization and event setup
func New(ctx context.Context, baseURL string, username string, password string, opts ...Option) (*Client, error) {
	c := &Client{
		socketioLogger:   &utils.DefaultLogger{Level: utils.NONE},
		readyEvents:      defaultReadyEvents,
		readyGracePeriod: defaultReadyGracePeriod,
		operationTimeout: defaultOperationTimeout,

		baseCtx: ctx,

		mu:        &sync.Mutex{},
		updates:   signals.New[string](),
		listLocks: newListLocks(),
		connLock:  semaphore.NewWeighted(exclusiveListWeight),
	}

	for _, opt := range opts {
		opt(c)
	}

	unknown := unknownReadyEvents(c.readyEvents)
	if len(unknown) > 0 {
		return nil, fmt.Errorf("ready events: unknown: %s", strings.Join(unknown, ", "))
	}

	creds, err := newCredentials(username, password, c.sessionTokenPreset)
	if err != nil {
		return nil, err
	}

	err = c.useAPIKey(&creds)
	if err != nil {
		return nil, err
	}

	// The count comes first: a caller who configured two sources is told that
	// before being sent to fix whichever of them also failed to decode.
	if c.totpSources > 1 {
		return nil, errors.New("totp: at most one of WithTOTPSecret and WithTOTPCode may be used")
	}

	if c.totpErr != nil {
		return nil, c.totpErr
	}

	httpBase, err := httpBaseURL(baseURL)
	if err != nil {
		return nil, err
	}

	c.httpBase = httpBase

	jar, err := cookiejar.New(nil)
	if err != nil {
		return nil, fmt.Errorf("create cookie jar: %w", err)
	}

	err = c.buildRequestHeaders(httpBase)
	if err != nil {
		return nil, err
	}

	c.jar = jar
	c.httpClient, err = c.newHTTPClient(jar, httpBase)
	if err != nil {
		return nil, err
	}

	c.auth = &betterAuthClient{base: httpBase, http: c.httpClient, jar: jar}

	ctxWithConnectTimeout := ctx

	// connectTimeoutDone is non-nil only when WithConnectTimeout is
	// configured. Using nil keeps the ready-wait select deterministic when
	// ctxWithConnectTimeout and ctx are the same context (no timeout set).
	var connectTimeoutDone <-chan struct{}

	if c.socketioClientConnectTimeout != 0 {
		var cancel func()
		ctxWithConnectTimeout, cancel = context.WithTimeout(ctx, c.socketioClientConnectTimeout)
		defer cancel()

		connectTimeoutDone = ctxWithConnectTimeout.Done()
	}

	// Handle database setup for Uptime Kuma v2 if autosetup is enabled
	if c.autosetup {
		err := setupDatabase(ctxWithConnectTimeout, c.httpClient, httpBase)
		if err != nil {
			return nil, fmt.Errorf("database setup: %w", err)
		}
	}

	err = c.settleAuthScheme(ctxWithConnectTimeout, creds)
	if err != nil {
		return nil, err
	}

	unsupported := c.unsupportedReadyEvents()
	if len(unsupported) > 0 {
		return nil, fmt.Errorf(
			"ready events: not emitted by an Uptime Kuma 3.x server: %s",
			strings.Join(unsupported, ", "),
		)
	}

	// A 3.x server is logged in to before the connection is made, because it
	// authenticates the connection from the cookie on its handshake, see
	// AuthSchemeHTTP. A server that is not set up yet rejects the credentials
	// it has no user for, and only the connection tells that apart from a
	// wrong password: that one rejection is carried on to confirmSession.
	var httpLoginErr error

	if c.scheme == AuthSchemeHTTP {
		httpLoginErr = c.authenticateHTTP(ctxWithConnectTimeout, creds)
		if httpLoginErr != nil && !errors.Is(httpLoginErr, ErrInvalidCredentials) {
			return nil, httpLoginErr
		}
	}

	gate := newReadyGate(c.splitReadyEvents())

	listenerID := uuid.New().String()
	c.updates.AddListener(func(_ context.Context, event string) {
		gate.observe(event)
	}, listenerID)
	defer c.updates.RemoveListener(listenerID)

	conn, err := c.connectSocket(ctxWithConnectTimeout, func(conn *socketConn) { c.installConn(conn) })
	if err != nil {
		return nil, err
	}

	// The socket.io client is now connected. On any subsequent error path
	// the caller receives no *Client handle and therefore cannot call
	// Disconnect themselves. Trigger a best-effort async close so that
	// goroutines and connections are eventually cleaned up.
	// Cleared to false on the success path so the caller takes ownership.
	closeOnErr := true
	defer func() {
		if closeOnErr {
			go func() {
				disconnectErr := c.Disconnect()
				if disconnectErr != nil {
					c.socketioLogger.Errorf("disconnect after New() error: %s", disconnectErr)
				}
			}()
		}
	}()

	var setupRequired <-chan struct{} = conn.setupRequired

	switch c.scheme {
	case AuthSchemeHTTP:
		err = c.confirmSession(ctxWithConnectTimeout, creds, conn.barrier(), httpLoginErr)

	case AuthSchemeSocket, AuthSchemeAuto:
		err = c.authenticate(ctxWithConnectTimeout, creds, conn.barrier())

	default:
		return nil, fmt.Errorf("auth scheme: unknown: %d", c.scheme)
	}

	// A server that is not set up yet rejects the credentials it does not have
	// a user for; running the setup is what makes them work, so that is not a
	// failure when the server asked for one. The setup event may still be on
	// its way when the rejection is read, on both server lines, see
	// setupPending.
	if err != nil && (!errors.Is(err, ErrInvalidCredentials) ||
		!setupPending(ctxWithConnectTimeout, setupRequired)) {
		return nil, err
	}

	// Both success paths hand the client over through returnReady, so neither
	// can skip the grace window the best-effort events get. connectTimeoutDone
	// keeps that wait inside the caller's WithConnectTimeout budget.
	returnReady := func() *Client {
		c.awaitOptionalReadyEvents(ctx, "New", gate, connectTimeoutDone)
		c.setMissingReadyEvents(gate.missingOptional())

		closeOnErr = false

		return c
	}

	for {
		// A server that needs setup says so right after the connect, while a
		// required set that is empty (see WithReadyEvents) opens the ready gate
		// before that. Checking setup first keeps it from losing that race and
		// handing back a client for a server that is not set up.
		select {
		case <-setupRequired:
			// Handled below the select.

		default:
			select {
			case <-gate.requiredDone:
				return returnReady(), nil

			case <-setupRequired:
				// Handled below the select.

			case <-conn.lost:
				return nil, fmt.Errorf(
					"wait for ready: %w (missing events: %s)",
					ErrConnectionLost,
					strings.Join(gate.missingRequired(), ", "),
				)

			case <-ctx.Done():
				return nil, fmt.Errorf("wait for ready: %w", ctx.Err())

			case <-connectTimeoutDone:
				// ctxWithConnectTimeout is derived from ctx, so its Done
				// channel closes whenever the parent ctx is cancelled too.
				// Prefer the parent's error in that case to avoid a misleading
				// "missing events" message on an ordinary cancellation.
				if ctx.Err() != nil {
					return nil, fmt.Errorf("wait for ready: %w", ctx.Err())
				}

				// If all ready events arrived at the exact same instant as the
				// timeout, prefer the success path over the error path.
				select {
				case <-gate.requiredDone:
					return returnReady(), nil

				default:
				}

				return nil, fmt.Errorf(
					"wait for ready: %w (missing events: %s)",
					ctxWithConnectTimeout.Err(),
					strings.Join(gate.missingRequired(), ", "),
				)
			}
		}

		setupRequired = nil

		if !c.autosetup {
			return nil, errors.New("server does require setup, but autosetup is disabled")
		}

		err = c.runSetup(ctxWithConnectTimeout, username, password)
		if err != nil {
			return nil, err
		}
	}
}

// Disconnect closes the connection to the Uptime Kuma server. Commands in
// flight fail, and no command or resync works on the client afterwards.
func (c *Client) Disconnect() error {
	c.mu.Lock()
	c.closed = true
	conn := c.conn
	c.mu.Unlock()

	if conn == nil {
		return nil
	}

	return c.teardown(conn)
}

// Resync rebuilds the local state cache from the server and returns once the
// server has resent the lists the cache is built from.
//
// It is the way out of the stale cache an operation that failed with
// ErrUpdateEventTimeout leaves behind: the getters that serve from the cache do
// not report a resource until its list is broadcast again, and for
// notifications, proxies and Docker hosts nothing else triggers that broadcast.
//
// The resync is all or nothing, because the server has no command to re-request
// a single list. What it does have is a login, which answers with all of them,
// so Resync logs in again with the session token the client holds - the one the
// login New performed handed out, or the one WithSessionToken supplied and the
// server accepted. A client New returned without logging it in never obtained
// one and cannot resync, except after a lost connection, see below: that is a
// client created without credentials, against a server that either has
// authentication disabled or never stated that it wants a login.
//
// A token the server has since stopped accepting is reported as
// ErrInvalidSessionToken, wrapped by ErrUserInactive when the account it names
// was deactivated or deleted. Neither is recoverable here: a new New is what
// obtains a fresh token.
//
// An Uptime Kuma 3.x server, see AuthSchemeHTTP, has no login command: it
// authenticates a connection from the session cookie on its handshake and
// answers that with every list. Against it Resync connects again, with the
// cookie the client holds, and replaces the connection once the server has
// authenticated the new one. Commands in flight finish first, and commands
// that arrive while the resync runs wait for it, see lockConnExclusive. A
// server with authentication disabled authenticates the new connection as it
// did the first, so there the resync needs no credentials at all, and neither
// does a client authenticated by WithAPIKey, whose key the new connection
// presents again. A key the server has stopped accepting since is reported as
// ErrAPIKeyRejected.
//
// Against a 2.x server whose connection was lost, see ErrConnectionLost, there
// is no connection left to log in again on, so Resync connects again the same
// way and logs the new connection in with the session token. A server with
// authentication disabled logs it in by itself, so there the resync needs no
// session token either; one that asks a client without a token for a login
// fails it with ErrAuthRequired.
//
// Which lists Resync waits for follows New: the events configured with
// WithReadyEvents are required and the remaining known events are best-effort,
// awaited for the ready grace period. The best-effort events New never saw are
// skipped altogether, because a server (or a proxy in front of it) that does
// not emit one while connecting does not emit it here either.
func (c *Client) Resync(ctx context.Context) error {
	if c.scheme == AuthSchemeHTTP || c.currentConn().isLost() {
		return c.resyncByReconnect(ctx)
	}

	c.mu.Lock()
	token := c.sessionToken
	autoLoggedIn := c.autoLoggedIn
	c.mu.Unlock()

	if token == "" {
		if autoLoggedIn {
			// The server hands a session token only to a login it performed
			// for a client that asked for one, and the commands it does have
			// resend some of the lists but not all of them.
			return errors.New(
				"resync: the server logged the client in itself (authentication disabled) " +
					"and offers no command to resend the lists, pass credentials to New " +
					"for a session token",
			)
		}

		return errors.New(
			"resync: no session token, the client was created without credentials",
		)
	}

	// Resync is one command and the lists it resends, so the operation budget
	// covers both, see WithOperationTimeout. emitAck derives one of its own,
	// which bounds the ack alone; a server that answers the token and then
	// never resends a list would otherwise block a caller that set no deadline
	// forever - in the very call ErrUpdateEventTimeout points it at.
	ctx, cancel := c.operationContext(ctx, "resync")
	defer cancel()

	gate := newReadyGate(c.resyncReadyEvents())

	// Registered before the command is emitted, so that no list can arrive
	// unnoticed between the two.
	listenerID := uuid.New()
	c.updates.AddListener(func(_ context.Context, update string) {
		gate.observe(update)
	}, listenerID.String())

	defer c.updates.RemoveListener(listenerID.String())

	// The lists come in on the connection the login goes out on, so a drop
	// of that one ends the wait for them.
	conn := c.currentConn()

	response, err := c.emitAck(ctx, "loginByToken", token)
	if err != nil {
		return fmt.Errorf("resync: %w", err)
	}

	if !response.OK {
		// A token the server no longer accepts is the one failure a caller can
		// act on: it means the password was changed or the user was removed,
		// and a new login is the only way back.
		return fmt.Errorf("resync: %w", loginError("loginByToken", response))
	}

	err = awaitResyncLists(ctx, gate, conn)
	if err != nil {
		return err
	}

	// The required lists are in. Give the best-effort ones the same grace
	// window New grants them, so the cache they feed is refreshed too.
	c.awaitOptionalReadyEvents(ctx, "Resync", gate, nil)

	return nil
}

// SessionToken returns the session token the client is authenticated with: the
// one the server handed out for the login New performed, or the one
// WithSessionToken supplied and the server accepted. It is the empty string for
// a client New returned without logging it in, which is a client created
// without credentials, against a server that either has authentication disabled
// or never stated that it wants a login, and for a client authenticated by
// WithAPIKey, which logs in with no session at all.
//
// It is the credential WithSessionToken takes, so a caller can persist it and
// reconnect later without the password and without a one-time code. It is a
// bearer credential; how long it stays valid depends on the server version,
// see WithSessionToken.
func (c *Client) SessionToken() string {
	c.mu.Lock()
	defer c.mu.Unlock()

	return c.sessionToken
}

// SessionTokenRejected reports whether the server refused the token
// WithSessionToken configured and New logged in with the username and password
// instead.
//
// It is what tells a caller that its stored token is dead, because nothing else
// does: the login succeeds either way, and SessionToken then returns the fresh
// token of the password login, which the caller cannot tell from the one it
// presented. A caller that persists tokens checks this and writes the new one
// back, see WithSessionToken.
func (c *Client) SessionTokenRejected() bool {
	c.mu.Lock()
	defer c.mu.Unlock()

	return c.sessionTokenRejected
}

// AuthScheme reports how the client authenticated: the scheme WithAuthScheme
// pinned, or the one New detected. It is AuthSchemeHTTP for an Uptime Kuma 3.x
// server and AuthSchemeSocket for a 2.x server, see those for what differs.
func (c *Client) AuthScheme() AuthScheme {
	return c.scheme
}

// ServerVersion returns the version the server reported once the client was
// logged in, such as "2.5.6", or the empty string for a server that reported
// none. The server states it only to an authenticated connection.
func (c *Client) ServerVersion() string {
	c.mu.Lock()
	defer c.mu.Unlock()

	return c.serverVersion
}

// MissingReadyEvents returns the best-effort ready events the server did not
// emit while New was connecting, sorted.
//
// The state such an event carries (maintenances, proxies, Docker hosts, API
// keys) is empty in the local cache for a reason the getters cannot tell apart
// from a genuinely empty server, so a caller that depends on one of them can
// check here — or require the event with WithReadyEvents and have New fail
// instead. Against an Uptime Kuma 3.x server apiKeyList is never among them,
// because New does not wait for it there, see WithReadyEvents.
func (c *Client) MissingReadyEvents() []string {
	c.mu.Lock()
	defer c.mu.Unlock()

	return slices.Clone(c.readyEventsMissing)
}

// runSetup sets the server up and logs in again afterwards, which is what a
// server that answers the connect with a setup event asks for.
func (c *Client) runSetup(ctx context.Context, username string, password string) error {
	if username == "" || password == "" {
		return errors.New("setup: the server requires setup, which needs a username and password")
	}

	if c.scheme == AuthSchemeHTTP {
		return c.runSetupHTTP(ctx, username, password)
	}

	_, err := c.syncEmit(ctx, "setup", username, password)
	if err != nil {
		return fmt.Errorf("setup: %w", err)
	}

	// The user the setup just created has no two-factor authentication, so
	// this login is answered without the server ever asking for a code.
	err = c.loginWithPassword(ctx, username, password)
	if err != nil {
		return fmt.Errorf("login: %w", err)
	}

	return nil
}

// runSetupHTTP is runSetup for a 3.x server, see AuthSchemeHTTP: the setup and
// the login that follows are HTTP requests, and the connection made before
// them carries no session, so it is replaced by one that does.
func (c *Client) runSetupHTTP(ctx context.Context, username string, password string) error {
	err := c.auth.setup(ctx, username, password)
	if err != nil {
		return err
	}

	err = c.signInHTTP(ctx, username, password)
	if err != nil {
		return fmt.Errorf("login: %w", err)
	}

	release, err := c.lockConnExclusive(ctx)
	if err != nil {
		return fmt.Errorf("login: %w", err)
	}

	defer release()

	err = c.reconnectLocked(ctx)
	if err != nil {
		return fmt.Errorf("login: %w", err)
	}

	return nil
}

// resyncByReconnect is Resync for a 3.x server, see AuthSchemeHTTP.
//
// The exclusive side of the connection lock is held from before the new
// connection is made until the required lists have arrived on it, so that no
// command goes out on the connection about to be replaced and none reads the
// cache between the swap and the lists that rebuild it. The best-effort lists
// are then given their grace period without holding anyone up.
func (c *Client) resyncByReconnect(ctx context.Context) error {
	// Resync is one command and the lists it resends, so the operation budget
	// covers both, see WithOperationTimeout.
	ctx, cancel := c.operationContext(ctx, "resync")
	defer cancel()

	release, err := c.lockConnExclusive(ctx)
	if err != nil {
		return fmt.Errorf("resync: %w", err)
	}

	released := false

	defer func() {
		if !released {
			release()
		}
	}()

	gate := newReadyGate(c.resyncReadyEvents())

	// Registered before the connection is made, so that no list can arrive
	// unnoticed between the two.
	listenerID := uuid.New().String()
	c.updates.AddListener(func(_ context.Context, update string) {
		gate.observe(update)
	}, listenerID)

	defer c.updates.RemoveListener(listenerID)

	err = c.reconnectLocked(ctx)
	if err != nil {
		return fmt.Errorf("resync: %w", err)
	}

	// The exclusive lock is held, so this is the connection reconnectLocked
	// just installed.
	err = awaitResyncLists(ctx, gate, c.currentConn())
	if err != nil {
		return err
	}

	release()

	released = true

	c.awaitOptionalReadyEvents(ctx, "Resync", gate, nil)

	return nil
}

// awaitResyncLists waits for the required lists a resync asked for on conn, and
// gives up once ctx is done or conn is lost, which no list arrives on anymore.
func awaitResyncLists(ctx context.Context, gate *readyGate, conn *socketConn) error {
	select {
	case <-gate.requiredDone:
		return nil

	case <-conn.lost:
		// Lists that came in just before the drop still rebuilt the cache.
		if isRequested(gate.requiredDone) {
			return nil
		}

		return fmt.Errorf(
			"resync: %w (missing events: %s)",
			ErrConnectionLost,
			strings.Join(gate.missingRequired(), ", "),
		)

	case <-ctx.Done():
		return fmt.Errorf(
			"resync: %w (missing events: %s)",
			contextErr(ctx),
			strings.Join(gate.missingRequired(), ", "),
		)
	}
}

// reconnectLocked replaces the connection with a fresh one, authenticated the
// way the server line asks for, see authenticateReconnect, which the server
// answers with every list. The caller holds the exclusive side of the
// connection lock, see lockConnExclusive.
//
// The connection is replaced only once the server has authenticated the new
// one. A 3.x server that refuses it, because the cookie expired or the
// password changed, leaves the old connection in service for the commands that
// still work on it. A 2.x server that no longer accepts the session token
// leaves the lost connection installed, so commands keep failing with
// ErrConnectionLost.
func (c *Client) reconnectLocked(ctx context.Context) error {
	if c.isClosed() {
		return errClientClosed
	}

	dialCtx, cancel := c.connectContext(ctx)
	defer cancel()

	next, err := c.connectSocket(dialCtx, nil)
	if err != nil {
		return err
	}

	mode, err := next.barrier().awaitStatedMode(dialCtx)
	if err != nil {
		c.disconnectOrphan(next)

		return err
	}

	err = c.authenticateReconnect(dialCtx, next, mode)
	if err != nil {
		c.disconnectOrphan(next)

		return err
	}

	old, ok := c.installConn(next)
	if !ok {
		c.disconnectOrphan(next)

		return errClientClosed
	}

	// Taken out of service at once, so that a list of the old connection
	// delivered late cannot overwrite what the new one sent, and closed in the
	// background.
	if old != nil && c.markClosed(old) {
		go c.closeOrphan(old)
	}

	return nil
}

// authenticateReconnect authenticates next, a connection reconnectLocked made,
// the way the server asked for it with mode, and fails for a server that wants
// something the client cannot give on its own. The caller disconnects next
// when it fails.
//
// A 3.x server authenticates the connection from the session cookie or the
// API key on its handshake. A 2.x server asks for a login on every connection,
// and gets one with the session token the client holds, or logs the client in
// itself when it has authentication disabled.
func (c *Client) authenticateReconnect(ctx context.Context, next *socketConn, mode authMode) error {
	if c.scheme != AuthSchemeHTTP {
		return c.authenticateReconnectSocket(ctx, next, mode)
	}

	switch mode {
	case authModeSession:
		return nil

	case authModeLoginRequired:
		if c.apiKey != "" {
			// The key was revoked or expired since, or the API was turned
			// off in the server's settings.
			return ErrAPIKeyRejected
		}

		if c.SessionToken() == "" {
			// The server authenticated the first connection by itself and
			// wants a login now: authentication was turned on since.
			return ErrAuthRequired
		}

		return fmt.Errorf("%w: the server asked the new connection for a login", ErrInvalidSessionToken)

	case authModeSetup, authModeAutoLogin, authModeUnknown:
		return errors.New("the server stated neither a session nor that it wants a login on the new connection")

	default:
		return fmt.Errorf("auth mode: unknown: %d", mode)
	}
}

// authenticateReconnectSocket is authenticateReconnect for a 2.x server, see
// AuthSchemeSocket. The login goes out on next, which is not in service yet,
// so it is not subject to the connection lock the caller holds exclusively.
func (c *Client) authenticateReconnectSocket(ctx context.Context, next *socketConn, mode authMode) error {
	switch mode {
	case authModeAutoLogin:
		// The server logged the client in itself and sends the lists as it
		// does after any login.
		return nil

	case authModeLoginRequired:
		token := c.SessionToken()
		if token == "" {
			return ErrAuthRequired
		}

		response, err := emitAckOn(ctx, next, "loginByToken", token)
		if err != nil {
			return err
		}

		if !response.OK {
			return loginError("loginByToken", response)
		}

		return nil

	case authModeSetup, authModeSession, authModeUnknown:
		return errors.New(
			"the server stated neither an automatic login nor that it wants a login on the new connection",
		)

	default:
		return fmt.Errorf("auth mode: unknown: %d", mode)
	}
}

// connectContext bounds a connect the way New bounds its own, see
// WithConnectTimeout, on top of whatever bounds ctx already.
func (c *Client) connectContext(ctx context.Context) (context.Context, context.CancelFunc) {
	if c.socketioClientConnectTimeout == 0 {
		return ctx, func() {}
	}

	return context.WithTimeout(ctx, c.socketioClientConnectTimeout)
}

// setMissingReadyEvents records what New waited for in vain, see
// MissingReadyEvents and resyncReadyEvents.
func (c *Client) setMissingReadyEvents(missing []string) {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.readyEventsMissing = missing
}

// setSessionToken records the JWT a login answered with, see Resync.
func (c *Client) setSessionToken(token string) {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.sessionToken = token
}

// setSessionTokenRejected records that the token WithSessionToken configured
// was refused and the password login recovered, see
// Client.SessionTokenRejected.
func (c *Client) setSessionTokenRejected() {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.sessionTokenRejected = true
}

// splitReadyEvents returns the update events that carry the lists the local
// state cache is built from, as two sets to strike them off as they arrive:
// the events the client waits for (its configured readyEvents) and the
// best-effort rest, which are cached when they arrive but never block. Events
// the server line never emits are in neither, see emitsReadyEvent. The server
// sends them after a login, which is what New waits for and what Resync
// repeats.
func (c *Client) splitReadyEvents() (required map[string]struct{}, optional map[string]struct{}) {
	required = make(map[string]struct{}, len(c.readyEvents))
	for _, event := range c.readyEvents {
		required[event] = empty
	}

	optional = make(map[string]struct{}, len(knownReadyEvents))

	for _, event := range knownReadyEvents {
		if _, isRequired := required[event]; !isRequired && c.emitsReadyEvent(event) {
			optional[event] = empty
		}
	}

	return required, optional
}

// resyncReadyEvents is splitReadyEvents for a resync: the best-effort events
// the server did not emit while New was connecting are dropped, because it does
// not emit them here either and waiting them out would cost every resync the
// full ready grace period for nothing.
func (c *Client) resyncReadyEvents() (required map[string]struct{}, optional map[string]struct{}) {
	required, optional = c.splitReadyEvents()

	for _, event := range c.MissingReadyEvents() {
		delete(optional, event)
	}

	return required, optional
}

// emitsReadyEvent reports whether a server of the line the client talks to
// emits the known ready event at all, see socketOnlyReadyEvents. The auth
// scheme has to be settled.
func (c *Client) emitsReadyEvent(event string) bool {
	return c.scheme != AuthSchemeHTTP || !slices.Contains(socketOnlyReadyEvents, event)
}

// unsupportedReadyEvents returns the configured readyEvents the server never
// emits, see emitsReadyEvent, sorted.
func (c *Client) unsupportedReadyEvents() []string {
	unsupported := make([]string, 0, len(c.readyEvents))

	for _, event := range c.readyEvents {
		if !c.emitsReadyEvent(event) {
			unsupported = append(unsupported, event)
		}
	}

	slices.Sort(unsupported)

	return unsupported
}

// unknownReadyEvents returns the events that are not among knownReadyEvents,
// sorted.
func unknownReadyEvents(events []string) []string {
	unknown := make([]string, 0, len(events))

	for _, event := range events {
		if !slices.Contains(knownReadyEvents, event) {
			unknown = append(unknown, event)
		}
	}

	slices.Sort(unknown)

	return unknown
}

// awaitOptionalReadyEvents gives the best-effort ready events the ready grace
// period to arrive, so the state they populate is current when the caller named
// by caller returns, and warns about the ones that never came. A grace period
// of zero skips the wait, and with it the warning: the caller asked to return
// as soon as the required events are in, which is too early to tell an event
// that is missing from one that is merely late.
//
// The wait cannot fail the caller: the required events are already in, so every
// way out of it is a success. Besides the optional events arriving and the
// grace period elapsing, those are a done context and abort, which is how New
// keeps the wait within the caller's WithConnectTimeout budget; a nil abort
// never fires.
func (c *Client) awaitOptionalReadyEvents(
	ctx context.Context,
	caller string,
	gate *readyGate,
	abort <-chan struct{},
) {
	if c.readyGracePeriod <= 0 {
		return
	}

	graceTimer := time.NewTimer(c.readyGracePeriod)
	defer graceTimer.Stop()

	select {
	case <-gate.optionalDone:
	case <-graceTimer.C:
	case <-abort:
	case <-ctx.Done():
	}

	missing := gate.missingOptional()
	if len(missing) > 0 {
		c.socketioLogger.Warnf(
			"%s: optional ready events did not arrive within the grace period: %s",
			caller,
			strings.Join(missing, ", "),
		)
	}
}

// readyGate tracks the initial list events a login answers with, so New and
// Resync can wait for the required ones and give the best-effort rest a grace
// period. Events are struck off both sets as they arrive, and a set that runs
// empty opens its gate.
type readyGate struct {
	mu       sync.Mutex
	required map[string]struct{}
	optional map[string]struct{}

	requiredDone  chan struct{}
	optionalDone  chan struct{}
	closeRequired func()
	closeOptional func()
}

func newReadyGate(required map[string]struct{}, optional map[string]struct{}) *readyGate {
	gate := &readyGate{
		required:     required,
		optional:     optional,
		requiredDone: make(chan struct{}),
		optionalDone: make(chan struct{}),
	}

	gate.closeRequired = sync.OnceFunc(func() { close(gate.requiredDone) })
	gate.closeOptional = sync.OnceFunc(func() { close(gate.optionalDone) })

	// A set that starts out empty has nothing to wait for, e.g. the required
	// set of a WithReadyEvents() with no events at all. No listener exists yet,
	// so this needs no lock.
	gate.openEmptyGates()

	return gate
}

// observe strikes event off both sets and opens the gates that ran empty.
func (g *readyGate) observe(event string) {
	g.mu.Lock()
	defer g.mu.Unlock()

	delete(g.required, event)
	delete(g.optional, event)

	g.openEmptyGates()
}

// openEmptyGates opens the gate of every set that has nothing left to wait for.
// Every caller but newReadyGate holds g.mu.
func (g *readyGate) openEmptyGates() {
	if len(g.required) == 0 {
		g.closeRequired()
	}

	if len(g.optional) == 0 {
		g.closeOptional()
	}
}

// missingRequired returns the required events that have not arrived, sorted.
func (g *readyGate) missingRequired() []string {
	g.mu.Lock()
	defer g.mu.Unlock()

	return sortedEvents(g.required)
}

// missingOptional returns the best-effort events that have not arrived, sorted.
func (g *readyGate) missingOptional() []string {
	g.mu.Lock()
	defer g.mu.Unlock()

	return sortedEvents(g.optional)
}

func sortedEvents(events map[string]struct{}) []string {
	sorted := make([]string, 0, len(events))
	for event := range events {
		sorted = append(sorted, event)
	}

	slices.Sort(sorted)

	return sorted
}

type ackResponse struct {
	Msg string `json:"msg"`
	OK  bool   `json:"ok"`

	// TokenRequired is how a login for an account with two-factor
	// authentication enabled is answered. Such an ack carries neither an ok
	// nor a message, so it has to be recognized by this field alone.
	TokenRequired bool `json:"tokenRequired"`

	// MsgI18n reports that Msg is a translation key rather than a sentence.
	MsgI18n bool `json:"msgi18n"`

	// URI is the otpauth:// URI a prepare2FA answers with.
	URI string `json:"uri"`

	// Status is whether two-factor authentication is on, from a twoFAStatus.
	Status bool `json:"status"`

	Token           string         `json:"token"`
	ID              int64          `json:"id"`
	MonitorID       int64          `json:"monitorID"`
	MaintenanceID   int64          `json:"maintenanceID"`
	Maintenance     map[string]any `json:"maintenance"`
	Monitors        []any          `json:"monitors"`
	StatusPages     []any          `json:"statusPages"`
	Monitor         map[string]any `json:"monitor"`
	Data            map[string]any `json:"data"`
	Tags            []any          `json:"tags"`
	Tag             map[string]any `json:"tag"`
	Config          map[string]any `json:"config"`
	PublicGroupList []any          `json:"publicGroupList"`
	Incident        map[string]any `json:"incident"`

	// Incidents, Total, NextCursor and HasMore are a page of the incident
	// history, from a getIncidentHistory. NextCursor is null on the last page.
	Incidents  []any   `json:"incidents"`
	Total      int64   `json:"total"`
	NextCursor *string `json:"nextCursor"`
	HasMore    bool    `json:"hasMore"`
}

// unboundedCommands names the commands the operation budget does not apply to:
// testNotification, behind TestNotification, testDockerHost, behind
// TestDockerHost, and clearStatistics, behind ClearStatistics.
//
// Every other command only touches Uptime Kuma's own database and is answered
// in milliseconds. The first two instead wait on the server while it makes a
// request of its own - to a notification provider, to a Docker daemon - and an
// unreachable one takes as long as that provider's own timeouts, which can run
// well past a minute. clearStatistics restarts every active monitor, one after
// another, before it answers, which grows with the number of monitors. The
// answer is the point of asking, so the client does not cut it short; the
// caller's context is the bound.
func unboundedCommands() []string {
	return []string{
		"testNotification",
		"testDockerHost",
		"clearStatistics",
	}
}

// operationContext derives the context command runs under, see
// WithOperationTimeout. It returns ctx unchanged when the budget is disabled or
// command is exempt from it, and context.WithTimeoutCause already keeps
// whichever of the two deadlines comes first, so a caller's own deadline is
// never extended.
func (c *Client) operationContext(ctx context.Context, command string) (context.Context, context.CancelFunc) {
	if c.operationTimeout <= 0 || slices.Contains(unboundedCommands(), command) {
		return ctx, func() {}
	}

	return context.WithTimeoutCause(ctx, c.operationTimeout, &operationTimeoutError{timeout: c.operationTimeout})
}

// ackOptions returns the emit options that deliver the ack on res, together
// with the expiry that reclaims the registration the socket.io client keeps
// for it. That registration is otherwise dropped only by the ack itself, so a
// command abandoned on a done context - the routine outcome now that an
// operation timeout bounds one, see WithOperationTimeout - would retain it,
// and the closure it holds, for the life of the socket. The expiry needs no
// callback of its own: the waiting select reports what happened.
//
// A context with no deadline gets no expiry, because there is no duration to
// give one; that is the WithOperationTimeout(0) opt-out, where a command is
// abandoned only if the caller abandons it.
func ackOptions(ctx context.Context, res chan<- ackResponse) []any {
	ack := emit.WithAck(func(response ackResponse) {
		res <- response
	})

	return append([]any{ack}, ackExpiry(ctx)...)
}

// ackExpiry returns the emit option that reclaims the ack registration once
// ctx expires, see ackOptions, or none for a context without a deadline.
func ackExpiry(ctx context.Context) []any {
	deadline, ok := ctx.Deadline()
	if !ok {
		return nil
	}

	return []any{emit.WithTimeout(time.Until(deadline), nil)}
}

// emitAck emits command and returns the ack the server answered with, whether
// it reports success or not.
//
// Unlike syncEmit it leaves the interpretation of the ack to the caller, which
// is what the login path needs: a login that wants a one-time code is answered
// with neither an ok nor a message, so there is nothing for syncEmit to report.
// The returned error is reserved for an ack that never arrived.
func (c *Client) emitAck(ctx context.Context, command string, args ...any) (ackResponse, error) {
	ctx, cancel := c.operationContext(ctx, command)
	defer cancel()

	// Held until the ack is in, so that a resync cannot replace the
	// connection under the command, see lockConn.
	release, err := c.lockConn(ctx)
	if err != nil {
		return ackResponse{}, fmt.Errorf("%s: %w", command, err)
	}

	defer release()

	return emitAckOn(ctx, c.currentConn(), command, args...)
}

func (c *Client) syncEmit(ctx context.Context, command string, args ...any) (ackResponse, error) {
	response, err := c.emitAck(ctx, command, args...)
	if err != nil {
		return ackResponse{}, err
	}

	if !response.OK {
		if response.Msg == "" {
			return ackResponse{}, fmt.Errorf("%s: ack without ok and message", command)
		}

		return ackResponse{}, fmt.Errorf("%s: %s", command, response.Msg)
	}

	return response, nil
}

// cachedByID reports whether list holds an entry with the given ID. It is what
// the create and delete confirmations are built from: a create is settled once
// the ID the server assigned is in the cache, a delete once it is gone.
func cachedByID[T interface{ GetID() int64 }](list []T, id int64) bool {
	for i := range list {
		if list[i].GetID() == id {
			return true
		}
	}

	return false
}

// updateEventConfirm reports whether the local state cache already reflects the
// write the server acknowledged with response.
//
// It exists because the update events are broadcasts with no reference to the
// write that caused them: they carry a whole list, and the listener sees only
// its name. With several writes in flight on one connection - a Terraform apply
// runs its resource operations concurrently over a single client - the first
// broadcast a waiting write observes may well be the one a neighbouring write
// triggered, taken from a list that predates its own change. Accepting it
// leaves the cache one broadcast behind, and the cache-served getters then
// report a resource the server has as missing.
//
// A confirmation closes that gap by looking at what the cache actually holds,
// so waiting continues until the write is visible there.
type updateEventConfirm func(response ackResponse) bool

// syncEmitWithUpdateEvent emits command and returns once the server has
// acknowledged it and has broadcast updateEvent, which is what refreshes the
// local state cache.
//
// The broadcast is matched by name alone, so the caller cannot tell which write
// caused the one it observes. Callers that can recognize their own write pass a
// confirmation to syncEmitWithConfirmedUpdateEvent instead.
//
// If the ack reports success but no update event arrives before ctx is done,
// the response is returned together with an error wrapping
// ErrUpdateEventTimeout and the context error: the command was applied, only
// the broadcast is missing. Discarding the response here would tell the caller
// the write failed for a write the server performed.
func (c *Client) syncEmitWithUpdateEvent(
	ctx context.Context,
	command string,
	updateEvent string,
	args ...any,
) (ackResponse, error) {
	return c.syncEmitWithConfirmedUpdateEvent(ctx, command, updateEvent, nil, args...)
}

// syncEmitWithConfirmedUpdateEvent is syncEmitWithUpdateEvent for a caller that
// can recognize its own write in the state cache.
//
// Every broadcast of updateEvent makes it re-evaluate confirm, and it returns
// once the ack has arrived and confirm reports the write is visible. A confirm
// that never does is reported like a broadcast that never arrives, as
// ErrUpdateEventTimeout: the server applied the command either way, and Resync
// is what rebuilds the cache.
//
// A nil confirm keeps the plain behaviour of returning on the first broadcast.
func (c *Client) syncEmitWithConfirmedUpdateEvent(
	ctx context.Context,
	command string,
	updateEvent string,
	confirm updateEventConfirm,
	args ...any,
) (ackResponse, error) {
	// Held for the whole command, so that the server never has two reads of
	// this list in flight and cannot emit them out of order.
	unlock, err := c.lockList(ctx, updateEvent)
	if err != nil {
		return ackResponse{}, fmt.Errorf("%s: %w", command, err)
	}

	if unlock != nil {
		defer unlock()
	}

	// Derived after the lock, not before it: the timeout bounds this command's
	// own round trip, and queueing behind the other commands on this list is not
	// part of it. Taking it earlier would let a busy list spend the budget
	// before the command is even sent.
	ctx, cancel := c.operationContext(ctx, command)
	defer cancel()

	// Held through the wait for the update event as well: a resync that
	// replaced the connection in between would answer with a whole list
	// where this command waits for the single-entry event of its write.
	releaseConn, err := c.lockConn(ctx)
	if err != nil {
		return ackResponse{}, fmt.Errorf("%s: %w", command, err)
	}

	defer releaseConn()

	// Buffered with room for one token and written to without blocking: the
	// listener runs on the goroutine that applied the state and must never be
	// held up, and a token that is already pending says everything a second
	// one would. The waiter re-reads the cache after every token it takes, so
	// a broadcast that is coalesced away cannot hide a state change.
	updated := make(chan struct{}, 1)

	listenerID := uuid.New()
	c.updates.AddListener(func(_ context.Context, update string) {
		if update != updateEvent {
			return
		}

		select {
		case updated <- struct{}{}:
		default:
		}
	}, listenerID.String())
	defer c.updates.RemoveListener(listenerID.String())

	// Buffered and never closed, for the same reason as in syncEmit: the ack
	// runs on a goroutine of its own, so a send with no receiver left leaks it,
	// and closing the channel underneath it panics the whole process. Checking
	// ctx.Err() in the callback does not help, because the context can expire
	// while the send is already blocked.
	res := make(chan ackResponse, 1)

	args = append(args, ackOptions(ctx, res)...)

	conn := c.currentConn()

	err = emitOn(ctx, conn, command, args...)
	if err != nil {
		return ackResponse{}, fmt.Errorf("%s: %w", command, err)
	}

	return awaitAckAndUpdateEvent(ctx, command, updated, res, conn.lost, confirm)
}
