package monitor

import (
	"encoding/json"
	"fmt"
	"strconv"
)

// RealBrowser represents a realbrowser monitor.
type RealBrowser struct {
	Base
	RealBrowserDetails
}

// Type returns the monitor type.
func (r RealBrowser) Type() string {
	return r.RealBrowserDetails.Type()
}

// String returns a string representation of the monitor.
func (r RealBrowser) String() string {
	return fmt.Sprintf("%s, %s", formatMonitor(r.Base, false), formatMonitor(r.RealBrowserDetails, true))
}

// UnmarshalJSON unmarshals a JSON byte slice into a monitor.
func (r *RealBrowser) UnmarshalJSON(data []byte) error {
	base := Base{}
	err := json.Unmarshal(data, &base)
	if err != nil {
		return fmt.Errorf("unmarshal: %w", err)
	}

	details := RealBrowserDetails{}
	err = json.Unmarshal(data, &details)
	if err != nil {
		return fmt.Errorf("unmarshal: %w", err)
	}

	*r = RealBrowser{
		Base:               base,
		RealBrowserDetails: details,
	}

	return nil
}

// MarshalJSON marshals a monitor into a JSON byte slice.
func (r RealBrowser) MarshalJSON() ([]byte, error) {
	raw := map[string]any{}
	raw["id"] = r.ID
	raw["type"] = "real-browser"
	raw["name"] = r.Name
	raw["description"] = r.Description
	// Don't set pathName, server generates it.
	// raw["pathName"] = r.PathName
	raw["parent"] = r.Parent
	raw["interval"] = r.Interval
	raw["retryInterval"] = r.RetryInterval
	raw["resendInterval"] = r.ResendInterval
	raw["maxretries"] = r.MaxRetries
	raw["upsideDown"] = r.UpsideDown
	raw["active"] = r.IsActive

	// Update notification IDs.
	ids := map[string]bool{}
	for _, id := range r.NotificationIDs {
		ids[strconv.FormatInt(id, 10)] = true
	}

	raw["notificationIDList"] = ids

	// Always override with current RealBrowser-specific field values.
	raw["url"] = r.URL
	raw["timeout"] = r.Timeout
	raw["ignoreTls"] = r.IgnoreTLS
	raw["maxredirects"] = r.MaxRedirects
	raw["accepted_statuscodes"] = r.AcceptedStatusCodes
	raw["proxyId"] = r.ProxyID
	raw["remote_browser"] = r.RemoteBrowser
	raw["domainExpiryNotification"] = r.DomainExpiryNotification
	if r.ScreenshotDelay != nil {
		raw["screenshot_delay"] = r.ScreenshotDelay
	}

	// Uptime Kuma v2 requires conditions field (empty array by default)
	raw["conditions"] = []any{}

	data, err := json.Marshal(raw)
	if err != nil {
		return nil, fmt.Errorf("marshal: %w", err)
	}

	return data, nil
}

// RealBrowserDetails contains realbrowser-specific monitor configuration.
//
// The server stores the screenshot of the last check. As of Uptime Kuma 3.0 it
// is served at /screenshots/<monitorID>.png and requires a session cookie,
// unless authentication is disabled. Earlier versions serve it without a login
// at a path that contains a signed token instead of the ID.
type RealBrowserDetails struct {
	URL string `json:"url"`
	// Timeout is the request timeout in seconds. The server stores it in a
	// floating point column, so fractional values round-trip unchanged, but
	// the realbrowser check never reads the column: it derives its timeout
	// from 80 percent of the interval instead.
	Timeout      float64 `json:"timeout"`
	IgnoreTLS    bool    `json:"ignoreTls"`
	MaxRedirects int     `json:"maxredirects"`
	// AcceptedStatusCodes is stored and returned by the server, but the
	// realbrowser check never reads it: it counts any status from 200 to 399
	// as up.
	AcceptedStatusCodes []string `json:"accepted_statuscodes"`
	RemoteBrowser       *int64   `json:"remote_browser,omitempty"`
	// ScreenshotDelay is the delay in milliseconds the browser waits before
	// taking the screenshot. As of Uptime Kuma 3.0 the check waits only for the
	// page's domcontentloaded event, not for the network to be idle, so a page
	// that renders late needs a delay to show up in the screenshot.
	// Uptime Kuma only returns the value since 2.5.0;
	// earlier versions stored it on create and applied it to the check, but
	// never echoed it back and silently ignored it on update.
	// As of 2.5.0 the server rejects negative values and values greater than or
	// equal to Interval * 500, that is half the interval converted to
	// milliseconds. Values at or above Interval * 800 are reported against the
	// 80 percent bound instead, because the server checks that one first.
	// A nil value omits the field from the request, which leaves any previously
	// stored delay untouched; the delay cannot be cleared through this client.
	ScreenshotDelay          *int `json:"screenshot_delay,omitempty"`
	DomainExpiryNotification bool `json:"domainExpiryNotification"`
}

// Type returns the monitor type.
func (RealBrowserDetails) Type() string {
	return "real-browser"
}
