// Package audiomuse implements a lightweight AudioMuse-AI REST client and seed station fulfiller.
package audiomuse

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"
)

// Default client timeout and prompt search limit values.
const (
	DefaultTimeout    = 30 * time.Second
	DefaultTrackLimit = 25
)

const maxResponseBytes = 10 << 20

// APIError represents an HTTP or structured JSON error returned by AudioMuse-AI.
type APIError struct {
	StatusCode int    `json:"-"`
	Code       int    `json:"error_code"`
	Class      string `json:"error_class"`
	Message    string `json:"error_message"`
	Detail     string `json:"error"`
}

// Error implements the error interface.
func (e *APIError) Error() string {
	switch {
	case e.Code != 0 && e.Message != "":
		return fmt.Sprintf("HTTP %d (error %d: %s)", e.StatusCode, e.Code, e.Message)
	case e.Code != 0:
		return fmt.Sprintf("HTTP %d (error %d)", e.StatusCode, e.Code)
	case e.Message != "":
		return fmt.Sprintf("HTTP %d (%s)", e.StatusCode, e.Message)
	case e.Detail != "":
		return fmt.Sprintf("HTTP %d (%s)", e.StatusCode, e.Detail)
	default:
		return fmt.Sprintf("HTTP %d", e.StatusCode)
	}
}

// Track represents a candidate track returned by AudioMuse-AI CLAP text search.
type Track struct {
	ItemID     string  `json:"item_id"`
	Title      string  `json:"title"`
	Author     string  `json:"author"`
	Similarity float64 `json:"similarity"`
}

// Client communicates with an AudioMuse-AI instance over HTTP/JSON.
type Client struct {
	baseURL    *url.URL
	apiToken   string
	httpClient *http.Client
}

// NewClient constructs a validated AudioMuse-AI REST client.
// When httpClient is nil, a client with DefaultTimeout is created.
func NewClient(baseURL, apiToken string, httpClient *http.Client) (*Client, error) {
	rawURL := strings.TrimSpace(baseURL)
	if rawURL == "" {
		return nil, errors.New("audiomuse base URL is required")
	}

	parsed, err := url.Parse(rawURL)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return nil, fmt.Errorf("invalid audiomuse base URL %q: must be a valid http or https URL", rawURL)
	}
	if parsed.RawQuery != "" || parsed.ForceQuery || parsed.Fragment != "" {
		return nil, fmt.Errorf("invalid audiomuse base URL %q: query strings and fragments are not allowed", rawURL)
	}
	parsed.Path = strings.TrimRight(parsed.Path, "/")

	if strings.ContainsAny(apiToken, "\r\n") {
		return nil, errors.New("invalid audiomuse API token: must not contain control characters")
	}
	trimmedToken := strings.TrimSpace(apiToken)

	return &Client{
		baseURL:    parsed,
		apiToken:   trimmedToken,
		httpClient: wrapHTTPClient(parsed, httpClient),
	}, nil
}

// Health verifies connectivity with AudioMuse-AI via GET /api/health.
func (c *Client) Health(ctx context.Context) error {
	data, err := c.doJSON(ctx, http.MethodGet, "/api/health", nil)
	if err != nil {
		return err
	}

	var payload struct {
		Status string `json:"status"`
	}
	if err := json.Unmarshal(data, &payload); err != nil {
		return fmt.Errorf("audiomuse /api/health: decode JSON response: %w", err)
	}
	if payload.Status != "ok" {
		return fmt.Errorf("audiomuse /api/health: unexpected status %q", payload.Status)
	}
	return nil
}

// SearchByText queries AudioMuse-AI's CLAP text-to-audio index via POST /api/clap/search.
func (c *Client) SearchByText(ctx context.Context, query string, limit int) ([]Track, error) {
	trimmed := strings.TrimSpace(query)
	if trimmed == "" {
		return nil, errors.New("audiomuse /api/clap/search: query must be non-empty")
	}
	if limit <= 0 {
		return nil, fmt.Errorf("audiomuse /api/clap/search: limit must be > 0, got %d", limit)
	}

	reqPayload := struct {
		Query string `json:"query"`
		Limit int    `json:"limit"`
	}{
		Query: trimmed,
		Limit: limit,
	}
	reqBytes, err := json.Marshal(reqPayload)
	if err != nil {
		return nil, fmt.Errorf("audiomuse /api/clap/search: marshal request: %w", err)
	}

	data, err := c.doJSON(ctx, http.MethodPost, "/api/clap/search", reqBytes)
	if err != nil {
		return nil, err
	}

	var respPayload struct {
		Results []Track `json:"results"`
	}
	if err := json.Unmarshal(data, &respPayload); err != nil {
		return nil, fmt.Errorf("audiomuse /api/clap/search: decode JSON response: %w", err)
	}
	if respPayload.Results == nil {
		return nil, errors.New("audiomuse /api/clap/search: missing results array in response")
	}

	for i, tr := range respPayload.Results {
		if !utf8.ValidString(tr.ItemID) || strings.TrimSpace(tr.ItemID) == "" {
			return nil, fmt.Errorf("audiomuse /api/clap/search: results[%d].item_id must be non-blank valid UTF-8", i)
		}
	}

	return respPayload.Results, nil
}

func (c *Client) doJSON(ctx context.Context, method, path string, reqBody []byte) ([]byte, error) {
	reqURL := *c.baseURL
	reqURL.Path += path

	var bodyReader io.Reader
	if reqBody != nil {
		bodyReader = bytes.NewReader(reqBody)
	}

	req, err := http.NewRequestWithContext(ctx, method, reqURL.String(), bodyReader)
	if err != nil {
		return nil, c.scrubError(path, err)
	}
	req.Header.Set("Accept", "application/json")
	if reqBody != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.apiToken != "" {
		req.Header.Set("Authorization", "Bearer "+c.apiToken)
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		if resp != nil && resp.Body != nil {
			_ = resp.Body.Close()
		}
		return nil, c.scrubError(path, err)
	}
	defer func() {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxResponseBytes))
		_ = resp.Body.Close()
	}()

	data, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes+1))
	if err != nil {
		return nil, fmt.Errorf("audiomuse %s: read response: %w", path, err)
	}
	if len(data) > maxResponseBytes {
		return nil, fmt.Errorf("audiomuse %s: response exceeds %d bytes", path, maxResponseBytes)
	}

	if resp.StatusCode != http.StatusOK {
		apiErr := &APIError{StatusCode: resp.StatusCode}
		_ = json.Unmarshal(data, apiErr)
		return nil, fmt.Errorf("audiomuse %s: %w", path, apiErr)
	}

	return data, nil
}

type redactedError struct {
	msg string
	err error
}

func (e *redactedError) Error() string { return e.msg }
func (e *redactedError) Unwrap() error { return e.err }

func (c *Client) scrubError(path string, err error) error {
	inner := err
	for {
		var urlErr *url.Error
		if !errors.As(inner, &urlErr) || urlErr.Err == nil {
			break
		}
		inner = urlErr.Err
	}

	if c.apiToken != "" && strings.Contains(inner.Error(), c.apiToken) {
		redacted := strings.ReplaceAll(inner.Error(), c.apiToken, "REDACTED")
		return &redactedError{
			msg: fmt.Sprintf("audiomuse %s: %s", path, redacted),
			err: inner,
		}
	}
	return fmt.Errorf("audiomuse %s: %w", path, inner)
}

func wrapHTTPClient(baseURL *url.URL, httpClient *http.Client) *http.Client {
	var client http.Client
	if httpClient == nil {
		client = http.Client{Timeout: DefaultTimeout}
	} else {
		client = *httpClient
	}

	prevCheckRedirect := client.CheckRedirect
	client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if !sameOrigin(baseURL, req.URL) {
			req.Header.Del("Authorization")
			req.Header.Del("Referer")
			if prevCheckRedirect != nil {
				if err := prevCheckRedirect(req, via); err != nil {
					return err
				}
			}
			return errors.New("cross-origin redirect is not allowed")
		}

		if isLoginRedirect(baseURL, req.URL) {
			return &APIError{
				StatusCode: http.StatusUnauthorized,
				Code:       1005,
				Class:      "Authentication Required",
				Message:    fmt.Sprintf("redirected to login endpoint %q", req.URL.Path),
				Detail:     "redirected to login endpoint",
			}
		}

		if prevCheckRedirect != nil {
			return prevCheckRedirect(req, via)
		}
		if len(via) >= 10 {
			return errors.New("stopped after 10 redirects")
		}
		return nil
	}
	return &client
}

func isLoginRedirect(baseURL, target *url.URL) bool {
	if target == nil {
		return false
	}
	cleanPath := strings.TrimRight(target.Path, "/")
	if cleanPath == "/login" {
		return true
	}
	return baseURL != nil && baseURL.Path != "" && cleanPath == baseURL.Path+"/login"
}

func sameOrigin(a, b *url.URL) bool {
	if a == nil || b == nil {
		return false
	}
	if !strings.EqualFold(a.Scheme, b.Scheme) {
		return false
	}
	if !strings.EqualFold(a.Hostname(), b.Hostname()) {
		return false
	}
	return effectivePort(a) == effectivePort(b)
}

func effectivePort(u *url.URL) string {
	if p := u.Port(); p != "" {
		return p
	}
	switch strings.ToLower(u.Scheme) {
	case "http":
		return "80"
	case "https":
		return "443"
	default:
		return ""
	}
}
