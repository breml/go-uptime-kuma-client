package kuma

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/breml/go-uptime-kuma-client/monitor"
)

var (
	// ErrInvalidPeriod is returned by GetMonitorBeats for a period that is not
	// positive.
	ErrInvalidPeriod = errors.New("period must be positive")

	// ErrInvalidPage is returned by GetImportantHeartbeats for a negative
	// offset or a count that is not positive.
	ErrInvalidPage = errors.New("offset must not be negative and count must be positive")
)

// GetMonitorBeats returns the heartbeats of the monitor from the last period,
// oldest first. The server counts the period in hours, which SQLite takes with
// a fraction and MariaDB rounds, so period is sent rounded up to whole hours
// for both to read it the same. A monitor that does not exist has no
// heartbeats: the result is empty, not an error.
//
// The server answers with all heartbeats of the period in one message, and the
// client accepts at most 32 MiB in one. A heartbeat is a few hundred bytes,
// more with a stored response body. A longer period of a monitor with a short
// interval can exceed it: over WebSocket the connection is then lost, and every
// command on it fails with ErrConnectionLost until Resync; over long polling
// the answer, and whatever else came with it, is dropped and the call runs
// into its timeout.
func (c *Client) GetMonitorBeats(
	ctx context.Context,
	monitorID int64,
	period time.Duration,
) ([]monitor.Heartbeat, error) {
	if period <= 0 {
		return nil, fmt.Errorf("get monitor beats: %w: %s", ErrInvalidPeriod, period)
	}

	var response struct {
		Data *[]monitor.Heartbeat `json:"data"`
	}

	err := c.syncEmitDecoded(ctx, "getMonitorBeats", &response, monitorID, periodHours(period))
	if err != nil {
		return nil, fmt.Errorf("get monitor beats: %w", err)
	}

	if response.Data == nil {
		return nil, fmt.Errorf("get monitor beats: %w", errAckWithout("getMonitorBeats", "data"))
	}

	return *response.Data, nil
}

func periodHours(period time.Duration) int64 {
	hours := int64(period / time.Hour)
	if period%time.Hour != 0 {
		hours++
	}

	return hours
}

// GetImportantHeartbeatCount returns the number of important heartbeats of the
// monitor, the ones Uptime Kuma lists as events, see monitor.Heartbeat. A nil
// monitorID counts those of all monitors.
func (c *Client) GetImportantHeartbeatCount(ctx context.Context, monitorID *int64) (int, error) {
	var response struct {
		Count *int `json:"count"`
	}

	err := c.syncEmitDecoded(ctx, "monitorImportantHeartbeatListCount", &response, optionalID(monitorID))
	if err != nil {
		return 0, fmt.Errorf("get important heartbeat count: %w", err)
	}

	if response.Count == nil {
		return 0, fmt.Errorf(
			"get important heartbeat count: %w",
			errAckWithout("monitorImportantHeartbeatListCount", "count"),
		)
	}

	return *response.Count, nil
}

// GetImportantHeartbeats returns a page of the important heartbeats of the
// monitor, the ones Uptime Kuma lists as events, newest first: count
// heartbeats, skipping the first offset. A nil monitorID pages through those of
// all monitors, see GetImportantHeartbeatCount for the total. Keep count small
// enough that the page stays below the size of a message the client accepts,
// see GetMonitorBeats.
func (c *Client) GetImportantHeartbeats(
	ctx context.Context,
	monitorID *int64,
	offset int,
	count int,
) ([]monitor.Heartbeat, error) {
	if offset < 0 || count <= 0 {
		return nil, fmt.Errorf("get important heartbeats: %w: offset %d, count %d", ErrInvalidPage, offset, count)
	}

	var response struct {
		Data *[]monitor.Heartbeat `json:"data"`
	}

	err := c.syncEmitDecoded(
		ctx,
		"monitorImportantHeartbeatListPaged",
		&response,
		optionalID(monitorID),
		offset,
		count,
	)
	if err != nil {
		return nil, fmt.Errorf("get important heartbeats: %w", err)
	}

	if response.Data == nil {
		return nil, fmt.Errorf(
			"get important heartbeats: %w",
			errAckWithout("monitorImportantHeartbeatListPaged", "data"),
		)
	}

	return *response.Data, nil
}

// ClearEvents clears the events of the monitor: its heartbeats remain, but
// none of them is important any more and their messages are emptied.
func (c *Client) ClearEvents(ctx context.Context, monitorID int64) error {
	_, err := c.syncEmit(ctx, "clearEvents", monitorID)
	if err != nil {
		return fmt.Errorf("clear events: %w", err)
	}

	return nil
}

// ClearHeartbeats deletes all heartbeats of the monitor together with its
// uptime statistics. An active monitor is restarted and, unless it is a push
// monitor, records a new heartbeat shortly after. The server deletes before it
// restarts the monitor, so an error does not mean the heartbeats are intact.
func (c *Client) ClearHeartbeats(ctx context.Context, monitorID int64) error {
	_, err := c.syncEmit(ctx, "clearHeartbeats", monitorID)
	if err != nil {
		return fmt.Errorf("clear heartbeats: %w", err)
	}

	return nil
}

// ClearStatistics deletes the heartbeats and uptime statistics of every
// monitor and restarts all active monitors. The server answers once every
// monitor is restarted, so the operation timeout does not apply, see
// WithOperationTimeout; and it deletes first, so an error does not mean the
// heartbeats are intact.
func (c *Client) ClearStatistics(ctx context.Context) error {
	_, err := c.syncEmit(ctx, "clearStatistics")
	if err != nil {
		return fmt.Errorf("clear statistics: %w", err)
	}

	return nil
}

func errAckWithout(command string, key string) error {
	return fmt.Errorf("%s: ack without %s", command, key)
}

// optionalID is the argument for a command that reads a null ID as all.
func optionalID(id *int64) any {
	if id == nil {
		return nil
	}

	return *id
}

// syncEmitDecoded is syncEmit for a command whose ack does not fit
// ackResponse, such as one with a list as data: it fails on an ack that does
// not report ok and otherwise decodes the ack into response.
func (c *Client) syncEmitDecoded(ctx context.Context, command string, response any, args ...any) error {
	ctx, cancel := c.operationContext(ctx, command)
	defer cancel()

	// Held until the ack is in, see lockConn.
	release, err := c.lockConn(ctx)
	if err != nil {
		return fmt.Errorf("%s: %w", command, err)
	}

	defer release()

	arguments, err := emitRawAckOn(ctx, c.currentConn(), command, args...)
	if err != nil {
		return err
	}

	if len(arguments) == 0 {
		return fmt.Errorf("%s: ack without arguments", command)
	}

	raw, ok := arguments[0].(json.RawMessage)
	if !ok {
		return fmt.Errorf("%s: unexpected ack argument of type %T", command, arguments[0])
	}

	var status struct {
		OK  bool   `json:"ok"`
		Msg string `json:"msg"`
	}

	err = json.Unmarshal(raw, &status)
	if err != nil {
		return fmt.Errorf("%s: parse ack: %w", command, err)
	}

	if !status.OK {
		if status.Msg == "" {
			return fmt.Errorf("%s: ack without ok and message: %s", command, truncateAck(raw))
		}

		return fmt.Errorf("%s: %s", command, status.Msg)
	}

	err = json.Unmarshal(raw, response)
	if err != nil {
		return fmt.Errorf("%s: parse ack: %w", command, err)
	}

	return nil
}

const maxAckInError = 200

func truncateAck(raw json.RawMessage) string {
	if len(raw) <= maxAckInError {
		return string(raw)
	}

	return string(raw[:maxAckInError]) + "..."
}
