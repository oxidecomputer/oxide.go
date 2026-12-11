package oxide

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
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

// RedirectResponse represents a 3xx redirect response (such as SAML login).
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
	method   string
	path     string
	query    url.Values
	headers  http.Header
	jsonBody any
	formBody url.Values
	rawBody  io.Reader
}

func (c *Client) buildURL(path string, query url.Values) string {
	base := strings.TrimRight(c.baseURL.String(), "/")
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	full := base + path
	if len(query) > 0 {
		full += "?" + query.Encode()
	}
	return full
}

func (c *Client) buildWebSocketRequest(path string, query url.Values, extra http.Header) (WebSocketRequest, error) {
	baseURL := *c.baseURL
	switch baseURL.Scheme {
	case "https":
		baseURL.Scheme = "wss"
	case "http":
		baseURL.Scheme = "ws"
	case "wss", "ws":
	default:
		return WebSocketRequest{}, fmt.Errorf("oxide: cannot derive websocket scheme from %q", baseURL.Scheme)
	}
	base := strings.TrimRight(baseURL.String(), "/")
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	full := base + path
	if len(query) > 0 {
		full += "?" + query.Encode()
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
	return WebSocketRequest{URL: full, Header: h}, nil
}

func (c *Client) newRequest(ctx context.Context, spec requestSpec) (*http.Request, error) {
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

	req, err := http.NewRequestWithContext(ctx, spec.method, c.buildURL(spec.path, spec.query), body)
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

func (c *Client) doJSON(ctx context.Context, spec requestSpec, dst any) error {
	req, err := c.newRequest(ctx, spec)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 400 {
		return decodeAPIError(resp)
	}
	if dst == nil || resp.StatusCode == http.StatusNoContent {
		return nil
	}
	if err := jsonv2.UnmarshalRead(resp.Body, dst); err != nil {
		return fmt.Errorf("oxide: decode response body: %w", err)
	}
	return nil
}

func (c *Client) doEmpty(ctx context.Context, spec requestSpec) error {
	req, err := c.newRequest(ctx, spec)
	if err != nil {
		return err
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 400 {
		return decodeAPIError(resp)
	}
	return nil
}

func (c *Client) doRaw(ctx context.Context, spec requestSpec) (*RawResponse, error) {
	req, err := c.newRequest(ctx, spec)
	if err != nil {
		return nil, err
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, err
	}

	if resp.StatusCode >= 400 {
		defer resp.Body.Close()
		return nil, decodeAPIError(resp)
	}
	return &RawResponse{
		StatusCode: resp.StatusCode,
		Header:     resp.Header.Clone(),
		Body:       resp.Body,
	}, nil
}

func (c *Client) doRedirect(ctx context.Context, spec requestSpec) (*RedirectResponse, error) {
	req, err := c.newRequest(ctx, spec)
	if err != nil {
		return nil, err
	}

	// Copy the client shallowly to disable automatic redirect following for this call.
	noRedirectClient := *c.httpClient
	noRedirectClient.CheckRedirect = func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}

	resp, err := noRedirectClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 400 {
		return nil, decodeAPIError(resp)
	}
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
	var payload Error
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

// ByteArray is a slice of bytes that marshals and unmarshals as a JSON array of
// unsigned 8-bit integers (for example, [72, 101, 108, 108, 111]) rather than a
// base64-encoded string, matching Rust Vec<u8> serialization in the Oxide API.
type ByteArray []uint8

// MarshalJSONTo encodes ByteArray as a JSON array of numbers.
func (b ByteArray) MarshalJSONTo(enc *jsontext.Encoder) error {
	if err := enc.WriteToken(jsontext.BeginArray); err != nil {
		return err
	}
	for _, v := range b {
		if err := enc.WriteToken(jsontext.Uint(uint64(v))); err != nil {
			return err
		}
	}
	return enc.WriteToken(jsontext.EndArray)
}

// UnmarshalJSONFrom decodes a JSON array of unsigned 8-bit integers into ByteArray.
func (b *ByteArray) UnmarshalJSONFrom(dec *jsontext.Decoder) error {
	if dec.PeekKind() == 'n' {
		if _, err := dec.ReadToken(); err != nil {
			return err
		}
		*b = nil
		return nil
	}
	tok, err := dec.ReadToken()
	if err != nil {
		return err
	}
	if tok.Kind() != '[' {
		return fmt.Errorf("oxide: expected JSON array for ByteArray, got %s", tok.Kind())
	}
	out := make(ByteArray, 0)
	for dec.PeekKind() != ']' {
		t, err := dec.ReadToken()
		if err != nil {
			return err
		}
		if t.Kind() != '0' {
			return fmt.Errorf("oxide: expected JSON number in ByteArray, got %s", t.Kind())
		}
		n, err := t.Uint()
		if err != nil {
			return fmt.Errorf("oxide: invalid ByteArray element: %w", err)
		}
		if n > 255 {
			return fmt.Errorf("oxide: ByteArray element %d out of uint8 range", n)
		}
		out = append(out, uint8(n))
	}
	if _, err := dec.ReadToken(); err != nil {
		return err
	}
	*b = out
	return nil
}

// formatValue formats named scalar or enum parameter values into URL strings.
func formatValue[T any](v T) string {
	return fmt.Sprint(v)
}
