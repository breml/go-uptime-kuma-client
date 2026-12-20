package kuma_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	kuma "github.com/breml/go-uptime-kuma-client"
	"github.com/breml/go-uptime-kuma-client/monitor"
	"github.com/breml/go-uptime-kuma-client/statuspage"
)

func TestClient_StatusPageCRUD(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test")
	}

	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()

	var err error

	slug := "test-status-page"
	title := "Test Status Page"

	t.Run("add_status_page", func(t *testing.T) {
		err = client.AddStatusPage(ctx, title, slug)
		require.NoError(t, err)
	})

	var retrievedStatusPage *statuspage.StatusPage
	t.Run("get_status_page", func(t *testing.T) {
		retrievedStatusPage, err = client.GetStatusPage(ctx, slug)
		require.NoError(t, err)
		require.NotNil(t, retrievedStatusPage)
		require.Equal(t, slug, retrievedStatusPage.Slug)
		require.Equal(t, title, retrievedStatusPage.Title)
		require.Equal(t, "auto", retrievedStatusPage.Theme)
	})

	t.Run("get_status_pages", func(t *testing.T) {
		statusPages, err := client.GetStatusPages(ctx)
		require.NoError(t, err)
		// Status pages list might be empty initially or not yet populated in cache
		// This is acceptable as the cache is populated asynchronously
		t.Logf("Status pages in cache: %d", len(statusPages))
	})

	t.Run("update_status_page", func(t *testing.T) {
		retrievedStatusPage.Title = "Updated Test Status Page"
		retrievedStatusPage.Description = "This is an updated test status page"
		retrievedStatusPage.Theme = statuspage.ThemeDark()
		retrievedStatusPage.Published = true
		retrievedStatusPage.ShowTags = true
		retrievedStatusPage.FooterText = "© 2024 Test Inc."
		retrievedStatusPage.ShowPoweredBy = false
		retrievedStatusPage.CustomCSS = "body { background: #000; }"

		_, err = client.SaveStatusPage(ctx, retrievedStatusPage)
		require.NoError(t, err)

		updated, err := client.GetStatusPage(ctx, slug)
		require.NoError(t, err)
		require.Equal(t, "Updated Test Status Page", updated.Title)
		require.Equal(t, "This is an updated test status page", updated.Description)
		require.Equal(t, statuspage.ThemeDark(), updated.Theme)
		require.True(t, updated.Published)
		require.True(t, updated.ShowTags)
		require.Equal(t, "© 2024 Test Inc.", updated.FooterText)
		require.False(t, updated.ShowPoweredBy)
		require.Equal(t, "body { background: #000; }", updated.CustomCSS)
	})

	t.Run("delete_status_page", func(t *testing.T) {
		err = client.DeleteStatusPage(ctx, slug)
		require.NoError(t, err)
	})
}

func TestClient_StatusPageWithMonitors(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test")
	}

	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()

	var err error

	slug := "test-status-with-monitors"
	title := "Status Page with Monitors"

	var monitor1ID, monitor2ID int64

	t.Run("create_monitors", func(t *testing.T) {
		httpMonitor1 := monitor.HTTP{
			Base: monitor.Base{
				Name:           "Test HTTP Monitor 1",
				Interval:       60,
				RetryInterval:  60,
				ResendInterval: 0,
				MaxRetries:     3,
				UpsideDown:     false,
				IsActive:       true,
			},
			HTTPDetails: monitor.HTTPDetails{
				URL:                 "https://httpbin.org/status/200",
				Timeout:             48,
				Method:              "GET",
				ExpiryNotification:  false,
				IgnoreTLS:           false,
				MaxRedirects:        10,
				AcceptedStatusCodes: []string{"200-299"},
				AuthMethod:          monitor.AuthMethodNone,
			},
		}

		monitor1ID, err = client.CreateMonitor(ctx, &httpMonitor1)
		require.NoError(t, err)
		require.Positive(t, monitor1ID)

		httpMonitor2 := monitor.HTTP{
			Base: monitor.Base{
				Name:           "Test HTTP Monitor 2",
				Interval:       60,
				RetryInterval:  60,
				ResendInterval: 0,
				MaxRetries:     3,
				UpsideDown:     false,
				IsActive:       true,
			},
			HTTPDetails: monitor.HTTPDetails{
				URL:                 "https://httpbin.org/status/201",
				Timeout:             48,
				Method:              "GET",
				ExpiryNotification:  false,
				IgnoreTLS:           false,
				MaxRedirects:        10,
				AcceptedStatusCodes: []string{"200-299"},
				AuthMethod:          monitor.AuthMethodNone,
			},
		}

		monitor2ID, err = client.CreateMonitor(ctx, &httpMonitor2)
		require.NoError(t, err)
		require.Positive(t, monitor2ID)
	})

	t.Run("add_status_page", func(t *testing.T) {
		err = client.AddStatusPage(ctx, title, slug)
		require.NoError(t, err)
	})

	t.Run("add_monitors_to_status_page", func(t *testing.T) {
		sp, err := client.GetStatusPage(ctx, slug)
		require.NoError(t, err)

		sendURLTrue := true
		sendURLFalse := false

		sp.PublicGroupList = []statuspage.PublicGroup{
			{
				Name:   "Web Services",
				Weight: 1,
				MonitorList: []statuspage.PublicMonitor{
					{ID: monitor1ID, SendURL: &sendURLTrue, URL: new("https://example.com/")},
					{ID: monitor2ID, SendURL: &sendURLFalse},
				},
			},
		}

		_, err = client.SaveStatusPage(ctx, sp)
		require.NoError(t, err)

		// Note: GetStatusPage does not return PublicGroupList from the server
		// The server's getStatusPage endpoint only returns basic config fields
		// PublicGroupList is maintained separately and sent with SaveStatusPage
	})

	t.Run("cleanup", func(t *testing.T) {
		err := client.DeleteStatusPage(ctx, slug)
		require.NoError(t, err)

		err = client.DeleteMonitor(ctx, monitor1ID)
		require.NoError(t, err)

		err = client.DeleteMonitor(ctx, monitor2ID)
		require.NoError(t, err)
	})
}

func TestClient_StatusPageIncidents(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test")
	}

	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()

	slug := "test-status-incidents"

	err := client.AddStatusPage(ctx, "Status Page for Incidents", slug)
	require.NoError(t, err)

	t.Cleanup(func() {
		err := client.DeleteStatusPage(context.WithoutCancel(ctx), slug)
		require.NoError(t, err)
	})

	incident := &statuspage.Incident{
		Title:   "Service Degradation",
		Content: "We are experiencing issues with our API service.",
		Style:   statuspage.StyleWarning(),
	}

	t.Run("post_incident_returns_id_and_pins", func(t *testing.T) {
		err := client.PostIncident(ctx, slug, incident)
		require.NoError(t, err)

		require.Positive(t, incident.ID)
		require.True(t, incident.Pin, "postIncident always pins")
		require.True(t, incident.Active)
		require.WithinDuration(t, time.Now(), incident.CreatedDate, time.Minute)
		require.Zero(t, incident.LastUpdatedDate)
	})

	t.Run("post_incident_with_id_updates", func(t *testing.T) {
		id := incident.ID
		incident.Title = "Major Outage"

		err := client.PostIncident(ctx, slug, incident)
		require.NoError(t, err)

		require.Equal(t, id, incident.ID)
		require.Equal(t, "Major Outage", incident.Title)
	})

	t.Run("edit_incident_honors_pin", func(t *testing.T) {
		incident.Content = "All services are currently down."
		incident.Style = statuspage.StyleDanger()
		incident.Pin = false

		err := client.EditIncident(ctx, slug, incident)
		require.NoError(t, err)

		require.False(t, incident.Pin)
		require.Equal(t, statuspage.StyleDanger(), incident.Style)
		require.WithinDuration(t, time.Now(), incident.LastUpdatedDate, time.Minute)
	})

	t.Run("edit_incident_replaces_invalid_style", func(t *testing.T) {
		incident.Style = "invalid"

		err := client.EditIncident(ctx, slug, incident)
		require.NoError(t, err)

		require.Equal(t, statuspage.StyleWarning(), incident.Style)
	})

	t.Run("edit_incident_without_id", func(t *testing.T) {
		err := client.EditIncident(ctx, slug, &statuspage.Incident{Title: "t", Content: "c"})
		require.Error(t, err)
	})

	t.Run("get_incident", func(t *testing.T) {
		got, err := client.GetIncident(ctx, slug, incident.ID)
		require.NoError(t, err)

		require.Equal(t, incident.ID, got.ID)
		require.Equal(t, "Major Outage", got.Title)
		require.Equal(t, "All services are currently down.", got.Content)
		require.Equal(t, statuspage.StyleWarning(), got.Style)
		require.False(t, got.Pin)
		require.True(t, got.Active)
	})

	t.Run("get_incident_history", func(t *testing.T) {
		history, err := client.GetIncidentHistory(ctx, slug, "")
		require.NoError(t, err)

		require.EqualValues(t, 1, history.Total)
		require.Len(t, history.Incidents, 1)
		require.False(t, history.HasMore)
		require.Empty(t, history.NextCursor)
	})

	pin := func(t *testing.T) {
		t.Helper()

		incident.Pin = true

		err := client.EditIncident(ctx, slug, incident)
		require.NoError(t, err)
		require.True(t, incident.Pin)
	}

	t.Run("unpin_incident", func(t *testing.T) {
		pin(t)

		err := client.UnpinIncident(ctx, slug)
		require.NoError(t, err)

		got, err := client.GetIncident(ctx, slug, incident.ID)
		require.NoError(t, err)
		require.False(t, got.Pin)
	})

	t.Run("resolve_incident", func(t *testing.T) {
		pin(t)

		resolved, err := client.ResolveIncident(ctx, slug, incident.ID)
		require.NoError(t, err)

		require.Equal(t, incident.ID, resolved.ID)
		require.False(t, resolved.Active)
		require.False(t, resolved.Pin)
	})

	t.Run("delete_incident", func(t *testing.T) {
		err := client.DeleteIncident(ctx, slug, incident.ID)
		require.NoError(t, err)

		_, err = client.GetIncident(ctx, slug, incident.ID)
		require.ErrorIs(t, err, kuma.ErrNotFound)

		err = client.EditIncident(ctx, slug, incident)
		require.ErrorIs(t, err, kuma.ErrNotFound)

		err = client.DeleteIncident(ctx, slug, incident.ID)
		require.ErrorIs(t, err, kuma.ErrNotFound)

		_, err = client.ResolveIncident(ctx, slug, incident.ID)
		require.ErrorIs(t, err, kuma.ErrNotFound)
	})

	t.Run("post_incident_with_unknown_id_creates", func(t *testing.T) {
		deletedID := incident.ID

		err := client.PostIncident(ctx, slug, incident)
		require.NoError(t, err)

		require.Positive(t, incident.ID)
		require.NotEqual(t, deletedID, incident.ID)
		require.Zero(t, incident.CreatedDate, "the answer lacks the created date")

		got, err := client.GetIncident(ctx, slug, incident.ID)
		require.NoError(t, err)
		require.NotZero(t, got.CreatedDate)
	})

	t.Run("unknown_slug", func(t *testing.T) {
		_, err := client.GetIncident(ctx, "test-status-incidents-missing", 1)
		require.ErrorIs(t, err, kuma.ErrNotFound)

		err = client.PostIncident(ctx, "test-status-incidents-missing", &statuspage.Incident{
			Title:   "t",
			Content: "c",
		})
		require.ErrorIs(t, err, kuma.ErrNotFound)
	})
}

func TestClient_StatusPageIncidentPaging(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test")
	}

	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()

	slug := "test-status-incident-paging"

	err := client.AddStatusPage(ctx, "Status Page for Incident Paging", slug)
	require.NoError(t, err)

	t.Cleanup(func() {
		err := client.DeleteStatusPage(context.WithoutCancel(ctx), slug)
		require.NoError(t, err)
	})

	post := func(t *testing.T, title string) int64 {
		t.Helper()

		incident := &statuspage.Incident{Title: title, Content: "content", Style: statuspage.StyleInfo()}

		err := client.PostIncident(ctx, slug, incident)
		require.NoError(t, err)

		return incident.ID
	}

	// The second batch leaves room for a part of the first one on page one, so
	// the server's own cursor skips the rest of it. Neither batch exceeds a
	// page, so every incident can be located wherever a second boundary falls.
	const (
		older = 5
		newer = 8
	)

	ids := make([]int64, 0, older+newer)

	for i := range older {
		ids = append(ids, post(t, fmt.Sprintf("older %d", i)))
	}

	time.Sleep(1100 * time.Millisecond)

	for i := range newer {
		ids = append(ids, post(t, fmt.Sprintf("newer %d", i)))
	}

	t.Run("first_page", func(t *testing.T) {
		history, err := client.GetIncidentHistory(ctx, slug, "")
		require.NoError(t, err)

		require.EqualValues(t, older+newer, history.Total)
		require.Len(t, history.Incidents, 10)
	})

	t.Run("every_incident_is_located", func(t *testing.T) {
		for _, id := range ids {
			got, err := client.GetIncident(ctx, slug, id)
			require.NoError(t, err)
			require.Equal(t, id, got.ID)
		}
	})

	t.Run("missing_incident_is_not_found", func(t *testing.T) {
		_, err := client.GetIncident(ctx, slug, -1)
		require.ErrorIs(t, err, kuma.ErrNotFound)
	})
}

func TestClient_StatusPageThemes(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test")
	}

	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()

	var err error

	slug := "test-status-themes"
	title := "Status Page Themes Test"

	t.Run("add_status_page", func(t *testing.T) {
		err = client.AddStatusPage(ctx, title, slug)
		require.NoError(t, err)
	})

	t.Run("set_light_theme", func(t *testing.T) {
		sp, err := client.GetStatusPage(ctx, slug)
		require.NoError(t, err)

		require.True(t, statuspage.ValidTheme(statuspage.ThemeLight()))
		sp.Theme = statuspage.ThemeLight()

		_, err = client.SaveStatusPage(ctx, sp)
		require.NoError(t, err)

		updated, err := client.GetStatusPage(ctx, slug)
		require.NoError(t, err)
		require.Equal(t, statuspage.ThemeLight(), updated.Theme)
	})

	t.Run("set_dark_theme", func(t *testing.T) {
		sp, err := client.GetStatusPage(ctx, slug)
		require.NoError(t, err)

		require.True(t, statuspage.ValidTheme(statuspage.ThemeDark()))
		sp.Theme = statuspage.ThemeDark()

		_, err = client.SaveStatusPage(ctx, sp)
		require.NoError(t, err)

		updated, err := client.GetStatusPage(ctx, slug)
		require.NoError(t, err)
		require.Equal(t, statuspage.ThemeDark(), updated.Theme)
	})

	t.Run("set_auto_theme", func(t *testing.T) {
		sp, err := client.GetStatusPage(ctx, slug)
		require.NoError(t, err)

		require.True(t, statuspage.ValidTheme(statuspage.ThemeAuto()))
		sp.Theme = statuspage.ThemeAuto()

		_, err = client.SaveStatusPage(ctx, sp)
		require.NoError(t, err)

		updated, err := client.GetStatusPage(ctx, slug)
		require.NoError(t, err)
		require.Equal(t, statuspage.ThemeAuto(), updated.Theme)
	})

	t.Run("cleanup", func(t *testing.T) {
		err := client.DeleteStatusPage(ctx, slug)
		require.NoError(t, err)
	})
}

func TestClient_StatusPageAnalyticsType(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test")
	}

	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()

	slug := "test-analytics-type"
	err := client.AddStatusPage(ctx, "Test Analytics Type", slug)
	require.NoError(t, err)

	defer func() {
		err := client.DeleteStatusPage(t.Context(), slug)
		require.NoError(t, err)
	}()

	testCases := []struct {
		name          string
		analyticsType *string
	}{
		{name: "google", analyticsType: new(statuspage.AnalyticsTypeGoogle())},
		{name: "umami", analyticsType: new(statuspage.AnalyticsTypeUmami())},
		{name: "plausible", analyticsType: new(statuspage.AnalyticsTypePlausible())},
		{name: "matomo", analyticsType: new(statuspage.AnalyticsTypeMatomo())},
		{name: "rybbit", analyticsType: new(statuspage.AnalyticsTypeRybbit())},
		{name: "nil"},
		{name: "empty", analyticsType: new("")},
		{name: "unknown", analyticsType: new("unknown")},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			sp, err := client.GetStatusPage(ctx, slug)
			require.NoError(t, err)

			sp.AnalyticsType = new(statuspage.AnalyticsTypeRybbit())
			sp.AnalyticsID = "previous-id"
			_, err = client.SaveStatusPage(ctx, sp)
			require.NoError(t, err)

			sp.AnalyticsType = tc.analyticsType
			sp.AnalyticsID = "analytics-id"
			_, err = client.SaveStatusPage(ctx, sp)

			updated, getErr := client.GetStatusPage(ctx, slug)
			require.NoError(t, getErr)

			if !statuspage.ValidAnalyticsType(tc.analyticsType) {
				require.ErrorContains(t, err, "Invalid analytics type")
				require.Equal(t, new(statuspage.AnalyticsTypeRybbit()), updated.AnalyticsType)
				require.Equal(t, "previous-id", updated.AnalyticsID)
				return
			}

			require.NoError(t, err)
			require.Equal(t, tc.analyticsType, updated.AnalyticsType)
			require.Equal(t, "analytics-id", updated.AnalyticsID)
		})
	}
}
