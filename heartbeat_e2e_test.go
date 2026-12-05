package kuma_test

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/breml/go-uptime-kuma-client/monitor"
)

// TestMonitorHeartbeats records heartbeats with a manual monitor, which beats
// with the status it is given on every start and every interval (60 s here,
// longer than the test), and reads and clears them.
func TestMonitorHeartbeats(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test")
	}

	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()

	monitorID, err := client.CreateMonitor(ctx, &monitor.Manual{
		Base: monitor.Base{
			Name:          "Test Heartbeats",
			Interval:      60,
			RetryInterval: 60,
			IsActive:      true,
		},
		ManualDetails: monitor.ManualDetails{
			ManualStatus: new(monitor.ManualStatusUp),
		},
	})
	require.NoError(t, err)

	t.Cleanup(func() {
		//nolint:usetesting // t.Context() cannot be used in cleanup, since it is already done.
		err := client.DeleteMonitor(context.Background(), monitorID)
		if err != nil {
			t.Logf("Failed to delete monitor: %v", err)
		}
	})

	awaitBeats := func(t *testing.T, minimum int) []monitor.Heartbeat {
		t.Helper()

		var (
			beats   []monitor.Heartbeat
			lastErr error
		)

		require.Eventually(t, func() bool {
			beats, lastErr = client.GetMonitorBeats(ctx, monitorID, time.Hour)

			return lastErr == nil && len(beats) >= minimum
		}, 20*time.Second, 200*time.Millisecond, "waiting for %d heartbeats", minimum)

		return beats
	}

	awaitBeats(t, 1)

	// A resume restarts the monitor, which beats again right away.
	err = client.ResumeMonitor(ctx, monitorID)
	require.NoError(t, err)

	beats := awaitBeats(t, 2)

	require.True(t, slices.IsSortedFunc(beats, func(a, b monitor.Heartbeat) int {
		return a.Time.Compare(b.Time)
	}), "heartbeats are returned oldest first")

	for _, beat := range beats {
		require.Equal(t, monitorID, beat.MonitorID)
		require.Equal(t, monitor.HeartbeatUp, beat.Status)
		require.Equal(t, time.UTC, beat.Time.Location())
		require.WithinDuration(t, time.Now(), beat.Time, 5*time.Minute)
	}

	require.True(t, beats[0].Important, "the first heartbeat of a monitor is important")
	require.Equal(t, "Up", beats[0].Msg)
	require.False(t, beats[1].Important, "the restart beats the same status again")

	count, err := client.GetImportantHeartbeatCount(ctx, &monitorID)
	require.NoError(t, err)
	require.Equal(t, 1, count)

	important, err := client.GetImportantHeartbeats(ctx, &monitorID, 0, 10)
	require.NoError(t, err)
	require.Len(t, important, 1)
	require.Equal(t, monitorID, important[0].MonitorID)
	require.Equal(t, monitor.HeartbeatUp, important[0].Status)
	require.True(t, important[0].Important)
	require.Equal(t, beats[0].Time, important[0].Time)

	total, err := client.GetImportantHeartbeatCount(ctx, nil)
	require.NoError(t, err)
	require.GreaterOrEqual(t, total, 1)

	// A margin for the important heartbeats other monitors record meanwhile.
	all, err := client.GetImportantHeartbeats(ctx, nil, 0, total+10)
	require.NoError(t, err)
	require.True(t, slices.ContainsFunc(all, func(beat monitor.Heartbeat) bool {
		return beat.MonitorID == monitorID
	}), "the important heartbeats of all monitors include this one")

	err = client.ClearEvents(ctx, monitorID)
	require.NoError(t, err)

	afterEvents, err := client.GetMonitorBeats(ctx, monitorID, time.Hour)
	require.NoError(t, err)
	require.GreaterOrEqual(t, len(afterEvents), len(beats), "clearing events keeps the heartbeats")

	for _, beat := range afterEvents {
		require.False(t, beat.Important)
		require.Empty(t, beat.Msg)
	}

	count, err = client.GetImportantHeartbeatCount(ctx, &monitorID)
	require.NoError(t, err)
	require.Zero(t, count)

	// The restart after a clear records a new first heartbeat, which is
	// important and, unlike the heartbeats of before, has its message.
	awaitRestartBeat := func(t *testing.T, before []monitor.Heartbeat) {
		t.Helper()

		after := awaitBeats(t, 1)

		for _, beat := range after {
			require.False(t, slices.ContainsFunc(before, func(old monitor.Heartbeat) bool {
				return old.Time.Equal(beat.Time)
			}), "a heartbeat from before the clear remains: %s", beat.Time)
		}

		require.True(t, after[0].Important)
		require.Equal(t, "Up", after[0].Msg)
	}

	err = client.ClearHeartbeats(ctx, monitorID)
	require.NoError(t, err)

	awaitRestartBeat(t, afterEvents)

	afterHeartbeats, err := client.GetMonitorBeats(ctx, monitorID, time.Hour)
	require.NoError(t, err)

	// ClearStatistics clears the heartbeats of every monitor on the shared
	// server, which no other test relies on.
	err = client.ClearStatistics(ctx)
	require.NoError(t, err)

	awaitRestartBeat(t, afterHeartbeats)

	unknown, err := client.GetMonitorBeats(ctx, 999_999, time.Hour)
	require.NoError(t, err)
	require.Empty(t, unknown, "a monitor that does not exist has no heartbeats")

	unknownID := int64(999_999)

	count, err = client.GetImportantHeartbeatCount(ctx, &unknownID)
	require.NoError(t, err)
	require.Zero(t, count)

	unknownImportant, err := client.GetImportantHeartbeats(ctx, &unknownID, 0, 10)
	require.NoError(t, err)
	require.Empty(t, unknownImportant)
}
