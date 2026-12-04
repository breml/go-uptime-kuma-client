package notification

import (
	"fmt"
)

// OpsiMate represents an OpsiMate notification provider, new in Uptime Kuma
// 3.0. It posts the heartbeat, the monitor and the message to the custom alert
// endpoint of an OpsiMate server.
type OpsiMate struct {
	Base
	OpsiMateDetails
}

// OpsiMateDetails contains the configuration fields for OpsiMate
// notifications.
type OpsiMateDetails struct {
	// URL is the base URL of the OpsiMate API, the port of the OpsiMate
	// server (e.g. https://opsimate.example.com:3001), not the one of its web
	// UI. The server strips one trailing slash and appends
	// /api/v1/alerts/custom/uptimekuma. The Uptime Kuma form requires it, the
	// server does not check it.
	URL string `json:"opsimateURL"`
	// APIToken is the API_TOKEN setting of the OpsiMate server and is sent in
	// the x-api-token header. It is a secret, the Uptime Kuma form masks it.
	// The form requires it, the server does not check it.
	APIToken string `json:"opsimateAPIToken"`
}

// Type returns the notification type identifier for OpsiMate.
func (o OpsiMate) Type() string {
	return o.OpsiMateDetails.Type()
}

// Type returns the notification type identifier for OpsiMateDetails.
func (OpsiMateDetails) Type() string {
	return "OpsiMate"
}

// String returns a string representation of the OpsiMate notification with
// the API token masked.
func (o OpsiMate) String() string {
	masked := o.OpsiMateDetails
	if masked.APIToken != "" {
		masked.APIToken = "***"
	}

	return fmt.Sprintf("%s, %s", formatNotification(o.Base, false), formatNotification(masked, true))
}

// UnmarshalJSON unmarshals JSON data into an OpsiMate notification.
func (o *OpsiMate) UnmarshalJSON(data []byte) error {
	detail := OpsiMateDetails{}
	base, err := unmarshalTo(data, &detail)
	if err != nil {
		return err
	}

	*o = OpsiMate{
		Base:            base,
		OpsiMateDetails: detail,
	}

	return nil
}

// MarshalJSON marshals the OpsiMate notification into JSON.
func (o OpsiMate) MarshalJSON() ([]byte, error) {
	return marshalJSON(o.Base, o.OpsiMateDetails)
}
