package notification_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/breml/go-uptime-kuma-client/notification"
)

func TestNotificationMicrosoftGraph_Unmarshal(t *testing.T) {
	base := notification.Base{
		ID:        1,
		Name:      "My Microsoft Graph Alert",
		IsActive:  true,
		UserID:    "1",
		IsDefault: false,
	}

	tests := []struct {
		name string
		data []byte

		want     notification.MicrosoftGraph
		wantJSON string
	}{
		{
			name: "minimal",
			data: []byte(
				`{"id":1,"name":"My Microsoft Graph Alert","active":true,"userId":1,"isDefault":false,"config":"{\"name\":\"My Microsoft Graph Alert\",\"type\":\"MicrosoftGraph\",\"isDefault\":false,\"msGraphTenantId\":\"contoso.onmicrosoft.com\",\"msGraphClientId\":\"00000000-0000-0000-0000-000000000001\",\"msGraphClientSecret\":\"secret\",\"msGraphMailbox\":\"alerts@contoso.com\",\"msGraphTo\":\"ops@contoso.com\",\"applyExisting\":false}"}`,
			),

			want: notification.MicrosoftGraph{
				Base: base,
				MicrosoftGraphDetails: notification.MicrosoftGraphDetails{
					TenantID:     "contoso.onmicrosoft.com",
					ClientID:     "00000000-0000-0000-0000-000000000001",
					ClientSecret: "secret",
					Mailbox:      "alerts@contoso.com",
					To:           new("ops@contoso.com"),
				},
			},
			wantJSON: `{"active":true,"applyExisting":false,"id":1,"isDefault":false,"msGraphClientId":"00000000-0000-0000-0000-000000000001","msGraphClientSecret":"secret","msGraphMailbox":"alerts@contoso.com","msGraphTenantId":"contoso.onmicrosoft.com","msGraphTo":"ops@contoso.com","name":"My Microsoft Graph Alert","type":"MicrosoftGraph","userId":1}`,
		},
		{
			name: "BCC only",
			data: []byte(
				`{"id":1,"name":"My Microsoft Graph Alert","active":true,"userId":1,"isDefault":false,"config":"{\"name\":\"My Microsoft Graph Alert\",\"type\":\"MicrosoftGraph\",\"isDefault\":false,\"msGraphTenantId\":\"contoso.onmicrosoft.com\",\"msGraphClientId\":\"00000000-0000-0000-0000-000000000001\",\"msGraphClientSecret\":\"secret\",\"msGraphMailbox\":\"alerts@contoso.com\",\"msGraphTo\":\"\",\"msGraphCC\":\"\",\"msGraphBCC\":\"a@contoso.com; b@contoso.com\",\"applyExisting\":false}"}`,
			),

			want: notification.MicrosoftGraph{
				Base: base,
				MicrosoftGraphDetails: notification.MicrosoftGraphDetails{
					TenantID:     "contoso.onmicrosoft.com",
					ClientID:     "00000000-0000-0000-0000-000000000001",
					ClientSecret: "secret",
					Mailbox:      "alerts@contoso.com",
					To:           new(""),
					CC:           new(""),
					BCC:          new("a@contoso.com; b@contoso.com"),
				},
			},
			wantJSON: `{"active":true,"applyExisting":false,"id":1,"isDefault":false,"msGraphBCC":"a@contoso.com; b@contoso.com","msGraphCC":"","msGraphClientId":"00000000-0000-0000-0000-000000000001","msGraphClientSecret":"secret","msGraphMailbox":"alerts@contoso.com","msGraphTenantId":"contoso.onmicrosoft.com","msGraphTo":"","name":"My Microsoft Graph Alert","type":"MicrosoftGraph","userId":1}`,
		},
		{
			name: "templates and HTML body",
			data: []byte(
				`{"id":1,"name":"My Microsoft Graph Alert","active":true,"userId":1,"isDefault":false,"config":"{\"name\":\"My Microsoft Graph Alert\",\"type\":\"MicrosoftGraph\",\"isDefault\":false,\"msGraphTenantId\":\"contoso.onmicrosoft.com\",\"msGraphClientId\":\"00000000-0000-0000-0000-000000000001\",\"msGraphClientSecret\":\"secret\",\"msGraphMailbox\":\"alerts@contoso.com\",\"msGraphTo\":\"ops@contoso.com,dev@contoso.com\",\"msGraphCC\":\"lead@contoso.com\",\"customSubject\":\"{{ monitorJSON['name'] }} is {{ status }}\",\"customBody\":\"<p>{{ msg }}</p>\",\"htmlBody\":true,\"applyExisting\":false}"}`,
			),

			want: notification.MicrosoftGraph{
				Base: base,
				MicrosoftGraphDetails: notification.MicrosoftGraphDetails{
					TenantID:      "contoso.onmicrosoft.com",
					ClientID:      "00000000-0000-0000-0000-000000000001",
					ClientSecret:  "secret",
					Mailbox:       "alerts@contoso.com",
					To:            new("ops@contoso.com,dev@contoso.com"),
					CC:            new("lead@contoso.com"),
					CustomSubject: new("{{ monitorJSON['name'] }} is {{ status }}"),
					CustomBody:    new("<p>{{ msg }}</p>"),
					HTMLBody:      new(true),
				},
			},
			wantJSON: `{"active":true,"applyExisting":false,"customBody":"<p>{{ msg }}</p>","customSubject":"{{ monitorJSON['name'] }} is {{ status }}","htmlBody":true,"id":1,"isDefault":false,"msGraphCC":"lead@contoso.com","msGraphClientId":"00000000-0000-0000-0000-000000000001","msGraphClientSecret":"secret","msGraphMailbox":"alerts@contoso.com","msGraphTenantId":"contoso.onmicrosoft.com","msGraphTo":"ops@contoso.com,dev@contoso.com","name":"My Microsoft Graph Alert","type":"MicrosoftGraph","userId":1}`,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			msGraph := notification.MicrosoftGraph{}

			err := json.Unmarshal(tc.data, &msGraph)
			require.NoError(t, err)

			require.EqualExportedValues(t, tc.want, msGraph)
			require.Equal(t, "MicrosoftGraph", msGraph.Type())

			data, err := json.Marshal(msGraph)
			require.NoError(t, err)

			require.JSONEq(t, tc.wantJSON, string(data))
		})
	}
}

func TestNotificationMicrosoftGraph_String(t *testing.T) {
	msGraph := notification.MicrosoftGraph{
		Base: notification.Base{ID: 1, Name: "My Microsoft Graph Alert"},
		MicrosoftGraphDetails: notification.MicrosoftGraphDetails{
			TenantID:     "contoso.onmicrosoft.com",
			ClientID:     "00000000-0000-0000-0000-000000000001",
			ClientSecret: "secret",
			Mailbox:      "alerts@contoso.com",
		},
	}

	str := msGraph.String()
	require.Contains(t, str, "type: MicrosoftGraph")
	require.Contains(t, str, "alerts@contoso.com")
	require.NotContains(t, str, "secret")
}
