package monitor

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"time"
)

// HeartbeatStatus is the outcome of a check.
type HeartbeatStatus int

const (
	// HeartbeatDown is a failed check.
	HeartbeatDown HeartbeatStatus = iota
	// HeartbeatUp is a successful check.
	HeartbeatUp
	// HeartbeatPending is a failed check the monitor still retries.
	HeartbeatPending
	// HeartbeatMaintenance is a check skipped for a maintenance window.
	HeartbeatMaintenance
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
// Uptime Kuma answers with two shapes, the raw heartbeat table rows
// (monitor_id, important as 0/1) and the serialized heartbeat (monitorID);
// both decode into this type.
type Heartbeat struct {
	MonitorID int64
	Status    HeartbeatStatus
	// Time is when the check ran, in UTC.
	Time time.Time
	Msg  string
	// Ping is the response time in milliseconds, nil when the check measured
	// none.
	Ping *float64
	// Important marks a change of status, an event in the web interface.
	Important bool
	// Duration is the time since the previous heartbeat of the monitor, in
	// whole seconds.
	Duration time.Duration
	Retries  int
}

// heartbeatTimeLayouts are the forms the server sends a heartbeat time in: the
// UTC datetime without a zone that SQLite stores, and ISO 8601 for a database
// driver that returns a date. A fractional second is accepted by both.
//
//nolint:gochecknoglobals // fixed table.
var heartbeatTimeLayouts = []string{
	time.DateTime,
	time.RFC3339Nano,
}

type heartbeatJSON struct {
	MonitorID    *int64          `json:"monitorID"`
	MonitorIDRaw *int64          `json:"monitor_id"`
	Status       HeartbeatStatus `json:"status"`
	Time         string          `json:"time"`
	Msg          *string         `json:"msg"`
	Ping         *float64        `json:"ping"`
	Important    json.RawMessage `json:"important"`
	Duration     *float64        `json:"duration"`
	Retries      *int            `json:"retries"`
}

// UnmarshalJSON decodes a heartbeat in either shape the server sends.
func (h *Heartbeat) UnmarshalJSON(data []byte) error {
	var raw heartbeatJSON

	err := json.Unmarshal(data, &raw)
	if err != nil {
		return fmt.Errorf("unmarshal heartbeat: %w", err)
	}

	beat := Heartbeat{
		Status: raw.Status,
		Ping:   raw.Ping,
	}

	switch {
	case raw.MonitorID != nil:
		beat.MonitorID = *raw.MonitorID

	case raw.MonitorIDRaw != nil:
		beat.MonitorID = *raw.MonitorIDRaw

	default:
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
		beat.Duration = time.Duration(math.Round(*raw.Duration * float64(time.Second)))
	}

	if raw.Retries != nil {
		beat.Retries = *raw.Retries
	}

	*h = beat

	return nil
}

// MarshalJSON encodes the heartbeat in the serialized shape of the server, so
// that it decodes again with UnmarshalJSON.
func (h Heartbeat) MarshalJSON() ([]byte, error) {
	data, err := json.Marshal(map[string]any{
		"monitorID": h.MonitorID,
		"status":    h.Status,
		"time":      h.Time.UTC().Format(time.RFC3339Nano),
		"msg":       h.Msg,
		"ping":      h.Ping,
		"important": h.Important,
		"duration":  h.Duration.Seconds(),
		"retries":   h.Retries,
	})
	if err != nil {
		return nil, fmt.Errorf("marshal heartbeat: %w", err)
	}

	return data, nil
}

func parseHeartbeatTime(value string) (time.Time, error) {
	if value == "" {
		return time.Time{}, nil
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
