package oxide

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const defaultUserAgent = "oxide.go"

// Client communicates with the Oxide Region API.
//
// Client is safe for concurrent use by multiple goroutines once constructed
// with NewClient.
type Client struct {
	clientServices

	baseURL    *url.URL
	token      string
	httpClient *http.Client
	userAgent  string
}

type clientConfig struct {
	host              string
	token             string
	profile           string
	useDefaultProfile bool
	unauthenticated   bool
	configDir         string
	httpClient        *http.Client
	userAgent         string
}

// ClientOption configures a Client created by NewClient.
type ClientOption func(*clientConfig)

// WithHost sets the base URL of the Oxide API (for example, "https://api.oxide.computer").
// Overrides OXIDE_HOST and conflicts with WithProfile or WithDefaultProfile.
func WithHost(host string) ClientOption {
	return func(c *clientConfig) {
		c.host = host
	}
}

// WithToken sets the Oxide API bearer token.
// Overrides OXIDE_TOKEN and conflicts with WithProfile or WithDefaultProfile.
func WithToken(token string) ClientOption {
	return func(c *clientConfig) {
		c.token = token
	}
}

// WithProfile selects a named profile from the Oxide CLI credentials.toml file.
// Overrides OXIDE_PROFILE and conflicts with WithHost, WithToken, or WithDefaultProfile.
func WithProfile(profile string) ClientOption {
	return func(c *clientConfig) {
		c.profile = profile
	}
}

// WithDefaultProfile loads the default-profile configured in the Oxide CLI config.toml file.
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

	parsedURL, err := url.Parse(strings.TrimRight(creds.host, "/"))
	if err != nil || parsedURL.Scheme == "" || parsedURL.Host == "" {
		return nil, fmt.Errorf("oxide: invalid host URL %q", creds.host)
	}

	httpClient := cfg.httpClient
	if httpClient == nil {
		httpClient = &http.Client{
			Timeout: 600 * time.Second,
		}
	}

	userAgent := cfg.userAgent
	if userAgent == "" {
		userAgent = defaultUserAgent
	}

	c := &Client{
		baseURL:    parsedURL,
		token:      creds.token,
		httpClient: httpClient,
		userAgent:  userAgent,
	}
	c.initServices()
	return c, nil
}
