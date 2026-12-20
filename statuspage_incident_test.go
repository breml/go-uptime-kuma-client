package kuma_test

import (
	"encoding/json"
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	kuma "github.com/breml/go-uptime-kuma-client"
	"github.com/breml/go-uptime-kuma-client/statuspage"
)

// incidentServer answers getIncidentHistory the way Uptime Kuma does: pages of
// ten, newest first, strictly older than the cursor.
type incidentServer struct {
	mu        sync.Mutex
	incidents []statuspage.Incident
	requests  int
	// afterRequest, when set, runs after the answer to each request was built,
	// with the number of requests so far.
	afterRequest func(s *incidentServer, requests int)
}

// add creates count incidents in the given second, with ascending IDs.
func (s *incidentServer) add(second int, count int) {
	for range count {
		s.incidents = append(s.incidents, statuspage.Incident{
			ID:          int64(len(s.incidents) + 1),
			Title:       "t",
			CreatedDate: time.Date(2026, 1, 1, 0, 0, second, 0, time.UTC),
		})
	}
}

func (s *incidentServer) onCommand(fake *fakeSocketIOServer, command string, ackID string) {
	if command != "getIncidentHistory" {
		fake.messages <- okAck(ackID)
		return
	}

	var cursor *string

	if args, ok := fake.commandArgs.Load(ackID); ok {
		if raw, isArgs := args.([]json.RawMessage); isArgs && len(raw) == 2 {
			_ = json.Unmarshal(raw[1], &cursor)
		}
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	s.requests++

	fake.messages <- fmt.Appendf(nil, `43%s[%s]`, ackID, s.page(cursor))

	if s.afterRequest != nil {
		s.afterRequest(s, s.requests)
	}
}

func (s *incidentServer) page(cursor *string) []byte {
	const pageSize = 10

	created := func(incident statuspage.Incident) string {
		return incident.CreatedDate.Format(time.DateTime)
	}

	matching := slices.Clone(s.incidents)
	slices.SortStableFunc(matching, func(a, b statuspage.Incident) int {
		return b.CreatedDate.Compare(a.CreatedDate)
	})

	if cursor != nil {
		matching = slices.DeleteFunc(matching, func(incident statuspage.Incident) bool {
			return created(incident) >= *cursor
		})
	}

	listed := matching[:min(pageSize, len(matching))]

	rows := make([]map[string]any, 0, len(listed))
	for _, incident := range listed {
		rows = append(rows, map[string]any{"id": incident.ID, "createdDate": created(incident)})
	}

	answer := map[string]any{
		"ok": true, "incidents": rows, "total": len(s.incidents), "nextCursor": nil, "hasMore": false,
	}

	if len(listed) > 0 {
		last := created(listed[len(listed)-1])
		if created(matching[len(matching)-1]) < last {
			answer["nextCursor"] = last
			answer["hasMore"] = true
		}
	}

	data, _ := json.Marshal(answer)

	return data
}

func TestGetIncidentPaging(t *testing.T) {
	const missing = 1000

	tests := []struct {
		name         string
		setup        func(s *incidentServer)
		afterRequest func(s *incidentServer, requests int)
		id           int64
		wantErr      error
		wantRequests int
	}{
		{
			name:         "no incidents",
			setup:        func(*incidentServer) {},
			id:           missing,
			wantErr:      kuma.ErrNotFound,
			wantRequests: 1,
		},
		{
			name:         "missing on a single page",
			setup:        func(s *incidentServer) { s.add(1, 10) },
			id:           missing,
			wantErr:      kuma.ErrNotFound,
			wantRequests: 1,
		},
		{
			name: "found beyond the second page",
			setup: func(s *incidentServer) {
				for second := range 35 {
					s.add(second, 1)
				}
			},
			id:           1,
			wantRequests: 4,
		},
		{
			name: "missing after a complete listing of several pages",
			setup: func(s *incidentServer) {
				for second := range 35 {
					s.add(second, 1)
				}
			},
			id:           missing,
			wantErr:      kuma.ErrNotFound,
			wantRequests: 4,
		},
		{
			name: "found in a second split between pages",
			setup: func(s *incidentServer) {
				s.add(1, 1)
				s.add(2, 5)
				s.add(3, 8)
			},
			id:           6,
			wantRequests: 2,
		},
		{
			name: "found in the oldest second, which the server says is the last page",
			setup: func(s *incidentServer) {
				s.add(1, 5)
				s.add(2, 8)
			},
			id:           5,
			wantRequests: 2,
		},
		{
			name: "found behind a second that fills more than a page",
			setup: func(s *incidentServer) {
				s.add(1, 1)
				s.add(2, 12)
			},
			id:           1,
			wantRequests: 3,
		},
		{
			name: "not located in a second that fills more than a page",
			setup: func(s *incidentServer) {
				s.add(1, 1)
				s.add(2, 12)
			},
			id:      13,
			wantErr: kuma.ErrIncidentNotLocated,
		},
		{
			name:    "not located when the oldest second fills more than a page",
			setup:   func(s *incidentServer) { s.add(1, 12) },
			id:      12,
			wantErr: kuma.ErrIncidentNotLocated,
		},
		{
			name: "deletion while paging does not hide a skipped incident",
			setup: func(s *incidentServer) {
				s.add(1, 1)
				s.add(2, 12)
			},
			afterRequest: func(s *incidentServer, requests int) {
				if requests == 1 {
					s.incidents = slices.Delete(s.incidents, 1, 2)
				}
			},
			id:      13,
			wantErr: kuma.ErrIncidentNotLocated,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			server := &incidentServer{afterRequest: tt.afterRequest}
			tt.setup(server)

			kumaClient := newMonitorListClient(t, server.onCommand)

			got, err := kumaClient.GetIncident(t.Context(), "slug", tt.id)
			if tt.wantErr != nil {
				require.ErrorIs(t, err, tt.wantErr)
			} else {
				require.NoError(t, err)
				require.Equal(t, tt.id, got.ID)
			}

			if tt.wantRequests != 0 {
				server.mu.Lock()
				defer server.mu.Unlock()

				require.Equal(t, tt.wantRequests, server.requests)
			}
		})
	}
}

func TestPostIncidentReplacesStaleFields(t *testing.T) {
	kumaClient := newMonitorListClient(t, func(fake *fakeSocketIOServer, _ string, ackID string) {
		fake.messages <- fmt.Appendf(nil,
			`43%s[{"ok":true,"incident":{"id":9,"title":"t","content":"c","style":"info","pin":true,"active":true}}]`,
			ackID,
		)
	})

	incident := &statuspage.Incident{
		Title:           "t",
		Content:         "c",
		Style:           "info",
		CreatedDate:     time.Now(),
		LastUpdatedDate: time.Now(),
	}

	err := kumaClient.PostIncident(t.Context(), "slug", incident)
	require.NoError(t, err)

	require.Equal(t, &statuspage.Incident{
		ID: 9, Title: "t", Content: "c", Style: "info", Pin: true, Active: true,
	}, incident)
}
