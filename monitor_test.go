package kuma_test

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	kuma "github.com/breml/go-uptime-kuma-client"
	"github.com/breml/go-uptime-kuma-client/dockerhost"
	"github.com/breml/go-uptime-kuma-client/monitor"
)

// monitorTestCase defines a single monitor type's CRUD test scenario.
type monitorTestCase struct {
	name              string                                                   // Test name (e.g., "HTTP", "Ping")
	create            monitor.Monitor                                          // Monitor to create
	updateFunc        func(monitor.Monitor)                                    // Function to modify monitor for update test
	verifyCreatedFunc func(t *testing.T, actual monitor.Monitor, id int64)     // Function to verify created monitor
	createTypedFunc   func(t *testing.T, base monitor.Monitor) monitor.Monitor // Function to create typed monitor
	verifyUpdatedFunc func(t *testing.T, actual monitor.Monitor)               // Function to verify updated monitor
	testPauseResume   bool                                                     // Whether to test pause/resume functionality
}

func TestMonitorCRUD(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test")
	}

	testCases := []monitorTestCase{
		{
			name: "HTTP",
			create: &monitor.HTTP{
				Base: monitor.Base{
					Name:           "Test HTTP Monitor",
					Interval:       60,
					RetryInterval:  60,
					ResendInterval: 0,
					MaxRetries:     3,
					UpsideDown:     false,
					IsActive:       true,
				},
				HTTPDetails: monitor.HTTPDetails{
					URL:                 "https://httpbin.org/status/200",
					Timeout:             48,
					Method:              "GET",
					ExpiryNotification:  false,
					IgnoreTLS:           false,
					MaxRedirects:        10,
					AcceptedStatusCodes: []string{"200-299"},
					AuthMethod:          monitor.AuthMethodNone,
				},
				IPFamilyDetails: monitor.IPFamilyDetails{
					IPFamily: monitor.IPFamilyIPv4,
				},
			},
			updateFunc: func(m monitor.Monitor) {
				http, ok := m.(*monitor.HTTP)
				if !ok {
					panic("failed to assert HTTP monitor")
				}

				http.Name = "Updated HTTP Monitor"
				http.URL = "https://httpbin.org/status/201"
				http.DomainExpiryNotification = true
				http.IPFamily = monitor.IPFamilyIPv6
			},
			verifyCreatedFunc: func(t *testing.T, actual monitor.Monitor, id int64) {
				t.Helper()
				var http monitor.HTTP
				err := actual.As(&http)
				require.NoError(t, err)
				require.Equal(t, id, http.ID)
				require.Equal(t, "Test HTTP Monitor", http.Name)
				require.Equal(t, monitor.IPFamilyIPv4, http.IPFamily)
			},
			createTypedFunc: func(t *testing.T, base monitor.Monitor) monitor.Monitor {
				t.Helper()
				var http monitor.HTTP
				err := base.As(&http)
				require.NoError(t, err)
				return &http
			},
			verifyUpdatedFunc: func(t *testing.T, actual monitor.Monitor) {
				t.Helper()
				var http monitor.HTTP
				err := actual.As(&http)
				require.NoError(t, err)
				require.Equal(t, "Updated HTTP Monitor", http.Name)
				require.Equal(t, "https://httpbin.org/status/201", http.URL)
				require.True(t, http.DomainExpiryNotification)
				require.Equal(t, monitor.IPFamilyIPv6, http.IPFamily)
			},
			testPauseResume: true,
		},
		{
			name: "Monitor Group",
			create: &monitor.Group{
				Base: monitor.Base{
					Name:           "Test Monitor Group",
					Interval:       60,
					RetryInterval:  60,
					ResendInterval: 0,
					MaxRetries:     0,
					UpsideDown:     false,
					IsActive:       true,
				},
			},
			updateFunc: func(m monitor.Monitor) {
				group, ok := m.(*monitor.Group)
				if !ok {
					panic("failed to assert Group monitor")
				}

				group.Name = "Updated Monitor Group"
			},
			verifyCreatedFunc: func(t *testing.T, actual monitor.Monitor, id int64) {
				t.Helper()
				var group monitor.Group
				err := actual.As(&group)
				require.NoError(t, err)
				require.Equal(t, id, group.ID)
				require.Equal(t, "Test Monitor Group", group.Name)
			},
			createTypedFunc: func(t *testing.T, base monitor.Monitor) monitor.Monitor {
				t.Helper()
				var group monitor.Group
				err := base.As(&group)
				require.NoError(t, err)
				return &group
			},
			verifyUpdatedFunc: func(t *testing.T, actual monitor.Monitor) {
				t.Helper()
				var group monitor.Group
				err := actual.As(&group)
				require.NoError(t, err)
				require.Equal(t, "Updated Monitor Group", group.Name)
			},
			testPauseResume: true,
		},
		{
			name: "Ping",
			create: &monitor.Ping{
				Base: monitor.Base{
					Name:           "Test Ping Monitor",
					Interval:       60,
					RetryInterval:  60,
					ResendInterval: 0,
					MaxRetries:     3,
					UpsideDown:     false,
					IsActive:       true,
				},
				PingDetails: monitor.PingDetails{
					Hostname:   "8.8.8.8",
					PacketSize: 56,
					Timeout:    new(float64(48)),
				},
			},
			updateFunc: func(m monitor.Monitor) {
				ping, ok := m.(*monitor.Ping)
				if !ok {
					panic("failed to assert Ping monitor")
				}

				ping.Name = "Updated Ping Monitor"
				ping.Hostname = "1.1.1.1"
				ping.PacketSize = 64
				ping.DomainExpiryNotification = true
			},
			verifyCreatedFunc: func(t *testing.T, actual monitor.Monitor, id int64) {
				t.Helper()
				var ping monitor.Ping
				err := actual.As(&ping)
				require.NoError(t, err)
				require.Equal(t, id, ping.ID)
				require.Equal(t, "Test Ping Monitor", ping.Name)
			},
			createTypedFunc: func(t *testing.T, base monitor.Monitor) monitor.Monitor {
				t.Helper()
				var ping monitor.Ping
				err := base.As(&ping)
				require.NoError(t, err)
				return &ping
			},
			verifyUpdatedFunc: func(t *testing.T, actual monitor.Monitor) {
				t.Helper()
				var ping monitor.Ping
				err := actual.As(&ping)
				require.NoError(t, err)
				require.Equal(t, "Updated Ping Monitor", ping.Name)
				require.Equal(t, "1.1.1.1", ping.Hostname)
				require.Equal(t, 64, ping.PacketSize)
				require.True(t, ping.DomainExpiryNotification)
			},
			testPauseResume: true,
		},
		{
			name: "Push",
			create: &monitor.Push{
				Base: monitor.Base{
					Name:           "Test Push Monitor",
					Interval:       60,
					RetryInterval:  60,
					ResendInterval: 0,
					MaxRetries:     0,
					UpsideDown:     false,
					IsActive:       true,
				},
				PushDetails: monitor.PushDetails{
					PushToken: "testtoken123",
				},
			},
			updateFunc: func(m monitor.Monitor) {
				push, ok := m.(*monitor.Push)
				if !ok {
					panic("failed to assert Push monitor")
				}

				push.Name = "Updated Push Monitor"
			},
			verifyCreatedFunc: func(t *testing.T, actual monitor.Monitor, id int64) {
				t.Helper()
				var push monitor.Push
				err := actual.As(&push)
				require.NoError(t, err)
				require.Equal(t, id, push.ID)
				require.Equal(t, "Test Push Monitor", push.Name)
				require.NotEmpty(t, push.PushToken)
			},
			createTypedFunc: func(t *testing.T, base monitor.Monitor) monitor.Monitor {
				t.Helper()
				var push monitor.Push
				err := base.As(&push)
				require.NoError(t, err)
				return &push
			},
			verifyUpdatedFunc: func(t *testing.T, actual monitor.Monitor) {
				t.Helper()
				var push monitor.Push
				err := actual.As(&push)
				require.NoError(t, err)
				require.Equal(t, "Updated Push Monitor", push.Name)
			},
			testPauseResume: false,
		},
		{
			name: "TCP Port",
			create: &monitor.TCPPort{
				Base: monitor.Base{
					Name:           "Test TCP Port Monitor",
					Interval:       60,
					RetryInterval:  60,
					ResendInterval: 0,
					MaxRetries:     3,
					UpsideDown:     false,
					IsActive:       true,
				},
				TCPPortDetails: monitor.TCPPortDetails{
					Hostname: "example.com",
					Port:     443,
				},
			},
			updateFunc: func(m monitor.Monitor) {
				tcp, ok := m.(*monitor.TCPPort)
				if !ok {
					panic("failed to assert TCPPort monitor")
				}

				tcp.Name = "Updated TCP Port Monitor"
				tcp.Hostname = "cloudflare.com"
				tcp.Port = 465
				tcp.DomainExpiryNotification = true
			},
			verifyCreatedFunc: func(t *testing.T, actual monitor.Monitor, id int64) {
				t.Helper()
				var tcp monitor.TCPPort
				err := actual.As(&tcp)
				require.NoError(t, err)
				require.Equal(t, id, tcp.ID)
				require.Equal(t, "Test TCP Port Monitor", tcp.Name)
			},
			createTypedFunc: func(t *testing.T, base monitor.Monitor) monitor.Monitor {
				t.Helper()
				var tcp monitor.TCPPort
				err := base.As(&tcp)
				require.NoError(t, err)
				return &tcp
			},
			verifyUpdatedFunc: func(t *testing.T, actual monitor.Monitor) {
				t.Helper()
				var tcp monitor.TCPPort
				err := actual.As(&tcp)
				require.NoError(t, err)
				require.Equal(t, "Updated TCP Port Monitor", tcp.Name)
				require.Equal(t, "cloudflare.com", tcp.Hostname)
				require.Equal(t, 465, tcp.Port)
				require.True(t, tcp.DomainExpiryNotification)
			},
			testPauseResume: true,
		},
		{
			name: "HTTP Keyword",
			create: &monitor.HTTPKeyword{
				Base: monitor.Base{
					Name:           "Test HTTP Keyword Monitor",
					Interval:       60,
					RetryInterval:  60,
					ResendInterval: 0,
					MaxRetries:     3,
					UpsideDown:     false,
					IsActive:       true,
				},
				HTTPDetails: monitor.HTTPDetails{
					URL:                 "https://httpbin.org/html",
					Timeout:             48,
					Method:              "GET",
					ExpiryNotification:  false,
					IgnoreTLS:           false,
					MaxRedirects:        10,
					AcceptedStatusCodes: []string{"200-299"},
					AuthMethod:          monitor.AuthMethodNone,
				},
				HTTPKeywordDetails: monitor.HTTPKeywordDetails{
					Keyword:       "Herman Melville",
					InvertKeyword: false,
				},
				IPFamilyDetails: monitor.IPFamilyDetails{
					IPFamily: monitor.IPFamilyIPv6,
				},
			},
			updateFunc: func(m monitor.Monitor) {
				http, ok := m.(*monitor.HTTPKeyword)
				if !ok {
					panic("failed to assert HTTPKeyword monitor")
				}

				http.Name = "Updated HTTP Keyword Monitor"
				http.Keyword = "Moby Dick"
				http.InvertKeyword = true
				http.DomainExpiryNotification = true
				http.IPFamily = monitor.IPFamilyAuto
			},
			verifyCreatedFunc: func(t *testing.T, actual monitor.Monitor, id int64) {
				t.Helper()
				var http monitor.HTTPKeyword
				err := actual.As(&http)
				require.NoError(t, err)
				require.Equal(t, id, http.ID)
				require.Equal(t, "Test HTTP Keyword Monitor", http.Name)
				require.Equal(t, monitor.IPFamilyIPv6, http.IPFamily)
			},
			createTypedFunc: func(t *testing.T, base monitor.Monitor) monitor.Monitor {
				t.Helper()
				var http monitor.HTTPKeyword
				err := base.As(&http)
				require.NoError(t, err)
				return &http
			},
			verifyUpdatedFunc: func(t *testing.T, actual monitor.Monitor) {
				t.Helper()
				var http monitor.HTTPKeyword
				err := actual.As(&http)
				require.NoError(t, err)
				require.Equal(t, "Updated HTTP Keyword Monitor", http.Name)
				require.Equal(t, "Moby Dick", http.Keyword)
				require.True(t, http.InvertKeyword)
				require.True(t, http.DomainExpiryNotification)
				require.Equal(t, monitor.IPFamilyAuto, http.IPFamily)
			},
			testPauseResume: true,
		},
		{
			name: "DNS",
			create: &monitor.DNS{
				Base: monitor.Base{
					Name:           "Test DNS Monitor",
					Interval:       60,
					RetryInterval:  60,
					ResendInterval: 0,
					MaxRetries:     3,
					UpsideDown:     false,
					IsActive:       true,
				},
				DNSDetails: monitor.DNSDetails{
					Hostname:       "example.com",
					ResolverServer: "1.1.1.1",
					ResolveType:    monitor.DNSResolveTypeA,
					Port:           53,
				},
			},
			updateFunc: func(m monitor.Monitor) {
				dns, ok := m.(*monitor.DNS)
				if !ok {
					panic("failed to assert DNS monitor")
				}

				dns.Name = "Updated DNS Monitor"
				dns.Hostname = "google.com"
				dns.SetResolverServers([]string{"8.8.8.8", "1.1.1.1"})
				dns.ResolveType = monitor.DNSResolveTypeAAAA
				dns.DomainExpiryNotification = true
			},
			verifyCreatedFunc: func(t *testing.T, actual monitor.Monitor, id int64) {
				t.Helper()
				var dns monitor.DNS
				err := actual.As(&dns)
				require.NoError(t, err)
				require.Equal(t, id, dns.ID)
				require.Equal(t, "Test DNS Monitor", dns.Name)
				require.Equal(t, monitor.DNSResolveTypeA, dns.ResolveType)
			},
			createTypedFunc: func(t *testing.T, base monitor.Monitor) monitor.Monitor {
				t.Helper()
				var dns monitor.DNS
				err := base.As(&dns)
				require.NoError(t, err)
				return &dns
			},
			verifyUpdatedFunc: func(t *testing.T, actual monitor.Monitor) {
				t.Helper()
				var dns monitor.DNS
				err := actual.As(&dns)
				require.NoError(t, err)
				require.Equal(t, "Updated DNS Monitor", dns.Name)
				require.Equal(t, "google.com", dns.Hostname)
				require.Equal(t, "8.8.8.8,1.1.1.1", dns.ResolverServer)
				require.Equal(t, []string{"8.8.8.8", "1.1.1.1"}, dns.ResolverServers())
				require.Equal(t, monitor.DNSResolveTypeAAAA, dns.ResolveType)
				require.True(t, dns.DomainExpiryNotification)
			},
			testPauseResume: true,
		},
		{
			name: "HTTP JSON Query",
			create: &monitor.HTTPJSONQuery{
				Base: monitor.Base{
					Name:           "Test JSON Query Monitor",
					Interval:       60,
					RetryInterval:  60,
					ResendInterval: 0,
					MaxRetries:     3,
					UpsideDown:     false,
					IsActive:       true,
				},
				HTTPDetails: monitor.HTTPDetails{
					URL:                 "https://httpbin.org/json",
					Timeout:             48,
					Method:              "GET",
					ExpiryNotification:  false,
					IgnoreTLS:           false,
					MaxRedirects:        10,
					AcceptedStatusCodes: []string{"200-299"},
					AuthMethod:          monitor.AuthMethodNone,
				},
				HTTPJSONQueryDetails: monitor.HTTPJSONQueryDetails{
					JSONPath:                     "slideshow.title",
					ExpectedValue:                "Sample Slide Show",
					RetryOnlyOnStatusCodeFailure: false,
				},
			},
			updateFunc: func(m monitor.Monitor) {
				json, ok := m.(*monitor.HTTPJSONQuery)
				if !ok {
					panic("failed to assert HTTPJSONQuery monitor")
				}

				json.Name = "Updated JSON Query Monitor"
				json.JSONPath = "slideshow.author"
				json.ExpectedValue = "Yours Truly"
				json.RetryOnlyOnStatusCodeFailure = true
				json.DomainExpiryNotification = true
				json.IPFamily = monitor.IPFamilyIPv4
			},
			verifyCreatedFunc: func(t *testing.T, actual monitor.Monitor, id int64) {
				t.Helper()
				var json monitor.HTTPJSONQuery
				err := actual.As(&json)
				require.NoError(t, err)
				require.Equal(t, id, json.ID)
				require.Equal(t, "Test JSON Query Monitor", json.Name)
				require.False(t, json.RetryOnlyOnStatusCodeFailure)
				require.Equal(t, monitor.IPFamilyAuto, json.IPFamily)
			},
			createTypedFunc: func(t *testing.T, base monitor.Monitor) monitor.Monitor {
				t.Helper()
				var json monitor.HTTPJSONQuery
				err := base.As(&json)
				require.NoError(t, err)
				return &json
			},
			verifyUpdatedFunc: func(t *testing.T, actual monitor.Monitor) {
				t.Helper()
				var json monitor.HTTPJSONQuery
				err := actual.As(&json)
				require.NoError(t, err)
				require.Equal(t, "Updated JSON Query Monitor", json.Name)
				require.Equal(t, "slideshow.author", json.JSONPath)
				require.Equal(t, "Yours Truly", json.ExpectedValue)
				require.True(t, json.RetryOnlyOnStatusCodeFailure)
				require.True(t, json.DomainExpiryNotification)
				require.Equal(t, monitor.IPFamilyIPv4, json.IPFamily)
			},
			testPauseResume: true,
		},
		{
			name: "Postgres",
			create: &monitor.Postgres{
				Base: monitor.Base{
					Name:           "Test Postgres Monitor",
					Interval:       60,
					RetryInterval:  60,
					ResendInterval: 0,
					MaxRetries:     3,
					UpsideDown:     false,
					IsActive:       false,
				},
				PostgresDetails: monitor.PostgresDetails{
					DatabaseConnectionString: "postgres://testuser:testpass@localhost:5432/testdb",
					DatabaseQuery:            new("SELECT 1"),
				},
			},
			updateFunc: func(m monitor.Monitor) {
				postgres, ok := m.(*monitor.Postgres)
				if !ok {
					panic("failed to assert Postgres monitor")
				}

				postgres.Name = "Updated Postgres Monitor"
				postgres.DatabaseConnectionString = "postgres://newuser:newpass@localhost:5432/newdb"
				postgres.DatabaseQuery = new("SELECT version()")
				postgres.Conditions = []monitor.Condition{
					{Variable: "result", Operator: "contains", Value: "PostgreSQL", AndOr: monitor.ConditionAnd},
				}
			},
			verifyCreatedFunc: func(t *testing.T, actual monitor.Monitor, id int64) {
				t.Helper()
				var postgres monitor.Postgres
				err := actual.As(&postgres)
				require.NoError(t, err)
				require.Equal(t, id, postgres.ID)
				require.Equal(t, "Test Postgres Monitor", postgres.Name)
			},
			createTypedFunc: func(t *testing.T, base monitor.Monitor) monitor.Monitor {
				t.Helper()
				var postgres monitor.Postgres
				err := base.As(&postgres)
				require.NoError(t, err)
				return &postgres
			},
			verifyUpdatedFunc: func(t *testing.T, actual monitor.Monitor) {
				t.Helper()
				var postgres monitor.Postgres
				err := actual.As(&postgres)
				require.NoError(t, err)
				require.Equal(t, "Updated Postgres Monitor", postgres.Name)
				require.Equal(t, "postgres://newuser:newpass@localhost:5432/newdb", postgres.DatabaseConnectionString)
				require.Equal(t, new("SELECT version()"), postgres.DatabaseQuery)
				require.Equal(t, []monitor.Condition{
					{Variable: "result", Operator: "contains", Value: "PostgreSQL", AndOr: monitor.ConditionAnd},
				}, postgres.Conditions)
			},
			testPauseResume: false,
		},
		{
			name: "OracleDB",
			create: &monitor.OracleDB{
				Base: monitor.Base{
					Name:           "Test OracleDB Monitor",
					Interval:       60,
					RetryInterval:  60,
					ResendInterval: 0,
					MaxRetries:     3,
					UpsideDown:     false,
					IsActive:       false,
				},
				OracleDBDetails: monitor.OracleDBDetails{
					DatabaseConnectionString: "localhost:1521/XEPDB1",
					DatabaseQuery:            new("SELECT 1 FROM DUAL"),
					Username:                 "oracle",
					Password:                 "oraclepass",
				},
			},
			updateFunc: func(m monitor.Monitor) {
				oracledb, ok := m.(*monitor.OracleDB)
				if !ok {
					panic("failed to assert OracleDB monitor")
				}

				oracledb.Name = "Updated OracleDB Monitor"
				oracledb.DatabaseConnectionString = "oracle.example.com:1521/PROD"
				oracledb.DatabaseQuery = new("SELECT banner FROM v$version WHERE banner LIKE 'Oracle%'")
				oracledb.Username = "system"
				oracledb.Password = "newsecret"
				oracledb.Conditions = []monitor.Condition{
					{Variable: "result", Operator: "contains", Value: "Oracle", AndOr: monitor.ConditionAnd},
				}
			},
			verifyCreatedFunc: func(t *testing.T, actual monitor.Monitor, id int64) {
				t.Helper()
				var oracledb monitor.OracleDB
				err := actual.As(&oracledb)
				require.NoError(t, err)
				require.Equal(t, id, oracledb.ID)
				require.Equal(t, "Test OracleDB Monitor", oracledb.Name)
				require.Equal(t, "oracle", oracledb.Username)
				require.Equal(t, "oraclepass", oracledb.Password)
			},
			createTypedFunc: func(t *testing.T, base monitor.Monitor) monitor.Monitor {
				t.Helper()
				var oracledb monitor.OracleDB
				err := base.As(&oracledb)
				require.NoError(t, err)
				return &oracledb
			},
			verifyUpdatedFunc: func(t *testing.T, actual monitor.Monitor) {
				t.Helper()
				var oracledb monitor.OracleDB
				err := actual.As(&oracledb)
				require.NoError(t, err)
				require.Equal(t, "Updated OracleDB Monitor", oracledb.Name)
				require.Equal(t, "oracle.example.com:1521/PROD", oracledb.DatabaseConnectionString)
				require.Equal(
					t,
					new("SELECT banner FROM v$version WHERE banner LIKE 'Oracle%'"),
					oracledb.DatabaseQuery,
				)
				require.Equal(t, "system", oracledb.Username)
				require.Equal(t, "newsecret", oracledb.Password)
				require.Equal(t, []monitor.Condition{
					{Variable: "result", Operator: "contains", Value: "Oracle", AndOr: monitor.ConditionAnd},
				}, oracledb.Conditions)
			},
			testPauseResume: false,
		},
		{
			name: "Real Browser",
			create: &monitor.RealBrowser{
				Base: monitor.Base{
					Name:           "Test RealBrowser Monitor",
					Interval:       60,
					RetryInterval:  60,
					ResendInterval: 0,
					MaxRetries:     3,
					UpsideDown:     false,
					IsActive:       true,
				},
				RealBrowserDetails: monitor.RealBrowserDetails{
					URL:                 "https://httpbin.org/status/200",
					Timeout:             48,
					IgnoreTLS:           false,
					MaxRedirects:        10,
					AcceptedStatusCodes: []string{"200-299"},
					ScreenshotDelay:     new(1500),
				},
			},
			updateFunc: func(m monitor.Monitor) {
				browser, ok := m.(*monitor.RealBrowser)
				if !ok {
					panic("failed to assert RealBrowser monitor")
				}

				browser.Name = "Updated RealBrowser Monitor"
				browser.URL = "https://httpbin.org/status/201"
				browser.ScreenshotDelay = new(2500)
				browser.DomainExpiryNotification = true
			},
			verifyCreatedFunc: func(t *testing.T, actual monitor.Monitor, id int64) {
				t.Helper()
				var browser monitor.RealBrowser
				err := actual.As(&browser)
				require.NoError(t, err)
				require.Equal(t, id, browser.ID)
				require.Equal(t, "Test RealBrowser Monitor", browser.Name)
				require.Equal(t, new(1500), browser.ScreenshotDelay)
			},
			createTypedFunc: func(t *testing.T, base monitor.Monitor) monitor.Monitor {
				t.Helper()
				var browser monitor.RealBrowser
				err := base.As(&browser)
				require.NoError(t, err)
				return &browser
			},
			verifyUpdatedFunc: func(t *testing.T, actual monitor.Monitor) {
				t.Helper()
				var browser monitor.RealBrowser
				err := actual.As(&browser)
				require.NoError(t, err)
				require.Equal(t, "Updated RealBrowser Monitor", browser.Name)
				require.Equal(t, "https://httpbin.org/status/201", browser.URL)
				require.Equal(t, new(2500), browser.ScreenshotDelay)
				require.True(t, browser.DomainExpiryNotification)
			},
			testPauseResume: true,
		},
		{
			name: "Redis",
			create: &monitor.Redis{
				Base: monitor.Base{
					Name:           "Test Redis Monitor",
					Interval:       60,
					RetryInterval:  60,
					ResendInterval: 0,
					MaxRetries:     3,
					UpsideDown:     false,
					IsActive:       true,
				},
				RedisDetails: monitor.RedisDetails{
					ConnectionString: "redis://localhost:6379",
				},
			},
			updateFunc: func(m monitor.Monitor) {
				redis, ok := m.(*monitor.Redis)
				if !ok {
					panic("failed to assert Redis monitor")
				}

				redis.Name = "Updated Redis Monitor"
				redis.ConnectionString = "redis://user:password@localhost:6380"
				redis.Conditions = []monitor.Condition{
					{Variable: "result", Operator: "==", Value: "PONG", AndOr: monitor.ConditionAnd},
				}
			},
			verifyCreatedFunc: func(t *testing.T, actual monitor.Monitor, id int64) {
				t.Helper()
				var redis monitor.Redis
				err := actual.As(&redis)
				require.NoError(t, err)
				require.Equal(t, id, redis.ID)
				require.Equal(t, "Test Redis Monitor", redis.Name)
			},
			createTypedFunc: func(t *testing.T, base monitor.Monitor) monitor.Monitor {
				t.Helper()
				var redis monitor.Redis
				err := base.As(&redis)
				require.NoError(t, err)
				return &redis
			},
			verifyUpdatedFunc: func(t *testing.T, actual monitor.Monitor) {
				t.Helper()
				var redis monitor.Redis
				err := actual.As(&redis)
				require.NoError(t, err)
				require.Equal(t, "Updated Redis Monitor", redis.Name)
				require.Equal(t, "redis://user:password@localhost:6380", redis.ConnectionString)
				require.Equal(t, []monitor.Condition{
					{Variable: "result", Operator: "==", Value: "PONG", AndOr: monitor.ConditionAnd},
				}, redis.Conditions)
			},
			testPauseResume: true,
		},
		{
			name: "SMTP",
			create: &monitor.SMTP{
				Base: monitor.Base{
					Name:           "Test SMTP Monitor",
					Interval:       60,
					RetryInterval:  60,
					ResendInterval: 0,
					MaxRetries:     3,
					UpsideDown:     false,
					IsActive:       false,
				},
				SMTPDetails: monitor.SMTPDetails{
					Hostname:     "mail.example.com",
					Port:         nil,
					SMTPSecurity: nil,
				},
			},
			updateFunc: func(m monitor.Monitor) {
				smtp, ok := m.(*monitor.SMTP)
				if !ok {
					panic("failed to assert SMTP monitor")
				}

				smtp.Name = "Updated SMTP Monitor"
				port465 := int64(465)
				securitySecure := "secure"
				smtp.Hostname = "smtp.newserver.com"
				smtp.Port = &port465
				smtp.SMTPSecurity = &securitySecure
				smtp.DomainExpiryNotification = true
			},
			verifyCreatedFunc: func(t *testing.T, actual monitor.Monitor, id int64) {
				t.Helper()
				var smtp monitor.SMTP
				err := actual.As(&smtp)
				require.NoError(t, err)
				require.Equal(t, id, smtp.ID)
				require.Equal(t, "Test SMTP Monitor", smtp.Name)
			},
			createTypedFunc: func(t *testing.T, base monitor.Monitor) monitor.Monitor {
				t.Helper()
				var smtp monitor.SMTP
				err := base.As(&smtp)
				require.NoError(t, err)
				return &smtp
			},
			verifyUpdatedFunc: func(t *testing.T, actual monitor.Monitor) {
				t.Helper()
				var smtp monitor.SMTP
				err := actual.As(&smtp)
				require.NoError(t, err)
				require.Equal(t, "Updated SMTP Monitor", smtp.Name)
				require.Equal(t, "smtp.newserver.com", smtp.Hostname)
				require.Equal(t, int64(465), *smtp.Port)
				require.Equal(t, "secure", *smtp.SMTPSecurity)
				require.True(t, smtp.DomainExpiryNotification)
			},
			testPauseResume: true,
		},
		{
			name: "gRPC Keyword",
			create: &monitor.GrpcKeyword{
				Base: monitor.Base{
					Name:           "Test gRPC Keyword Monitor",
					Interval:       60,
					RetryInterval:  60,
					ResendInterval: 0,
					MaxRetries:     3,
					UpsideDown:     false,
					IsActive:       false,
				},
				GrpcKeywordDetails: monitor.GrpcKeywordDetails{
					GrpcURL:         "localhost:50051",
					GrpcProtobuf:    "syntax = \"proto3\";\n\npackage grpc.health.v1;\n\nservice Health {\n  rpc Check(HealthCheckRequest) returns (HealthCheckResponse);\n}\n\nmessage HealthCheckRequest {\n  string service = 1;\n}\n\nmessage HealthCheckResponse {\n  enum ServingStatus {\n    UNKNOWN = 0;\n    SERVING = 1;\n    NOT_SERVING = 2;\n  }\n  ServingStatus status = 1;\n}\n",
					GrpcServiceName: "Health",
					GrpcMethod:      "Check",
					GrpcEnableTLS:   false,
					GrpcBody:        "{\"service\":\"\"}",
					Keyword:         "SERVING",
					InvertKeyword:   false,
				},
			},
			updateFunc: func(m monitor.Monitor) {
				grpc, ok := m.(*monitor.GrpcKeyword)
				if !ok {
					panic("failed to assert GrpcKeyword monitor")
				}

				grpc.Name = "Updated gRPC Keyword Monitor"
				grpc.GrpcURL = "example.com:443"
				grpc.Keyword = "NOT_SERVING"
				grpc.InvertKeyword = true
				grpc.GrpcEnableTLS = true
				grpc.DomainExpiryNotification = true
			},
			verifyCreatedFunc: func(t *testing.T, actual monitor.Monitor, id int64) {
				t.Helper()
				var grpc monitor.GrpcKeyword
				err := actual.As(&grpc)
				require.NoError(t, err)
				require.Equal(t, id, grpc.ID)
				require.Equal(t, "Test gRPC Keyword Monitor", grpc.Name)
			},
			createTypedFunc: func(t *testing.T, base monitor.Monitor) monitor.Monitor {
				t.Helper()
				var grpc monitor.GrpcKeyword
				err := base.As(&grpc)
				require.NoError(t, err)
				return &grpc
			},
			verifyUpdatedFunc: func(t *testing.T, actual monitor.Monitor) {
				t.Helper()
				var grpc monitor.GrpcKeyword
				err := actual.As(&grpc)
				require.NoError(t, err)
				require.Equal(t, "Updated gRPC Keyword Monitor", grpc.Name)
				require.Equal(t, "example.com:443", grpc.GrpcURL)
				require.Equal(t, "NOT_SERVING", grpc.Keyword)
				require.True(t, grpc.InvertKeyword)
				require.True(t, grpc.GrpcEnableTLS)
				require.True(t, grpc.DomainExpiryNotification)
			},
			testPauseResume: false,
		},
		{
			name: "SNMP",
			create: &monitor.SNMP{
				Base: monitor.Base{
					Name:           "Test SNMP Monitor",
					Interval:       60,
					RetryInterval:  60,
					ResendInterval: 0,
					MaxRetries:     3,
					UpsideDown:     false,
					IsActive:       true,
				},
				SNMPDetails: monitor.SNMPDetails{
					Hostname:      "192.168.1.1",
					Port:          new(int64(161)),
					SNMPVersion:   "2c",
					SNMPOID:       "1.3.6.1.2.1.1.3.0",
					SNMPCommunity: "public",
				},
			},
			updateFunc: func(m monitor.Monitor) {
				snmp, ok := m.(*monitor.SNMP)
				if !ok {
					panic("failed to assert SNMP monitor")
				}

				snmp.Name = "Updated SNMP Monitor"
				snmp.Hostname = "10.0.0.1"
				snmp.SNMPOID = "1.3.6.1.2.1.2.2.1.5.1"
				snmp.Conditions = []monitor.Condition{
					{Variable: "snmp", Operator: ">", Value: "0", AndOr: monitor.ConditionAnd},
				}
				snmp.DomainExpiryNotification = true
			},
			verifyCreatedFunc: func(t *testing.T, actual monitor.Monitor, id int64) {
				t.Helper()
				var snmp monitor.SNMP
				err := actual.As(&snmp)
				require.NoError(t, err)
				require.Equal(t, id, snmp.ID)
				require.Equal(t, "Test SNMP Monitor", snmp.Name)
			},
			createTypedFunc: func(t *testing.T, base monitor.Monitor) monitor.Monitor {
				t.Helper()
				var snmp monitor.SNMP
				err := base.As(&snmp)
				require.NoError(t, err)
				return &snmp
			},
			verifyUpdatedFunc: func(t *testing.T, actual monitor.Monitor) {
				t.Helper()
				var snmp monitor.SNMP
				err := actual.As(&snmp)
				require.NoError(t, err)
				require.Equal(t, "Updated SNMP Monitor", snmp.Name)
				require.Equal(t, "10.0.0.1", snmp.Hostname)
				require.Equal(t, "1.3.6.1.2.1.2.2.1.5.1", snmp.SNMPOID)
				require.Equal(t, []monitor.Condition{
					{Variable: "snmp", Operator: ">", Value: "0", AndOr: monitor.ConditionAnd},
				}, snmp.Conditions)
				require.True(t, snmp.DomainExpiryNotification)
			},
			testPauseResume: true,
		},
		{
			name: "SNMPv3",
			create: &monitor.SNMP{
				Base: monitor.Base{
					Name:           "Test SNMPv3 Monitor",
					Interval:       60,
					RetryInterval:  60,
					ResendInterval: 0,
					MaxRetries:     3,
					UpsideDown:     false,
					IsActive:       true,
				},
				SNMPDetails: monitor.SNMPDetails{
					Hostname:       "192.168.1.1",
					Port:           new(int64(161)),
					SNMPVersion:    "3",
					SNMPOID:        "1.3.6.1.2.1.1.3.0",
					SNMPV3Username: new("snmpuser"),
				},
			},
			updateFunc: func(m monitor.Monitor) {
				snmp, ok := m.(*monitor.SNMP)
				if !ok {
					panic("failed to assert SNMP monitor")
				}

				snmp.Name = "Updated SNMPv3 Monitor"
				snmp.Hostname = "10.0.0.1"
				snmp.SNMPV3Username = new("updateduser")
			},
			verifyCreatedFunc: func(t *testing.T, actual monitor.Monitor, id int64) {
				t.Helper()
				var snmp monitor.SNMP
				err := actual.As(&snmp)
				require.NoError(t, err)
				require.Equal(t, id, snmp.ID)
				require.Equal(t, "Test SNMPv3 Monitor", snmp.Name)
				require.Equal(t, "3", snmp.SNMPVersion)
				// Uptime Kuma returns snmpV3Username as of 2.5.13 and
				// 3.0.0-beta.4, see https://github.com/louislam/uptime-kuma/pull/8070.
				// Older servers drop it, so this assert, and the one after the
				// update, fail against an older UPTIME_KUMA_IMAGE.
				require.Equal(t, new("snmpuser"), snmp.SNMPV3Username)
			},
			createTypedFunc: func(t *testing.T, base monitor.Monitor) monitor.Monitor {
				t.Helper()
				var snmp monitor.SNMP
				err := base.As(&snmp)
				require.NoError(t, err)
				return &snmp
			},
			verifyUpdatedFunc: func(t *testing.T, actual monitor.Monitor) {
				t.Helper()
				var snmp monitor.SNMP
				err := actual.As(&snmp)
				require.NoError(t, err)
				require.Equal(t, "Updated SNMPv3 Monitor", snmp.Name)
				require.Equal(t, "10.0.0.1", snmp.Hostname)
				require.Equal(t, "3", snmp.SNMPVersion)
				require.Equal(t, new("updateduser"), snmp.SNMPV3Username)
			},
			testPauseResume: true,
		},
		{
			name: "Docker",
			create: &monitor.Docker{
				Base: monitor.Base{
					Name:           "Test Docker Monitor",
					Interval:       60,
					RetryInterval:  60,
					ResendInterval: 0,
					MaxRetries:     3,
					UpsideDown:     false,
					IsActive:       true,
				},
				DockerDetails: monitor.DockerDetails{
					DockerHost:      1,
					DockerContainer: "my-container",
				},
			},
			updateFunc: func(m monitor.Monitor) {
				docker, ok := m.(*monitor.Docker)
				if !ok {
					panic("failed to assert Docker monitor")
				}

				docker.Name = "Updated Docker Monitor"
				docker.DockerContainer = "updated-container"
			},
			verifyCreatedFunc: func(t *testing.T, actual monitor.Monitor, id int64) {
				t.Helper()
				var docker monitor.Docker
				err := actual.As(&docker)
				require.NoError(t, err)
				require.Equal(t, id, docker.ID)
				require.Equal(t, "Test Docker Monitor", docker.Name)
			},
			createTypedFunc: func(t *testing.T, base monitor.Monitor) monitor.Monitor {
				t.Helper()
				var docker monitor.Docker
				err := base.As(&docker)
				require.NoError(t, err)
				return &docker
			},
			verifyUpdatedFunc: func(t *testing.T, actual monitor.Monitor) {
				t.Helper()
				var docker monitor.Docker
				err := actual.As(&docker)
				require.NoError(t, err)
				require.Equal(t, "Updated Docker Monitor", docker.Name)
				require.Equal(t, "updated-container", docker.DockerContainer)
			},
			testPauseResume: true,
		},
		{
			name: "Steam",
			create: &monitor.Steam{
				Base: monitor.Base{
					Name:           "Test Steam Monitor",
					Interval:       60,
					RetryInterval:  60,
					ResendInterval: 0,
					MaxRetries:     3,
					UpsideDown:     false,
					IsActive:       true,
				},
				SteamDetails: monitor.SteamDetails{
					Hostname: "192.168.1.100",
					Port:     27015,
					Timeout:  new(float64(48)),
				},
			},
			updateFunc: func(m monitor.Monitor) {
				steam, ok := m.(*monitor.Steam)
				if !ok {
					panic("failed to assert Steam monitor")
				}

				steam.Name = "Updated Steam Monitor"
				steam.Hostname = "10.0.0.1"
				steam.Port = 27016
				steam.DomainExpiryNotification = true
			},
			verifyCreatedFunc: func(t *testing.T, actual monitor.Monitor, id int64) {
				t.Helper()
				var steam monitor.Steam
				err := actual.As(&steam)
				require.NoError(t, err)
				require.Equal(t, id, steam.ID)
				require.Equal(t, "Test Steam Monitor", steam.Name)
			},
			createTypedFunc: func(t *testing.T, base monitor.Monitor) monitor.Monitor {
				t.Helper()
				var steam monitor.Steam
				err := base.As(&steam)
				require.NoError(t, err)
				return &steam
			},
			verifyUpdatedFunc: func(t *testing.T, actual monitor.Monitor) {
				t.Helper()
				var steam monitor.Steam
				err := actual.As(&steam)
				require.NoError(t, err)
				require.Equal(t, "Updated Steam Monitor", steam.Name)
				require.Equal(t, "10.0.0.1", steam.Hostname)
				require.Equal(t, 27016, steam.Port)
				require.True(t, steam.DomainExpiryNotification)
			},
			testPauseResume: true,
		},
		{
			name: "GameDig",
			create: &monitor.GameDig{
				Base: monitor.Base{
					Name:           "Test GameDig Monitor",
					Interval:       60,
					RetryInterval:  60,
					ResendInterval: 0,
					MaxRetries:     3,
					UpsideDown:     false,
					IsActive:       true,
				},
				GameDigDetails: monitor.GameDigDetails{
					Hostname:             "127.0.0.1",
					Port:                 25565,
					Game:                 "minecraft",
					GameDigGivenPortOnly: true,
				},
			},
			updateFunc: func(m monitor.Monitor) {
				gamedig, ok := m.(*monitor.GameDig)
				if !ok {
					panic("failed to assert GameDig monitor")
				}

				gamedig.Name = "Updated GameDig Monitor"
				gamedig.Hostname = "192.168.1.100"
				gamedig.Port = 27015
				gamedig.Game = "csgo"
				gamedig.GameDigGivenPortOnly = false
				gamedig.DomainExpiryNotification = true
			},
			verifyCreatedFunc: func(t *testing.T, actual monitor.Monitor, id int64) {
				t.Helper()
				var gamedig monitor.GameDig
				err := actual.As(&gamedig)
				require.NoError(t, err)
				require.Equal(t, id, gamedig.ID)
				require.Equal(t, "Test GameDig Monitor", gamedig.Name)
			},
			createTypedFunc: func(t *testing.T, base monitor.Monitor) monitor.Monitor {
				t.Helper()
				var gamedig monitor.GameDig
				err := base.As(&gamedig)
				require.NoError(t, err)
				return &gamedig
			},
			verifyUpdatedFunc: func(t *testing.T, actual monitor.Monitor) {
				t.Helper()
				var gamedig monitor.GameDig
				err := actual.As(&gamedig)
				require.NoError(t, err)
				require.Equal(t, "Updated GameDig Monitor", gamedig.Name)
				require.Equal(t, "192.168.1.100", gamedig.Hostname)
				require.Equal(t, 27015, gamedig.Port)
				require.Equal(t, "csgo", gamedig.Game)
				require.False(t, gamedig.GameDigGivenPortOnly)
				require.True(t, gamedig.DomainExpiryNotification)
			},
			testPauseResume: true,
		},
		{
			name: "MQTT",
			create: &monitor.MQTT{
				Base: monitor.Base{
					Name:           "Test MQTT Monitor",
					Interval:       60,
					RetryInterval:  60,
					ResendInterval: 0,
					MaxRetries:     3,
					UpsideDown:     false,
					IsActive:       true,
				},
				MQTTDetails: monitor.MQTTDetails{
					Hostname:           "mqtt.example.com",
					Port:               new(int64(1883)),
					MQTTTopic:          "home/temperature",
					MQTTUsername:       new("user"),
					MQTTPassword:       new("pass"),
					MQTTWebsocketPath:  nil,
					MQTTCheckType:      monitor.MQTTCheckTypeKeyword,
					MQTTSuccessMessage: new("OK"),
					JSONPath:           nil,
					ExpectedValue:      nil,
				},
			},
			updateFunc: func(m monitor.Monitor) {
				mqtt, ok := m.(*monitor.MQTT)
				if !ok {
					panic("failed to assert MQTT monitor")
				}

				mqtt.Name = "Updated MQTT Monitor"
				mqtt.Hostname = "mqtt-new.example.com"
				mqtt.Port = new(int64(8883))
				mqtt.MQTTCheckType = monitor.MQTTCheckTypeJSONQuery
				mqtt.MQTTSuccessMessage = nil
				mqtt.JSONPath = new("status")
				mqtt.ExpectedValue = new("online")
				mqtt.Conditions = []monitor.Condition{
					{Variable: "topic", Operator: "==", Value: "home/temperature", AndOr: monitor.ConditionAnd},
					{Variable: "message", Operator: "contains", Value: "online", AndOr: monitor.ConditionAnd},
				}
				mqtt.DomainExpiryNotification = true
			},
			verifyCreatedFunc: func(t *testing.T, actual monitor.Monitor, id int64) {
				t.Helper()
				var mqtt monitor.MQTT
				err := actual.As(&mqtt)
				require.NoError(t, err)
				require.Equal(t, id, mqtt.ID)
				require.Equal(t, "Test MQTT Monitor", mqtt.Name)
			},
			createTypedFunc: func(t *testing.T, base monitor.Monitor) monitor.Monitor {
				t.Helper()
				var mqtt monitor.MQTT
				err := base.As(&mqtt)
				require.NoError(t, err)
				return &mqtt
			},
			verifyUpdatedFunc: func(t *testing.T, actual monitor.Monitor) {
				t.Helper()
				var mqtt monitor.MQTT
				err := actual.As(&mqtt)
				require.NoError(t, err)
				require.Equal(t, "Updated MQTT Monitor", mqtt.Name)
				require.Equal(t, "mqtt-new.example.com", mqtt.Hostname)
				require.Equal(t, int64(8883), *mqtt.Port)
				require.Equal(t, monitor.MQTTCheckTypeJSONQuery, mqtt.MQTTCheckType)
				require.Equal(t, "status", *mqtt.JSONPath)
				require.Equal(t, "online", *mqtt.ExpectedValue)
				require.Equal(t, []monitor.Condition{
					{Variable: "topic", Operator: "==", Value: "home/temperature", AndOr: monitor.ConditionAnd},
					{Variable: "message", Operator: "contains", Value: "online", AndOr: monitor.ConditionAnd},
				}, mqtt.Conditions)
				require.True(t, mqtt.DomainExpiryNotification)
			},
			testPauseResume: true,
		},
		{
			name: "RabbitMQ",
			create: &monitor.RabbitMQ{
				Base: monitor.Base{
					Name:           "Test RabbitMQ Monitor",
					Interval:       60,
					RetryInterval:  60,
					ResendInterval: 0,
					MaxRetries:     3,
					UpsideDown:     false,
					IsActive:       true,
				},
				RabbitMQDetails: monitor.RabbitMQDetails{
					Nodes:    "[\"http://rabbitmq.example.com:15672/\"]",
					Username: new("guest"),
					Password: new("guest"),
					Timeout:  new(float64(48)),
				},
			},
			updateFunc: func(m monitor.Monitor) {
				rmq, ok := m.(*monitor.RabbitMQ)
				if !ok {
					panic("failed to assert RabbitMQ monitor")
				}

				rmq.Name = "Updated RabbitMQ Monitor"
				rmq.Nodes = "[\"http://rabbitmq-new.example.com:15672/\"]"
				rmq.Username = new("admin")
				rmq.Password = new("newpassword")
				rmq.Timeout = new(float64(60))
			},
			verifyCreatedFunc: func(t *testing.T, actual monitor.Monitor, id int64) {
				t.Helper()
				var rmq monitor.RabbitMQ
				err := actual.As(&rmq)
				require.NoError(t, err)
				require.Equal(t, id, rmq.ID)
				require.Equal(t, "Test RabbitMQ Monitor", rmq.Name)
			},
			createTypedFunc: func(t *testing.T, base monitor.Monitor) monitor.Monitor {
				t.Helper()
				var rmq monitor.RabbitMQ
				err := base.As(&rmq)
				require.NoError(t, err)
				return &rmq
			},
			verifyUpdatedFunc: func(t *testing.T, actual monitor.Monitor) {
				t.Helper()
				var rmq monitor.RabbitMQ
				err := actual.As(&rmq)
				require.NoError(t, err)
				require.Equal(t, "Updated RabbitMQ Monitor", rmq.Name)
				require.Equal(t, "[\"http://rabbitmq-new.example.com:15672/\"]", rmq.Nodes)
				require.Equal(t, "admin", *rmq.Username)
				require.Equal(t, "newpassword", *rmq.Password)
				require.InEpsilon(t, float64(60), *rmq.Timeout, 0)
			},
			testPauseResume: true,
		},
		{
			name: "Kafka Producer",
			create: &monitor.KafkaProducer{
				Base: monitor.Base{
					Name:           "Test Kafka Producer Monitor",
					Interval:       60,
					RetryInterval:  60,
					ResendInterval: 0,
					MaxRetries:     3,
					UpsideDown:     false,
					IsActive:       true,
				},
				KafkaProducerDetails: monitor.KafkaProducerDetails{
					Brokers:                []string{"localhost:9092"},
					Topic:                  "test-topic",
					Message:                "test message",
					SSL:                    false,
					AllowAutoTopicCreation: false,
					SASLOptions:            nil,
					// Timeout is left unset on purpose: the server column is
					// NOT NULL, so MarshalJSON has to substitute a value.
				},
			},
			updateFunc: func(m monitor.Monitor) {
				kafka, ok := m.(*monitor.KafkaProducer)
				if !ok {
					panic("failed to assert KafkaProducer monitor")
				}

				kafka.Name = "Updated Kafka Producer Monitor"
				kafka.Brokers = []string{"kafka1:9092", "kafka2:9092"}
				kafka.Topic = "updated-topic"
				kafka.Message = "updated message"
				kafka.SSL = true
				kafka.AllowAutoTopicCreation = true
				// The monitor.timeout column is a floating point column, so a
				// fractional timeout survives the round-trip.
				kafka.Timeout = new(5.5)
			},
			verifyCreatedFunc: func(t *testing.T, actual monitor.Monitor, id int64) {
				t.Helper()
				var kafka monitor.KafkaProducer
				err := actual.As(&kafka)
				require.NoError(t, err)
				require.Equal(t, id, kafka.ID)
				require.Equal(t, "Test Kafka Producer Monitor", kafka.Name)
				require.NotNil(t, kafka.Timeout)
				require.InEpsilon(t, float64(1), *kafka.Timeout, 0)
			},
			createTypedFunc: func(t *testing.T, base monitor.Monitor) monitor.Monitor {
				t.Helper()
				var kafka monitor.KafkaProducer
				err := base.As(&kafka)
				require.NoError(t, err)
				return &kafka
			},
			verifyUpdatedFunc: func(t *testing.T, actual monitor.Monitor) {
				t.Helper()
				var kafka monitor.KafkaProducer
				err := actual.As(&kafka)
				require.NoError(t, err)
				require.Equal(t, "Updated Kafka Producer Monitor", kafka.Name)
				require.Equal(t, []string{"kafka1:9092", "kafka2:9092"}, kafka.Brokers)
				require.Equal(t, "updated-topic", kafka.Topic)
				require.Equal(t, "updated message", kafka.Message)
				require.True(t, kafka.SSL)
				require.True(t, kafka.AllowAutoTopicCreation)
				require.NotNil(t, kafka.Timeout)
				require.InEpsilon(t, 5.5, *kafka.Timeout, 0)
			},
			testPauseResume: true,
		},
		{
			name: "SQL Server",
			create: &monitor.SQLServer{
				Base: monitor.Base{
					Name:           "Test SQL Server Monitor",
					Interval:       60,
					RetryInterval:  60,
					ResendInterval: 0,
					MaxRetries:     3,
					UpsideDown:     false,
					IsActive:       false,
				},
				SQLServerDetails: monitor.SQLServerDetails{
					DatabaseConnectionString: "Server=localhost;User Id=sa;Password=password123;",
					DatabaseQuery:            nil,
				},
			},
			updateFunc: func(m monitor.Monitor) {
				sqlserver, ok := m.(*monitor.SQLServer)
				if !ok {
					panic("failed to assert SQLServer monitor")
				}

				sqlserver.Name = "Updated SQL Server Monitor"
				sqlserver.DatabaseConnectionString = "Server=sqlserver.example.com,1433;Database=testdb;User Id=user;Password=pass;"
				sqlserver.DatabaseQuery = new("SELECT COUNT(*) FROM sys.tables;")
				sqlserver.Conditions = []monitor.Condition{
					{Variable: "result", Operator: ">", Value: "0", AndOr: monitor.ConditionAnd},
				}
			},
			verifyCreatedFunc: func(t *testing.T, actual monitor.Monitor, id int64) {
				t.Helper()
				var sqlserver monitor.SQLServer
				err := actual.As(&sqlserver)
				require.NoError(t, err)
				require.Equal(t, id, sqlserver.ID)
				require.Equal(t, "Test SQL Server Monitor", sqlserver.Name)
			},
			createTypedFunc: func(t *testing.T, base monitor.Monitor) monitor.Monitor {
				t.Helper()
				var sqlserver monitor.SQLServer
				err := base.As(&sqlserver)
				require.NoError(t, err)
				return &sqlserver
			},
			verifyUpdatedFunc: func(t *testing.T, actual monitor.Monitor) {
				t.Helper()
				var sqlserver monitor.SQLServer
				err := actual.As(&sqlserver)
				require.NoError(t, err)
				require.Equal(t, "Updated SQL Server Monitor", sqlserver.Name)
				require.Equal(
					t,
					"Server=sqlserver.example.com,1433;Database=testdb;User Id=user;Password=pass;",
					sqlserver.DatabaseConnectionString,
				)
				require.Equal(t, "SELECT COUNT(*) FROM sys.tables;", *sqlserver.DatabaseQuery)
				require.Equal(t, []monitor.Condition{
					{Variable: "result", Operator: ">", Value: "0", AndOr: monitor.ConditionAnd},
				}, sqlserver.Conditions)
			},
			testPauseResume: false,
		},
		{
			name: "MySQL",
			create: &monitor.MySQL{
				Base: monitor.Base{
					Name:           "Test MySQL Monitor",
					Interval:       60,
					RetryInterval:  60,
					ResendInterval: 0,
					MaxRetries:     3,
					UpsideDown:     false,
					IsActive:       false,
				},
				MySQLDetails: monitor.MySQLDetails{
					DatabaseConnectionString: "mysql://user:password@localhost:3306/database",
					DatabaseQuery:            nil,
				},
			},
			updateFunc: func(m monitor.Monitor) {
				mysql, ok := m.(*monitor.MySQL)
				if !ok {
					panic("failed to assert MySQL monitor")
				}

				mysql.Name = "Updated MySQL Monitor"
				mysql.DatabaseConnectionString = "mysql://admin:secret@mysql.example.com:3306/mydb"
				mysql.DatabaseQuery = new("SELECT COUNT(*) FROM information_schema.tables;")
				mysql.Conditions = []monitor.Condition{
					{Variable: "result", Operator: ">", Value: "0", AndOr: monitor.ConditionAnd},
				}
			},
			verifyCreatedFunc: func(t *testing.T, actual monitor.Monitor, id int64) {
				t.Helper()
				var mysql monitor.MySQL
				err := actual.As(&mysql)
				require.NoError(t, err)
				require.Equal(t, id, mysql.ID)
				require.Equal(t, "Test MySQL Monitor", mysql.Name)
			},
			createTypedFunc: func(t *testing.T, base monitor.Monitor) monitor.Monitor {
				t.Helper()
				var mysql monitor.MySQL
				err := base.As(&mysql)
				require.NoError(t, err)
				return &mysql
			},
			verifyUpdatedFunc: func(t *testing.T, actual monitor.Monitor) {
				t.Helper()
				var mysql monitor.MySQL
				err := actual.As(&mysql)
				require.NoError(t, err)
				require.Equal(t, "Updated MySQL Monitor", mysql.Name)
				require.Equal(t, "mysql://admin:secret@mysql.example.com:3306/mydb", mysql.DatabaseConnectionString)
				require.Equal(t, "SELECT COUNT(*) FROM information_schema.tables;", *mysql.DatabaseQuery)
				require.Equal(t, []monitor.Condition{
					{Variable: "result", Operator: ">", Value: "0", AndOr: monitor.ConditionAnd},
				}, mysql.Conditions)
			},
			testPauseResume: false,
		},
		{
			name: "MongoDB",
			create: &monitor.MongoDB{
				Base: monitor.Base{
					Name:           "Test MongoDB Monitor",
					Interval:       60,
					RetryInterval:  60,
					ResendInterval: 0,
					MaxRetries:     3,
					UpsideDown:     false,
					IsActive:       false,
				},
				MongoDBDetails: monitor.MongoDBDetails{
					DatabaseConnectionString: "mongodb://localhost:27017",
					DatabaseQuery:            nil,
					JSONPath:                 nil,
					ExpectedValue:            nil,
				},
			},
			updateFunc: func(m monitor.Monitor) {
				mongodb, ok := m.(*monitor.MongoDB)
				if !ok {
					panic("failed to assert MongoDB monitor")
				}

				mongodb.Name = "Updated MongoDB Monitor"
				mongodb.DatabaseConnectionString = "mongodb://user:pass@mongodb.example.com:27017/admin"
				mongodb.DatabaseQuery = new("{\"dbStats\": 1}")
				mongodb.JSONPath = new("$.ok")
				mongodb.ExpectedValue = new("1")
				mongodb.Conditions = []monitor.Condition{
					{Variable: "numericValue", Operator: ">=", Value: "1", AndOr: monitor.ConditionAnd},
				}
			},
			verifyCreatedFunc: func(t *testing.T, actual monitor.Monitor, id int64) {
				t.Helper()
				var mongodb monitor.MongoDB
				err := actual.As(&mongodb)
				require.NoError(t, err)
				require.Equal(t, id, mongodb.ID)
				require.Equal(t, "Test MongoDB Monitor", mongodb.Name)
			},
			createTypedFunc: func(t *testing.T, base monitor.Monitor) monitor.Monitor {
				t.Helper()
				var mongodb monitor.MongoDB
				err := base.As(&mongodb)
				require.NoError(t, err)
				return &mongodb
			},
			verifyUpdatedFunc: func(t *testing.T, actual monitor.Monitor) {
				t.Helper()
				var mongodb monitor.MongoDB
				err := actual.As(&mongodb)
				require.NoError(t, err)
				require.Equal(t, "Updated MongoDB Monitor", mongodb.Name)
				require.Equal(
					t,
					"mongodb://user:pass@mongodb.example.com:27017/admin",
					mongodb.DatabaseConnectionString,
				)
				require.Equal(t, "{\"dbStats\": 1}", *mongodb.DatabaseQuery)
				require.Equal(t, "$.ok", *mongodb.JSONPath)
				require.Equal(t, "1", *mongodb.ExpectedValue)
				require.Equal(t, []monitor.Condition{
					{Variable: "numericValue", Operator: ">=", Value: "1", AndOr: monitor.ConditionAnd},
				}, mongodb.Conditions)
			},
			testPauseResume: false,
		},
		{
			name: "Radius",
			create: &monitor.Radius{
				Base: monitor.Base{
					Name:           "Test Radius Monitor",
					Interval:       60,
					RetryInterval:  60,
					ResendInterval: 0,
					MaxRetries:     3,
					UpsideDown:     false,
					IsActive:       true,
				},
				RadiusDetails: monitor.RadiusDetails{
					Hostname:         "radius.example.com",
					Port:             new(int64(1812)),
					Username:         "testuser",
					Password:         "testpass",
					Secret:           "sharedsecret",
					CalledStationID:  nil,
					CallingStationID: nil,
				},
			},
			updateFunc: func(m monitor.Monitor) {
				radius, ok := m.(*monitor.Radius)
				if !ok {
					panic("failed to assert Radius monitor")
				}

				radius.Name = "Updated Radius Monitor"
				radius.Hostname = "auth.example.com"
				radius.Port = new(int64(1813))
				radius.Username = "admin"
				radius.Password = "adminpass"
				radius.Secret = "newsecret"
				radius.CalledStationID = new("555-1234")
				radius.CallingStationID = new("555-9999")
				radius.DomainExpiryNotification = true
			},
			verifyCreatedFunc: func(t *testing.T, actual monitor.Monitor, id int64) {
				t.Helper()
				var radius monitor.Radius
				err := actual.As(&radius)
				require.NoError(t, err)
				require.Equal(t, id, radius.ID)
				require.Equal(t, "Test Radius Monitor", radius.Name)
			},
			createTypedFunc: func(t *testing.T, base monitor.Monitor) monitor.Monitor {
				t.Helper()
				var radius monitor.Radius
				err := base.As(&radius)
				require.NoError(t, err)
				return &radius
			},
			verifyUpdatedFunc: func(t *testing.T, actual monitor.Monitor) {
				t.Helper()
				var radius monitor.Radius
				err := actual.As(&radius)
				require.NoError(t, err)
				require.Equal(t, "Updated Radius Monitor", radius.Name)
				require.Equal(t, "auth.example.com", radius.Hostname)
				require.Equal(t, int64(1813), *radius.Port)
				require.Equal(t, "admin", radius.Username)
				require.Equal(t, "adminpass", radius.Password)
				require.Equal(t, "newsecret", radius.Secret)
				require.Equal(t, "555-1234", *radius.CalledStationID)
				require.Equal(t, "555-9999", *radius.CallingStationID)
				require.True(t, radius.DomainExpiryNotification)
			},
			testPauseResume: true,
		},
		{
			name: "Tailscale Ping",
			create: &monitor.TailscalePing{
				Base: monitor.Base{
					Name:           "Test Tailscale Ping Monitor",
					Interval:       60,
					RetryInterval:  60,
					ResendInterval: 0,
					MaxRetries:     3,
					UpsideDown:     false,
					IsActive:       true,
				},
				TailscalePingDetails: monitor.TailscalePingDetails{
					Hostname: "100.100.100.100",
				},
			},
			updateFunc: func(m monitor.Monitor) {
				tailscale, ok := m.(*monitor.TailscalePing)
				if !ok {
					panic("failed to assert TailscalePing monitor")
				}

				tailscale.Name = "Updated Tailscale Ping Monitor"
				tailscale.Hostname = "mydevice.mydomain.ts.net"
				tailscale.DomainExpiryNotification = true
			},
			verifyCreatedFunc: func(t *testing.T, actual monitor.Monitor, id int64) {
				t.Helper()
				var tailscale monitor.TailscalePing
				err := actual.As(&tailscale)
				require.NoError(t, err)
				require.Equal(t, id, tailscale.ID)
				require.Equal(t, "Test Tailscale Ping Monitor", tailscale.Name)
			},
			createTypedFunc: func(t *testing.T, base monitor.Monitor) monitor.Monitor {
				t.Helper()
				var tailscale monitor.TailscalePing
				err := base.As(&tailscale)
				require.NoError(t, err)
				return &tailscale
			},
			verifyUpdatedFunc: func(t *testing.T, actual monitor.Monitor) {
				t.Helper()
				var tailscale monitor.TailscalePing
				err := actual.As(&tailscale)
				require.NoError(t, err)
				require.Equal(t, "Updated Tailscale Ping Monitor", tailscale.Name)
				require.Equal(t, "mydevice.mydomain.ts.net", tailscale.Hostname)
				require.True(t, tailscale.DomainExpiryNotification)
			},
			testPauseResume: true,
		},
		{
			name: "Globalping",
			create: &monitor.Globalping{
				Base: monitor.Base{
					Name:           "Test Globalping Monitor",
					Interval:       60,
					RetryInterval:  60,
					ResendInterval: 0,
					MaxRetries:     3,
					UpsideDown:     false,
					IsActive:       true,
				},
				HTTPDetails: monitor.HTTPDetails{
					Method:              "GET",
					MaxRedirects:        10,
					AcceptedStatusCodes: []string{"200-299"},
					AuthMethod:          monitor.AuthMethodNone,
				},
				GlobalpingDetails: monitor.GlobalpingDetails{
					Subtype:   monitor.GlobalpingSubtypePing,
					Location:  "world",
					IPFamily:  monitor.IPFamilyAuto,
					Protocol:  "ICMP",
					PingCount: 3,
					Hostname:  "example.com",
				},
			},
			updateFunc: func(m monitor.Monitor) {
				g, ok := m.(*monitor.Globalping)
				if !ok {
					panic("failed to assert Globalping monitor")
				}

				g.Name = "Updated Globalping Monitor"
				g.Hostname = "google.com"
				g.Location = "europe"
				g.IPFamily = monitor.IPFamilyIPv4
				g.PingCount = 5
			},
			verifyCreatedFunc: func(t *testing.T, actual monitor.Monitor, id int64) {
				t.Helper()
				var g monitor.Globalping
				err := actual.As(&g)
				require.NoError(t, err)
				require.Equal(t, id, g.ID)
				require.Equal(t, "Test Globalping Monitor", g.Name)
				require.Equal(t, monitor.GlobalpingSubtypePing, g.Subtype)
				require.Equal(t, "world", g.Location)
				require.Equal(t, "example.com", g.Hostname)
				require.Equal(t, "ICMP", g.Protocol)
				require.Equal(t, 3, g.PingCount)
			},
			createTypedFunc: func(t *testing.T, base monitor.Monitor) monitor.Monitor {
				t.Helper()
				var g monitor.Globalping
				err := base.As(&g)
				require.NoError(t, err)
				return &g
			},
			verifyUpdatedFunc: func(t *testing.T, actual monitor.Monitor) {
				t.Helper()
				var g monitor.Globalping
				err := actual.As(&g)
				require.NoError(t, err)
				require.Equal(t, "Updated Globalping Monitor", g.Name)
				require.Equal(t, "google.com", g.Hostname)
				require.Equal(t, "europe", g.Location)
				require.Equal(t, monitor.IPFamilyIPv4, g.IPFamily)
				require.Equal(t, 5, g.PingCount)
			},
			testPauseResume: true,
		},
		{
			name: "SIP Options",
			create: &monitor.SIPOptions{
				Base: monitor.Base{
					Name:           "Test SIP Options Monitor",
					Interval:       60,
					RetryInterval:  60,
					ResendInterval: 0,
					MaxRetries:     3,
					UpsideDown:     false,
					IsActive:       true,
				},
				SIPOptionsDetails: monitor.SIPOptionsDetails{
					Hostname: "sip.example.com",
					Port:     5060,
				},
			},
			updateFunc: func(m monitor.Monitor) {
				sip, ok := m.(*monitor.SIPOptions)
				if !ok {
					panic("failed to assert SIPOptions monitor")
				}

				sip.Name = "Updated SIP Options Monitor"
				sip.Hostname = "sip2.example.com"
				sip.Port = 5061
				sip.DomainExpiryNotification = true
			},
			verifyCreatedFunc: func(t *testing.T, actual monitor.Monitor, id int64) {
				t.Helper()
				var sip monitor.SIPOptions
				err := actual.As(&sip)
				require.NoError(t, err)
				require.Equal(t, id, sip.ID)
				require.Equal(t, "Test SIP Options Monitor", sip.Name)
				require.Equal(t, "sip.example.com", sip.Hostname)
				require.Equal(t, 5060, sip.Port)
			},
			createTypedFunc: func(t *testing.T, base monitor.Monitor) monitor.Monitor {
				t.Helper()
				var sip monitor.SIPOptions
				err := base.As(&sip)
				require.NoError(t, err)
				return &sip
			},
			verifyUpdatedFunc: func(t *testing.T, actual monitor.Monitor) {
				t.Helper()
				var sip monitor.SIPOptions
				err := actual.As(&sip)
				require.NoError(t, err)
				require.Equal(t, "Updated SIP Options Monitor", sip.Name)
				require.Equal(t, "sip2.example.com", sip.Hostname)
				require.Equal(t, 5061, sip.Port)
				require.True(t, sip.DomainExpiryNotification)
			},
			testPauseResume: true,
		},
		{
			name: "System Service",
			create: &monitor.SystemService{
				Base: monitor.Base{
					Name:           "Test System Service Monitor",
					Interval:       60,
					RetryInterval:  60,
					ResendInterval: 0,
					MaxRetries:     3,
					UpsideDown:     false,
					IsActive:       true,
				},
				SystemServiceDetails: monitor.SystemServiceDetails{
					SystemServiceName: "nginx.service",
				},
			},
			updateFunc: func(m monitor.Monitor) {
				ss, ok := m.(*monitor.SystemService)
				if !ok {
					panic("failed to assert SystemService monitor")
				}

				ss.Name = "Updated System Service Monitor"
				ss.SystemServiceName = "sshd.service"
			},
			verifyCreatedFunc: func(t *testing.T, actual monitor.Monitor, id int64) {
				t.Helper()
				var ss monitor.SystemService
				err := actual.As(&ss)
				require.NoError(t, err)
				require.Equal(t, id, ss.ID)
				require.Equal(t, "Test System Service Monitor", ss.Name)
				require.Equal(t, "nginx.service", ss.SystemServiceName)
			},
			createTypedFunc: func(t *testing.T, base monitor.Monitor) monitor.Monitor {
				t.Helper()
				var ss monitor.SystemService
				err := base.As(&ss)
				require.NoError(t, err)
				return &ss
			},
			verifyUpdatedFunc: func(t *testing.T, actual monitor.Monitor) {
				t.Helper()
				var ss monitor.SystemService
				err := actual.As(&ss)
				require.NoError(t, err)
				require.Equal(t, "Updated System Service Monitor", ss.Name)
				require.Equal(t, "sshd.service", ss.SystemServiceName)
			},
			testPauseResume: true,
		},
		{
			name: "PM2",
			create: &monitor.PM2{
				Base: monitor.Base{
					Name:           "Test PM2 Monitor",
					Interval:       60,
					RetryInterval:  60,
					ResendInterval: 0,
					MaxRetries:     3,
					UpsideDown:     false,
					IsActive:       true,
				},
				PM2Details: monitor.PM2Details{
					ProcessName: "api-server",
				},
			},
			updateFunc: func(m monitor.Monitor) {
				pm2, ok := m.(*monitor.PM2)
				if !ok {
					panic("failed to assert PM2 monitor")
				}

				pm2.Name = "Updated PM2 Monitor"
				// The space in "worker 1" is deliberate: the server rejects it
				// for system-service monitors but allows it for pm2, so the
				// update fails if the client ever sends the wrong type.
				pm2.ProcessName = "worker 1"
			},
			verifyCreatedFunc: func(t *testing.T, actual monitor.Monitor, id int64) {
				t.Helper()
				var pm2 monitor.PM2
				err := actual.As(&pm2)
				require.NoError(t, err)
				require.Equal(t, "pm2", pm2.Type())
				require.Equal(t, id, pm2.ID)
				require.Equal(t, "Test PM2 Monitor", pm2.Name)
				require.Equal(t, "api-server", pm2.ProcessName)
			},
			createTypedFunc: func(t *testing.T, base monitor.Monitor) monitor.Monitor {
				t.Helper()
				var pm2 monitor.PM2
				err := base.As(&pm2)
				require.NoError(t, err)
				return &pm2
			},
			verifyUpdatedFunc: func(t *testing.T, actual monitor.Monitor) {
				t.Helper()
				var pm2 monitor.PM2
				err := actual.As(&pm2)
				require.NoError(t, err)
				require.Equal(t, "pm2", pm2.Type())
				require.Equal(t, "Updated PM2 Monitor", pm2.Name)
				require.Equal(t, "worker 1", pm2.ProcessName)
			},
			testPauseResume: true,
		},
		{
			name: "Manual",
			create: &monitor.Manual{
				Base: monitor.Base{
					Name:           "Test Manual Monitor",
					Interval:       60,
					RetryInterval:  60,
					ResendInterval: 0,
					MaxRetries:     0,
					UpsideDown:     false,
					IsActive:       true,
				},
				ManualDetails: monitor.ManualDetails{
					ManualStatus: new(monitor.ManualStatusUp),
				},
			},
			updateFunc: func(m monitor.Monitor) {
				manual, ok := m.(*monitor.Manual)
				if !ok {
					panic("failed to assert Manual monitor")
				}

				manual.Name = "Updated Manual Monitor"
				manual.ManualStatus = new(monitor.ManualStatusDown)
			},
			// ManualStatus is write-only: the server never emits manual_status,
			// so it always reads back as nil.
			verifyCreatedFunc: func(t *testing.T, actual monitor.Monitor, id int64) {
				t.Helper()
				var manual monitor.Manual
				err := actual.As(&manual)
				require.NoError(t, err)
				require.Equal(t, "manual", manual.Type())
				require.Equal(t, id, manual.ID)
				require.Equal(t, "Test Manual Monitor", manual.Name)
				require.Nil(t, manual.ManualStatus)
			},
			createTypedFunc: func(t *testing.T, base monitor.Monitor) monitor.Monitor {
				t.Helper()
				var manual monitor.Manual
				err := base.As(&manual)
				require.NoError(t, err)
				return &manual
			},
			verifyUpdatedFunc: func(t *testing.T, actual monitor.Monitor) {
				t.Helper()
				var manual monitor.Manual
				err := actual.As(&manual)
				require.NoError(t, err)
				require.Equal(t, "manual", manual.Type())
				require.Equal(t, "Updated Manual Monitor", manual.Name)
				require.Nil(t, manual.ManualStatus)
			},
			testPauseResume: true,
		},
		{
			name: "NTP",
			create: &monitor.NTP{
				Base: monitor.Base{
					Name:           "Test NTP Monitor",
					Interval:       300,
					RetryInterval:  60,
					ResendInterval: 0,
					MaxRetries:     3,
					UpsideDown:     false,
					IsActive:       true,
				},
				// Timeout is left unset on purpose: the server column is
				// NOT NULL, so MarshalJSON has to substitute a value.
				NTPDetails: monitor.NTPDetails{
					Hostname:                   "pool.ntp.org",
					Port:                       new(int64(1123)),
					NTPStratumThreshold:        new(int64(4)),
					NTPTimeOffsetThreshold:     new(int64(500)),
					NTPRootDispersionThreshold: new(int64(250)),
				},
			},
			updateFunc: func(m monitor.Monitor) {
				ntp, ok := m.(*monitor.NTP)
				if !ok {
					panic("failed to assert NTP monitor")
				}

				ntp.Name = "Updated NTP Monitor"
				ntp.Hostname = "time.cloudflare.com"
				ntp.Port = new(int64(1123))
				ntp.Timeout = new(float64(20))
				ntp.NTPStratumThreshold = new(int64(3))
				ntp.NTPTimeOffsetThreshold = new(int64(250))
				ntp.NTPRootDispersionThreshold = new(int64(100))
			},
			verifyCreatedFunc: func(t *testing.T, actual monitor.Monitor, id int64) {
				t.Helper()
				var ntp monitor.NTP
				err := actual.As(&ntp)
				require.NoError(t, err)
				require.Equal(t, id, ntp.ID)
				require.Equal(t, "Test NTP Monitor", ntp.Name)
				require.Equal(t, "pool.ntp.org", ntp.Hostname)
				require.NotNil(t, ntp.Port)
				require.Equal(t, int64(1123), *ntp.Port)
				require.NotNil(t, ntp.Timeout)
				require.InEpsilon(t, float64(10), *ntp.Timeout, 0)
				require.NotNil(t, ntp.NTPStratumThreshold)
				require.Equal(t, int64(4), *ntp.NTPStratumThreshold)
				require.NotNil(t, ntp.NTPTimeOffsetThreshold)
				require.Equal(t, int64(500), *ntp.NTPTimeOffsetThreshold)
				require.NotNil(t, ntp.NTPRootDispersionThreshold)
				require.Equal(t, int64(250), *ntp.NTPRootDispersionThreshold)
			},
			createTypedFunc: func(t *testing.T, base monitor.Monitor) monitor.Monitor {
				t.Helper()
				var ntp monitor.NTP
				err := base.As(&ntp)
				require.NoError(t, err)
				return &ntp
			},
			verifyUpdatedFunc: func(t *testing.T, actual monitor.Monitor) {
				t.Helper()
				var ntp monitor.NTP
				err := actual.As(&ntp)
				require.NoError(t, err)
				require.Equal(t, "Updated NTP Monitor", ntp.Name)
				require.Equal(t, "time.cloudflare.com", ntp.Hostname)
				require.NotNil(t, ntp.Port)
				require.Equal(t, int64(1123), *ntp.Port)
				require.NotNil(t, ntp.Timeout)
				require.InEpsilon(t, float64(20), *ntp.Timeout, 0)
				require.NotNil(t, ntp.NTPStratumThreshold)
				require.Equal(t, int64(3), *ntp.NTPStratumThreshold)
				require.NotNil(t, ntp.NTPTimeOffsetThreshold)
				require.Equal(t, int64(250), *ntp.NTPTimeOffsetThreshold)
				require.NotNil(t, ntp.NTPRootDispersionThreshold)
				require.Equal(t, int64(100), *ntp.NTPRootDispersionThreshold)
			},
			testPauseResume: true,
		},
		{
			name: "SFTP",
			create: &monitor.SFTP{
				Base: monitor.Base{
					Name:           "Test SFTP Monitor",
					Interval:       60,
					RetryInterval:  60,
					ResendInterval: 0,
					MaxRetries:     3,
					UpsideDown:     false,
					IsActive:       true,
				},
				// Timeout is left unset on purpose: the server column is
				// NOT NULL, so MarshalJSON has to substitute a value.
				SFTPDetails: monitor.SFTPDetails{
					Hostname:      "sftp.example.com",
					Port:          new(int64(22)),
					SSHUsername:   "sftpuser",
					SSHAuthMethod: monitor.SFTPAuthMethodPassword,
					SSHPassword:   new("sftppass"),
					SFTPPath:      new("/upload"),
				},
			},
			updateFunc: func(m monitor.Monitor) {
				sftp, ok := m.(*monitor.SFTP)
				if !ok {
					panic("failed to assert SFTP monitor")
				}

				sftp.Name = "Updated SFTP Monitor"
				sftp.Hostname = "files.example.com"
				sftp.Port = new(int64(2222))
				sftp.Timeout = new(float64(20))
				sftp.SSHUsername = "deploy"
				sftp.SSHAuthMethod = monitor.SFTPAuthMethodPrivateKey
				sftp.SSHPassword = nil
				sftp.SSHPrivateKey = new(
					"-----BEGIN OPENSSH PRIVATE KEY-----\nabc\n-----END OPENSSH PRIVATE KEY-----",
				)
				sftp.SSHPassphrase = new("secret")
				sftp.SFTPPath = new("/srv/incoming")
			},
			verifyCreatedFunc: func(t *testing.T, actual monitor.Monitor, id int64) {
				t.Helper()
				var sftp monitor.SFTP
				err := actual.As(&sftp)
				require.NoError(t, err)
				require.Equal(t, id, sftp.ID)
				require.Equal(t, "Test SFTP Monitor", sftp.Name)
				require.Equal(t, "sftp.example.com", sftp.Hostname)
				require.NotNil(t, sftp.Port)
				require.Equal(t, int64(22), *sftp.Port)
				require.NotNil(t, sftp.Timeout)
				require.InEpsilon(t, float64(10), *sftp.Timeout, 0)
				require.Equal(t, "sftpuser", sftp.SSHUsername)
				require.Equal(t, monitor.SFTPAuthMethodPassword, sftp.SSHAuthMethod)
				require.NotNil(t, sftp.SSHPassword)
				require.Equal(t, "sftppass", *sftp.SSHPassword)
				require.NotNil(t, sftp.SFTPPath)
				require.Equal(t, "/upload", *sftp.SFTPPath)
			},
			createTypedFunc: func(t *testing.T, base monitor.Monitor) monitor.Monitor {
				t.Helper()
				var sftp monitor.SFTP
				err := base.As(&sftp)
				require.NoError(t, err)
				return &sftp
			},
			verifyUpdatedFunc: func(t *testing.T, actual monitor.Monitor) {
				t.Helper()
				var sftp monitor.SFTP
				err := actual.As(&sftp)
				require.NoError(t, err)
				require.Equal(t, "Updated SFTP Monitor", sftp.Name)
				require.Equal(t, "files.example.com", sftp.Hostname)
				require.NotNil(t, sftp.Port)
				require.Equal(t, int64(2222), *sftp.Port)
				require.NotNil(t, sftp.Timeout)
				require.InEpsilon(t, float64(20), *sftp.Timeout, 0)
				require.Equal(t, "deploy", sftp.SSHUsername)
				require.Equal(t, monitor.SFTPAuthMethodPrivateKey, sftp.SSHAuthMethod)
				require.Nil(t, sftp.SSHPassword)
				require.NotNil(t, sftp.SSHPrivateKey)
				require.Equal(
					t,
					"-----BEGIN OPENSSH PRIVATE KEY-----\nabc\n-----END OPENSSH PRIVATE KEY-----",
					*sftp.SSHPrivateKey,
				)
				require.NotNil(t, sftp.SSHPassphrase)
				require.Equal(t, "secret", *sftp.SSHPassphrase)
				require.NotNil(t, sftp.SFTPPath)
				require.Equal(t, "/srv/incoming", *sftp.SFTPPath)
			},
			testPauseResume: true,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
			defer cancel()

			var dockerHostID int64
			// For Docker monitors, we need to create a Docker host first
			if tc.name == "Docker" {
				hostID, err := client.CreateDockerHost(ctx, dockerhost.Config{
					Name:         "Test Docker Host",
					DockerDaemon: "unix:///var/run/docker.sock",
					DockerType:   "socket",
				})
				require.NoError(t, err)
				dockerHostID = hostID

				// Update the monitor's docker_host to use the created host
				dockerMonitor, ok := tc.create.(*monitor.Docker)
				if !ok {
					panic("failed to assert Docker monitor")
				}

				dockerMonitor.DockerHost = dockerHostID
				tc.create = dockerMonitor
			}

			var initialCount int
			monitors, err := client.GetMonitors(ctx)
			require.NoError(t, err)
			initialCount = len(monitors)

			// Create
			created := tc.create
			monitorID, err := client.CreateMonitor(ctx, created)
			require.NoError(t, err)
			require.Positive(t, monitorID)

			// Verify count increased
			monitors, err = client.GetMonitors(ctx)
			require.NoError(t, err)
			require.Len(t, monitors, initialCount+1)

			// Retrieve
			retrievedMonitor, err := client.GetMonitor(ctx, monitorID)
			require.NoError(t, err)
			require.Equal(t, monitorID, retrievedMonitor.ID)

			// Verify retrieved monitor
			retrieved := tc.createTypedFunc(t, &retrievedMonitor)
			tc.verifyCreatedFunc(t, retrieved, monitorID)

			// Update
			tc.updateFunc(retrieved)
			err = client.UpdateMonitor(ctx, retrieved)
			require.NoError(t, err)

			// Verify update
			updated, err := client.GetMonitor(ctx, monitorID)
			require.NoError(t, err)
			updatedTyped := tc.createTypedFunc(t, &updated)
			tc.verifyUpdatedFunc(t, updatedTyped)

			// Pause/Resume if supported
			if tc.testPauseResume {
				err = client.PauseMonitor(ctx, monitorID)
				require.NoError(t, err)

				err = client.ResumeMonitor(ctx, monitorID)
				require.NoError(t, err)
			}

			// Delete
			err = client.DeleteMonitor(ctx, monitorID)
			require.NoError(t, err)

			// Verify count restored
			monitors, err = client.GetMonitors(ctx)
			require.NoError(t, err)
			require.Len(t, monitors, initialCount)

			// Clean up Docker host if created
			if dockerHostID > 0 {
				err = client.DeleteDockerHost(ctx, dockerHostID)
				require.NoError(t, err)
			}
		})
	}
}

func TestMonitorPingTimeoutBelowPerRequestDefault(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test")
	}

	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()

	ping := &monitor.Ping{
		Base: monitor.Base{
			Name:          "Test Ping Timeout",
			Interval:      60,
			RetryInterval: 60,
			MaxRetries:    0,
			IsActive:      false,
		},
		PingDetails: monitor.PingDetails{
			Hostname:   "127.0.0.1",
			PacketSize: 56,
			Timeout:    new(float64(1)),
		},
	}

	monitorID, err := client.CreateMonitor(ctx, ping)
	require.NoError(t, err)

	defer func() {
		err := client.DeleteMonitor(ctx, monitorID)
		require.NoError(t, err)
	}()

	var created monitor.Ping
	err = client.GetMonitorAs(ctx, monitorID, &created)
	require.NoError(t, err)
	require.Equal(t, new(float64(1)), created.Timeout)

	created.Name = "Updated Ping Timeout"
	err = client.UpdateMonitor(ctx, &created)
	require.NoError(t, err)

	var updated monitor.Ping
	err = client.GetMonitorAs(ctx, monitorID, &updated)
	require.NoError(t, err)
	require.Equal(t, new(float64(1)), updated.Timeout)
}

// TestGetMonitorsListShape pins what the monitor list describes on each server
// line, see GetMonitors: a 3.x server sends compact entries that identify the
// monitor and leave every other field at its zero value, with Description
// standing in for the fields the compact form drops, while GetMonitor returns
// the full monitor on both lines. If this assertion fails, the server changed
// the payload and the GetMonitors documentation and the README have to follow.
func TestGetMonitorsListShape(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test")
	}

	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()

	description := "list shape " + randomString(8)

	ping := &monitor.Ping{
		Base: monitor.Base{
			Name:          "Test List Shape",
			Description:   &description,
			Interval:      60,
			RetryInterval: 60,
			MaxRetries:    0,
			IsActive:      false,
		},
		PingDetails: monitor.PingDetails{
			Hostname:   "127.0.0.1",
			PacketSize: 56,
			Timeout:    new(float64(1)),
		},
	}

	monitorID, err := client.CreateMonitor(ctx, ping)
	require.NoError(t, err)

	defer func() {
		err := client.DeleteMonitor(ctx, monitorID)
		require.NoError(t, err)
	}()

	monitors, err := client.GetMonitors(ctx)
	require.NoError(t, err)

	index := slices.IndexFunc(monitors, func(m monitor.Base) bool { return m.ID == monitorID })
	require.NotEqual(t, -1, index, "the list identifies the monitor on both lines")

	listed := monitors[index]
	require.Equal(t, "Test List Shape", listed.Name)
	require.Equal(t, "ping", listed.Type())
	require.Equal(t, int64(60), listed.Interval)

	full, err := client.GetMonitor(ctx, monitorID)
	require.NoError(t, err)
	require.NotNil(t, full.Description)
	require.Equal(t, description, *full.Description)

	switch client.AuthScheme() {
	case kuma.AuthSchemeHTTP:
		require.Nil(t, listed.Description, "a 3.x server sends the list in its compact form")

	case kuma.AuthSchemeSocket:
		require.NotNil(t, listed.Description, "a 2.x server sends the full monitors")
		require.Equal(t, description, *listed.Description)

	case kuma.AuthSchemeAuto:
		t.Fatal("the client reports the scheme it detected, never auto")

	default:
		t.Fatalf("unexpected auth scheme %s", client.AuthScheme())
	}
}
