package statuspage

// Incident represents an incident on a status page.
//
// Title, Content, Style and Pin are what the client sends when it posts or
// edits an incident. The other fields are set by the server and are only read.
type Incident struct {
	ID      int64  `json:"id,omitempty"`
	Title   string `json:"title"`
	Content string `json:"content"`
	Style   string `json:"style"`
	Pin     bool   `json:"pin"`

	// Active is false once the incident is resolved.
	Active bool `json:"active"`

	// CreatedDate is when the incident was created, in the server's date
	// format (UTC, "2006-01-02 15:04:05" on SQLite).
	CreatedDate string `json:"createdDate,omitempty"`

	// LastUpdatedDate is when the incident was last edited or resolved,
	// empty if it never was.
	LastUpdatedDate string `json:"lastUpdatedDate,omitempty"`

	// StatusPageID is the ID of the status page the incident belongs to.
	StatusPageID int64 `json:"status_page_id,omitempty"`
}

// IncidentHistory is one page of a status page's incidents, newest first, as
// getIncidentHistory answers.
type IncidentHistory struct {
	Incidents []Incident `json:"incidents"`

	// Total is the number of incidents of the status page.
	Total int64 `json:"total"`

	// NextCursor is the cursor of the following page, empty if HasMore is
	// false.
	NextCursor string `json:"nextCursor"`

	// HasMore reports whether a following page exists.
	HasMore bool `json:"hasMore"`
}
