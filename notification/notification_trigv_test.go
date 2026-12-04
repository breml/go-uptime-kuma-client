package notification_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/breml/go-uptime-kuma-client/notification"
)

func TestNotificationTrigv_Unmarshal(t *testing.T) {
	base := notification.Base{
		ID:        1,
		Name:      "My Trigv Alert",
		IsActive:  true,
		UserID:    "1",
		IsDefault: false,
	}

	tests := []struct {
		name string
		data []byte

		want     notification.Trigv
		wantJSON string
	}{
		{
			name: "with channel",
			data: []byte(
				`{"id":1,"name":"My Trigv Alert","active":true,"userId":1,"isDefault":false,"config":"{\"name\":\"My Trigv Alert\",\"type\":\"trigv\",\"isDefault\":false,\"trigvApiKey\":\"key\",\"trigvChannel\":\"alerts\",\"applyExisting\":false}"}`,
			),

			want: notification.Trigv{
				Base: base,
				TrigvDetails: notification.TrigvDetails{
					APIKey:  "key",
					Channel: new("alerts"),
				},
			},
			wantJSON: `{"active":true,"applyExisting":false,"id":1,"isDefault":false,"name":"My Trigv Alert","trigvApiKey":"key","trigvChannel":"alerts","type":"trigv","userId":1}`,
		},
		{
			name: "without channel",
			data: []byte(
				`{"id":1,"name":"My Trigv Alert","active":true,"userId":1,"isDefault":false,"config":"{\"name\":\"My Trigv Alert\",\"type\":\"trigv\",\"isDefault\":false,\"trigvApiKey\":\"key\",\"applyExisting\":false}"}`,
			),

			want: notification.Trigv{
				Base: base,
				TrigvDetails: notification.TrigvDetails{
					APIKey: "key",
				},
			},
			wantJSON: `{"active":true,"applyExisting":false,"id":1,"isDefault":false,"name":"My Trigv Alert","trigvApiKey":"key","type":"trigv","userId":1}`,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			trigv := notification.Trigv{}

			err := json.Unmarshal(tc.data, &trigv)
			require.NoError(t, err)

			require.EqualExportedValues(t, tc.want, trigv)
			require.Equal(t, "trigv", trigv.Type())

			data, err := json.Marshal(trigv)
			require.NoError(t, err)

			require.JSONEq(t, tc.wantJSON, string(data))
		})
	}
}

func TestNotificationTrigv_String(t *testing.T) {
	trigv := notification.Trigv{
		Base: notification.Base{ID: 1, Name: "My Trigv Alert"},
		TrigvDetails: notification.TrigvDetails{
			APIKey:  "secret-key",
			Channel: new("alerts"),
		},
	}

	str := trigv.String()
	require.Contains(t, str, "type: trigv")
	require.Contains(t, str, "alerts")
	require.NotContains(t, str, "secret-key")
	require.Contains(t, str, `trigvApiKey: "***"`)

	trigv.APIKey = ""
	str = trigv.String()
	require.Contains(t, str, `trigvApiKey: ""`)
}
