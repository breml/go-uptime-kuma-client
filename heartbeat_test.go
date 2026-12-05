package kuma_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	kuma "github.com/breml/go-uptime-kuma-client"
	"github.com/breml/go-uptime-kuma-client/monitor"
)

func (s *fakeAckServer) setCommandAnswer(command string, ack string) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.commandAnswers == nil {
		s.commandAnswers = map[string]string{}
	}

	s.commandAnswers[command] = ack
}

func (s *fakeAckServer) receivedCommandFrames(command string) []string {
	s.mu.Lock()
	defer s.mu.Unlock()

	return slices.Clone(s.commandFrames[command])
}

// answerCommand answers a command a test configured with setCommandAnswer and
// records the frame it came in; an empty ack answers without arguments. It
// reports whether it answered.
func (s *fakeAckServer) answerCommand(session *fakeSession, ackID string, payload string) bool {
	var frame []json.RawMessage

	if json.Unmarshal([]byte(payload), &frame) != nil || len(frame) < 1 {
		return false
	}

	var command string

	if json.Unmarshal(frame[0], &command) != nil {
		return false
	}

	s.mu.Lock()
	ack, ok := s.commandAnswers[command]

	if ok {
		if s.commandFrames == nil {
			s.commandFrames = map[string][]string{}
		}

		s.commandFrames[command] = append(s.commandFrames[command], payload)
	}

	s.mu.Unlock()

	if !ok {
		return false
	}

	s.sendTo(session, fmt.Appendf(nil, `43%s[%s]`, ackID, ack))

	return true
}

func TestGetMonitorBeatsRawRows(t *testing.T) {
	t.Parallel()

	fake := &fakeAckServer{messages: make(chan []byte, 32)}
	kumaClient := newFakeAckClient(t, fake)

	fake.setCommandAnswer("getMonitorBeats", `{"ok":true,"data":[`+
		`{"id":1,"monitor_id":7,"status":1,"msg":"200 - OK","time":"2026-12-05 10:00:00.123",`+
		`"ping":12,"important":1,"duration":0,"down_count":0,"end_time":null,"retries":0,"response":null},`+
		`{"id":2,"monitor_id":7,"status":0,"msg":"timeout","time":"2026-12-05 10:01:00",`+
		`"ping":null,"important":0,"duration":60,"down_count":1,"end_time":null,"retries":2,"response":"abc"}]}`)

	beats, err := kumaClient.GetMonitorBeats(t.Context(), 7, 90*time.Minute)
	require.NoError(t, err)

	require.Equal(t, []monitor.Heartbeat{
		{
			MonitorID: 7,
			Status:    monitor.HeartbeatUp,
			Time:      time.Date(2026, 12, 5, 10, 0, 0, 123000000, time.UTC),
			Msg:       "200 - OK",
			Ping:      new(12 * time.Millisecond),
			Important: true,
		},
		{
			MonitorID: 7,
			Status:    monitor.HeartbeatDown,
			Time:      time.Date(2026, 12, 5, 10, 1, 0, 0, time.UTC),
			Msg:       "timeout",
			Duration:  time.Minute,
			Retries:   2,
		},
	}, beats)

	frames := fake.receivedCommandFrames("getMonitorBeats")
	require.Len(t, frames, 1)
	require.JSONEq(t, `["getMonitorBeats",7,2]`, frames[0], "90 minutes are sent as 2 hours")
}

func TestGetMonitorBeatsRejectsNonPositivePeriod(t *testing.T) {
	t.Parallel()

	fake := &fakeAckServer{messages: make(chan []byte, 32)}
	kumaClient := newFakeAckClient(t, fake)

	fake.setCommandAnswer("getMonitorBeats", `{"ok":true,"data":[]}`)

	for _, period := range []time.Duration{0, -time.Hour} {
		_, err := kumaClient.GetMonitorBeats(t.Context(), 7, period)
		require.ErrorIs(t, err, kuma.ErrInvalidPeriod)
	}

	require.Empty(t, fake.receivedCommandFrames("getMonitorBeats"), "nothing is sent for an invalid period")
}

func TestGetMonitorBeatsPeriodRounding(t *testing.T) {
	t.Parallel()

	fake := &fakeAckServer{messages: make(chan []byte, 32)}
	kumaClient := newFakeAckClient(t, fake)

	fake.setCommandAnswer("getMonitorBeats", `{"ok":true,"data":[]}`)

	tests := []struct {
		period time.Duration
		hours  int
	}{
		{period: time.Nanosecond, hours: 1},
		{period: time.Hour, hours: 1},
		{period: time.Hour + time.Second, hours: 2},
		{period: 24 * time.Hour, hours: 24},
	}

	for _, tc := range tests {
		beats, err := kumaClient.GetMonitorBeats(t.Context(), 7, tc.period)
		require.NoError(t, err)
		require.Empty(t, beats)
	}

	frames := fake.receivedCommandFrames("getMonitorBeats")
	require.Len(t, frames, len(tests))

	for i, tc := range tests {
		require.JSONEq(t, fmt.Sprintf(`["getMonitorBeats",7,%d]`, tc.hours), frames[i], "period %s", tc.period)
	}
}

func TestGetImportantHeartbeats(t *testing.T) {
	t.Parallel()

	fake := &fakeAckServer{messages: make(chan []byte, 32)}
	kumaClient := newFakeAckClient(t, fake)

	fake.setCommandAnswer("monitorImportantHeartbeatListCount", `{"ok":true,"count":3}`)
	fake.setCommandAnswer("monitorImportantHeartbeatListPaged", `{"ok":true,"data":[`+
		`{"monitorID":7,"status":3,"time":"2026-12-05 10:02:00.000","msg":"","ping":null,`+
		`"important":1,"duration":30,"retries":0,"response":null},`+
		`{"monitorID":8,"status":2,"time":"2026-12-05T10:01:00.500Z","msg":"retrying","ping":1.5,`+
		`"important":true,"duration":0,"retries":1}]}`)

	monitorID := int64(7)

	count, err := kumaClient.GetImportantHeartbeatCount(t.Context(), &monitorID)
	require.NoError(t, err)
	require.Equal(t, 3, count)

	_, err = kumaClient.GetImportantHeartbeatCount(t.Context(), nil)
	require.NoError(t, err)

	beats, err := kumaClient.GetImportantHeartbeats(t.Context(), nil, 10, 25)
	require.NoError(t, err)

	require.Equal(t, []monitor.Heartbeat{
		{
			MonitorID: 7,
			Status:    monitor.HeartbeatMaintenance,
			Time:      time.Date(2026, 12, 5, 10, 2, 0, 0, time.UTC),
			Important: true,
			Duration:  30 * time.Second,
		},
		{
			MonitorID: 8,
			Status:    monitor.HeartbeatPending,
			Time:      time.Date(2026, 12, 5, 10, 1, 0, 500000000, time.UTC),
			Msg:       "retrying",
			Ping:      new(1500 * time.Microsecond),
			Important: true,
			Retries:   1,
		},
	}, beats)

	_, err = kumaClient.GetImportantHeartbeats(t.Context(), &monitorID, 0, 5)
	require.NoError(t, err)

	countFrames := fake.receivedCommandFrames("monitorImportantHeartbeatListCount")
	require.Len(t, countFrames, 2)
	require.JSONEq(t, `["monitorImportantHeartbeatListCount",7]`, countFrames[0])
	require.JSONEq(t, `["monitorImportantHeartbeatListCount",null]`, countFrames[1], "nil means all monitors")

	pagedFrames := fake.receivedCommandFrames("monitorImportantHeartbeatListPaged")
	require.Len(t, pagedFrames, 2)
	require.JSONEq(t, `["monitorImportantHeartbeatListPaged",null,10,25]`, pagedFrames[0])
	require.JSONEq(t, `["monitorImportantHeartbeatListPaged",7,0,5]`, pagedFrames[1])
}

func TestClearHeartbeatCommands(t *testing.T) {
	t.Parallel()

	fake := &fakeAckServer{messages: make(chan []byte, 32)}
	kumaClient := newFakeAckClient(t, fake)

	for _, command := range []string{"clearEvents", "clearHeartbeats", "clearStatistics"} {
		fake.setCommandAnswer(command, `{"ok":true}`)
	}

	require.NoError(t, kumaClient.ClearEvents(t.Context(), 7))
	require.NoError(t, kumaClient.ClearHeartbeats(t.Context(), 8))
	require.NoError(t, kumaClient.ClearStatistics(t.Context()))

	require.Equal(t, []string{`["clearEvents",7]`}, fake.receivedCommandFrames("clearEvents"))
	require.Equal(t, []string{`["clearHeartbeats",8]`}, fake.receivedCommandFrames("clearHeartbeats"))
	require.Equal(t, []string{`["clearStatistics"]`}, fake.receivedCommandFrames("clearStatistics"))
}

func TestGetImportantHeartbeatsRejectsInvalidPage(t *testing.T) {
	t.Parallel()

	fake := &fakeAckServer{messages: make(chan []byte, 32)}
	kumaClient := newFakeAckClient(t, fake)

	fake.setCommandAnswer("monitorImportantHeartbeatListPaged", `{"ok":true,"data":[]}`)

	for _, page := range []struct{ offset, count int }{{-1, 10}, {0, 0}, {0, -1}} {
		_, err := kumaClient.GetImportantHeartbeats(t.Context(), nil, page.offset, page.count)
		require.ErrorIs(t, err, kuma.ErrInvalidPage, "offset %d, count %d", page.offset, page.count)
	}

	require.Empty(t, fake.receivedCommandFrames("monitorImportantHeartbeatListPaged"),
		"nothing is sent for an invalid page")
}

func TestHeartbeatReadsRejectAckWithoutResult(t *testing.T) {
	t.Parallel()

	fake := &fakeAckServer{messages: make(chan []byte, 32)}
	kumaClient := newFakeAckClient(t, fake)

	monitorID := int64(7)

	tests := []struct {
		command string
		key     string
		call    func(ctx context.Context) error
	}{
		{"getMonitorBeats", "data", func(ctx context.Context) error {
			_, err := kumaClient.GetMonitorBeats(ctx, monitorID, time.Hour)
			return err
		}},
		{"monitorImportantHeartbeatListCount", "count", func(ctx context.Context) error {
			_, err := kumaClient.GetImportantHeartbeatCount(ctx, &monitorID)
			return err
		}},
		{"monitorImportantHeartbeatListPaged", "data", func(ctx context.Context) error {
			_, err := kumaClient.GetImportantHeartbeats(ctx, &monitorID, 0, 10)
			return err
		}},
	}

	for _, tc := range tests {
		t.Run(tc.command, func(t *testing.T) {
			t.Parallel()

			for _, ack := range []string{`{"ok":true}`, `{"ok":true,"` + tc.key + `":null}`} {
				fake.setCommandAnswer(tc.command, ack)

				err := tc.call(t.Context())
				require.ErrorContains(t, err, tc.command+": ack without "+tc.key, "ack %s", ack)
			}
		})
	}
}

// TestHeartbeatReadOperationTimeout pins that the reads, which do not go
// through syncEmit, are bounded by the operation timeout as well.
func TestHeartbeatReadOperationTimeout(t *testing.T) {
	t.Parallel()

	const operationTimeout = 300 * time.Millisecond

	fake := &fakeAckServer{messages: make(chan []byte, 32)}
	server := httptest.NewServer(fake)

	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	t.Cleanup(func() {
		cancel()
		server.CloseClientConnections()
		server.Close()
	})

	kumaClient, err := kuma.New(
		ctx,
		server.URL,
		"admin", "admin1",
		kuma.WithConnectTimeout(10*time.Second),
		kuma.WithOperationTimeout(operationTimeout),
	)
	require.NoError(t, err)

	t.Cleanup(func() { _ = kumaClient.Disconnect() })

	fake.setAckDelay(10 * operationTimeout)

	_, err = kumaClient.GetMonitorBeats(t.Context(), 7, time.Hour)
	require.ErrorIs(t, err, kuma.ErrOperationTimeout)
	require.ErrorContains(t, err, "getMonitorBeats")
}

func TestGetMonitorBeatsRejectsMalformedAck(t *testing.T) {
	t.Parallel()

	fake := &fakeAckServer{messages: make(chan []byte, 32)}
	kumaClient := newFakeAckClient(t, fake)

	tests := []struct {
		name string
		ack  string
		want string
	}{
		{"no arguments", "", "getMonitorBeats: ack without arguments"},
		{"not an object", `"ok"`, "getMonitorBeats: parse ack"},
		{"data not a list", `{"ok":true,"data":{}}`, "getMonitorBeats: parse ack"},
		{"without ok", `{"data":[]}`, `getMonitorBeats: ack without ok and message: {"data":[]}`},
		{"empty object", `{}`, "getMonitorBeats: ack without ok and message: {}"},
		{
			"long ack without ok",
			`{"data":"` + strings.Repeat("x", 300) + `"}`,
			`getMonitorBeats: ack without ok and message: {"data":"` + strings.Repeat("x", 191) + "...",
		},
		{
			"heartbeat that does not decode",
			`{"ok":true,"data":[{"monitor_id":7,"status":1,"time":"2026-12-05 10:00:00"},` +
				`{"monitor_id":7,"status":1,"time":"yesterday"}]}`,
			`getMonitorBeats: parse ack: unmarshal heartbeat: unsupported time "yesterday"`,
		},
	}

	for _, tc := range tests {
		fake.setCommandAnswer("getMonitorBeats", tc.ack)

		beats, err := kumaClient.GetMonitorBeats(t.Context(), 7, time.Hour)
		require.ErrorContains(t, err, tc.want, tc.name)
		require.Nil(t, beats, tc.name)
	}

	fake.setCommandAnswer("getMonitorBeats", `{"ok":true,"data":[]}`)

	beats, err := kumaClient.GetMonitorBeats(t.Context(), 7, time.Hour)
	require.NoError(t, err, "a malformed ack leaves the connection usable")
	require.Empty(t, beats)
}

func TestHeartbeatCommandErrors(t *testing.T) {
	t.Parallel()

	fake := &fakeAckServer{messages: make(chan []byte, 32)}
	kumaClient := newFakeAckClient(t, fake)

	monitorID := int64(7)

	tests := []struct {
		command string
		call    func(ctx context.Context) error
	}{
		{"getMonitorBeats", func(ctx context.Context) error {
			_, err := kumaClient.GetMonitorBeats(ctx, monitorID, time.Hour)
			return err
		}},
		{"monitorImportantHeartbeatListCount", func(ctx context.Context) error {
			_, err := kumaClient.GetImportantHeartbeatCount(ctx, &monitorID)
			return err
		}},
		{"monitorImportantHeartbeatListPaged", func(ctx context.Context) error {
			_, err := kumaClient.GetImportantHeartbeats(ctx, &monitorID, 0, 10)
			return err
		}},
		{"clearEvents", func(ctx context.Context) error {
			return kumaClient.ClearEvents(ctx, monitorID)
		}},
		{"clearHeartbeats", func(ctx context.Context) error {
			return kumaClient.ClearHeartbeats(ctx, monitorID)
		}},
		{"clearStatistics", kumaClient.ClearStatistics},
	}

	for _, tc := range tests {
		t.Run(tc.command, func(t *testing.T) {
			t.Parallel()

			fake.setCommandAnswer(tc.command, `{"ok":false,"msg":"You are not logged in."}`)

			err := tc.call(t.Context())
			require.ErrorContains(t, err, tc.command+": You are not logged in.")

			fake.setCommandAnswer(tc.command, `{"ok":false}`)

			err = tc.call(t.Context())
			require.ErrorContains(t, err, tc.command+": ack without ok and message")
		})
	}
}
