package kuma

import (
	"errors"
	"fmt"
)

// ErrInvalidRequestConfig is matched by every RequestConfigError.
var ErrInvalidRequestConfig = errors.New("invalid request configuration")

// ErrRedirectRefused is matched by every RedirectError.
var ErrRedirectRefused = errors.New("redirect refused")

// ErrAuthSchemeProbe is matched by every ProbeError.
var ErrAuthSchemeProbe = errors.New("auth scheme probe failed")

// RequestConfigOption names the part of the configuration a
// RequestConfigError is about.
type RequestConfigOption string

const (
	// RequestConfigHeaders stands for WithHeaders.
	RequestConfigHeaders RequestConfigOption = "WithHeaders"

	// RequestConfigUserAgent stands for WithUserAgent.
	RequestConfigUserAgent RequestConfigOption = "WithUserAgent"

	// RequestConfigAPIKey stands for WithAPIKey.
	RequestConfigAPIKey RequestConfigOption = "WithAPIKey"

	// RequestConfigBaseURL stands for the base URL given to New.
	RequestConfigBaseURL RequestConfigOption = "base URL"
)

// RequestConfigError is returned by New when it rejects the headers, the
// User-Agent or the API key it is configured with, WithAPIKey next to another
// credential or WithAutosetup, a base URL that does not parse or whose scheme
// is not http, https, ws or wss, or a base URL with userinfo next to an API key
// or an Authorization header. New rejects them before it sends any request,
// and another attempt with the same configuration fails the same way.
//
// What the server makes of an API key is not a RequestConfigError, see
// ErrAPIKeyUnsupported, ErrAPIKeySetupRequired and ErrAPIKeyRejected.
//
// It wraps ErrInvalidRequestConfig.
type RequestConfigError struct {
	// Option is what has to change. For an Authorization header next to
	// WithAPIKey that is RequestConfigHeaders, for userinfo next to either of
	// them, or an invalid base URL, RequestConfigBaseURL, and for WithAPIKey next to another credential
	// or WithAutosetup RequestConfigAPIKey.
	Option RequestConfigOption

	// Header is the name of the rejected header for RequestConfigHeaders and
	// RequestConfigUserAgent, and empty otherwise.
	Header string

	message string
}

// Error tells what is wrong with the configuration, without the value of a
// header, the API key or a password in the base URL.
func (e *RequestConfigError) Error() string {
	if e.message == "" {
		return ErrInvalidRequestConfig.Error()
	}

	return e.message
}

// Unwrap returns ErrInvalidRequestConfig.
func (*RequestConfigError) Unwrap() error {
	return ErrInvalidRequestConfig
}

// RedirectError is returned when the client refuses to follow a redirect that
// leaves the origin of the base URL, see WithHeaders. A redirect within that
// origin is followed, but fails the auth scheme probe, see ProbeError.
//
// It wraps ErrRedirectRefused.
type RedirectError struct {
	// From is the URL that answered with the redirect, with a password in it
	// redacted, see url.URL.Redacted.
	From string

	// To is the URL the redirect leads to, redacted like From.
	To string

	// HTTPSUpgrade reports whether the redirect leads from http to https on
	// the same host, whatever the ports.
	HTTPSUpgrade bool

	// advice is what to do about the redirect, see suggestBaseURL and
	// redirectNote.
	advice string
}

// Error names both URLs and, where the redirect tells it, the base URL to use
// instead.
func (e *RedirectError) Error() string {
	reason := "leaves the server's origin"
	if e.HTTPSUpgrade {
		reason = "upgrades to https"
	}

	msg := fmt.Sprintf("redirect from %s to %s %s", e.From, e.To, reason)
	if e.advice != "" {
		msg += "; " + e.advice
	}

	return msg
}

// Unwrap returns ErrRedirectRefused.
func (*RedirectError) Unwrap() error {
	return ErrRedirectRefused
}

// ProbeError is returned by New when the request that detects the auth scheme,
// see WithAuthScheme, gets an answer neither Uptime Kuma 2.x nor 3.x gives,
// such as the one of an access proxy in front of the server. That includes a
// redirect within the origin of the base URL that cannot be followed to its
// end, such as a loop, and one with an invalid Location, see Err.
//
// A probe that gets no answer is not a ProbeError: a network failure or a
// timeout is reported as such, and a redirect that leaves the origin of the
// base URL as a RedirectError.
//
// It wraps ErrAuthSchemeProbe, and Err where it is set.
type ProbeError struct {
	// URL is the URL of the probe, with a password in it redacted, see
	// url.URL.Redacted.
	URL string

	// FinalURL is the URL that gave the (last) answer, redacted like URL. It is the
	// same as URL unless Redirected is set.
	FinalURL string

	// Redirected reports whether the probe was redirected to another URL within
	// the origin of the base URL. The redirect alone makes the probe fail, whatever
	// StatusCode and ContentType are: they describe the answer of FinalURL,
	// such as the 200 of a sign-in page.
	Redirected bool

	// StatusCode is the HTTP status of the answer.
	StatusCode int

	// ContentType is the Content-Type header of the answer, as it was sent.
	ContentType string

	// Err is why the redirect in the answer could not be followed, and nil for
	// any other answer. StatusCode and ContentType are those of that redirect.
	Err error
}

// Error describes the answer and what may have caused it.
func (e *ProbeError) Error() string {
	if e.Err != nil {
		return fmt.Sprintf(
			"detect auth scheme: %s; neither Uptime Kuma 2.x nor 3.x redirects GET %s; an access proxy "+
				"in front of the server may be redirecting it (check WithHeaders), or pin the scheme "+
				"with WithAuthScheme",
			e.Err, e.URL,
		)
	}

	if e.Redirected {
		return fmt.Sprintf(
			"detect auth scheme: GET %s was redirected to %s, which neither "+
				"Uptime Kuma 2.x nor 3.x does; an access proxy in front of the server may be "+
				"redirecting to its sign-in (check WithHeaders), or pin the scheme with WithAuthScheme",
			e.URL, e.FinalURL,
		)
	}

	return fmt.Sprintf(
		"detect auth scheme: GET %s answered status %d with Content-Type %q, "+
			"which is neither Uptime Kuma 2.x nor 3.x; an access proxy in front of the server may "+
			"be rejecting the request (check WithHeaders), or pin the scheme with WithAuthScheme",
		e.URL, e.StatusCode, e.ContentType,
	)
}

// Unwrap returns ErrAuthSchemeProbe, and Err where it is set.
func (e *ProbeError) Unwrap() []error {
	if e.Err == nil {
		return []error{ErrAuthSchemeProbe}
	}

	return []error{ErrAuthSchemeProbe, e.Err}
}
