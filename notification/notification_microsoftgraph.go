package notification

import (
	"fmt"
)

// MicrosoftGraph represents a Microsoft Graph notification provider, new in
// Uptime Kuma 3.0. It sends e-mail through the Microsoft Graph sendMail
// endpoint and authenticates with the OAuth2 client credentials flow.
//
// The app registration needs the Mail.Send application permission with admin
// consent, or an Exchange Online application RBAC assignment that allows it to
// send as the mailbox.
type MicrosoftGraph struct {
	Base
	MicrosoftGraphDetails
}

// MicrosoftGraphDetails contains the configuration fields for Microsoft Graph
// notifications.
//
// To, CC and BCC each hold addresses separated by comma or semicolon. At least
// one of them must contain an address. The server checks this only when a
// notification is sent.
type MicrosoftGraphDetails struct {
	// TenantID is the Microsoft Entra tenant ID or a domain of the tenant. The
	// server trims it.
	TenantID string `json:"msGraphTenantId"`
	// ClientID is the application (client) ID of the app registration. The
	// server trims it.
	ClientID string `json:"msGraphClientId"`
	// ClientSecret is the client secret of the app registration. The server
	// does not trim it.
	ClientSecret string `json:"msGraphClientSecret"`
	// Mailbox is the sender mailbox. The server rejects a notification if it
	// is empty after trimming.
	Mailbox string `json:"msGraphMailbox"`
	// To holds the recipient addresses.
	To *string `json:"msGraphTo,omitempty"`
	// CC holds the carbon copy recipient addresses.
	CC *string `json:"msGraphCC,omitempty"`
	// BCC holds the blind carbon copy recipient addresses.
	BCC *string `json:"msGraphBCC,omitempty"`
	// CustomSubject is the subject template. If unset or empty after trimming,
	// the server uses the message as subject. The server renders it only for
	// a heartbeat with a monitor or a test notification.
	CustomSubject *string `json:"customSubject,omitempty"`
	// CustomBody is the body template. If unset or empty after trimming, the
	// server uses the message as body. The server renders it only for a
	// heartbeat with a monitor or a test notification.
	CustomBody *string `json:"customBody,omitempty"`
	// HTMLBody sends the body as HTML. It has an effect only with a non-empty
	// CustomBody.
	HTMLBody *bool `json:"htmlBody,omitempty"`
}

// Type returns the notification type identifier for MicrosoftGraph.
func (m MicrosoftGraph) Type() string {
	return m.MicrosoftGraphDetails.Type()
}

// Type returns the notification type identifier for MicrosoftGraphDetails.
func (MicrosoftGraphDetails) Type() string {
	return "MicrosoftGraph"
}

// String returns a string representation of the Microsoft Graph notification
// with the client secret masked.
func (m MicrosoftGraph) String() string {
	masked := m.MicrosoftGraphDetails
	if masked.ClientSecret != "" {
		masked.ClientSecret = "***"
	}

	return fmt.Sprintf("%s, %s", formatNotification(m.Base, false), formatNotification(masked, true))
}

// UnmarshalJSON unmarshals JSON data into a Microsoft Graph notification.
func (m *MicrosoftGraph) UnmarshalJSON(data []byte) error {
	detail := MicrosoftGraphDetails{}
	base, err := unmarshalTo(data, &detail)
	if err != nil {
		return err
	}

	*m = MicrosoftGraph{
		Base:                  base,
		MicrosoftGraphDetails: detail,
	}

	return nil
}

// MarshalJSON marshals the Microsoft Graph notification into JSON.
func (m MicrosoftGraph) MarshalJSON() ([]byte, error) {
	return marshalJSON(m.Base, m.MicrosoftGraphDetails)
}
