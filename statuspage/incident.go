package statuspage

import (
	"encoding/json"
	"fmt"
	"time"
)

// Incident represents an incident on a status page.
//
// ID selects the incident to update; Title, Content, Style and Pin are its
// editable properties. The other fields are set by the server and ignored when
// posting or editing.
type Incident struct {
	ID      int64  `json:"id,omitempty"`
	Title   string `json:"title"`
	Content string `json:"content"`
	Style   string `json:"style"`
	Pin     bool   `json:"pin"`

	// Active is false once the incident is resolved. Uptime Kuma before 2.1
	// does not state it, so it is always false there.
	Active bool `json:"active"`

	// CreatedDate is when the incident was created, in UTC, with a precision of
	// one second.
	CreatedDate time.Time `json:"createdDate"`

	// LastUpdatedDate is when the incident was last edited or resolved,
	// in UTC. It is the zero time if it never was.
	LastUpdatedDate time.Time `json:"lastUpdatedDate"`

	// StatusPageID is the ID of the status page the incident belongs to.
	StatusPageID int64 `json:"status_page_id,omitempty"`
}

// incidentFields is Incident without its methods.
type incidentFields Incident

// incidentJSON shadows the dates of an incident with their encoded form.
type incidentJSON struct {
	incidentFields

	CreatedDate     string `json:"createdDate,omitempty"`
	LastUpdatedDate string `json:"lastUpdatedDate,omitempty"`
}

// UnmarshalJSON decodes an incident as the server sends it, and as MarshalJSON
// writes it. A missing or null date decodes to the zero time.
func (i *Incident) UnmarshalJSON(data []byte) error {
	var raw incidentJSON

	err := json.Unmarshal(data, &raw)
	if err != nil {
		return fmt.Errorf("unmarshal incident: %w", err)
	}

	incident := Incident(raw.incidentFields)

	incident.CreatedDate, err = parseIncidentDate(raw.CreatedDate)
	if err != nil {
		return fmt.Errorf("unmarshal incident: created date: %w", err)
	}

	incident.LastUpdatedDate, err = parseIncidentDate(raw.LastUpdatedDate)
	if err != nil {
		return fmt.Errorf("unmarshal incident: last updated date: %w", err)
	}

	*i = incident

	return nil
}

// MarshalJSON encodes the incident with the keys of the server and the dates as
// RFC 3339, leaving out a zero date.
func (i Incident) MarshalJSON() ([]byte, error) {
	data, err := json.Marshal(incidentJSON{
		incidentFields:  incidentFields(i),
		CreatedDate:     formatIncidentDate(i.CreatedDate),
		LastUpdatedDate: formatIncidentDate(i.LastUpdatedDate),
	})
	if err != nil {
		return nil, fmt.Errorf("marshal incident: %w", err)
	}

	return data, nil
}

// parseIncidentDate reads the UTC datetime without a zone the server sends, or
// RFC 3339.
func parseIncidentDate(value string) (time.Time, error) {
	if value == "" {
		return time.Time{}, nil
	}

	for _, layout := range []string{time.DateTime, time.RFC3339Nano} {
		parsed, err := time.Parse(layout, value)
		if err == nil {
			return parsed.UTC(), nil
		}
	}

	return time.Time{}, fmt.Errorf("unsupported date %q", value)
}

func formatIncidentDate(date time.Time) string {
	if date.IsZero() {
		return ""
	}

	return date.UTC().Format(time.RFC3339Nano)
}

// IncidentHistory is one page of a status page's incidents, newest first, as
// getIncidentHistory answers.
type IncidentHistory struct {
	Incidents []Incident `json:"incidents"`

	// Total is the number of incidents of the status page, including any that
	// paging skips.
	Total int64 `json:"total"`

	// NextCursor is the cursor of the following page, empty if HasMore is
	// false.
	NextCursor string `json:"nextCursor"`

	// HasMore reports whether a following page exists.
	HasMore bool `json:"hasMore"`
}
