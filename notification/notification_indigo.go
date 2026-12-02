package notification

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strconv"
)

// Indigo represents an Indigo notification provider, new in Uptime Kuma 3.0.
// Indigo (https://www.indigodomo.com/) is a home automation server. The
// provider writes the alert message to an Indigo variable, executes an action
// group, or both.
type Indigo struct {
	Base
	IndigoDetails
}

// IndigoDetails contains the configuration fields for Indigo notifications.
//
// At least one of VariableID and ActionGroupID is required. A set ID must be at
// least 1, the server treats an ID of 0 as unset. The server checks this only
// when a notification is sent, a configuration without a usable ID is accepted
// on create and update. With both set, the variable is written before
// the action group runs, so the action group can read the message.
type IndigoDetails struct {
	// URL is the base URL of the Indigo Reflector or Web Server. The server
	// trims it, strips trailing slashes and posts to <URL>/v2/api/command.
	URL string `json:"indigoUrl"`
	// APIKey authenticates against Indigo as a bearer token. It is a secret,
	// the Uptime Kuma form masks it.
	APIKey string `json:"indigoApiKey"`
	// IgnoreTLSError skips the certificate verification, for the self-signed
	// certificate of an Indigo Web Server on the LAN.
	IgnoreTLSError *bool `json:"indigoIgnoreTlsError,omitempty"`
	// VariableID is the Indigo variable that receives the alert message.
	VariableID *int64 `json:"indigoVariableId,omitempty"`
	// ActionGroupID is the Indigo action group to execute.
	ActionGroupID *int64 `json:"indigoActionGroupId,omitempty"`
}

// Type returns the notification type.
func (i Indigo) Type() string {
	return i.IndigoDetails.Type()
}

// Type returns the notification type.
func (IndigoDetails) Type() string {
	return "Indigo"
}

// String returns a string representation of the notification.
func (i Indigo) String() string {
	return fmt.Sprintf("%s, %s", formatNotification(i.Base, false), formatNotification(i.IndigoDetails, true))
}

// UnmarshalJSON unmarshals a JSON byte slice into a notification.
func (i *Indigo) UnmarshalJSON(data []byte) error {
	detail := IndigoDetails{}
	base, err := unmarshalTo(data, &detail)
	if err != nil {
		return err
	}

	*i = Indigo{
		Base:          base,
		IndigoDetails: detail,
	}

	return nil
}

// MarshalJSON marshals a notification into a JSON byte slice.
func (i Indigo) MarshalJSON() ([]byte, error) {
	return marshalJSON(i.Base, i.IndigoDetails)
}

// UnmarshalJSON unmarshals the Indigo configuration.
//
// The Uptime Kuma form stores an ID as a JSON number, but as an empty string
// once the input is cleared. Such an ID is decoded as unset, the way the
// server treats it. A numeric string is decoded as its number.
func (d *IndigoDetails) UnmarshalJSON(data []byte) error {
	type plain IndigoDetails

	aux := struct {
		*plain

		VariableID    json.RawMessage `json:"indigoVariableId"`
		ActionGroupID json.RawMessage `json:"indigoActionGroupId"`
	}{
		plain: (*plain)(d),
	}

	err := json.Unmarshal(data, &aux)
	if err != nil {
		return fmt.Errorf("unmarshal indigo details: %w", err)
	}

	d.VariableID, err = decodeIndigoID(aux.VariableID)
	if err != nil {
		return fmt.Errorf("indigoVariableId: %w", err)
	}

	d.ActionGroupID, err = decodeIndigoID(aux.ActionGroupID)
	if err != nil {
		return fmt.Errorf("indigoActionGroupId: %w", err)
	}

	return nil
}

// decodeIndigoID decodes an Indigo object ID: a number, a numeric string, or
// an empty string, null or absent for an unset ID.
func decodeIndigoID(raw json.RawMessage) (*int64, error) {
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return nil, nil //nolint:nilnil // an unset ID is not an error.
	}

	var id int64

	err := json.Unmarshal(raw, &id)
	if err == nil {
		return &id, nil
	}

	var str string

	strErr := json.Unmarshal(raw, &str)
	if strErr != nil {
		return nil, fmt.Errorf("decode id: %w", err)
	}

	if str == "" {
		return nil, nil //nolint:nilnil // a cleared input is an unset ID.
	}

	id, err = strconv.ParseInt(str, 10, 64)
	if err != nil {
		return nil, fmt.Errorf("decode id: %w", err)
	}

	return &id, nil
}
