package config

import (
	"net/url"
	"strings"
)

// AIKeyScope identifies where an AI API key may be sent: the provider name,
// plus the base URL's origin for "custom". A stored key is only used while the
// selected provider's scope equals the one it was saved with.
func AIKeyScope(provider, baseURL string) string {
	switch provider {
	case "":
		return "anthropic" // the default provider
	case "custom":
		return strings.TrimSpace("custom " + urlOrigin(baseURL))
	default:
		return provider
	}
}

// urlOrigin is raw's scheme, host and port, with a scheme's default port
// left out. It is empty when raw isn't an absolute URL.
func urlOrigin(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme == "" || u.Host == "" {
		return ""
	}
	host := strings.ToLower(u.Host)
	switch u.Scheme {
	case "https":
		host = strings.TrimSuffix(host, ":443")
	case "http":
		host = strings.TrimSuffix(host, ":80")
	}
	return u.Scheme + "://" + host
}
