package kuma

import (
	"context"
	"errors"
	"fmt"

	"github.com/breml/go-uptime-kuma-client/statuspage"
)

// ErrIncidentNotLocated is returned by GetIncident when the incident was not
// found, but the incident history did not list every incident of the status
// page either, so the incident may still exist.
//
// Uptime Kuma pages the history by created date with a strict "older than the
// last incident of the previous page", and the created date has a precision of
// one second. An incident created in the same second as the last one of a
// full page is therefore never listed.
var ErrIncidentNotLocated = errors.New("incident could not be located in the incident history")

// Answers of Uptime Kuma to a slug or incident it does not know.
const (
	msgSlugNotFound     = "slug is not found"
	msgIncidentNotFound = "Incident not found or access denied"
)

// incidentPayload is the incident as editIncident takes it. postIncident takes
// the ID in it as well, see postIncidentPayload.
func incidentPayload(incident *statuspage.Incident) map[string]any {
	return map[string]any{
		"title":   incident.Title,
		"content": incident.Content,
		"style":   incident.Style,
		"pin":     incident.Pin,
	}
}

// postIncidentPayload is the incident as postIncident takes it.
func postIncidentPayload(incident *statuspage.Incident) map[string]any {
	payload := incidentPayload(incident)
	if incident.ID != 0 {
		payload["id"] = incident.ID
	}

	return payload
}

// incidentEmit is syncEmit for the incident commands: an answer that the slug
// or the incident does not exist is reported as ErrNotFound.
func (c *Client) incidentEmit(ctx context.Context, command string, args ...any) (ackResponse, error) {
	response, err := c.emitAck(ctx, command, args...)
	if err != nil {
		return ackResponse{}, err
	}

	if response.OK {
		return response, nil
	}

	switch response.Msg {
	case "":
		return ackResponse{}, fmt.Errorf("%s: ack without ok and message", command)

	case msgSlugNotFound, msgIncidentNotFound:
		return ackResponse{}, fmt.Errorf("%s: %s: %w", command, response.Msg, ErrNotFound)

	default:
		return ackResponse{}, fmt.Errorf("%s: %s", command, response.Msg)
	}
}

// decodeIncident copies the incident of an answer into incident.
func decodeIncident(response ackResponse, incident *statuspage.Incident) error {
	if response.Incident == nil {
		return errors.New("no incident in response")
	}

	err := convertToStruct(response.Incident, incident)
	if err != nil {
		return fmt.Errorf("decode incident: %w", err)
	}

	return nil
}

// PostIncident creates an incident on a status page, or updates the one with
// incident.ID if it is set. On success, incident holds the incident as the
// server stored it, with its ID.
//
// Uptime Kuma always pins and activates a posted incident, whatever Pin is
// set to. EditIncident honors Pin.
func (c *Client) PostIncident(ctx context.Context, slug string, incident *statuspage.Incident) error {
	response, err := c.incidentEmit(ctx, "postIncident", slug, postIncidentPayload(incident))
	if err != nil {
		return fmt.Errorf("post incident: %w", err)
	}

	err = decodeIncident(response, incident)
	if err != nil {
		return fmt.Errorf("post incident: %w", err)
	}

	return nil
}

// EditIncident updates the title, content, style and pin of the incident with
// incident.ID on a status page. On success, incident holds the incident as the
// server stored it.
//
// Uptime Kuma replaces a style it does not know, the empty one included, with
// "warning".
func (c *Client) EditIncident(ctx context.Context, slug string, incident *statuspage.Incident) error {
	if incident.ID == 0 {
		return errors.New("edit incident: incident must have ID set")
	}

	response, err := c.incidentEmit(ctx, "editIncident", slug, incident.ID, incidentPayload(incident))
	if err != nil {
		return fmt.Errorf("edit incident %d: %w", incident.ID, err)
	}

	err = decodeIncident(response, incident)
	if err != nil {
		return fmt.Errorf("edit incident %d: %w", incident.ID, err)
	}

	return nil
}

// DeleteIncident deletes the incident with the given ID from a status page.
func (c *Client) DeleteIncident(ctx context.Context, slug string, incidentID int64) error {
	_, err := c.incidentEmit(ctx, "deleteIncident", slug, incidentID)
	if err != nil {
		return fmt.Errorf("delete incident %d: %w", incidentID, err)
	}

	return nil
}

// ResolveIncident resolves the incident with the given ID on a status page:
// it is no longer active and no longer pinned. It returns the resolved
// incident.
func (c *Client) ResolveIncident(
	ctx context.Context,
	slug string,
	incidentID int64,
) (*statuspage.Incident, error) {
	response, err := c.incidentEmit(ctx, "resolveIncident", slug, incidentID)
	if err != nil {
		return nil, fmt.Errorf("resolve incident %d: %w", incidentID, err)
	}

	var incident statuspage.Incident

	err = decodeIncident(response, &incident)
	if err != nil {
		return nil, fmt.Errorf("resolve incident %d: %w", incidentID, err)
	}

	return &incident, nil
}

// UnpinIncident unpins every pinned incident of a status page.
func (c *Client) UnpinIncident(ctx context.Context, slug string) error {
	_, err := c.syncEmit(ctx, "unpinIncident", slug)
	if err != nil {
		return fmt.Errorf("unpin incident: %w", err)
	}

	return nil
}

// GetIncidentHistory returns one page of the incidents of a status page,
// newest first. An empty cursor asks for the first page, the NextCursor of a
// page for the one after it.
func (c *Client) GetIncidentHistory(
	ctx context.Context,
	slug string,
	cursor string,
) (*statuspage.IncidentHistory, error) {
	var cursorArg any
	if cursor != "" {
		cursorArg = cursor
	}

	response, err := c.incidentEmit(ctx, "getIncidentHistory", slug, cursorArg)
	if err != nil {
		return nil, fmt.Errorf("get incident history %s: %w", slug, err)
	}

	history := statuspage.IncidentHistory{
		Total:   response.Total,
		HasMore: response.HasMore,
	}

	if response.NextCursor != nil {
		history.NextCursor = *response.NextCursor
	}

	err = convertToStruct(response.Incidents, &history.Incidents)
	if err != nil {
		return nil, fmt.Errorf("get incident history %s: decode incidents: %w", slug, err)
	}

	return &history, nil
}

// GetIncident returns the incident with the given ID of a status page. Uptime
// Kuma has no command to get a single incident, so GetIncident pages through
// the incident history until it finds it.
//
// It returns ErrNotFound if the status page or the incident does not exist,
// and ErrIncidentNotLocated if the incident was not found but the history did
// not list every incident of the status page.
func (c *Client) GetIncident(ctx context.Context, slug string, incidentID int64) (*statuspage.Incident, error) {
	var (
		cursor string
		seen   int64
		total  int64
	)

	for page := 0; ; page++ {
		history, err := c.GetIncidentHistory(ctx, slug, cursor)
		if err != nil {
			return nil, fmt.Errorf("get incident %d: %w", incidentID, err)
		}

		// Incidents created while paging are newer than the first page and
		// never listed, so they must not count towards the total either.
		if page == 0 {
			total = history.Total
		}

		for i := range history.Incidents {
			if history.Incidents[i].ID == incidentID {
				incident := history.Incidents[i]
				return &incident, nil
			}
		}

		seen += int64(len(history.Incidents))

		if !history.HasMore || history.NextCursor == "" || history.NextCursor == cursor {
			break
		}

		cursor = history.NextCursor
	}

	if seen < total {
		return nil, fmt.Errorf(
			"get incident %d: %d of %d incidents listed: %w",
			incidentID,
			seen,
			total,
			ErrIncidentNotLocated,
		)
	}

	return nil, fmt.Errorf("get incident %d: %w", incidentID, ErrNotFound)
}
