package notification_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/breml/go-uptime-kuma-client/notification"
)

func TestNotificationIndigo_Unmarshal(t *testing.T) {
	base := notification.Base{
		ID:        1,
		Name:      "My Indigo Alert",
		IsActive:  true,
		UserID:    "1",
		IsDefault: false,
	}

	tests := []struct {
		name string
		data []byte

		want     notification.Indigo
		wantJSON string
	}{
		{
			name: "variable only",
			data: []byte(
				`{"id":1,"name":"My Indigo Alert","active":true,"userId":1,"isDefault":false,"config":"{\"name\":\"My Indigo Alert\",\"type\":\"Indigo\",\"isDefault\":false,\"indigoUrl\":\"https://home.indigodomo.net\",\"indigoApiKey\":\"secret\",\"indigoVariableId\":123456,\"applyExisting\":false}"}`,
			),

			want: notification.Indigo{
				Base: base,
				IndigoDetails: notification.IndigoDetails{
					URL:        "https://home.indigodomo.net",
					APIKey:     "secret",
					VariableID: new(int64(123456)),
				},
			},
			wantJSON: `{"active":true,"applyExisting":false,"id":1,"indigoApiKey":"secret","indigoUrl":"https://home.indigodomo.net","indigoVariableId":123456,"isDefault":false,"name":"My Indigo Alert","type":"Indigo","userId":1}`,
		},
		{
			name: "action group only",
			data: []byte(
				`{"id":1,"name":"My Indigo Alert","active":true,"userId":1,"isDefault":false,"config":"{\"name\":\"My Indigo Alert\",\"type\":\"Indigo\",\"isDefault\":false,\"indigoUrl\":\"https://home.indigodomo.net\",\"indigoApiKey\":\"secret\",\"indigoActionGroupId\":654321,\"applyExisting\":false}"}`,
			),

			want: notification.Indigo{
				Base: base,
				IndigoDetails: notification.IndigoDetails{
					URL:           "https://home.indigodomo.net",
					APIKey:        "secret",
					ActionGroupID: new(int64(654321)),
				},
			},
			wantJSON: `{"active":true,"applyExisting":false,"id":1,"indigoActionGroupId":654321,"indigoApiKey":"secret","indigoUrl":"https://home.indigodomo.net","isDefault":false,"name":"My Indigo Alert","type":"Indigo","userId":1}`,
		},
		{
			name: "variable and action group with ignore TLS error",
			data: []byte(
				`{"id":1,"name":"My Indigo Alert","active":true,"userId":1,"isDefault":false,"config":"{\"name\":\"My Indigo Alert\",\"type\":\"Indigo\",\"isDefault\":false,\"indigoUrl\":\"https://192.168.1.10:8176\",\"indigoApiKey\":\"secret\",\"indigoIgnoreTlsError\":true,\"indigoVariableId\":123456,\"indigoActionGroupId\":654321,\"applyExisting\":false}"}`,
			),

			want: notification.Indigo{
				Base: base,
				IndigoDetails: notification.IndigoDetails{
					URL:            "https://192.168.1.10:8176",
					APIKey:         "secret",
					IgnoreTLSError: new(true),
					VariableID:     new(int64(123456)),
					ActionGroupID:  new(int64(654321)),
				},
			},
			wantJSON: `{"active":true,"applyExisting":false,"id":1,"indigoActionGroupId":654321,"indigoApiKey":"secret","indigoIgnoreTlsError":true,"indigoUrl":"https://192.168.1.10:8176","indigoVariableId":123456,"isDefault":false,"name":"My Indigo Alert","type":"Indigo","userId":1}`,
		},
		{
			name: "cleared variable ID and false ignore TLS error",
			data: []byte(
				`{"id":1,"name":"My Indigo Alert","active":true,"userId":1,"isDefault":false,"config":"{\"name\":\"My Indigo Alert\",\"type\":\"Indigo\",\"isDefault\":false,\"indigoUrl\":\"https://home.indigodomo.net\",\"indigoApiKey\":\"secret\",\"indigoIgnoreTlsError\":false,\"indigoVariableId\":\"\",\"indigoActionGroupId\":654321,\"applyExisting\":false}"}`,
			),

			want: notification.Indigo{
				Base: base,
				IndigoDetails: notification.IndigoDetails{
					URL:            "https://home.indigodomo.net",
					APIKey:         "secret",
					IgnoreTLSError: new(false),
					ActionGroupID:  new(int64(654321)),
				},
			},
			wantJSON: `{"active":true,"applyExisting":false,"id":1,"indigoActionGroupId":654321,"indigoApiKey":"secret","indigoIgnoreTlsError":false,"indigoUrl":"https://home.indigodomo.net","isDefault":false,"name":"My Indigo Alert","type":"Indigo","userId":1}`,
		},
		{
			name: "null and numeric string IDs",
			data: []byte(
				`{"id":1,"name":"My Indigo Alert","active":true,"userId":1,"isDefault":false,"config":"{\"name\":\"My Indigo Alert\",\"type\":\"Indigo\",\"isDefault\":false,\"indigoUrl\":\"https://home.indigodomo.net\",\"indigoApiKey\":\"secret\",\"indigoVariableId\":null,\"indigoActionGroupId\":\"654321\",\"applyExisting\":false}"}`,
			),

			want: notification.Indigo{
				Base: base,
				IndigoDetails: notification.IndigoDetails{
					URL:           "https://home.indigodomo.net",
					APIKey:        "secret",
					ActionGroupID: new(int64(654321)),
				},
			},
			wantJSON: `{"active":true,"applyExisting":false,"id":1,"indigoActionGroupId":654321,"indigoApiKey":"secret","indigoUrl":"https://home.indigodomo.net","isDefault":false,"name":"My Indigo Alert","type":"Indigo","userId":1}`,
		},
		{
			name: "no ID is accepted at rest",
			data: []byte(
				`{"id":1,"name":"My Indigo Alert","active":true,"userId":1,"isDefault":false,"config":"{\"name\":\"My Indigo Alert\",\"type\":\"Indigo\",\"isDefault\":false,\"indigoUrl\":\"https://home.indigodomo.net\",\"indigoApiKey\":\"secret\",\"indigoVariableId\":\"\",\"indigoActionGroupId\":\"\",\"applyExisting\":false}"}`,
			),

			want: notification.Indigo{
				Base: base,
				IndigoDetails: notification.IndigoDetails{
					URL:    "https://home.indigodomo.net",
					APIKey: "secret",
				},
			},
			wantJSON: `{"active":true,"applyExisting":false,"id":1,"indigoApiKey":"secret","indigoUrl":"https://home.indigodomo.net","isDefault":false,"name":"My Indigo Alert","type":"Indigo","userId":1}`,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			indigo := notification.Indigo{}

			err := json.Unmarshal(tc.data, &indigo)
			require.NoError(t, err)

			require.EqualExportedValues(t, tc.want, indigo)
			require.Equal(t, "Indigo", indigo.Type())

			data, err := json.Marshal(indigo)
			require.NoError(t, err)

			require.JSONEq(t, tc.wantJSON, string(data))
		})
	}
}

func TestNotificationIndigo_UnmarshalInvalidID(t *testing.T) {
	tests := []struct {
		name   string
		config string
	}{
		{
			name:   "non-numeric string variable ID",
			config: `{\"type\":\"Indigo\",\"indigoVariableId\":\"abc\"}`,
		},
		{
			name:   "boolean action group ID",
			config: `{\"type\":\"Indigo\",\"indigoActionGroupId\":true}`,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			data := []byte(
				`{"id":1,"name":"x","active":true,"userId":1,"isDefault":false,"config":"` + tc.config + `"}`,
			)

			indigo := notification.Indigo{}
			err := json.Unmarshal(data, &indigo)
			require.Error(t, err)
		})
	}
}

func TestNotificationIndigo_String(t *testing.T) {
	indigo := notification.Indigo{
		Base: notification.Base{ID: 1, Name: "My Indigo Alert"},
		IndigoDetails: notification.IndigoDetails{
			URL:        "https://home.indigodomo.net",
			APIKey:     "secret",
			VariableID: new(int64(123456)),
		},
	}

	str := indigo.String()
	require.Contains(t, str, "type: Indigo")
	require.Contains(t, str, "123456")
}
