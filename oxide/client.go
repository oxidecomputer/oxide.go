package oxide

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const defaultUserAgent = "oxide.go"

type clientRuntime struct {
	baseURL    *url.URL
	token      string
	httpClient *http.Client
	userAgent  string
}

type clientConfig struct {
	// nil means omitted; an explicit empty value must not fall back to the environment.
	host              *string
	token             *string
	profile           *string
	useDefaultProfile bool
	unauthenticated   bool
	configDir         string
	httpClient        *http.Client
	userAgent         string
}

// ClientOption configures a Client created by NewClient.
type ClientOption func(*clientConfig)

// WithHost sets the base URL of the Oxide API (for example, "https://api.oxide.computer").
// A host without a scheme defaults to HTTPS. Path prefixes are allowed,
// but the URL must not contain a query or fragment.
// Overrides OXIDE_HOST and conflicts with WithProfile or WithDefaultProfile.
func WithHost(host string) ClientOption {
	return func(c *clientConfig) {
		c.host = &host
	}
}

// WithToken sets the Oxide API bearer token.
// Overrides OXIDE_TOKEN and conflicts with WithProfile or WithDefaultProfile.
func WithToken(token string) ClientOption {
	return func(c *clientConfig) {
		c.token = &token
	}
}

// WithProfile selects a named profile from the Oxide CLI credentials.toml file.
// Overrides OXIDE_PROFILE and conflicts with WithHost, WithToken, or WithDefaultProfile.
func WithProfile(profile string) ClientOption {
	return func(c *clientConfig) {
		c.profile = &profile
	}
}

// WithDefaultProfile uses OXIDE_PROFILE if set, otherwise the default-profile
// configured in the Oxide CLI config.toml file.
// Conflicts with WithHost, WithToken, or WithProfile.
func WithDefaultProfile() ClientOption {
	return func(c *clientConfig) {
		c.useDefaultProfile = true
	}
}

// WithUnauthenticated allows constructing a Client with a host URL and no bearer
// token (useful for unauthenticated endpoints such as device auth or login).
func WithUnauthenticated() ClientOption {
	return func(c *clientConfig) {
		c.unauthenticated = true
	}
}

// WithConfigDir overrides the directory searched for Oxide CLI credentials.toml
// and config.toml files (defaults to $HOME/.config/oxide).
func WithConfigDir(dir string) ClientOption {
	return func(c *clientConfig) {
		c.configDir = dir
	}
}

// WithHTTPClient supplies a custom *http.Client for API requests.
// The SDK uses a shallow copy with automatic redirects disabled.
func WithHTTPClient(httpClient *http.Client) ClientOption {
	return func(c *clientConfig) {
		c.httpClient = httpClient
	}
}

// WithUserAgent overrides the User-Agent header sent on API requests.
func WithUserAgent(userAgent string) ClientOption {
	return func(c *clientConfig) {
		c.userAgent = userAgent
	}
}

// NewClient creates a new Oxide API client.
//
// Authentication is resolved from functional options first, falling back to
// environment variables (OXIDE_HOST + OXIDE_TOKEN, or OXIDE_PROFILE) and Oxide
// CLI configuration files ($HOME/.config/oxide/credentials.toml and config.toml).
func NewClient(opts ...ClientOption) (*Client, error) {
	var cfg clientConfig
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}

	creds, err := resolveCredentials(&cfg)
	if err != nil {
		return nil, err
	}

	host := creds.host
	if !strings.Contains(host, "://") {
		host = "https://" + host
	}
	parsedURL, err := url.Parse(host)
	if err != nil || parsedURL.Hostname() == "" || strings.ContainsAny(host, "?#") ||
		(parsedURL.Scheme != "https" && parsedURL.Scheme != "http") {
		return nil, fmt.Errorf("oxide: invalid host URL %q", creds.host)
	}

	httpClient := http.Client{Timeout: 600 * time.Second}
	if cfg.httpClient != nil {
		httpClient = *cfg.httpClient
	}
	// Validate the original response, including SAML's 303, before any redirect.
	httpClient.CheckRedirect = func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}

	userAgent := cfg.userAgent
	if userAgent == "" {
		userAgent = defaultUserAgent
	}

	c := &Client{clientRuntime: clientRuntime{
		baseURL:    parsedURL,
		token:      creds.token,
		httpClient: &httpClient,
		userAgent:  userAgent,
	}}
	c.initServices()
	return c, nil
}
