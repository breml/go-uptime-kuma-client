package monitor

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strconv"
	"time"
)

// HeartbeatStatus is the outcome of a check, with the numbers the server uses.
type HeartbeatStatus int

const (
	// HeartbeatDown is a failed check.
	HeartbeatDown HeartbeatStatus = 0
	// HeartbeatUp is a successful check.
	HeartbeatUp HeartbeatStatus = 1
	// HeartbeatPending is a failed check the monitor still retries.
	HeartbeatPending HeartbeatStatus = 2
	// HeartbeatMaintenance is a check skipped for a maintenance window.
	HeartbeatMaintenance HeartbeatStatus = 3
)

// String returns the name of the status.
func (s HeartbeatStatus) String() string {
	switch s {
	case HeartbeatDown:
		return "down"

	case HeartbeatUp:
		return "up"

	case HeartbeatPending:
		return "pending"

	case HeartbeatMaintenance:
		return "maintenance"

	default:
		return "unknown(" + strconv.Itoa(int(s)) + ")"
	}
}

// Heartbeat is the stored result of one check of a monitor.
//
// Uptime Kuma answers with two shapes that differ in the key of the monitor ID,
// monitor_id in the raw heartbeat table rows and monitorID in the serialized
// heartbeat; both decode into this type.
type Heartbeat struct {
	MonitorID int64
	Status    HeartbeatStatus
	// Time is when the check ran, in UTC.
	Time time.Time
	Msg  string
	// Ping is the response time, nil when the check measured none. The server
	// counts it in milliseconds, possibly with a fraction.
	Ping *time.Duration
	// Important marks an event in the web interface: the first heartbeat of
	// the monitor, and a change between up, down and maintenance or from
	// pending to down. A change between up and pending, or between pending and
	// maintenance, is not one. ClearEvents clears the flag.
	Important bool
	// Duration is, for a push monitor, the time since its previous heartbeat in
	// whole seconds; a missed push without a previous heartbeat records the
	// interval instead. Zero otherwise.
	Duration time.Duration
	Retries  int
}

// heartbeatTimeLayouts are the forms a heartbeat time is decoded from: the UTC
// datetime without a zone the server sends, and RFC 3339 as MarshalJSON writes
// it. A fractional second is accepted by both.
//
//nolint:gochecknoglobals // fixed table.
var heartbeatTimeLayouts = []string{
	time.DateTime,
	time.RFC3339Nano,
}

type heartbeatJSON struct {
	MonitorID    *int64           `json:"monitorID"`
	MonitorIDRaw *int64           `json:"monitor_id"`
	Status       *HeartbeatStatus `json:"status"`
	Time         string           `json:"time"`
	Msg          *string          `json:"msg"`
	Ping         *float64         `json:"ping"`
	Important    json.RawMessage  `json:"important"`
	Duration     *float64         `json:"duration"`
	Retries      *int             `json:"retries"`
}

// UnmarshalJSON decodes a heartbeat in either shape the server sends. The
// monitor ID, status and time are required, since a heartbeat without them is
// not one the server sends.
func (h *Heartbeat) UnmarshalJSON(data []byte) error {
	var raw heartbeatJSON

	err := json.Unmarshal(data, &raw)
	if err != nil {
		return fmt.Errorf("unmarshal heartbeat: %w", err)
	}

	if raw.Status == nil {
		return errors.New("unmarshal heartbeat: missing status")
	}

	beat := Heartbeat{
		Status: *raw.Status,
	}

	if raw.Ping != nil {
		ping, err := heartbeatDuration("ping", *raw.Ping, time.Millisecond)
		if err != nil {
			return err
		}

		beat.Ping = &ping
	}

	switch {
	case raw.MonitorID != nil:
		beat.MonitorID = *raw.MonitorID

	case raw.MonitorIDRaw != nil:
		beat.MonitorID = *raw.MonitorIDRaw

	default:
		return errors.New("unmarshal heartbeat: missing monitor ID")
	}

	beat.Time, err = parseHeartbeatTime(raw.Time)
	if err != nil {
		return err
	}

	if raw.Msg != nil {
		beat.Msg = *raw.Msg
	}

	beat.Important, err = parseHeartbeatBool(raw.Important)
	if err != nil {
		return err
	}

	if raw.Duration != nil {
		beat.Duration, err = heartbeatDuration("duration", *raw.Duration, time.Second)
		if err != nil {
			return err
		}
	}

	if raw.Retries != nil {
		beat.Retries = *raw.Retries
	}

	*h = beat

	return nil
}

// MarshalJSON encodes the heartbeat with the keys of the serialized shape of
// the server, so that it decodes again with UnmarshalJSON.
func (h Heartbeat) MarshalJSON() ([]byte, error) {
	var ping *float64

	if h.Ping != nil {
		ping = new(float64(*h.Ping) / float64(time.Millisecond))
	}

	data, err := json.Marshal(map[string]any{
		"monitorID": h.MonitorID,
		"status":    h.Status,
		"time":      h.Time.UTC().Format(time.RFC3339Nano),
		"msg":       h.Msg,
		"ping":      ping,
		"important": h.Important,
		"duration":  h.Duration.Seconds(),
		"retries":   h.Retries,
	})
	if err != nil {
		return nil, fmt.Errorf("marshal heartbeat: %w", err)
	}

	return data, nil
}

// heartbeatDuration converts value counted in unit, failing for one a
// time.Duration cannot hold rather than overflowing.
func heartbeatDuration(field string, value float64, unit time.Duration) (time.Duration, error) {
	scaled := math.Round(value * float64(unit))
	if scaled >= math.MaxInt64 || scaled < math.MinInt64 {
		return 0, fmt.Errorf("unmarshal heartbeat: %s %v out of range", field, value)
	}

	return time.Duration(scaled), nil
}

func parseHeartbeatTime(value string) (time.Time, error) {
	if value == "" {
		return time.Time{}, errors.New("unmarshal heartbeat: missing time")
	}

	for _, layout := range heartbeatTimeLayouts {
		parsed, err := time.ParseInLocation(layout, value, time.UTC)
		if err == nil {
			return parsed.UTC(), nil
		}
	}

	return time.Time{}, fmt.Errorf("unmarshal heartbeat: unsupported time %q", value)
}

// parseHeartbeatBool reads a flag the database returns as 0/1 or, depending on
// the driver, as a boolean.
func parseHeartbeatBool(value json.RawMessage) (bool, error) {
	switch string(bytes.TrimSpace(value)) {
	case "", "null", "false", "0", `"0"`:
		return false, nil

	case "true", "1", `"1"`:
		return true, nil

	default:
		return false, fmt.Errorf("unmarshal heartbeat: unsupported important %s", value)
	}
}
