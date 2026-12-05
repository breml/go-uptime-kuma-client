package kuma_test

import (
	"context"
	"errors"
	"fmt"
	"net/http/httptest"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	kuma "github.com/breml/go-uptime-kuma-client"
)

// newAuthFake starts a fakeAckServer and returns it together with its URL, so
// each test can set the auth behaviour it needs before connecting.
func newAuthFake(t *testing.T) (fake *fakeAckServer, url string) {
	t.Helper()

	fake = &fakeAckServer{messages: make(chan []byte, 32)}
	server := httptest.NewServer(fake)

	t.Cleanup(func() {
		server.CloseClientConnections()
		server.Close()
	})

	return fake, server.URL
}

// TestNewProbeRateLimitedByProxy covers a 2.x server behind a proxy that rate
// limits the auth scheme probe: a 429 that does not carry better-auth's
// X-Retry-After header is not a 3.x answer, and the client logs in over the
// socket as it would have without the proxy.
func TestNewProbeRateLimitedByProxy(t *testing.T) {
	fake, url := newAuthFake(t)
	fake.setProbeRateLimitedByProxy(true)

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	client, err := kuma.New(ctx, url, "admin", "admin1", kuma.WithConnectTimeout(5*time.Second))
	require.NoError(t, err)

	t.Cleanup(func() { _ = client.Disconnect() })

	require.Equal(t, kuma.AuthSchemeSocket, client.AuthScheme())
}

// TestNewTwoFactorRequired covers the account with two-factor authentication
// enabled. The server answers such a login with an ack that carries neither an
// ok nor a message, which without the typed error surfaces as an error with an
// empty message.
func TestNewTwoFactorRequired(t *testing.T) {
	fake, url := newAuthFake(t)
	fake.setTwoFactorRequired(true)

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	client, err := kuma.New(ctx, url, "admin", "admin1", kuma.WithConnectTimeout(5*time.Second))

	require.ErrorIs(t, err, kuma.ErrTwoFactorRequired)
	require.Nil(t, client)
	require.Equal(t, 1, fake.loginFrameCount())
}

// TestNewInvalidCredentials covers the server that rejects the username and
// password, without ever asking to be set up.
func TestNewInvalidCredentials(t *testing.T) {
	fake, url := newAuthFake(t)
	fake.setRejectCreds()

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	client, err := kuma.New(ctx, url, "admin", "wrong", kuma.WithConnectTimeout(5*time.Second))

	require.ErrorIs(t, err, kuma.ErrInvalidCredentials)
	require.Nil(t, client)
}

// TestNewAuthRequiredWithoutCredentials covers the caller that offers no
// credentials to a server that asks for a login. Before the client observed
// that request it had nothing to react to and waited out its connect timeout
// instead.
func TestNewAuthRequiredWithoutCredentials(t *testing.T) {
	_, url := newAuthFake(t)

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	start := time.Now()
	client, err := kuma.New(ctx, url, "", "", kuma.WithConnectTimeout(5*time.Second))
	elapsed := time.Since(start)

	require.ErrorIs(t, err, kuma.ErrAuthRequired)
	require.Nil(t, client)
	require.Less(t, elapsed, 3*time.Second, "must not wait out the connect timeout")
}

// TestNewAutoLogin covers the server with authentication disabled: it logs the
// client in itself and broadcasts the lists unprompted, so the client must not
// send a login at all.
func TestNewAutoLogin(t *testing.T) {
	fake, url := newAuthFake(t)
	fake.setAutoLogin()

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	client, err := kuma.New(ctx, url, "", "", kuma.WithConnectTimeout(5*time.Second))

	require.NoError(t, err)
	require.NotNil(t, client)

	t.Cleanup(func() { _ = client.Disconnect() })

	require.Equal(t, 0, fake.loginFrameCount())

	// The server hands out no session token on this path, and has no command
	// that resends every list, so a resync cannot work.
	err = client.Resync(ctx)
	require.Error(t, err)
	require.Contains(t, err.Error(), "authentication disabled")
}

// TestNewWithoutLoginRequiredEvent covers the server that never states how it
// wants to be authenticated, as a version too old to send the event or a proxy
// dropping it does. The client falls back to logging in anyway.
func TestNewWithoutLoginRequiredEvent(t *testing.T) {
	fake, url := newAuthFake(t)
	fake.setOmitLoginRequired()

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	client, err := kuma.New(ctx, url, "admin", "admin1", kuma.WithConnectTimeout(5*time.Second))

	require.NoError(t, err)
	require.NotNil(t, client)

	t.Cleanup(func() { _ = client.Disconnect() })

	require.Equal(t, 1, fake.loginFrameCount())
}

// TestNewLoginWaitsForLoginRequired covers the ordering the barrier exists for:
// the server registers its login handler after an await and only then says it
// wants a login, so a login sent before that can be dropped without a trace.
func TestNewLoginWaitsForLoginRequired(t *testing.T) {
	fake, url := newAuthFake(t)
	fake.setLoginRequiredDelay(200 * time.Millisecond)

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	client, err := kuma.New(ctx, url, "admin", "admin1", kuma.WithConnectTimeout(5*time.Second))

	require.NoError(t, err)
	require.NotNil(t, client)

	t.Cleanup(func() { _ = client.Disconnect() })

	require.True(
		t,
		fake.firstLoginAfterLoginRequired(),
		"the login must not be sent before the server asked for one",
	)
}

// TestNewSetupFallbackAfterRejectedCredentials covers the server that is not
// set up yet: it has no user to match the credentials against, so it rejects
// them and asks to be set up instead. Running the setup is what makes the same
// credentials work, so the rejection must not end the connect.
//
// This is the case where the setup event is already in when the barrier reads
// it, so the client never sends the doomed login at all. The other orderings
// are TestNewSetupFallbackAfterLateSetupEvent, where it arrives only after the
// rejection, and TestNewSetupFallbackSetupInOnePayloadWithLoginRequired, where
// either can come first.
func TestNewSetupFallbackAfterRejectedCredentials(t *testing.T) {
	fake, url := newAuthFake(t)
	fake.setEarlySetup()

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	client, err := kuma.New(
		ctx,
		url,
		"admin",
		"admin1",
		kuma.WithAutosetup(),
		kuma.WithConnectTimeout(5*time.Second),
	)

	require.NoError(t, err)
	require.NotNil(t, client)

	t.Cleanup(func() { _ = client.Disconnect() })

	// Answering the setup is what makes the credentials work, so the only
	// login is the one the setup ends with. A client that answers the
	// loginRequired instead sends a doomed one before it.
	require.Equal(t, 1, fake.loginFrameCount())
}

// TestNewSetupFallbackSetupInOnePayloadWithLoginRequired covers the server that
// is not set up yet and delivers the setup event and loginRequired in one
// payload, the way a real server does to a client that polls. The client
// dispatches every handler on a goroutine of its own, so either event can be
// applied first: the barrier reads setup, or the client sends a login the
// server rejects and the fallback runs the setup. Both end in a connected
// client.
func TestNewSetupFallbackSetupInOnePayloadWithLoginRequired(t *testing.T) {
	t.Cleanup(kuma.SetSetupEventGrace(2 * time.Second))

	fake, url := newAuthFake(t)
	fake.setSetupRequired()

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	client, err := kuma.New(
		ctx,
		url,
		"admin",
		"admin1",
		kuma.WithAutosetup(),
		kuma.WithConnectTimeout(5*time.Second),
	)

	require.NoError(t, err)
	require.NotNil(t, client)

	t.Cleanup(func() { _ = client.Disconnect() })

	// The login the setup ends with, and at most one doomed login before it.
	require.GreaterOrEqual(t, fake.loginFrameCount(), 1)
	require.LessOrEqual(t, fake.loginFrameCount(), 2)
}

// TestNewSetupFallbackAfterLateSetupEvent covers the ordering the fallback
// exists for: the server states that it wants a login, rejects the credentials
// it has no user for, and only then does the setup event arrive.
//
// Nothing guarantees the barrier sees the setup event first - a real client
// dispatches every handler on its own goroutine, so two events of one payload
// have no delivery order - which is why the rejection is re-examined instead of
// being handed to the caller. This is the regression guard for classifying that
// rejection by the message the server sent rather than by matching on a
// formatted error string.
func TestNewSetupFallbackAfterLateSetupEvent(t *testing.T) {
	t.Cleanup(kuma.SetSetupEventGrace(2 * time.Second))

	fake, url := newAuthFake(t)
	fake.setLateSetup()

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	client, err := kuma.New(
		ctx,
		url,
		"admin",
		"admin1",
		kuma.WithAutosetup(),
		kuma.WithConnectTimeout(5*time.Second),
	)

	require.NoError(t, err)
	require.NotNil(t, client)

	t.Cleanup(func() { _ = client.Disconnect() })

	// The doomed login the client answered loginRequired with, and the one the
	// setup ends with. A client that gave up on the rejection sends only the
	// first and never reaches this.
	require.Equal(t, 2, fake.loginFrameCount())
}

// TestNewSetupRequiredWithoutAutosetup covers the same server for a caller that
// did not ask for the setup to be run: the rejection it gets has to say that
// the server wants to be set up, not that the password is wrong.
func TestNewSetupRequiredWithoutAutosetup(t *testing.T) {
	t.Cleanup(kuma.SetSetupEventGrace(2 * time.Second))

	fake, url := newAuthFake(t)
	fake.setLateSetup()

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	client, err := kuma.New(ctx, url, "admin", "admin1", kuma.WithConnectTimeout(5*time.Second))

	require.Error(t, err)
	require.Nil(t, client)
	require.NotErrorIs(t, err, kuma.ErrInvalidCredentials)
	require.Contains(t, err.Error(), "autosetup is disabled")
}

// untranslatedCredsRejection is what a server from before the login messages
// were translated answers a rejected login with, trailing period included.
const untranslatedCredsRejection = "Incorrect username or password."

// TestNewSetupFallbackUntranslatedRejection covers the same setup fallback
// against a server too old to send the translation key: it rejects the
// credentials with the message itself, which the client has to recognize just
// as well or the autosetup never runs.
func TestNewSetupFallbackUntranslatedRejection(t *testing.T) {
	t.Cleanup(kuma.SetSetupEventGrace(2 * time.Second))

	fake, url := newAuthFake(t)
	fake.setLateSetup()
	fake.setCredsRejectionMsg(untranslatedCredsRejection)

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	client, err := kuma.New(
		ctx,
		url,
		"admin",
		"admin1",
		kuma.WithAutosetup(),
		kuma.WithConnectTimeout(5*time.Second),
	)

	require.NoError(t, err)
	require.NotNil(t, client)

	t.Cleanup(func() { _ = client.Disconnect() })

	// The untranslated rejection had to be recognized for the setup to run at
	// all, which the second login is the evidence of.
	require.Equal(t, 2, fake.loginFrameCount())
}

// TestNewInvalidCredentialsUntranslated covers the wrong password against that
// same older server, which has to reach the caller as ErrInvalidCredentials
// rather than as the server's message.
func TestNewInvalidCredentialsUntranslated(t *testing.T) {
	fake, url := newAuthFake(t)
	fake.setRejectCreds()
	fake.setCredsRejectionMsg(untranslatedCredsRejection)

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	client, err := kuma.New(ctx, url, "admin", "wrong", kuma.WithConnectTimeout(5*time.Second))

	require.ErrorIs(t, err, kuma.ErrInvalidCredentials)
	require.Nil(t, client)
}

// TestNewAutoLoginWithCredentials covers the server with authentication
// disabled that is given credentials anyway: its login handler still works and
// the login is the only thing that hands out a session token, so the client
// has to send one to keep Resync working.
func TestNewAutoLoginWithCredentials(t *testing.T) {
	fake, url := newAuthFake(t)
	fake.setAutoLogin()

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	client, err := kuma.New(ctx, url, "admin", "admin1", kuma.WithConnectTimeout(5*time.Second))

	require.NoError(t, err)
	require.NotNil(t, client)

	t.Cleanup(func() { _ = client.Disconnect() })

	require.Equal(t, 1, fake.loginFrameCount())
	require.NotEmpty(t, client.SessionToken())

	resyncCtx, resyncCancel := context.WithTimeout(ctx, 5*time.Second)
	defer resyncCancel()

	require.NoError(t, client.Resync(resyncCtx))
}

// TestNewSetupWithoutCredentials covers the server that is not set up yet and
// is given nothing to set it up with: the setup it asks for is what the client
// has to report as unanswerable, not the login the same payload also asks for.
// Which of the two events wins when both are in is settled in
// TestAuthBarrierSetupWins.
func TestNewSetupWithoutCredentials(t *testing.T) {
	fake, url := newAuthFake(t)
	fake.setSetupRequired()

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	client, err := kuma.New(
		ctx,
		url,
		"",
		"",
		kuma.WithAutosetup(),
		kuma.WithConnectTimeout(5*time.Second),
	)

	require.Error(t, err)
	require.Contains(t, err.Error(), "needs a username and password")
	require.Nil(t, client)
	require.Equal(t, 0, fake.loginFrameCount())
}

// TestNewShortConnectTimeoutWithoutLoginRequired covers the short connect
// timeout against a server that never states how it wants to be authenticated.
// The wait for that statement is bounded by what is left of the caller's
// budget, so the login that follows still has time to run.
func TestNewShortConnectTimeoutWithoutLoginRequired(t *testing.T) {
	fake, url := newAuthFake(t)
	fake.setOmitLoginRequired()

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	client, err := kuma.New(
		ctx,
		url,
		"admin",
		"admin1",
		kuma.WithConnectTimeout(400*time.Millisecond),
	)

	require.NoError(t, err)
	require.NotNil(t, client)

	t.Cleanup(func() { _ = client.Disconnect() })
}

// TestNewRejectsHalfCredentials covers the caller that sets only one of the two
// credentials, which used to reach the server as a login that could not
// succeed.
func TestNewRejectsHalfCredentials(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()

	client, err := kuma.New(ctx, "http://127.0.0.1:1", "admin", "")

	require.Error(t, err)
	require.Contains(t, err.Error(), "have to be set together")
	require.Nil(t, client)
}

// TestResyncRejectedToken covers the session token the server no longer
// accepts, which is what a password change leaves behind.
func TestResyncRejectedToken(t *testing.T) {
	fake, url := newAuthFake(t)

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	client, err := kuma.New(ctx, url, "admin", "admin1", kuma.WithConnectTimeout(5*time.Second))
	require.NoError(t, err)

	t.Cleanup(func() { _ = client.Disconnect() })

	fake.setRejectToken()

	resyncCtx, resyncCancel := context.WithTimeout(ctx, 2*time.Second)
	defer resyncCancel()

	err = client.Resync(resyncCtx)

	require.ErrorIs(t, err, kuma.ErrInvalidSessionToken)
}

// TestNewWithTOTPSecret covers the account with two-factor authentication
// enabled against a client that holds the shared secret: the server asks for a
// one-time code and the client answers it without a human at the keyboard.
func TestNewWithTOTPSecret(t *testing.T) {
	// The code is compared against one generated after New returned, so both
	// have to fall into the same step for the comparison to mean anything.
	requireTOTPStepHeadroom(t, 5*time.Second)

	fake, url := newAuthFake(t)
	fake.setTwoFactorSecret(false)

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	client, err := kuma.New(
		ctx,
		url,
		"admin",
		"admin1",
		kuma.WithTOTPSecret(rfc6238Secret),
		kuma.WithConnectTimeout(5*time.Second),
	)

	require.NoError(t, err)
	require.NotNil(t, client)

	t.Cleanup(func() { _ = client.Disconnect() })

	// The code is generated only once the server asks for one, because the
	// server evaluates the fields of a login independently and would verify a
	// code it never asked for against a secret that does not exist.
	codes := fake.receivedLoginCodes()
	require.Len(t, codes, 2)
	require.Empty(t, codes[0])

	want, err := kuma.TOTPCodeAt(rfc6238Secret, time.Now())
	require.NoError(t, err)
	require.Equal(t, want, codes[1])
}

// TestNewWithTOTPCode covers the caller whose secret lives somewhere the client
// cannot read it, so it hands over a callback instead.
func TestNewWithTOTPCode(t *testing.T) {
	fake, url := newAuthFake(t)
	fake.setTwoFactorSecret(false)

	calls := 0

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	client, err := kuma.New(
		ctx,
		url,
		"admin",
		"admin1",
		kuma.WithTOTPCode(func(context.Context) (string, error) {
			calls++

			return kuma.TOTPCodeAt(rfc6238Secret, time.Now())
		}),
		kuma.WithConnectTimeout(5*time.Second),
	)

	require.NoError(t, err)
	require.NotNil(t, client)

	t.Cleanup(func() { _ = client.Disconnect() })

	require.Equal(t, 1, calls, "the code is asked for only once the server wants one")
}

// TestNewTOTPReplayGuardTightDeadline covers the code the server has accepted
// before, which it refuses to see again. Recovering means waiting out the
// current time step, so a caller whose deadline cannot cover that wait has to
// be told promptly instead of being run into it.
func TestNewTOTPReplayGuardTightDeadline(t *testing.T) {
	// The deadline has to be shorter than the wait for the next step for this
	// to cover anything, and how long that wait is depends on the time of day,
	// so the step is given room for both before either is measured.
	const tightDeadline = 3 * time.Second

	requireTOTPStepHeadroom(t, 2*tightDeadline)

	fake, url := newAuthFake(t)
	fake.setTwoFactorSecret(true)

	// Use up the code of the current step, the way another client logging in
	// with the same account just before would have.
	code, err := kuma.TOTPCodeAt(rfc6238Secret, time.Now())
	require.NoError(t, err)
	fake.useCode(code)

	ctx, cancel := context.WithTimeout(t.Context(), tightDeadline)
	defer cancel()

	start := time.Now()
	client, err := kuma.New(
		ctx,
		url,
		"admin",
		"admin1",
		kuma.WithTOTPSecret(rfc6238Secret),
		kuma.WithConnectTimeout(3*time.Second),
	)
	elapsed := time.Since(start)

	require.ErrorIs(t, err, kuma.ErrInvalidTOTPCode)
	require.Nil(t, client)
	require.Less(t, elapsed, tightDeadline, "must not run into the deadline waiting for the next step")
}

// requireTOTPStepHeadroom leaves at least want of the current time step, by
// sleeping out a step that is nearly over.
//
// A test that says something about the wait for the next step otherwise says
// it only for the time of day it happens to run at: near the end of a step
// that wait is short, and a deadline meant to be too small to cover it covers
// it after all.
func requireTOTPStepHeadroom(t *testing.T, want time.Duration) {
	t.Helper()

	const step = 30 * time.Second

	remaining := time.Until(time.Now().Truncate(step).Add(step))
	if remaining > want {
		return
	}

	time.Sleep(remaining + 100*time.Millisecond)
}

// TestNewTOTPSecretRejected covers the secret the client cannot decode, which
// fails the connect rather than the login it would be needed for.
func TestNewTOTPSecretRejected(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()

	client, err := kuma.New(ctx, "http://127.0.0.1:1", "admin", "admin1", kuma.WithTOTPSecret("!!!"))

	require.ErrorIs(t, err, kuma.ErrInvalidTOTPSecret)
	require.Contains(t, err.Error(), "totp secret")
	require.Nil(t, client)
}

// TestNewTOTPOptionsConflict covers configuring both ways of producing a code.
func TestNewTOTPOptionsConflict(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()

	client, err := kuma.New(
		ctx,
		"http://127.0.0.1:1",
		"admin",
		"admin1",
		kuma.WithTOTPSecret(rfc6238Secret),
		kuma.WithTOTPCode(func(context.Context) (string, error) { return "000000", nil }),
	)

	require.Error(t, err)
	require.Contains(t, err.Error(), "at most one")
	require.Nil(t, client)
}

// TestNewTOTPCodeNil covers the nil callback, which is a caller who meant to
// configure a code source and did not. It fails the connect rather than
// leaving the client to report at login time that nothing was configured.
func TestNewTOTPCodeNil(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()

	client, err := kuma.New(ctx, "http://127.0.0.1:1", "admin", "admin1", kuma.WithTOTPCode(nil))

	require.Error(t, err)
	require.Contains(t, err.Error(), "nil callback")
	require.Nil(t, client)
}

// TestNewTOTPOptionsConflictReportsTheConflictFirst covers both options given
// with a secret that also fails to decode: the conflict is the caller's first
// mistake, so fixing the secret must not be what uncovers it.
func TestNewTOTPOptionsConflictReportsTheConflictFirst(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()

	client, err := kuma.New(
		ctx,
		"http://127.0.0.1:1",
		"admin",
		"admin1",
		kuma.WithTOTPSecret("!!!"),
		kuma.WithTOTPCode(func(context.Context) (string, error) { return "000000", nil }),
	)

	require.Error(t, err)
	require.Contains(t, err.Error(), "at most one")
	require.Nil(t, client)
}

// TestNewTOTPEmptyCode covers the callback that produces nothing, such as a
// hardware token prompt the user dismissed. The server reads an empty code as
// no code and asks again, in an ack carrying neither an ok nor a message, so
// sending it would buy an error with nothing in it.
func TestNewTOTPEmptyCode(t *testing.T) {
	fake, url := newAuthFake(t)
	fake.setTwoFactorSecret(false)

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	client, err := kuma.New(
		ctx,
		url,
		"admin",
		"admin1",
		kuma.WithTOTPCode(func(context.Context) (string, error) { return "", nil }),
		kuma.WithConnectTimeout(5*time.Second),
	)

	require.ErrorIs(t, err, kuma.ErrTwoFactorRequired)
	require.Nil(t, client)
	require.Empty(t, fake.receivedLoginCodes()[1:], "an empty code is not worth sending")
}

// TestNewTOTPCodeFails covers the callback that reports an error, which is the
// caller's own failure and has to reach them as one rather than as a rejected
// code.
func TestNewTOTPCodeFails(t *testing.T) {
	fake, url := newAuthFake(t)
	fake.setTwoFactorSecret(false)

	wantErr := errors.New("hardware token unplugged")

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	client, err := kuma.New(
		ctx,
		url,
		"admin",
		"admin1",
		kuma.WithTOTPCode(func(context.Context) (string, error) { return "", wantErr }),
		kuma.WithConnectTimeout(5*time.Second),
	)

	require.ErrorIs(t, err, wantErr)
	require.NotErrorIs(t, err, kuma.ErrInvalidTOTPCode)
	require.Nil(t, client)
}

// TestNewTOTPRejectedForAnotherReason covers the coded login the server
// rejects for something other than the code. Only a rejected code is worth the
// retry, so anything else has to reach the caller as itself rather than as the
// replay guard the retry would end in.
func TestNewTOTPRejectedForAnotherReason(t *testing.T) {
	fake, url := newAuthFake(t)
	fake.setTwoFactorSecret(false)
	fake.setRejectCodedLogin(true)

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	client, err := kuma.New(
		ctx,
		url,
		"admin",
		"admin1",
		kuma.WithTOTPSecret(rfc6238Secret),
		kuma.WithConnectTimeout(5*time.Second),
	)

	require.ErrorIs(t, err, kuma.ErrInvalidCredentials)
	require.NotErrorIs(t, err, kuma.ErrInvalidTOTPCode)
	require.Nil(t, client)
	require.Len(t, fake.receivedLoginCodes(), 2, "a rejection the retry cannot change is not retried")
}

// TestNewTOTPWaitCancelled covers the caller who gives up while the client is
// waiting out the time step: the cancellation is what happened, and reporting
// it as a rejected code would send them looking for a second client that used
// the same one.
func TestNewTOTPWaitCancelled(t *testing.T) {
	requireTOTPStepHeadroom(t, 5*time.Second)

	fake, url := newAuthFake(t)
	fake.setTwoFactorSecret(true)

	code, err := kuma.TOTPCodeAt(rfc6238Secret, time.Now())
	require.NoError(t, err)
	fake.useCode(code)

	// No deadline, so the client commits to the wait instead of skipping it.
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	go func() {
		for range 100 {
			if len(fake.receivedLoginCodes()) > 1 {
				break
			}

			time.Sleep(20 * time.Millisecond)
		}

		cancel()
	}()

	client, err := kuma.New(ctx, url, "admin", "admin1", kuma.WithTOTPSecret(rfc6238Secret))

	require.ErrorIs(t, err, context.Canceled)
	require.NotErrorIs(t, err, kuma.ErrInvalidTOTPCode)
	require.Nil(t, client)
}

// TestNewTOTPReplayGuardRecovers covers the same rejection with a deadline
// generous enough to wait the time step out: the next step produces a code the
// server has not seen, so the login goes through without the caller doing
// anything.
//
// Waiting for the step boundary takes up to 30 seconds, so this runs only when
// E2E_TEST is set, even though it drives the fake rather than a real server.
func TestNewTOTPReplayGuardRecovers(t *testing.T) {
	e2eTest, _ := strconv.ParseBool(os.Getenv("E2E_TEST"))
	if !e2eTest {
		t.Skip("skipping test that waits out a TOTP time step")
	}

	fake, url := newAuthFake(t)
	fake.setTwoFactorSecret(true)

	code, err := kuma.TOTPCodeAt(rfc6238Secret, time.Now())
	require.NoError(t, err)
	fake.useCode(code)

	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()

	client, err := kuma.New(
		ctx,
		url,
		"admin",
		"admin1",
		kuma.WithTOTPSecret(rfc6238Secret),
		kuma.WithConnectTimeout(60*time.Second),
	)

	require.NoError(t, err)
	require.NotNil(t, client)

	t.Cleanup(func() { _ = client.Disconnect() })

	codes := fake.receivedLoginCodes()
	require.Len(t, codes, 3, "the login without a code, the rejected one and the retry")
	require.NotEqual(t, codes[1], codes[2], "the retry has to fall into a later time step")
}

// TestNewWithSessionToken covers the client that holds a token from an earlier
// login: it authenticates with no password and no one-time code at all.
func TestNewWithSessionToken(t *testing.T) {
	fake, url := newAuthFake(t)

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	client, err := kuma.New(
		ctx,
		url,
		"",
		"",
		kuma.WithSessionToken(fakePresetToken),
		kuma.WithConnectTimeout(5*time.Second),
	)

	require.NoError(t, err)
	require.NotNil(t, client)

	t.Cleanup(func() { _ = client.Disconnect() })

	require.Equal(t, 0, fake.loginFrameCount(), "a token login sends no password login")
	require.Equal(t, []string{fakePresetToken}, fake.receivedTokens(),
		"the configured token is what goes on the wire")
	require.Equal(t, fakePresetToken, client.SessionToken(),
		"a loginByToken is answered without a token, so the one that worked is kept")
	require.False(t, client.SessionTokenRejected())
}

// TestNewSessionTokenBypassesTwoFactor covers the reason a token is worth
// keeping for an account with two-factor authentication: the server accepts it
// without ever asking for a one-time code.
func TestNewSessionTokenBypassesTwoFactor(t *testing.T) {
	fake, url := newAuthFake(t)
	fake.setTwoFactorSecret(false)

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	client, err := kuma.New(
		ctx,
		url,
		"",
		"",
		kuma.WithSessionToken(fakePresetToken),
		kuma.WithConnectTimeout(5*time.Second),
	)

	require.NoError(t, err)
	require.NotNil(t, client)

	t.Cleanup(func() { _ = client.Disconnect() })

	require.Equal(t, 0, fake.loginFrameCount(), "the token login never asks for a code")
	require.Empty(t, fake.receivedLoginCodes())
}

// TestNewRejectedSessionTokenFallsBack covers the token the server no longer
// accepts, which is what a password change leaves behind. A caller that also
// gave a username and password recovers with it.
func TestNewRejectedSessionTokenFallsBack(t *testing.T) {
	fake, url := newAuthFake(t)
	fake.setRejectToken()

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	client, err := kuma.New(
		ctx,
		url,
		"admin",
		"admin1",
		kuma.WithSessionToken("stale-token"),
		kuma.WithConnectTimeout(5*time.Second),
	)

	require.NoError(t, err)
	require.NotNil(t, client)

	t.Cleanup(func() { _ = client.Disconnect() })

	require.Equal(t, []string{"stale-token"}, fake.receivedTokens(), "the token is tried first")
	require.Equal(t, 1, fake.loginFrameCount(), "the password login is the fallback")
	require.True(t, fake.loginAfterToken(), "the password login follows the rejected token")
	require.Equal(t, fakeSessionToken, client.SessionToken(), "the fresh token replaces the stale one")
	require.True(t, client.SessionTokenRejected(),
		"the caller has no other way to learn that the token it stored is dead")
}

// TestNewRejectedSessionTokenWithoutPassword covers the same rejection for a
// caller that has nothing to fall back to.
func TestNewRejectedSessionTokenWithoutPassword(t *testing.T) {
	fake, url := newAuthFake(t)
	fake.setRejectToken()

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	client, err := kuma.New(
		ctx,
		url,
		"",
		"",
		kuma.WithSessionToken("stale-token"),
		kuma.WithConnectTimeout(5*time.Second),
	)

	require.ErrorIs(t, err, kuma.ErrInvalidSessionToken)
	require.Nil(t, client)
	require.Equal(t, []string{"stale-token"}, fake.receivedTokens())
	require.Equal(t, 0, fake.loginFrameCount())
}

// TestNewRejectedSessionTokenAndPassword covers the caller whose stored token
// and stored password are both stale: the rejected token has to survive in the
// error, because the password failure alone sends the caller after the wrong
// credential.
func TestNewRejectedSessionTokenAndPassword(t *testing.T) {
	fake, url := newAuthFake(t)
	fake.setRejectToken()
	fake.setRejectCreds()

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	client, err := kuma.New(
		ctx,
		url,
		"admin",
		"outdated",
		kuma.WithSessionToken("stale-token"),
		kuma.WithConnectTimeout(5*time.Second),
	)

	require.Nil(t, client)
	require.ErrorIs(t, err, kuma.ErrInvalidCredentials)
	require.ErrorIs(t, err, kuma.ErrInvalidSessionToken,
		"the rejected token is what sent the login to the password")

	var fallbackErr *kuma.SessionTokenFallbackError
	require.ErrorAs(t, err, &fallbackErr, "the two halves can be told apart")
	require.ErrorIs(t, fallbackErr.TokenErr, kuma.ErrInvalidSessionToken)
	require.ErrorIs(t, fallbackErr.PasswordErr, kuma.ErrInvalidCredentials)
	require.NotErrorIs(t, fallbackErr.PasswordErr, kuma.ErrInvalidSessionToken,
		"the password half does not carry the token rejection")
}

// TestNewSessionTokenUserInactive covers the rejection a password cannot
// recover from, because the server requires an active user for that login too.
func TestNewSessionTokenUserInactive(t *testing.T) {
	fake, url := newAuthFake(t)
	fake.setRejectTokenWith("authUserInactiveOrDeleted")

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	client, err := kuma.New(
		ctx,
		url,
		"admin",
		"admin1",
		kuma.WithSessionToken("token-of-a-deactivated-user"),
		kuma.WithConnectTimeout(5*time.Second),
	)

	require.Nil(t, client)
	require.ErrorIs(t, err, kuma.ErrUserInactive)
	require.ErrorIs(t, err, kuma.ErrInvalidSessionToken, "the token is gone either way")
	require.Equal(t, 0, fake.loginFrameCount(),
		"a password login for a deactivated user fails just the same")
}

// TestNewSessionTokenUnknownRejection covers a refusal the client does not
// recognize, which says nothing about the password and is reported as it is.
func TestNewSessionTokenUnknownRejection(t *testing.T) {
	fake, url := newAuthFake(t)
	fake.setRejectTokenWith("somethingElseEntirely")

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	client, err := kuma.New(
		ctx,
		url,
		"admin",
		"admin1",
		kuma.WithSessionToken("stale-token"),
		kuma.WithConnectTimeout(5*time.Second),
	)

	require.Nil(t, client)
	require.ErrorContains(t, err, "somethingElseEntirely")
	require.NotErrorIs(t, err, kuma.ErrInvalidSessionToken)
	require.Equal(t, 0, fake.loginFrameCount(), "only a rejected token falls back to the password")
}

// TestSessionTokenAfterAutoLogin covers the server with authentication
// disabled, which logs the client in without handing out a token.
func TestSessionTokenAfterAutoLogin(t *testing.T) {
	fake, url := newAuthFake(t)
	fake.setAutoLogin()

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	client, err := kuma.New(ctx, url, "", "", kuma.WithConnectTimeout(5*time.Second))
	require.NoError(t, err)

	t.Cleanup(func() { _ = client.Disconnect() })

	require.Empty(t, client.SessionToken())
}

// TestNewCancelledDuringAuthBarrier covers the caller that gives up while the
// client is still waiting for the server to state how it wants to be
// authenticated.
//
// The barrier answers that wait and a server that stated nothing with the same
// value, so without reading the context back a cancellation would be reported
// as a server that wants no login: a successful New for a client with no
// credentials, and for one with them a login emitted into a connection that is
// already being torn down.
func TestNewCancelledDuringAuthBarrier(t *testing.T) {
	for _, tc := range []struct {
		name     string
		username string
		password string
	}{
		{name: "without_credentials"},
		{name: "with_credentials", username: "admin", password: "admin1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fake, url := newAuthFake(t)

			// A server that states nothing is what makes the barrier wait at
			// all, so the cancellation below lands inside that wait rather
			// than in the connect before it.
			fake.setOmitLoginRequired()

			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()

			go func() {
				time.Sleep(250 * time.Millisecond)
				cancel()
			}()

			client, err := kuma.New(
				ctx, url, tc.username, tc.password,
				// Long enough that only the cancellation can end the wait.
				kuma.WithConnectTimeout(30*time.Second),
			)

			require.Nil(t, client)
			require.ErrorIs(t, err, context.Canceled)

			// Naming the barrier is what distinguishes the fix from a
			// cancellation merely caught later, by the ready wait or by a
			// login sent into a connection already being torn down.
			require.ErrorContains(t, err, "auth mode")
		})
	}
}

// TestNewLoginWithoutSessionToken covers the server that accepts a login and
// hands out no token with it. The client is authenticated but cannot resync,
// which is reported where it happens rather than surfacing much later as a
// Resync claiming the client was created without credentials.
func TestNewLoginWithoutSessionToken(t *testing.T) {
	fake, url := newAuthFake(t)
	fake.setOmitLoginToken(true)

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	client, err := kuma.New(ctx, url, "admin", "admin1", kuma.WithConnectTimeout(5*time.Second))

	require.Nil(t, client)
	require.ErrorContains(t, err, "handed out no session token")
}

// TestNewRateLimited covers the server refusing a login because too many were
// attempted in a short time. It says so in a sentence rather than a translation
// key, and a caller has to be able to tell it from a wrong password: one is
// worth retrying later, the other never is.
func TestNewRateLimited(t *testing.T) {
	fake, url := newAuthFake(t)
	fake.setRejectCreds()
	fake.setCredsRejectionMsg("Too frequently, try again later.")

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	client, err := kuma.New(ctx, url, "admin", "admin1", kuma.WithConnectTimeout(5*time.Second))

	require.Nil(t, client)
	require.ErrorIs(t, err, kuma.ErrRateLimited)
	require.NotErrorIs(t, err, kuma.ErrInvalidCredentials)
}

// TestNewUnclassifiedRejection covers the two rejections this client version
// has no sentinel for: a translation key it does not know, which must not be
// passed off as a sentence, and a rejection naming no reason at all, which
// without this reaches the caller as an error with nothing in it.
func TestNewUnclassifiedRejection(t *testing.T) {
	for _, tc := range []struct {
		name string
		ack  string
		want string
	}{
		{
			name: "unknown_translation_key",
			ack:  `{"ok":false,"msg":"authSomethingNew","msgi18n":true}`,
			want: `untranslated reason "authSomethingNew"`,
		},
		{
			name: "no_reason_at_all",
			ack:  `{"ok":false,"msg":""}`,
			want: "rejected it without saying why",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fake, url := newAuthFake(t)
			fake.setCredsRejectionAck(tc.ack)

			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()

			client, err := kuma.New(ctx, url, "admin", "admin1", kuma.WithConnectTimeout(5*time.Second))

			require.Nil(t, client)
			require.ErrorContains(t, err, tc.want)
			require.NotErrorIs(t, err, kuma.ErrInvalidCredentials)
		})
	}
}

// TestErrUserInactiveWrapsInvalidSessionToken covers the relationship the
// sentinel documents. It is what recoverableWithPassword reads to skip the
// password fallback, so it has to hold for the sentinel itself and not only for
// the error one particular call site builds.
func TestErrUserInactiveWrapsInvalidSessionToken(t *testing.T) {
	require.ErrorIs(t, kuma.ErrUserInactive, kuma.ErrInvalidSessionToken)
}

// TestNewSessionTokenRejectedCallback covers the pushed form of
// SessionTokenRejected: the fallback leaves New succeeding, so a caller that
// persists tokens is told as it happens instead of having to remember to ask.
func TestNewSessionTokenRejectedCallback(t *testing.T) {
	fake, url := newAuthFake(t)
	fake.setRejectToken()

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	var rejected []error

	client, err := kuma.New(
		ctx,
		url,
		"admin",
		"admin1",
		kuma.WithSessionToken("stale-token"),
		kuma.WithSessionTokenRejectedCallback(func(err error) { rejected = append(rejected, err) }),
		kuma.WithConnectTimeout(5*time.Second),
	)

	require.NoError(t, err)
	require.NotNil(t, client)

	t.Cleanup(func() { _ = client.Disconnect() })

	require.Len(t, rejected, 1, "the callback reports the one token that was refused")
	require.ErrorIs(t, rejected[0], kuma.ErrInvalidSessionToken)
	require.True(t, client.SessionTokenRejected())
}

// TestNewSessionTokenAcceptedSkipsCallback covers the other half: a client
// whose token the server took never calls the callback, so a caller can treat
// it as the signal to rewrite what it stored.
func TestNewSessionTokenAcceptedSkipsCallback(t *testing.T) {
	_, url := newAuthFake(t)

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	called := false

	client, err := kuma.New(
		ctx,
		url,
		"admin",
		"admin1",
		kuma.WithSessionToken(fakePresetToken),
		kuma.WithSessionTokenRejectedCallback(func(error) { called = true }),
		kuma.WithConnectTimeout(5*time.Second),
	)

	require.NoError(t, err)

	t.Cleanup(func() { _ = client.Disconnect() })

	require.False(t, called)
	require.False(t, client.SessionTokenRejected())
}

// TestSessionTokenFallbackError covers the error type on its own: both halves
// match through errors.Is and errors.As, also once wrapped, and the message
// names the token rejection first.
func TestSessionTokenFallbackError(t *testing.T) {
	passwordErr := &kuma.RateLimitedError{RetryAfter: time.Second}

	var err error = &kuma.SessionTokenFallbackError{
		TokenErr:    kuma.ErrInvalidSessionToken,
		PasswordErr: passwordErr,
	}

	err = fmt.Errorf("login: %w", err)

	require.ErrorIs(t, err, kuma.ErrInvalidSessionToken)
	require.ErrorIs(t, err, kuma.ErrRateLimited)

	var rateLimited *kuma.RateLimitedError
	require.ErrorAs(t, err, &rateLimited)
	require.Equal(t, time.Second, rateLimited.RetryAfter)

	var fallbackErr *kuma.SessionTokenFallbackError
	require.ErrorAs(t, err, &fallbackErr)
	require.Same(t, passwordErr, fallbackErr.PasswordErr)

	require.Equal(t,
		"login: session token rejected, and the password login that followed: "+passwordErr.Error(),
		err.Error(),
	)
}

// TestSignOut covers SignOut against a 2.x server: the logout command, which
// the server acks with no arguments and which leaves the session token valid,
// and the refusal of its rate limiter.
func TestSignOut(t *testing.T) {
	t.Run("the logout command keeps the token valid", func(t *testing.T) {
		fake, url := newAuthFake(t)

		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()

		client, err := kuma.New(ctx, url, "admin", "admin1", kuma.WithConnectTimeout(5*time.Second))
		require.NoError(t, err)

		t.Cleanup(func() { _ = client.Disconnect() })

		token := client.SessionToken()
		require.NotEmpty(t, token)

		err = client.SignOut(ctx)
		require.NoError(t, err)

		require.Equal(t, 1, fake.signOutCount())
		require.Equal(t, token, client.SessionToken(), "a 2.x token outlives the logout")
		require.Error(t, client.Resync(ctx), "the client is disconnected")
		require.Error(t, client.SignOut(ctx), "the client is disconnected")
		require.NoError(t, client.Disconnect())

		again, err := kuma.New(
			ctx,
			url,
			"",
			"",
			kuma.WithSessionToken(token),
			kuma.WithConnectTimeout(5*time.Second),
		)
		require.NoError(t, err)

		t.Cleanup(func() { _ = again.Disconnect() })
	})

	t.Run("a rate limited logout leaves the client connected", func(t *testing.T) {
		fake, url := newAuthFake(t)
		fake.setLogoutRateLimited(true)

		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()

		client, err := kuma.New(ctx, url, "admin", "admin1", kuma.WithConnectTimeout(5*time.Second))
		require.NoError(t, err)

		t.Cleanup(func() { _ = client.Disconnect() })

		err = client.SignOut(ctx)
		require.ErrorIs(t, err, kuma.ErrRateLimited)
		require.Equal(t, 0, fake.signOutCount())

		require.NoError(t, client.Resync(ctx), "the client is still logged in")

		fake.setLogoutRateLimited(false)

		require.NoError(t, client.SignOut(ctx), "the sign out can be retried")
		require.Equal(t, 1, fake.signOutCount())
	})

	t.Run("a lost connection only disconnects", func(t *testing.T) {
		fake, url := newAuthFake(t)
		client := newLostClient(t, url, "admin", "admin1")

		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()

		fake.forgetSessions()
		requireConnectionLost(ctx, t, client)

		require.NoError(t, client.SignOut(ctx), "a lost connection has nothing left to end")
		require.Equal(t, 0, fake.signOutCount())
		require.NotEmpty(t, client.SessionToken(), "a 2.x token outlives the sign out")
		require.Error(t, client.Resync(ctx), "the client is disconnected")
	})

	t.Run("a client the server logged in by itself only disconnects", func(t *testing.T) {
		fake, url := newAuthFake(t)
		fake.setAutoLogin()

		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()

		client, err := kuma.New(ctx, url, "", "", kuma.WithConnectTimeout(5*time.Second))
		require.NoError(t, err)

		t.Cleanup(func() { _ = client.Disconnect() })

		require.NoError(t, client.SignOut(ctx))
		require.Equal(t, 0, fake.signOutCount())
		require.Error(t, client.SignOut(ctx), "the client is disconnected")
	})
}
