package notification_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/breml/go-uptime-kuma-client/notification"
)

func TestNotificationKwtSMS_Unmarshal(t *testing.T) {
	base := notification.Base{
		ID:        1,
		Name:      "My kwtSMS Alert",
		IsActive:  true,
		UserID:    "1",
		IsDefault: false,
	}

	tests := []struct {
		name string
		data []byte

		want     notification.KwtSMS
		wantJSON string
	}{
		{
			name: "minimal",
			data: []byte(
				`{"id":1,"name":"My kwtSMS Alert","active":true,"userId":1,"isDefault":false,"config":"{\"name\":\"My kwtSMS Alert\",\"type\":\"kwtsms\",\"isDefault\":false,\"kwtsmsUsername\":\"api-user\",\"kwtsmsPassword\":\"secret\",\"kwtsmsToNumber\":\"96598765432\",\"applyExisting\":false}"}`,
			),

			want: notification.KwtSMS{
				Base: base,
				KwtSMSDetails: notification.KwtSMSDetails{
					Username: "api-user",
					Password: "secret",
					ToNumber: "96598765432",
				},
			},
			wantJSON: `{"active":true,"applyExisting":false,"id":1,"isDefault":false,"kwtsmsPassword":"secret","kwtsmsToNumber":"96598765432","kwtsmsUsername":"api-user","name":"My kwtSMS Alert","type":"kwtsms","userId":1}`,
		},
		{
			name: "fully populated",
			data: []byte(
				`{"id":1,"name":"My kwtSMS Alert","active":true,"userId":1,"isDefault":false,"config":"{\"name\":\"My kwtSMS Alert\",\"type\":\"kwtsms\",\"isDefault\":false,\"kwtsmsUsername\":\"api-user\",\"kwtsmsPassword\":\"secret\",\"kwtsmsToNumber\":\"96598765432, 0096512345678;96511111111\",\"kwtsmsSenderId\":\"MY-SENDER\",\"kwtsmsTestMode\":true,\"applyExisting\":false}"}`,
			),

			want: notification.KwtSMS{
				Base: base,
				KwtSMSDetails: notification.KwtSMSDetails{
					Username: "api-user",
					Password: "secret",
					ToNumber: "96598765432, 0096512345678;96511111111",
					SenderID: new("MY-SENDER"),
					TestMode: new(true),
				},
			},
			wantJSON: `{"active":true,"applyExisting":false,"id":1,"isDefault":false,"kwtsmsPassword":"secret","kwtsmsSenderId":"MY-SENDER","kwtsmsTestMode":true,"kwtsmsToNumber":"96598765432, 0096512345678;96511111111","kwtsmsUsername":"api-user","name":"My kwtSMS Alert","type":"kwtsms","userId":1}`,
		},
		{
			name: "empty sender ID and test mode off",
			data: []byte(
				`{"id":1,"name":"My kwtSMS Alert","active":true,"userId":1,"isDefault":false,"config":"{\"name\":\"My kwtSMS Alert\",\"type\":\"kwtsms\",\"isDefault\":false,\"kwtsmsUsername\":\"api-user\",\"kwtsmsPassword\":\"secret\",\"kwtsmsToNumber\":\"96598765432\",\"kwtsmsSenderId\":\"\",\"kwtsmsTestMode\":false,\"applyExisting\":false}"}`,
			),

			want: notification.KwtSMS{
				Base: base,
				KwtSMSDetails: notification.KwtSMSDetails{
					Username: "api-user",
					Password: "secret",
					ToNumber: "96598765432",
					SenderID: new(""),
					TestMode: new(false),
				},
			},
			wantJSON: `{"active":true,"applyExisting":false,"id":1,"isDefault":false,"kwtsmsPassword":"secret","kwtsmsSenderId":"","kwtsmsTestMode":false,"kwtsmsToNumber":"96598765432","kwtsmsUsername":"api-user","name":"My kwtSMS Alert","type":"kwtsms","userId":1}`,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			kwtsms := notification.KwtSMS{}

			err := json.Unmarshal(tc.data, &kwtsms)
			require.NoError(t, err)

			require.EqualExportedValues(t, tc.want, kwtsms)
			require.Equal(t, "kwtsms", kwtsms.Type())

			data, err := json.Marshal(kwtsms)
			require.NoError(t, err)

			require.JSONEq(t, tc.wantJSON, string(data))
		})
	}
}

func TestNotificationKwtSMS_String(t *testing.T) {
	kwtsms := notification.KwtSMS{
		Base: notification.Base{ID: 1, Name: "My kwtSMS Alert"},
		KwtSMSDetails: notification.KwtSMSDetails{
			Username: "api-user",
			Password: "secret",
			ToNumber: "96598765432",
		},
	}

	str := kwtsms.String()
	require.Contains(t, str, "type: kwtsms")
	require.Contains(t, str, "96598765432")
	require.NotContains(t, str, "secret")
}
