package kuma

import (
	"context"
	"encoding/json"
	"fmt"
)

// SignOut ends the session on the server and disconnects, after which the
// client is as Disconnect leaves it: no command or resync works on it any more.
//
// Against an Uptime Kuma 3.x server, see AuthSchemeHTTP, the session is
// revoked, so a token read from SessionToken before the call no longer
// authenticates anything, and SessionToken returns the empty string afterwards.
// This is how a persisted 3.x token is retired; it would otherwise stay valid
// until it expires. The server does not end the connections the session
// authenticated, which is why SignOut closes the client's own.
//
// Against a 2.x server, see AuthSchemeSocket, the server only unauthenticates
// the connection: the session token stays valid and SessionToken keeps
// returning it, because the server keeps no state for it, see WithSessionToken
// for what retires a 2.x token. The server rate limits the command together
// with the password logins, which fails it with ErrRateLimited. A connection
// that is already lost is no longer authenticated, so there SignOut only
// disconnects.
//
// A client without a session token has no session to end: one the server
// logged in by itself (authentication disabled), one created without
// credentials, and one authenticated by WithAPIKey. SignOut only disconnects
// such a client.
//
// A sign out the server refused leaves the client connected and authenticated,
// so the call can be retried. One whose answer never came (the context ended,
// the connection was lost) leaves the client connected too, but the server may
// have ended the session already: a 3.x token may then be revoked although
// SessionToken still returns it, and a 2.x connection may be unauthenticated
// until a Resync. Retrying the call is safe in either case. Once the session
// ended, SignOut always disconnects; an error from closing the connection then
// says so, and the client is closed.
//
// Disconnect, in contrast, never ends the session: a caller that persisted the
// token for the next run keeps it alive that way.
func (c *Client) SignOut(ctx context.Context) error {
	if c.isClosed() {
		return fmt.Errorf("sign out: %w", errClientClosed)
	}

	ctx, cancel := c.operationContext(ctx, "signOut")
	defer cancel()

	// Held until the client is disconnected, so that a resync can neither
	// reconnect with a session being revoked underneath it nor install a new
	// connection before Disconnect closed the client, see lockConn.
	release, err := c.lockConn(ctx)
	if err != nil {
		return fmt.Errorf("sign out: %w", err)
	}

	defer release()

	if c.SessionToken() != "" {
		err = c.endSession(ctx)
		if err != nil {
			return fmt.Errorf("sign out: %w", err)
		}
	}

	err = c.Disconnect()
	if err != nil {
		return fmt.Errorf("sign out: session ended, but closing the connection failed: %w", err)
	}

	return nil
}

// endSession ends the session the client holds a token for, see
// Client.SignOut. The caller holds the shared side of the connection lock.
//
// A 3.x server revokes the session cookie, which the client then drops along
// with the token. A 2.x server has a logout command, which unauthenticates the
// connection and acks with no arguments; a refusal by the rate limiter is the
// only answer that carries any. A lost 2.x connection has nothing left to end.
func (c *Client) endSession(ctx context.Context) error {
	if c.scheme == AuthSchemeHTTP {
		err := c.auth.signOut(ctx)
		if err != nil {
			return err
		}

		c.auth.clearSessionCookie()
		c.setSessionToken("")

		return nil
	}

	conn := c.currentConn()
	if conn.isLost() {
		return nil
	}

	arguments, err := emitRawAckOn(ctx, conn, "logout")
	if err != nil {
		return err
	}

	if len(arguments) == 0 {
		return nil
	}

	raw, ok := arguments[0].(json.RawMessage)
	if !ok {
		return fmt.Errorf("logout: unexpected ack argument of type %T", arguments[0])
	}

	var response ackResponse

	err = json.Unmarshal(raw, &response)
	if err != nil {
		return fmt.Errorf("logout: parse ack: %w", err)
	}

	if response.OK {
		return nil
	}

	return loginError("logout", response)
}
