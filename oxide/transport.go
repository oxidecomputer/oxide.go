package oxide

import (
	"bytes"
	"context"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/oxidecomputer/oxide.go/oxide/types"
)

// RawResponse represents an arbitrary HTTP response (such as binary downloads,
// HEAD responses, or form-based auth endpoints). Callers must close Body when
// non-nil.
type RawResponse struct {
	StatusCode int
	Header     http.Header
	Body       io.ReadCloser
}

// Close closes the underlying response body if non-nil.
func (r *RawResponse) Close() error {
	if r == nil || r.Body == nil {
		return nil
	}
	return r.Body.Close()
}

// Bytes reads the full response body and closes it.
func (r *RawResponse) Bytes() ([]byte, error) {
	if r == nil || r.Body == nil {
		return nil, nil
	}
	defer r.Body.Close()
	return io.ReadAll(r.Body)
}

// DecodeJSON reads and decodes the response body as JSON into dst, then closes Body.
func (r *RawResponse) DecodeJSON(dst any) error {
	if r == nil || r.Body == nil {
		return io.EOF
	}
	defer r.Body.Close()
	return jsonv2.UnmarshalRead(r.Body, dst)
}

// RedirectResponse represents a 303 See Other response from SAML login.
type RedirectResponse struct {
	StatusCode int
	Location   string
	Header     http.Header
}

// WebSocketRequest holds the prepared WebSocket URL (ws:// or wss://) and
// HTTP headers (including API-Version, Authorization, and User-Agent) for
// upgrading an Oxide WebSocket endpoint with any WebSocket client library.
type WebSocketRequest struct {
	URL    string
	Header http.Header
}

type requestSpec struct {
	statusCodes []int // A default-only response accepts any 2xx status.
	method      string
	path        []string // Unescaped segments in route order.
	query       url.Values
	headers     http.Header
	jsonBody    any
	formBody    url.Values
	rawBody     io.Reader
}

func (c *Client) buildURL(segments []string, query url.Values) (*url.URL, error) {
	escaped := make([]string, len(segments))
	for i, segment := range segments {
		// JoinPath cleans dot segments. Check embedded ones too, since a
		// proxy may decode escaped slashes before normalizing the path.
		for part := range strings.SplitSeq(segment, "/") {
			if part == "." || part == ".." {
				return nil, errors.New(`oxide: request path must not contain "." or ".." segments`)
			}
		}
		escaped[i] = url.PathEscape(segment)
	}
	u := c.baseURL.JoinPath(escaped...)
	u.RawQuery = query.Encode()
	return u, nil
}

func (c *Client) buildWebSocketRequest(path []string, query url.Values, extra http.Header) (WebSocketRequest, error) {
	u, err := c.buildURL(path, query)
	if err != nil {
		return WebSocketRequest{}, err
	}
	if u.Scheme == "https" {
		u.Scheme = "wss"
	} else {
		u.Scheme = "ws"
	}
	h := make(http.Header)
	if extra != nil {
		for k, vals := range extra {
			for _, v := range vals {
				h.Add(k, v)
			}
		}
	}
	if APIVersion != "" {
		h.Set("API-Version", APIVersion)
	}
	if c.token != "" {
		h.Set("Authorization", "Bearer "+c.token)
	}
	if c.userAgent != "" {
		h.Set("User-Agent", c.userAgent)
	}
	return WebSocketRequest{URL: u.String(), Header: h}, nil
}

func (c *Client) newRequest(ctx context.Context, spec requestSpec) (*http.Request, error) {
	u, err := c.buildURL(spec.path, spec.query)
	if err != nil {
		return nil, err
	}
	var body io.Reader
	var contentType string

	switch {
	case spec.jsonBody != nil:
		data, err := jsonv2.Marshal(spec.jsonBody)
		if err != nil {
			return nil, fmt.Errorf("oxide: marshal request body: %w", err)
		}
		body = bytes.NewReader(data)
		contentType = "application/json"
	case spec.formBody != nil:
		body = strings.NewReader(spec.formBody.Encode())
		contentType = "application/x-www-form-urlencoded"
	case spec.rawBody != nil:
		body = spec.rawBody
		contentType = "application/octet-stream"
	}

	req, err := http.NewRequestWithContext(ctx, spec.method, u.String(), body)
	if err != nil {
		return nil, fmt.Errorf("oxide: create request: %w", err)
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	if APIVersion != "" {
		req.Header.Set("API-Version", APIVersion)
	}
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	if c.userAgent != "" {
		req.Header.Set("User-Agent", c.userAgent)
	}
	for k, vals := range spec.headers {
		for _, v := range vals {
			req.Header.Add(k, v)
		}
	}
	return req, nil
}

func (c *Client) do(ctx context.Context, spec requestSpec) (*http.Response, error) {
	req, err := c.newRequest(ctx, spec)
	if err != nil {
		return nil, err
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	accepted := resp.StatusCode >= 200 && resp.StatusCode < 300
	if len(spec.statusCodes) > 0 {
		accepted = slices.Contains(spec.statusCodes, resp.StatusCode)
	}
	if !accepted {
		defer resp.Body.Close()
		return nil, decodeAPIError(resp)
	}
	return resp, nil
}

func (c *Client) doJSON(ctx context.Context, spec requestSpec, dst any) error {
	if spec.headers == nil {
		spec.headers = make(http.Header)
	}
	spec.headers.Set("Accept", "application/json")
	resp, err := c.do(ctx, spec)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if err := jsonv2.UnmarshalRead(resp.Body, dst); err != nil {
		return fmt.Errorf("oxide: decode response body: %w", err)
	}
	return nil
}

func (c *Client) doEmpty(ctx context.Context, spec requestSpec) error {
	resp, err := c.do(ctx, spec)
	if err != nil {
		return err
	}
	resp.Body.Close()
	return nil
}

func (c *Client) doRaw(ctx context.Context, spec requestSpec) (*RawResponse, error) {
	resp, err := c.do(ctx, spec)
	if err != nil {
		return nil, err
	}

	return &RawResponse{
		StatusCode: resp.StatusCode,
		Header:     resp.Header.Clone(),
		Body:       resp.Body,
	}, nil
}

func (c *Client) doRedirect(ctx context.Context, spec requestSpec) (*RedirectResponse, error) {
	resp, err := c.do(ctx, spec)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	return &RedirectResponse{
		StatusCode: resp.StatusCode,
		Location:   resp.Header.Get("Location"),
		Header:     resp.Header.Clone(),
	}, nil
}

func decodeAPIError(resp *http.Response) error {
	raw, _ := io.ReadAll(resp.Body)
	apiErr := &APIError{
		StatusCode: resp.StatusCode,
		Header:     resp.Header.Clone(),
		RawBody:    raw,
	}
	var payload types.Error
	if len(raw) > 0 && jsonv2.Unmarshal(raw, &payload) == nil && (payload.Message != "" || payload.RequestID != "") {
		apiErr.Message = payload.Message
		apiErr.RequestID = payload.RequestID
		if payload.ErrorCode != nil {
			apiErr.ErrorCode = *payload.ErrorCode
		}
	} else if len(raw) > 0 {
		apiErr.Message = strings.TrimSpace(string(raw))
	}
	return apiErr
}
