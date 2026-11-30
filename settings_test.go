package kuma_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	kuma "github.com/breml/go-uptime-kuma-client"
	"github.com/breml/go-uptime-kuma-client/settings"
)

func TestSettingsGetAndSet(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test")
	}

	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()

	t.Run("get_default_settings", func(t *testing.T) {
		s, err := client.GetSettings(ctx)
		require.NoError(t, err)
		require.NotNil(t, s)

		require.NotEmpty(t, s.ServerTimezone)
	})

	t.Run("update_timezone", func(t *testing.T) {
		original, err := client.GetSettings(ctx)
		require.NoError(t, err)

		modified := *original
		modified.ServerTimezone = "Europe/Berlin"

		err = client.SetSettings(ctx, modified, "")
		require.NoError(t, err)

		updated, err := client.GetSettings(ctx)
		require.NoError(t, err)
		require.Equal(t, "Europe/Berlin", updated.ServerTimezone)

		// Restore original
		err = client.SetSettings(ctx, *original, "")
		require.NoError(t, err)
	})

	t.Run("update_keep_data_period_days", func(t *testing.T) {
		original, err := client.GetSettings(ctx)
		require.NoError(t, err)

		modified := *original
		modified.KeepDataPeriodDays = 7

		err = client.SetSettings(ctx, modified, "")
		require.NoError(t, err)

		updated, err := client.GetSettings(ctx)
		require.NoError(t, err)
		require.Equal(t, 7, updated.KeepDataPeriodDays)

		// Restore original
		err = client.SetSettings(ctx, *original, "")
		require.NoError(t, err)
	})

	t.Run("update_tls_expiry_notify_days", func(t *testing.T) {
		original, err := client.GetSettings(ctx)
		require.NoError(t, err)

		modified := *original
		modified.TLSExpiryNotifyDays = []int{3, 7, 30}

		err = client.SetSettings(ctx, modified, "")
		require.NoError(t, err)

		updated, err := client.GetSettings(ctx)
		require.NoError(t, err)
		require.Equal(t, []int{3, 7, 30}, updated.TLSExpiryNotifyDays)

		// Restore original
		err = client.SetSettings(ctx, *original, "")
		require.NoError(t, err)
	})

	t.Run("update_multiple_settings", func(t *testing.T) {
		original, err := client.GetSettings(ctx)
		require.NoError(t, err)

		modified := *original
		modified.SearchEngineIndex = !original.SearchEngineIndex
		modified.TrustProxy = !original.TrustProxy
		modified.EntryPage = "dashboard"

		err = client.SetSettings(ctx, modified, "")
		require.NoError(t, err)

		updated, err := client.GetSettings(ctx)
		require.NoError(t, err)
		require.Equal(t, modified.SearchEngineIndex, updated.SearchEngineIndex)
		require.Equal(t, modified.TrustProxy, updated.TrustProxy)
		require.Equal(t, "dashboard", updated.EntryPage)

		// Restore original
		err = client.SetSettings(ctx, *original, "")
		require.NoError(t, err)
	})
}

// TestSettingsAPIToggles covers the settings an Uptime Kuma 3.x server added
// for /metrics and for "API and MCP".
func TestSettingsAPIToggles(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test")
	}

	if client.AuthScheme() != kuma.AuthSchemeHTTP {
		t.Skip("the settings exist on Uptime Kuma 3.x only")
	}

	tests := []struct {
		name  string
		field func(s *settings.Settings) **bool
	}{
		{
			name:  "prometheus_api_enabled",
			field: func(s *settings.Settings) **bool { return &s.PrometheusAPIEnabled },
		},
		{
			name:  "api_enabled",
			field: func(s *settings.Settings) **bool { return &s.APIEnabled },
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
			defer cancel()

			original, err := client.GetSettings(ctx)
			require.NoError(t, err)

			t.Cleanup(func() {
				restoreCtx, restoreCancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
				defer restoreCancel()

				// A stored setting cannot be removed again, so one that was not
				// stored goes back to its default.
				restored := *original
				if *tc.field(&restored) == nil {
					*tc.field(&restored) = new(false)
				}

				require.NoError(t, client.SetSettings(restoreCtx, restored, ""))
			})

			requireStored := func(want bool) {
				t.Helper()

				stored, err := client.GetSettings(ctx)
				require.NoError(t, err)
				require.NotNil(t, *tc.field(stored))
				require.Equal(t, want, **tc.field(stored))
			}

			modified := *original

			for _, value := range []bool{false, true} {
				*tc.field(&modified) = new(value)
				require.NoError(t, client.SetSettings(ctx, modified, ""))
				requireStored(value)
			}

			// An unrelated write keeps the stored true, whether it sends the
			// value GetSettings returned or leaves it out.
			unrelated, err := client.GetSettings(ctx)
			require.NoError(t, err)

			unrelated.KeepDataPeriodDays = 7
			require.NoError(t, client.SetSettings(ctx, *unrelated, ""))
			requireStored(true)

			unrelated.KeepDataPeriodDays = 14
			*tc.field(unrelated) = nil
			require.NoError(t, client.SetSettings(ctx, *unrelated, ""))
			requireStored(true)
		})
	}
}
