package notification

import (
	"fmt"
)

// KwtSMS represents a kwtSMS notification provider, new in Uptime Kuma 3.0.
// kwtSMS (https://www.kwtsms.com/) is an SMS gateway in Kuwait. The server
// strips emoji and invisible characters from the message before it is sent,
// since a single emoji would switch the whole SMS to Unicode.
type KwtSMS struct {
	Base
	KwtSMSDetails
}

// KwtSMSDetails contains the configuration fields for kwtSMS notifications.
type KwtSMSDetails struct {
	// Username is the kwtSMS API username.
	Username string `json:"kwtsmsUsername"`
	// Password is the kwtSMS API password. It is a secret, the Uptime Kuma
	// form masks it.
	Password string `json:"kwtsmsPassword"`
	// ToNumber holds one or more recipient phone numbers in international
	// format, separated by comma, semicolon or newline. The server converts
	// Arabic-Indic and Persian digits, drops every other non-digit character
	// and a leading "00", keeps the numbers of 7 to 15 digits, removes
	// duplicates and sends in batches of 200 numbers. The numbers are checked
	// only when a notification is sent: the server rejects it then if no
	// number remains.
	ToNumber string `json:"kwtsmsToNumber"`
	// SenderID is the sender ID shown to the recipient. The Uptime Kuma form
	// limits it to 11 characters. If unset or empty, the server falls back to
	// "KWT-SMS".
	SenderID *string `json:"kwtsmsSenderId,omitempty"`
	// TestMode sends the messages in the test mode of the kwtSMS API, which
	// accepts them without delivering them.
	TestMode *bool `json:"kwtsmsTestMode,omitempty"`
}

// Type returns the notification type identifier for KwtSMS.
func (k KwtSMS) Type() string {
	return k.KwtSMSDetails.Type()
}

// Type returns the notification type identifier for KwtSMSDetails.
//
// Note: this is the provider name of Uptime Kuma
// (server/notification-providers/kwtsms.js) and deliberately does not follow
// the casing of the Go type. Do not "fix" it, the server dispatches on this
// exact string.
func (KwtSMSDetails) Type() string {
	return "kwtsms"
}

// String returns a string representation of the kwtSMS notification with the
// password masked.
func (k KwtSMS) String() string {
	masked := k.KwtSMSDetails
	if masked.Password != "" {
		masked.Password = "***"
	}

	return fmt.Sprintf("%s, %s", formatNotification(k.Base, false), formatNotification(masked, true))
}

// UnmarshalJSON unmarshals JSON data into a kwtSMS notification.
func (k *KwtSMS) UnmarshalJSON(data []byte) error {
	detail := KwtSMSDetails{}
	base, err := unmarshalTo(data, &detail)
	if err != nil {
		return err
	}

	*k = KwtSMS{
		Base:          base,
		KwtSMSDetails: detail,
	}

	return nil
}

// MarshalJSON marshals the kwtSMS notification into JSON.
func (k KwtSMS) MarshalJSON() ([]byte, error) {
	return marshalJSON(k.Base, k.KwtSMSDetails)
}
