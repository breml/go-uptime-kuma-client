package notification_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/breml/go-uptime-kuma-client/notification"
)

func TestNotificationOpsiMate_Unmarshal(t *testing.T) {
	base := notification.Base{
		ID:        1,
		Name:      "My OpsiMate Alert",
		IsActive:  true,
		UserID:    "1",
		IsDefault: false,
	}

	tests := []struct {
		name string
		data []byte

		want     notification.OpsiMate
		wantJSON string
	}{
		{
			name: "success",
			data: []byte(
				`{"id":1,"name":"My OpsiMate Alert","active":true,"userId":1,"isDefault":false,"config":"{\"name\":\"My OpsiMate Alert\",\"type\":\"OpsiMate\",\"isDefault\":false,\"opsimateURL\":\"https://opsimate.example.com:3001/\",\"opsimateAPIToken\":\"token\",\"applyExisting\":false}"}`,
			),

			want: notification.OpsiMate{
				Base: base,
				OpsiMateDetails: notification.OpsiMateDetails{
					URL:      "https://opsimate.example.com:3001/",
					APIToken: "token",
				},
			},
			wantJSON: `{"active":true,"applyExisting":false,"id":1,"isDefault":false,"name":"My OpsiMate Alert","opsimateAPIToken":"token","opsimateURL":"https://opsimate.example.com:3001/","type":"OpsiMate","userId":1}`,
		},
		{
			name: "empty fields are kept",
			data: []byte(
				`{"id":1,"name":"My OpsiMate Alert","active":true,"userId":1,"isDefault":false,"config":"{\"name\":\"My OpsiMate Alert\",\"type\":\"OpsiMate\",\"isDefault\":false,\"opsimateURL\":\"\",\"opsimateAPIToken\":\"\",\"applyExisting\":false}"}`,
			),

			want: notification.OpsiMate{
				Base: base,
			},
			wantJSON: `{"active":true,"applyExisting":false,"id":1,"isDefault":false,"name":"My OpsiMate Alert","opsimateAPIToken":"","opsimateURL":"","type":"OpsiMate","userId":1}`,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			opsimate := notification.OpsiMate{}

			err := json.Unmarshal(tc.data, &opsimate)
			require.NoError(t, err)

			require.EqualExportedValues(t, tc.want, opsimate)
			require.Equal(t, "OpsiMate", opsimate.Type())

			data, err := json.Marshal(opsimate)
			require.NoError(t, err)

			require.JSONEq(t, tc.wantJSON, string(data))
		})
	}
}

func TestNotificationOpsiMate_String(t *testing.T) {
	opsimate := notification.OpsiMate{
		Base: notification.Base{ID: 1, Name: "My OpsiMate Alert"},
		OpsiMateDetails: notification.OpsiMateDetails{
			URL:      "https://opsimate.example.com",
			APIToken: "secret-token",
		},
	}

	str := opsimate.String()
	require.Contains(t, str, "type: OpsiMate")
	require.Contains(t, str, "https://opsimate.example.com")
	require.NotContains(t, str, "secret-token")
	require.Contains(t, str, `opsimateAPIToken: "***"`)

	opsimate.APIToken = ""
	str = opsimate.String()
	require.Contains(t, str, `opsimateAPIToken: ""`)
}
