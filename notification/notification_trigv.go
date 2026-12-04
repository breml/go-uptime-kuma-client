package notification

import (
	"fmt"
)

// Trigv represents a Trigv notification provider, new in Uptime Kuma 3.0. It
// posts events to the hosted Trigv API at https://api.trigv.com/v1/events.
// The event level, title and URL are derived from the heartbeat and the
// monitor and are not configurable.
type Trigv struct {
	Base
	TrigvDetails
}

// TrigvDetails contains the configuration fields for Trigv notifications.
type TrigvDetails struct {
	// APIKey is the Trigv API key and is sent as an "Authorization: Bearer"
	// header. It is a secret, the Uptime Kuma form masks it. The form requires
	// it, the server does not check it.
	APIKey string `json:"trigvApiKey"`
	// Channel is the Trigv channel the events are posted to. The Uptime Kuma
	// form limits it to 120 characters. If unset or empty, the server falls
	// back to "general".
	Channel *string `json:"trigvChannel,omitempty"`
}

// Type returns the notification type identifier for Trigv.
func (t Trigv) Type() string {
	return t.TrigvDetails.Type()
}

// Type returns the notification type identifier for TrigvDetails.
func (TrigvDetails) Type() string {
	return "trigv"
}

// String returns a string representation of the Trigv notification with the
// API key masked.
func (t Trigv) String() string {
	masked := t.TrigvDetails
	if masked.APIKey != "" {
		masked.APIKey = "***"
	}

	return fmt.Sprintf("%s, %s", formatNotification(t.Base, false), formatNotification(masked, true))
}

// UnmarshalJSON unmarshals JSON data into a Trigv notification.
func (t *Trigv) UnmarshalJSON(data []byte) error {
	detail := TrigvDetails{}
	base, err := unmarshalTo(data, &detail)
	if err != nil {
		return err
	}

	*t = Trigv{
		Base:         base,
		TrigvDetails: detail,
	}

	return nil
}

// MarshalJSON marshals the Trigv notification into JSON.
func (t Trigv) MarshalJSON() ([]byte, error) {
	return marshalJSON(t.Base, t.TrigvDetails)
}
