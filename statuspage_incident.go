package kuma

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/breml/go-uptime-kuma-client/statuspage"
)

// ErrIncidentNotLocated is returned by GetIncident when the incident was not
// found, but the incident history did not list every incident of the status
// page either, so the incident may still exist.
//
// Uptime Kuma pages the history by created date, which has a precision of one
// second. If more incidents than fit on a page (10) were created within the same
// second, those that did not fit are never listed, and retrying does not help.
// The error is also returned, for that call only, when incidents are created or
// deleted while GetIncident is paging.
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

// decodeIncident replaces incident with the one of an answer. It decodes into a
// new value, since a field the answer leaves out would keep its old value.
func decodeIncident(response ackResponse, incident *statuspage.Incident) error {
	if response.Incident == nil {
		return errors.New("no incident in response")
	}

	var stored statuspage.Incident

	err := convertToStruct(response.Incident, &stored)
	if err != nil {
		return fmt.Errorf("decode incident: %w", err)
	}

	*incident = stored

	return nil
}

// PostIncident creates an incident on a status page, or updates the one with
// incident.ID if it is set. On success, incident is replaced with the server's
// answer, its ID included, so posting the same incident again updates it. Reset
// ID to create another one.
//
// Uptime Kuma always pins and activates a posted incident, whatever Pin is set
// to, so incident.Pin is true afterwards. To unpin it, set Pin to false again
// and call EditIncident, which honors it.
//
// If the status page has no incident with incident.ID, Uptime Kuma creates a
// new one with a new ID, and its answer lacks the CreatedDate. EditIncident
// reports ErrNotFound instead. PostIncident returns ErrNotFound only if the
// status page does not exist.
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
// incident.ID on a status page. On success, incident is replaced with the
// incident as the server stored it. It returns ErrNotFound if the status page or
// the incident does not exist.
//
// Uptime Kuma replaces a style it does not know, the empty one included, with
// "warning".
//
// Requires Uptime Kuma 2.1 or later.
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

// DeleteIncident deletes the incident with the given ID from a status page. It
// returns ErrNotFound if the status page or the incident does not exist.
//
// Requires Uptime Kuma 2.1 or later.
func (c *Client) DeleteIncident(ctx context.Context, slug string, incidentID int64) error {
	_, err := c.incidentEmit(ctx, "deleteIncident", slug, incidentID)
	if err != nil {
		return fmt.Errorf("delete incident %d: %w", incidentID, err)
	}

	return nil
}

// ResolveIncident resolves the incident with the given ID on a status page:
// it is no longer active and no longer pinned. It returns the resolved
// incident, or ErrNotFound if the status page or the incident does not exist.
//
// Requires Uptime Kuma 2.1 or later.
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

// UnpinIncident unpins every pinned incident of a status page. Uptime Kuma does
// not report an unknown slug: the call succeeds without effect.
func (c *Client) UnpinIncident(ctx context.Context, slug string) error {
	_, err := c.syncEmit(ctx, "unpinIncident", slug)
	if err != nil {
		return fmt.Errorf("unpin incident: %w", err)
	}

	return nil
}

// GetIncidentHistory returns one page of the incidents of a status page,
// newest first. An empty cursor asks for the first page, the NextCursor of a
// page for the one after it. It returns ErrNotFound if the status page does not
// exist.
//
// Paging by NextCursor skips the incidents created in the same second as the
// last one of a page that did not fit on it. The pages then hold fewer than
// Total incidents.
//
// Requires Uptime Kuma 2.1 or later.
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
//
// Requires Uptime Kuma 2.1 or later.
func (c *Client) GetIncident(ctx context.Context, slug string, incidentID int64) (*statuspage.Incident, error) {
	var (
		before time.Time
		cursor string
		total  int64
	)

	seen := map[int64]struct{}{}

	for {
		history, err := c.GetIncidentHistory(ctx, slug, cursor)
		if err != nil {
			return nil, fmt.Errorf("get incident %d: %w", incidentID, err)
		}

		// An incident deleted while paging is still in seen, so a total that
		// dropped must not make the listing look complete.
		total = max(total, history.Total)

		for _, incident := range history.Incidents {
			if incident.ID == incidentID {
				return &incident, nil
			}

			seen[incident.ID] = struct{}{}
		}

		if !history.HasMore && int64(len(seen)) >= total {
			return nil, fmt.Errorf("get incident %d: %w", incidentID, ErrNotFound)
		}

		next, ok := nextIncidentsBefore(history, before)
		if !ok {
			break
		}

		before = next
		cursor = next.Format(time.DateTime)
	}

	return nil, fmt.Errorf(
		"get incident %d: %d of %d incidents listed: %w",
		incidentID,
		len(seen),
		total,
		ErrIncidentNotLocated,
	)
}

// nextIncidentsBefore returns the time to list the incidents before for the
// page following history, which listed those before the given time, zero for the
// first page. It reports false if there is nothing more to list.
//
// The server's own cursor skips the incidents that share the second of the last
// one of a page but did not fit on it. The next page therefore lists that second
// again, unless history already started with it: then the second fills a whole
// page, and only the server's cursor gets past it.
func nextIncidentsBefore(history *statuspage.IncidentHistory, before time.Time) (time.Time, bool) {
	if len(history.Incidents) == 0 {
		return time.Time{}, false
	}

	last := history.Incidents[len(history.Incidents)-1].CreatedDate
	if last.IsZero() {
		return time.Time{}, false
	}

	overlap := last.Add(time.Second)
	if before.IsZero() || overlap.Before(before) {
		return overlap, true
	}

	return last, history.HasMore
}
