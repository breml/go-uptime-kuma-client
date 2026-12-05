package monitor_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/breml/go-uptime-kuma-client/monitor"
)

func TestHeartbeatStatusString(t *testing.T) {
	t.Parallel()

	require.Equal(t, "down", monitor.HeartbeatDown.String())
	require.Equal(t, "up", monitor.HeartbeatUp.String())
	require.Equal(t, "pending", monitor.HeartbeatPending.String())
	require.Equal(t, "maintenance", monitor.HeartbeatMaintenance.String())
	require.Equal(t, "unknown(9)", monitor.HeartbeatStatus(9).String())
}

func TestHeartbeatUnmarshal(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		data string
		want monitor.Heartbeat
	}{
		{
			name: "raw row",
			data: `{"id":1,"monitor_id":3,"status":1,"msg":"OK","time":"2026-12-05 10:00:00.123",` +
				`"ping":12,"important":1,"duration":20,"down_count":0,"end_time":null,"retries":0,"response":null}`,
			want: monitor.Heartbeat{
				MonitorID: 3,
				Status:    monitor.HeartbeatUp,
				Time:      time.Date(2026, 12, 5, 10, 0, 0, 123000000, time.UTC),
				Msg:       "OK",
				Ping:      new(12 * time.Millisecond),
				Important: true,
				Duration:  20 * time.Second,
			},
		},
		{
			name: "serialized",
			data: `{"monitorID":3,"status":0,"time":"2026-12-05 10:00:00","msg":"down","ping":null,` +
				`"important":0,"duration":0,"retries":4,"response":null}`,
			want: monitor.Heartbeat{
				MonitorID: 3,
				Status:    monitor.HeartbeatDown,
				Time:      time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC),
				Msg:       "down",
				Retries:   4,
			},
		},
		{
			name: "ISO 8601 time and boolean important",
			data: `{"monitorID":3,"status":2,"time":"2026-12-05T11:00:00.250+01:00","important":true}`,
			want: monitor.Heartbeat{
				MonitorID: 3,
				Status:    monitor.HeartbeatPending,
				Time:      time.Date(2026, 12, 5, 10, 0, 0, 250000000, time.UTC),
				Important: true,
			},
		},
		{
			name: "null fields",
			data: `{"monitorID":3,"status":3,"time":"2026-12-05 10:00:00","msg":null,"important":null,` +
				`"duration":null,"retries":null}`,
			want: monitor.Heartbeat{
				MonitorID: 3,
				Status:    monitor.HeartbeatMaintenance,
				Time:      time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC),
			},
		},
		{
			name: "both monitor ID keys",
			data: `{"monitorID":3,"monitor_id":4,"status":1,"time":"2026-12-05 10:00:00"}`,
			want: monitor.Heartbeat{
				MonitorID: 3,
				Status:    monitor.HeartbeatUp,
				Time:      time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC),
			},
		},
		{
			name: "null monitorID falls back to monitor_id",
			data: `{"monitorID":null,"monitor_id":4,"status":1,"time":"2026-12-05 10:00:00"}`,
			want: monitor.Heartbeat{
				MonitorID: 4,
				Status:    monitor.HeartbeatUp,
				Time:      time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC),
			},
		},
		{
			name: "negative ping",
			data: `{"monitorID":3,"status":1,"time":"2026-12-05 10:00:00","ping":-5}`,
			want: monitor.Heartbeat{
				MonitorID: 3,
				Status:    monitor.HeartbeatUp,
				Time:      time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC),
				Ping:      new(-5 * time.Millisecond),
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			var beat monitor.Heartbeat

			err := json.Unmarshal([]byte(tc.data), &beat)
			require.NoError(t, err)
			require.Equal(t, tc.want, beat)
			require.Equal(t, time.UTC, beat.Time.Location())
		})
	}
}

func TestHeartbeatUnmarshalImportant(t *testing.T) {
	t.Parallel()

	tests := []struct {
		value string
		want  bool
	}{
		{"1", true},
		{"true", true},
		{`"1"`, true},
		{"0", false},
		{"false", false},
		{`"0"`, false},
		{"null", false},
	}

	for _, tc := range tests {
		t.Run(tc.value, func(t *testing.T) {
			t.Parallel()

			var beat monitor.Heartbeat

			err := json.Unmarshal(
				[]byte(`{"monitorID":3,"status":1,"time":"2026-12-05 10:00:00","important":`+tc.value+`}`),
				&beat,
			)
			require.NoError(t, err)
			require.Equal(t, tc.want, beat.Important)
		})
	}
}

func TestHeartbeatUnmarshalErrors(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		data string
		want string
	}{
		{"time", `{"monitorID":3,"status":1,"time":"yesterday"}`, `unsupported time "yesterday"`},
		{
			"important",
			`{"monitorID":3,"status":1,"time":"2026-12-05 10:00:00","important":2}`,
			"unsupported important 2",
		},
		{"missing status", `{"monitorID":3,"time":"2026-12-05 10:00:00"}`, "missing status"},
		{"null status", `{"monitorID":3,"status":null,"time":"2026-12-05 10:00:00"}`, "missing status"},
		{"missing monitor ID", `{"status":1,"time":"2026-12-05 10:00:00"}`, "missing monitor ID"},
		{"missing time", `{"monitorID":3,"status":1}`, "missing time"},
		{"null time", `{"monitor_id":3,"status":1,"time":null}`, "missing time"},
		{
			"important as string",
			`{"monitorID":3,"status":1,"time":"2026-12-05 10:00:00","important":"true"}`,
			`unsupported important "true"`,
		},
		{"status as string", `{"monitorID":3,"status":"1","time":"2026-12-05 10:00:00"}`, "unmarshal heartbeat: json"},
		{
			"ping as string",
			`{"monitorID":3,"status":1,"time":"2026-12-05 10:00:00","ping":"12.5"}`,
			"unmarshal heartbeat: json",
		},
		{
			"monitor ID as string",
			`{"monitorID":"3","status":1,"time":"2026-12-05 10:00:00"}`,
			"unmarshal heartbeat: json",
		},
		{
			"ping out of range",
			`{"monitorID":3,"status":1,"time":"2026-12-05 10:00:00","ping":1e13}`,
			"ping 1e+13 out of range",
		},
		{
			"negative ping out of range",
			`{"monitorID":3,"status":1,"time":"2026-12-05 10:00:00","ping":-1e13}`,
			"ping -1e+13 out of range",
		},
		{
			"duration out of range",
			`{"monitorID":3,"status":1,"time":"2026-12-05 10:00:00","duration":1e10}`,
			"duration 1e+10 out of range",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			var beat monitor.Heartbeat

			err := json.Unmarshal([]byte(tc.data), &beat)
			require.ErrorContains(t, err, tc.want)
		})
	}
}

func TestHeartbeatMarshalRoundTrip(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		beat monitor.Heartbeat
	}{
		{
			name: "populated",
			beat: monitor.Heartbeat{
				MonitorID: 3,
				Status:    monitor.HeartbeatUp,
				Time:      time.Date(2026, 12, 5, 10, 0, 0, 123000000, time.UTC),
				Msg:       "OK",
				Ping:      new(1250 * time.Microsecond),
				Important: true,
				Duration:  20 * time.Second,
				Retries:   1,
			},
		},
		{
			name: "no ping",
			beat: monitor.Heartbeat{
				MonitorID: 3,
				Status:    monitor.HeartbeatDown,
				Time:      time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC),
			},
		},
		{
			name: "zero ping",
			beat: monitor.Heartbeat{
				MonitorID: 3,
				Status:    monitor.HeartbeatUp,
				Time:      time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC),
				Ping:      new(time.Duration(0)),
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			data, err := json.Marshal(tc.beat)
			require.NoError(t, err)

			var decoded monitor.Heartbeat

			err = json.Unmarshal(data, &decoded)
			require.NoError(t, err)
			require.Equal(t, tc.beat, decoded)
		})
	}
}

func TestHeartbeatMarshalConvertsTimeToUTC(t *testing.T) {
	t.Parallel()

	beat := monitor.Heartbeat{
		MonitorID: 3,
		Status:    monitor.HeartbeatUp,
		Time:      time.Date(2026, 12, 5, 11, 0, 0, 0, time.FixedZone("CET", 3600)),
	}

	data, err := json.Marshal(beat)
	require.NoError(t, err)

	var decoded monitor.Heartbeat

	err = json.Unmarshal(data, &decoded)
	require.NoError(t, err)
	require.True(t, beat.Time.Equal(decoded.Time))
	require.Equal(t, time.UTC, decoded.Time.Location())
}
