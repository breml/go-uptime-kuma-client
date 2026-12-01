package kuma_test

import (
	"os"
	"regexp"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// TestServerVersionAgainstServer covers the version a real server reports: the
// full version of the image, including the suffix of a prerelease such as
// 3.0.0-beta.3.
func TestServerVersionAgainstServer(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test")
	}

	e2eTest, _ := strconv.ParseBool(os.Getenv("E2E_TEST"))
	if !e2eTest {
		t.Skip(`skipping end to end test, "E2E_TEST" env var not set`)
	}

	_, tag := kumaImage()
	if !regexp.MustCompile(`^\d+\.\d+\.\d+(-beta\.\d+)?$`).MatchString(tag) {
		t.Skipf("the image tag %q does not state the version", tag)
	}

	// The server sends the version after the login, so it may still be on its
	// way when New returns.
	require.Eventually(t, func() bool {
		return client.ServerVersion() != ""
	}, 5*time.Second, 10*time.Millisecond)

	require.Equal(t, tag, client.ServerVersion())
}
