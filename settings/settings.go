package settings

// Settings represents the general server settings of Uptime Kuma.
type Settings struct {
	ServerTimezone      string `json:"serverTimezone"`
	KeepDataPeriodDays  int    `json:"keepDataPeriodDays"`
	CheckUpdate         bool   `json:"checkUpdate"`
	SearchEngineIndex   bool   `json:"searchEngineIndex"`
	EntryPage           string `json:"entryPage"`
	NSCD                bool   `json:"nscd"`
	TLSExpiryNotifyDays []int  `json:"tlsExpiryNotifyDays"`
	TrustProxy          bool   `json:"trustProxy"`
	PrimaryBaseURL      string `json:"primaryBaseURL"`
	SteamAPIKey         string `json:"steamAPIKey"`
	ChromeExecutable    string `json:"chromeExecutable"`

	// PrometheusAPIEnabled serves the Prometheus metrics on /metrics, which an
	// Uptime Kuma 3.x server answers with 404 unless this is true. It is off by
	// default. Scraping also takes valid credentials, unless authentication is
	// disabled on the server.
	//
	// The setting exists on 3.x only, leave it nil for a 2.x server. Nil is not
	// sent and keeps the stored value, but has a side effect where that value is
	// true: the server takes the missing key for a change and pauses the event
	// loop delay sampling (nodejs_eventloop_lag_*) until the next request to
	// /metrics. Sending back the value GetSettings returned avoids that.
	PrometheusAPIEnabled *bool `json:"prometheusApiEnabled,omitempty"`

	// APIEnabled turns on "API and MCP": the HTTP API, MCP and the login with an
	// API key on the socket.io API. It is off by default and alpha upstream.
	//
	// The setting exists on 3.x only, leave it nil for a 2.x server. Nil is not
	// sent and keeps the stored value.
	APIEnabled *bool `json:"apiEnabled,omitempty"`
}
