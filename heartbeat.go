package kuma

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/breml/go-uptime-kuma-client/monitor"
)

// ErrInvalidPeriod is returned by GetMonitorBeats for a period that is not
// positive.
var ErrInvalidPeriod = errors.New("period must be positive")

// GetMonitorBeats returns the heartbeats of the monitor from the last period,
// oldest first. The server only accepts whole hours, so period is rounded up to
// the next hour. A monitor that does not exist has no heartbeats.
func (c *Client) GetMonitorBeats(
	ctx context.Context,
	monitorID int64,
	period time.Duration,
) ([]monitor.Heartbeat, error) {
	if period <= 0 {
		return nil, fmt.Errorf("get monitor beats: %w: %s", ErrInvalidPeriod, period)
	}

	var response struct {
		Data []monitor.Heartbeat `json:"data"`
	}

	err := c.syncEmitDecoded(ctx, "getMonitorBeats", &response, monitorID, periodHours(period))
	if err != nil {
		return nil, fmt.Errorf("get monitor beats: %w", err)
	}

	return response.Data, nil
}

// periodHours rounds period up to whole hours.
func periodHours(period time.Duration) int64 {
	hours := int64(period / time.Hour)
	if period%time.Hour != 0 {
		hours++
	}

	return hours
}

// GetImportantHeartbeatCount returns the number of important heartbeats, the
// status changes, of the monitor. A nil monitorID counts those of all
// monitors.
func (c *Client) GetImportantHeartbeatCount(ctx context.Context, monitorID *int64) (int, error) {
	var response struct {
		Count int `json:"count"`
	}

	err := c.syncEmitDecoded(ctx, "monitorImportantHeartbeatListCount", &response, optionalID(monitorID))
	if err != nil {
		return 0, fmt.Errorf("get important heartbeat count: %w", err)
	}

	return response.Count, nil
}

// GetImportantHeartbeats returns a page of the important heartbeats, the status
// changes, of the monitor, newest first: count heartbeats, skipping the first
// offset. A nil monitorID pages through those of all monitors, see
// GetImportantHeartbeatCount for the total.
func (c *Client) GetImportantHeartbeats(
	ctx context.Context,
	monitorID *int64,
	offset int,
	count int,
) ([]monitor.Heartbeat, error) {
	var response struct {
		Data []monitor.Heartbeat `json:"data"`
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

	return response.Data, nil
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
// uptime statistics. An active monitor is restarted, so it records a new
// heartbeat right away.
func (c *Client) ClearHeartbeats(ctx context.Context, monitorID int64) error {
	_, err := c.syncEmit(ctx, "clearHeartbeats", monitorID)
	if err != nil {
		return fmt.Errorf("clear heartbeats: %w", err)
	}

	return nil
}

// ClearStatistics deletes the heartbeats and uptime statistics of every
// monitor and restarts all active monitors.
func (c *Client) ClearStatistics(ctx context.Context) error {
	_, err := c.syncEmit(ctx, "clearStatistics")
	if err != nil {
		return fmt.Errorf("clear statistics: %w", err)
	}

	return nil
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
		return fmt.Errorf("%s: %s", command, status.Msg)
	}

	err = json.Unmarshal(raw, response)
	if err != nil {
		return fmt.Errorf("%s: parse ack: %w", command, err)
	}

	return nil
}
