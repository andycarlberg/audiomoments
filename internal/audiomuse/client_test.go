package audiomuse_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/andycarlberg/audiomoments/internal/audiomuse"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func loadFixture(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatalf("read fixture %s: %v", name, err)
	}
	return data
}

func writeJSON(t *testing.T, w http.ResponseWriter, statusCode int, payload []byte) {
	t.Helper()
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(statusCode)
	if _, err := w.Write(payload); err != nil {
		t.Errorf("write JSON response: %v", err)
	}
}

func TestNewClient_Validation(t *testing.T) {
	tests := []struct {
		name       string
		baseURL    string
		apiToken   string
		httpClient *http.Client
		wantErr    bool
	}{
		{
			name:     "valid http url with trailing slash and nil httpClient",
			baseURL:  "http://localhost:8000/",
			apiToken: "test-api-token",
		},
		{
			name:       "valid https url with path prefix, custom httpClient, and empty token",
			baseURL:    "https://audio.example.com/audiomuse/",
			apiToken:   "",
			httpClient: &http.Client{},
		},
		{
			name:     "whitespace-padded token accepted",
			baseURL:  "http://localhost:8000",
			apiToken: "  test-api-token  ",
		},
		{
			name:     "empty url",
			baseURL:  "",
			apiToken: "test-api-token",
			wantErr:  true,
		},
		{
			name:     "whitespace url",
			baseURL:  "   ",
			apiToken: "test-api-token",
			wantErr:  true,
		},
		{
			name:     "missing scheme",
			baseURL:  "localhost:8000",
			apiToken: "test-api-token",
			wantErr:  true,
		},
		{
			name:     "unsupported scheme ftp",
			baseURL:  "ftp://localhost:8000",
			apiToken: "test-api-token",
			wantErr:  true,
		},
		{
			name:     "missing host",
			baseURL:  "http://",
			apiToken: "test-api-token",
			wantErr:  true,
		},
		{
			name:     "url with query string rejected",
			baseURL:  "http://localhost:8000?foo=bar",
			apiToken: "test-api-token",
			wantErr:  true,
		},
		{
			name:     "url with bare query marker rejected",
			baseURL:  "http://localhost:8000?",
			apiToken: "test-api-token",
			wantErr:  true,
		},
		{
			name:     "url with fragment rejected",
			baseURL:  "http://localhost:8000#frag",
			apiToken: "test-api-token",
			wantErr:  true,
		},
		{
			name:     "token with newline rejected",
			baseURL:  "http://localhost:8000",
			apiToken: "bad\ntoken-secret",
			wantErr:  true,
		},
		{
			name:     "token with carriage return rejected",
			baseURL:  "http://localhost:8000",
			apiToken: "bad\rtoken-secret",
			wantErr:  true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			client, err := audiomuse.NewClient(tt.baseURL, tt.apiToken, tt.httpClient)
			if tt.wantErr {
				if err == nil {
					t.Fatal("expected error, got nil")
				}
				if strings.Contains(err.Error(), "token-secret") {
					t.Errorf("error leaked apiToken value: %q", err.Error())
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if client == nil {
				t.Fatal("expected non-nil client")
			}
		})
	}

	t.Run("nil httpClient uses working default client", func(t *testing.T) {
		healthOK := loadFixture(t, "health_ok.json")
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			writeJSON(t, w, http.StatusOK, healthOK)
		}))
		defer srv.Close()

		client, err := audiomuse.NewClient(srv.URL, "", nil)
		if err != nil {
			t.Fatalf("NewClient failed: %v", err)
		}
		if err := client.Health(context.Background()); err != nil {
			t.Fatalf("Health with default httpClient failed: %v", err)
		}
	})
}

func TestClient_BasePathPrefix(t *testing.T) {
	healthOK := loadFixture(t, "health_ok.json")
	searchOK := loadFixture(t, "clap_search_ok.json")

	tests := []struct {
		name           string
		rawPrefix      string
		wantHealthPath string
		wantSearchPath string
	}{
		{
			name:           "plain prefix",
			rawPrefix:      "/audiomuse/",
			wantHealthPath: "/audiomuse/api/health",
			wantSearchPath: "/audiomuse/api/clap/search",
		},
		{
			name:           "escaped slash prefix preserved",
			rawPrefix:      "/my%2Fprefix/",
			wantHealthPath: "/my%2Fprefix/api/health",
			wantSearchPath: "/my%2Fprefix/api/clap/search",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var (
				mu    sync.Mutex
				paths []string
			)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				escaped := r.URL.EscapedPath()
				mu.Lock()
				paths = append(paths, r.Method+" "+escaped)
				mu.Unlock()
				switch escaped {
				case tt.wantHealthPath:
					writeJSON(t, w, http.StatusOK, healthOK)
				case tt.wantSearchPath:
					writeJSON(t, w, http.StatusOK, searchOK)
				default:
					t.Errorf("unexpected path %q (escaped %q)", r.URL.Path, escaped)
					http.Error(w, "unexpected path", http.StatusNotFound)
				}
			}))
			defer srv.Close()

			client, err := audiomuse.NewClient(srv.URL+tt.rawPrefix, "test-api-token", srv.Client())
			if err != nil {
				t.Fatalf("NewClient failed: %v", err)
			}

			if err := client.Health(context.Background()); err != nil {
				t.Fatalf("Health failed: %v", err)
			}
			if _, err := client.SearchByText(context.Background(), "upbeat morning indie", 10); err != nil {
				t.Fatalf("SearchByText failed: %v", err)
			}

			want := []string{
				"GET " + tt.wantHealthPath,
				"POST " + tt.wantSearchPath,
			}
			mu.Lock()
			gotPaths := append([]string(nil), paths...)
			mu.Unlock()
			if !reflect.DeepEqual(gotPaths, want) {
				t.Errorf("request sequence = %v, want %v", gotPaths, want)
			}
		})
	}
}

func TestClient_AuthHeader(t *testing.T) {
	healthOK := loadFixture(t, "health_ok.json")
	searchOK := loadFixture(t, "clap_search_ok.json")

	t.Run("sends Bearer header when token is configured", func(t *testing.T) {
		var (
			mu         sync.Mutex
			gotHeaders []string
		)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			gotHeaders = append(gotHeaders, r.Header.Get("Authorization"))
			mu.Unlock()
			switch r.URL.Path {
			case "/api/health":
				writeJSON(t, w, http.StatusOK, healthOK)
			case "/api/clap/search":
				writeJSON(t, w, http.StatusOK, searchOK)
			default:
				t.Errorf("unexpected path %q", r.URL.Path)
				http.Error(w, "unexpected path", http.StatusNotFound)
			}
		}))
		defer srv.Close()

		client, err := audiomuse.NewClient(srv.URL, "  test-api-token  ", srv.Client())
		if err != nil {
			t.Fatalf("NewClient failed: %v", err)
		}
		if err := client.Health(context.Background()); err != nil {
			t.Fatalf("Health failed: %v", err)
		}
		if _, err := client.SearchByText(context.Background(), "ambient piano", 5); err != nil {
			t.Fatalf("SearchByText failed: %v", err)
		}

		want := []string{"Bearer test-api-token", "Bearer test-api-token"}
		mu.Lock()
		got := append([]string(nil), gotHeaders...)
		mu.Unlock()
		if !reflect.DeepEqual(got, want) {
			t.Errorf("Authorization headers = %v, want %v", got, want)
		}
	})

	t.Run("omits Authorization header when token is empty", func(t *testing.T) {
		var authPresent atomic.Bool
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, present := r.Header["Authorization"]
			authPresent.Store(present)
			writeJSON(t, w, http.StatusOK, searchOK)
		}))
		defer srv.Close()

		client, err := audiomuse.NewClient(srv.URL, "   ", srv.Client())
		if err != nil {
			t.Fatalf("NewClient failed: %v", err)
		}
		if _, err := client.SearchByText(context.Background(), "ambient piano", 5); err != nil {
			t.Fatalf("SearchByText failed: %v", err)
		}
		if authPresent.Load() {
			t.Error("expected Authorization header to be omitted when token is empty")
		}
	})

	t.Run("transport error redacts apiToken", func(t *testing.T) {
		const authValue = "must-not-leak-value"
		sentinel := errors.New("upstream rejected Bearer " + authValue)
		httpClient := &http.Client{
			Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				return nil, fmt.Errorf("proxy wrap: %w", &url.Error{
					Op:  "Post",
					URL: req.URL.String(),
					Err: sentinel,
				})
			}),
		}

		client, err := audiomuse.NewClient("https://audio.example.com", authValue, httpClient)
		if err != nil {
			t.Fatalf("NewClient failed: %v", err)
		}

		_, err = client.SearchByText(context.Background(), "ambient piano", 5)
		if err == nil {
			t.Fatal("expected error from transport, got nil")
		}
		if strings.Contains(err.Error(), authValue) {
			t.Errorf("error string %q leaked authValue %q", err.Error(), authValue)
		}
		if !strings.Contains(err.Error(), "REDACTED") {
			t.Errorf("expected redacted marker in error %q", err.Error())
		}
		if !errors.Is(err, sentinel) {
			t.Errorf("expected wrapped sentinel error to remain discoverable via errors.Is")
		}
	})

	t.Run("non-200 APIError redacts apiToken from error fields", func(t *testing.T) {
		const authValue = "must-not-leak-value"
		errPayload, err := json.Marshal(map[string]any{
			"error_code":    1005,
			"error_class":   "Auth failed for " + authValue,
			"error_message": "Invalid Bearer " + authValue,
			"error":         "rejected " + authValue,
		})
		if err != nil {
			t.Fatalf("marshal error payload: %v", err)
		}

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			writeJSON(t, w, http.StatusUnauthorized, errPayload)
		}))
		defer srv.Close()

		client, err := audiomuse.NewClient(srv.URL, authValue, srv.Client())
		if err != nil {
			t.Fatalf("NewClient failed: %v", err)
		}

		_, err = client.SearchByText(context.Background(), "ambient piano", 5)
		var apiErr *audiomuse.APIError
		if !errors.As(err, &apiErr) {
			t.Fatalf("expected *audiomuse.APIError, got %T (%v)", err, err)
		}
		if apiErr.StatusCode != http.StatusUnauthorized {
			t.Errorf("StatusCode = %d, want 401", apiErr.StatusCode)
		}
		if apiErr.Code != 1005 {
			t.Errorf("Code = %d, want 1005", apiErr.Code)
		}
		for _, got := range []string{apiErr.Class, apiErr.Message, apiErr.Detail, err.Error()} {
			if strings.Contains(got, authValue) {
				t.Errorf("APIError leaked authValue in %q", got)
			}
			if !strings.Contains(got, "REDACTED") {
				t.Errorf("expected REDACTED in %q", got)
			}
		}
	})

	t.Run("suppresses text when token equals REDACTED", func(t *testing.T) {
		const authValue = "REDACTED"

		t.Run("transport error", func(t *testing.T) {
			sentinel := errors.New("upstream rejected Bearer " + authValue)
			httpClient := &http.Client{
				Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
					return nil, &url.Error{
						Op:  "Post",
						URL: req.URL.String(),
						Err: sentinel,
					}
				}),
			}

			client, err := audiomuse.NewClient("https://audio.example.com", authValue, httpClient)
			if err != nil {
				t.Fatalf("NewClient failed: %v", err)
			}

			_, err = client.SearchByText(context.Background(), "ambient piano", 5)
			if err == nil {
				t.Fatal("expected error from transport, got nil")
			}
			if strings.Contains(err.Error(), authValue) {
				t.Errorf("error string %q leaked token %q", err.Error(), authValue)
			}
			if !errors.Is(err, sentinel) {
				t.Errorf("expected wrapped sentinel error to remain discoverable via errors.Is")
			}
		})

		t.Run("non-200 APIError", func(t *testing.T) {
			errPayload, err := json.Marshal(map[string]any{
				"error_code":    1005,
				"error_class":   "Auth failed for " + authValue,
				"error_message": "Invalid Bearer " + authValue,
				"error":         "rejected " + authValue,
			})
			if err != nil {
				t.Fatalf("marshal error payload: %v", err)
			}

			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				writeJSON(t, w, http.StatusUnauthorized, errPayload)
			}))
			defer srv.Close()

			client, err := audiomuse.NewClient(srv.URL, authValue, srv.Client())
			if err != nil {
				t.Fatalf("NewClient failed: %v", err)
			}

			_, err = client.SearchByText(context.Background(), "ambient piano", 5)
			var apiErr *audiomuse.APIError
			if !errors.As(err, &apiErr) {
				t.Fatalf("expected *audiomuse.APIError, got %T (%v)", err, err)
			}
			if apiErr.StatusCode != http.StatusUnauthorized {
				t.Errorf("StatusCode = %d, want 401", apiErr.StatusCode)
			}
			if apiErr.Code != 1005 {
				t.Errorf("Code = %d, want 1005", apiErr.Code)
			}
			for _, got := range []string{apiErr.Class, apiErr.Message, apiErr.Detail, err.Error()} {
				if strings.Contains(got, authValue) {
					t.Errorf("APIError retained token in %q", got)
				}
			}
		})
	})
}

func TestClient_Health(t *testing.T) {
	healthOK := loadFixture(t, "health_ok.json")

	t.Run("success", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodGet {
				t.Errorf("expected GET, got %s", r.Method)
			}
			if r.URL.Path != "/api/health" {
				t.Errorf("expected /api/health, got %q", r.URL.Path)
			}
			if got := r.Header.Get("Accept"); got != "application/json" {
				t.Errorf("expected Accept application/json, got %q", got)
			}
			writeJSON(t, w, http.StatusOK, healthOK)
		}))
		defer srv.Close()

		client, err := audiomuse.NewClient(srv.URL, "", srv.Client())
		if err != nil {
			t.Fatalf("NewClient failed: %v", err)
		}
		if err := client.Health(context.Background()); err != nil {
			t.Fatalf("expected nil error, got %v", err)
		}
	})

	t.Run("HTTP 200 unexpected status value does not echo server value", func(t *testing.T) {
		const tokenVal = "health-echoed-token-val"
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprintf(w, `{"status":%q}`, tokenVal)
		}))
		defer srv.Close()

		client, err := audiomuse.NewClient(srv.URL, tokenVal, srv.Client())
		if err != nil {
			t.Fatalf("NewClient failed: %v", err)
		}
		err = client.Health(context.Background())
		if err == nil {
			t.Fatal("expected error for non-ok health status")
		}
		if strings.Contains(err.Error(), tokenVal) {
			t.Errorf("Health error leaked server status value: %q", err.Error())
		}
	})

	t.Run("HTTP 503 returns APIError", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte("service unavailable"))
		}))
		defer srv.Close()

		client, err := audiomuse.NewClient(srv.URL, "", srv.Client())
		if err != nil {
			t.Fatalf("NewClient failed: %v", err)
		}
		err = client.Health(context.Background())
		var apiErr *audiomuse.APIError
		if !errors.As(err, &apiErr) {
			t.Fatalf("expected *audiomuse.APIError, got %T (%v)", err, err)
		}
		if apiErr.StatusCode != http.StatusServiceUnavailable {
			t.Errorf("expected StatusCode 503, got %d", apiErr.StatusCode)
		}
	})

	t.Run("HTTP 200 malformed JSON", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(`{not-json`))
		}))
		defer srv.Close()

		client, err := audiomuse.NewClient(srv.URL, "", srv.Client())
		if err != nil {
			t.Fatalf("NewClient failed: %v", err)
		}
		if err := client.Health(context.Background()); err == nil {
			t.Fatal("expected decode error for malformed JSON")
		}
	})
}

func TestClient_SearchByText(t *testing.T) {
	searchOK := loadFixture(t, "clap_search_ok.json")
	searchEmpty := loadFixture(t, "clap_search_empty.json")

	t.Run("happy path request contract and decoded tracks", func(t *testing.T) {
		var (
			mu             sync.Mutex
			gotContentType string
			gotAccept      string
			gotBody        map[string]any
		)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodPost {
				t.Errorf("expected POST, got %s", r.Method)
			}
			if r.URL.Path != "/api/clap/search" {
				t.Errorf("expected /api/clap/search, got %q", r.URL.Path)
			}
			bodyBytes, err := io.ReadAll(r.Body)
			if err != nil {
				t.Errorf("read request body: %v", err)
				http.Error(w, "read request body failed", http.StatusInternalServerError)
				return
			}
			var decoded map[string]any
			if err := json.Unmarshal(bodyBytes, &decoded); err != nil {
				t.Errorf("decode request body: %v", err)
				http.Error(w, "invalid JSON request body", http.StatusBadRequest)
				return
			}
			mu.Lock()
			gotContentType = r.Header.Get("Content-Type")
			gotAccept = r.Header.Get("Accept")
			gotBody = decoded
			mu.Unlock()
			writeJSON(t, w, http.StatusOK, searchOK)
		}))
		defer srv.Close()

		client, err := audiomuse.NewClient(srv.URL, "test-api-token", srv.Client())
		if err != nil {
			t.Fatalf("NewClient failed: %v", err)
		}

		tracks, err := client.SearchByText(context.Background(), "  Upbeat morning indie rock  ", 25)
		if err != nil {
			t.Fatalf("SearchByText failed: %v", err)
		}

		mu.Lock()
		contentType := gotContentType
		accept := gotAccept
		body := gotBody
		mu.Unlock()
		if contentType != "application/json" {
			t.Errorf("expected Content-Type application/json, got %q", contentType)
		}
		if accept != "application/json" {
			t.Errorf("expected Accept application/json, got %q", accept)
		}
		wantBody := map[string]any{
			"query": "Upbeat morning indie rock",
			"limit": float64(25),
		}
		if !reflect.DeepEqual(body, wantBody) {
			t.Errorf("request JSON = %#v, want %#v", body, wantBody)
		}

		wantTracks := []audiomuse.Track{
			{ItemID: "nav-track-001", Title: "Morning Drive", Author: "The Synths", Similarity: 0.7842},
			{ItemID: "nav-track-002", Title: "Sunlit Avenue", Author: "Neon Static", Similarity: 0.7511},
			{ItemID: "nav-track-003", Title: "Commuter Pulse", Author: "Glass Harbor", Similarity: 0.7294},
			{ItemID: "nav-track-004", Title: "Coffeehouse Kick", Author: "Velvet Arcade", Similarity: 0.7102},
			{ItemID: "nav-track-005", Title: "Bright Horizon", Author: "Paper Satellite", Similarity: 0.6988},
			{ItemID: "nav-track-006", Title: "First Light Run", Author: "Daybreak Club", Similarity: 0.6845},
		}
		if !reflect.DeepEqual(tracks, wantTracks) {
			t.Errorf("tracks mismatch:\n got: %+v\nwant: %+v", tracks, wantTracks)
		}
	})

	t.Run("empty results array returns non-nil empty slice", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			writeJSON(t, w, http.StatusOK, searchEmpty)
		}))
		defer srv.Close()

		client, err := audiomuse.NewClient(srv.URL, "", srv.Client())
		if err != nil {
			t.Fatalf("NewClient failed: %v", err)
		}
		tracks, err := client.SearchByText(context.Background(), "obscure unmatched prompt", 25)
		if err != nil {
			t.Fatalf("SearchByText failed: %v", err)
		}
		if tracks == nil || len(tracks) != 0 {
			t.Fatalf("expected non-nil empty slice, got %#v", tracks)
		}
	})

	t.Run("missing or null results rejected", func(t *testing.T) {
		for _, body := range []string{`{}`, `{"query":"x","count":0,"results":null}`} {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(body))
			}))

			client, err := audiomuse.NewClient(srv.URL, "", srv.Client())
			if err != nil {
				srv.Close()
				t.Fatalf("NewClient failed: %v", err)
			}
			_, err = client.SearchByText(context.Background(), "ambient piano", 10)
			srv.Close()
			if err == nil {
				t.Errorf("expected error for body %s, got nil", body)
			}
		}
	})

	t.Run("duplicate results member cannot carry over earlier item_id", func(t *testing.T) {
		payload := []byte(`{"results":[{"item_id":"old"}],"results":[{"title":"New"}]}`)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			writeJSON(t, w, http.StatusOK, payload)
		}))
		defer srv.Close()

		client, err := audiomuse.NewClient(srv.URL, "", srv.Client())
		if err != nil {
			t.Fatalf("NewClient failed: %v", err)
		}
		if _, err := client.SearchByText(context.Background(), "ambient piano", 10); err == nil {
			t.Fatal("expected error when replacement results object omits item_id")
		}
	})

	t.Run("blank item_id in results rejected", func(t *testing.T) {
		for _, itemID := range []string{"", "   "} {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = fmt.Fprintf(w, `{"query":"x","count":1,"results":[{"item_id":%q,"title":"T","author":"A","similarity":0.5}]}`, itemID)
			}))

			client, err := audiomuse.NewClient(srv.URL, "", srv.Client())
			if err != nil {
				srv.Close()
				t.Fatalf("NewClient failed: %v", err)
			}
			_, err = client.SearchByText(context.Background(), "ambient piano", 10)
			srv.Close()
			if err == nil {
				t.Errorf("expected error for item_id %q, got nil", itemID)
			}
		}
	})

	t.Run("item_id UTF-8 and surrogate validation", func(t *testing.T) {
		t.Run("rejects malformed surrogates and invalid UTF-8 bytes", func(t *testing.T) {
			tests := []struct {
				name    string
				payload []byte
			}{
				{
					name:    "lone high surrogate escape",
					payload: []byte(`{"query":"x","count":1,"results":[{"item_id":"\uD800","title":"T","author":"A","similarity":0.5}]}`),
				},
				{
					name:    "lone low surrogate escape",
					payload: []byte(`{"query":"x","count":1,"results":[{"item_id":"\uDC00","title":"T","author":"A","similarity":0.5}]}`),
				},
				{
					name:    "high surrogate paired with non-low code unit",
					payload: []byte(`{"query":"x","count":1,"results":[{"item_id":"\uD800\u0041","title":"T","author":"A","similarity":0.5}]}`),
				},
				{
					name:    "raw invalid UTF-8 byte",
					payload: []byte("{\"query\":\"x\",\"count\":1,\"results\":[{\"item_id\":\"bad\xffid\",\"title\":\"T\",\"author\":\"A\",\"similarity\":0.5}]}"),
				},
			}

			for _, tt := range tests {
				t.Run(tt.name, func(t *testing.T) {
					srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
						writeJSON(t, w, http.StatusOK, tt.payload)
					}))
					defer srv.Close()

					client, err := audiomuse.NewClient(srv.URL, "", srv.Client())
					if err != nil {
						t.Fatalf("NewClient failed: %v", err)
					}
					if _, err := client.SearchByText(context.Background(), "ambient piano", 10); err == nil {
						t.Fatalf("expected error for %s, got nil", tt.name)
					}
				})
			}
		})

		t.Run("accepts valid surrogate pairs, escaped backslashes, and literal U+FFFD", func(t *testing.T) {
			tests := []struct {
				name       string
				payload    []byte
				wantItemID string
			}{
				{
					name:       "valid surrogate pair",
					payload:    []byte(`{"query":"x","count":1,"results":[{"item_id":"\uD83D\uDE00","title":"T","author":"A","similarity":0.5}]}`),
					wantItemID: "😀",
				},
				{
					name:       "escaped backslash before uD800",
					payload:    []byte(`{"query":"x","count":1,"results":[{"item_id":"\\uD800","title":"T","author":"A","similarity":0.5}]}`),
					wantItemID: `\uD800`,
				},
				{
					name:       "escaped U+FFFD",
					payload:    []byte(`{"query":"x","count":1,"results":[{"item_id":"\uFFFD","title":"T","author":"A","similarity":0.5}]}`),
					wantItemID: "\ufffd",
				},
				{
					name:       "literal UTF-8 U+FFFD",
					payload:    []byte("{\"query\":\"x\",\"count\":1,\"results\":[{\"item_id\":\"id-\ufffd\",\"title\":\"T\",\"author\":\"A\",\"similarity\":0.5}]}"),
					wantItemID: "id-\ufffd",
				},
			}

			for _, tt := range tests {
				t.Run(tt.name, func(t *testing.T) {
					srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
						writeJSON(t, w, http.StatusOK, tt.payload)
					}))
					defer srv.Close()

					client, err := audiomuse.NewClient(srv.URL, "", srv.Client())
					if err != nil {
						t.Fatalf("NewClient failed: %v", err)
					}
					tracks, err := client.SearchByText(context.Background(), "ambient piano", 10)
					if err != nil {
						t.Fatalf("SearchByText failed for %s: %v", tt.name, err)
					}
					if len(tracks) != 1 || tracks[0].ItemID != tt.wantItemID {
						t.Errorf("tracks = %+v, want single ItemID %q", tracks, tt.wantItemID)
					}
				})
			}
		})
	})

	t.Run("input validation fails before HTTP request", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			t.Error("unexpected HTTP request on invalid SearchByText input")
			w.WriteHeader(http.StatusInternalServerError)
		}))
		defer srv.Close()

		client, err := audiomuse.NewClient(srv.URL, "", srv.Client())
		if err != nil {
			t.Fatalf("NewClient failed: %v", err)
		}

		tests := []struct {
			name  string
			query string
			limit int
		}{
			{name: "empty query", query: "", limit: 10},
			{name: "whitespace query", query: "   ", limit: 10},
			{name: "zero limit", query: "upbeat rock", limit: 0},
			{name: "negative limit", query: "upbeat rock", limit: -5},
		}

		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				if _, err := client.SearchByText(context.Background(), tt.query, tt.limit); err == nil {
					t.Fatal("expected validation error, got nil")
				}
			})
		}
	})

	t.Run("structured AudioMuse APIError envelopes", func(t *testing.T) {
		tests := []struct {
			name       string
			statusCode int
			fixture    string
			wantCode   int
			wantClass  string
		}{
			{
				name:       "401 unauthorized",
				statusCode: http.StatusUnauthorized,
				fixture:    "error_unauthorized.json",
				wantCode:   1005,
				wantClass:  "Authentication Required",
			},
			{
				name:       "400 invalid request CLAP disabled",
				statusCode: http.StatusBadRequest,
				fixture:    "error_invalid_request.json",
				wantCode:   1003,
				wantClass:  "Invalid Request",
			},
			{
				name:       "503 index empty",
				statusCode: http.StatusServiceUnavailable,
				fixture:    "error_index_empty.json",
				wantCode:   3002,
				wantClass:  "Index Error",
			},
			{
				name:       "500 search failed",
				statusCode: http.StatusInternalServerError,
				fixture:    "error_search_failed.json",
				wantCode:   3003,
				wantClass:  "Search Error",
			},
		}

		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				payload := loadFixture(t, tt.fixture)
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
					writeJSON(t, w, tt.statusCode, payload)
				}))
				defer srv.Close()

				client, err := audiomuse.NewClient(srv.URL, "test-api-token", srv.Client())
				if err != nil {
					t.Fatalf("NewClient failed: %v", err)
				}

				_, err = client.SearchByText(context.Background(), "upbeat rock", 25)
				var apiErr *audiomuse.APIError
				if !errors.As(err, &apiErr) {
					t.Fatalf("expected *audiomuse.APIError, got %T (%v)", err, err)
				}
				if apiErr.StatusCode != tt.statusCode {
					t.Errorf("StatusCode = %d, want %d", apiErr.StatusCode, tt.statusCode)
				}
				if apiErr.Code != tt.wantCode {
					t.Errorf("Code = %d, want %d", apiErr.Code, tt.wantCode)
				}
				if apiErr.Class != tt.wantClass {
					t.Errorf("Class = %q, want %q", apiErr.Class, tt.wantClass)
				}
				if apiErr.Message == "" || apiErr.Detail == "" {
					t.Errorf("expected non-empty Message and Detail, got %+v", apiErr)
				}
				if !strings.Contains(err.Error(), fmt.Sprintf("%d", tt.statusCode)) || !strings.Contains(err.Error(), fmt.Sprintf("%d", tt.wantCode)) {
					t.Errorf("expected error string %q to include HTTP status %d and error code %d", err.Error(), tt.statusCode, tt.wantCode)
				}
			})
		}
	})

	t.Run("non-JSON HTTP error returns APIError with status code", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusBadGateway)
			_, _ = w.Write([]byte("<html>502 Bad Gateway</html>"))
		}))
		defer srv.Close()

		client, err := audiomuse.NewClient(srv.URL, "", srv.Client())
		if err != nil {
			t.Fatalf("NewClient failed: %v", err)
		}

		_, err = client.SearchByText(context.Background(), "ambient piano", 10)
		var apiErr *audiomuse.APIError
		if !errors.As(err, &apiErr) {
			t.Fatalf("expected *audiomuse.APIError, got %T (%v)", err, err)
		}
		if apiErr.StatusCode != http.StatusBadGateway {
			t.Errorf("StatusCode = %d, want 502", apiErr.StatusCode)
		}
		if apiErr.Code != 0 {
			t.Errorf("Code = %d, want 0 for non-JSON error", apiErr.Code)
		}
		if !strings.Contains(err.Error(), "502") {
			t.Errorf("expected error string %q to include 502", err.Error())
		}
	})

	t.Run("HTTP 200 malformed JSON rejected", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(`{invalid-json`))
		}))
		defer srv.Close()

		client, err := audiomuse.NewClient(srv.URL, "", srv.Client())
		if err != nil {
			t.Fatalf("NewClient failed: %v", err)
		}
		if _, err := client.SearchByText(context.Background(), "ambient piano", 10); err == nil {
			t.Fatal("expected decode error for malformed JSON")
		}
	})

	t.Run("oversized response body rejected", func(t *testing.T) {
		const maxBytes = 10 << 20
		base := []byte(`{"query":"x","count":0,"results":[]}`)
		makePaddedJSON := func(total int) []byte {
			buf := make([]byte, total)
			copy(buf, base)
			for i := len(base); i < total; i++ {
				buf[i] = ' '
			}
			return buf
		}

		t.Run("exactly 10 MiB succeeds", func(t *testing.T) {
			exact := makePaddedJSON(maxBytes)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				writeJSON(t, w, http.StatusOK, exact)
			}))
			defer srv.Close()

			client, err := audiomuse.NewClient(srv.URL, "", srv.Client())
			if err != nil {
				t.Fatalf("NewClient failed: %v", err)
			}
			tracks, err := client.SearchByText(context.Background(), "ambient piano", 10)
			if err != nil {
				t.Fatalf("expected 10 MiB response to succeed, got %v", err)
			}
			if len(tracks) != 0 {
				t.Errorf("expected 0 tracks, got %d", len(tracks))
			}
		})

		t.Run("10 MiB plus 1 byte rejected", func(t *testing.T) {
			oversized := makePaddedJSON(maxBytes + 1)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				writeJSON(t, w, http.StatusOK, oversized)
			}))
			defer srv.Close()

			client, err := audiomuse.NewClient(srv.URL, "", srv.Client())
			if err != nil {
				t.Fatalf("NewClient failed: %v", err)
			}
			_, err = client.SearchByText(context.Background(), "ambient piano", 10)
			if err == nil {
				t.Fatal("expected error for oversized response body")
			}
			if !strings.Contains(err.Error(), "exceeds") {
				t.Errorf("expected size-limit error containing %q, got %v", "exceeds", err)
			}
		})
	})

	t.Run("context cancellation and deadline exceeded", func(t *testing.T) {
		t.Run("canceled context", func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				writeJSON(t, w, http.StatusOK, searchOK)
			}))
			defer srv.Close()

			client, err := audiomuse.NewClient(srv.URL, "", srv.Client())
			if err != nil {
				t.Fatalf("NewClient failed: %v", err)
			}

			ctx, cancel := context.WithCancel(context.Background())
			cancel()

			_, err = client.SearchByText(ctx, "ambient piano", 10)
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("expected context.Canceled, got %v", err)
			}
		})

		t.Run("deadline exceeded", func(t *testing.T) {
			release := make(chan struct{})
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				select {
				case <-r.Context().Done():
				case <-release:
				}
				w.WriteHeader(http.StatusRequestTimeout)
			}))
			defer func() {
				close(release)
				srv.Close()
			}()

			httpClient := srv.Client()
			httpClient.Timeout = 2 * time.Second
			client, err := audiomuse.NewClient(srv.URL, "", httpClient)
			if err != nil {
				t.Fatalf("NewClient failed: %v", err)
			}

			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
			defer cancel()

			_, err = client.SearchByText(ctx, "ambient piano", 10)
			if !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("expected context.DeadlineExceeded, got %v", err)
			}
			if !errors.Is(ctx.Err(), context.DeadlineExceeded) {
				t.Fatalf("expected ctx.Err() == context.DeadlineExceeded, got %v", ctx.Err())
			}
			if strings.Contains(err.Error(), "Client.Timeout") {
				t.Errorf("expected request deadline expiry rather than client timeout, got %v", err)
			}
		})
	})
}

func TestClient_Redirects(t *testing.T) {
	healthOK := loadFixture(t, "health_ok.json")
	searchOK := loadFixture(t, "clap_search_ok.json")

	t.Run("same-origin non-login redirect permitted", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/api/health":
				w.Header().Set("Location", "/v2/api/health")
				w.WriteHeader(http.StatusFound)
			case "/v2/api/health":
				writeJSON(t, w, http.StatusOK, healthOK)
			default:
				t.Errorf("unexpected path %q", r.URL.Path)
				http.Error(w, "unexpected path", http.StatusNotFound)
			}
		}))
		defer srv.Close()

		client, err := audiomuse.NewClient(srv.URL, "test-api-token", srv.Client())
		if err != nil {
			t.Fatalf("NewClient failed: %v", err)
		}
		if err := client.Health(context.Background()); err != nil {
			t.Fatalf("expected same-origin redirect to succeed, got %v", err)
		}
	})

	t.Run("same-origin redirect to login rejected without fetching login page", func(t *testing.T) {
		for _, basePath := range []string{"", "/audiomuse"} {
			t.Run("prefix_"+basePath, func(t *testing.T) {
				var loginHits atomic.Int32
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.URL.Path == basePath+"/login" {
						loginHits.Add(1)
						_, _ = w.Write([]byte("<html>login</html>"))
						return
					}
					w.Header().Set("Location", basePath+"/login")
					w.WriteHeader(http.StatusFound)
				}))
				defer srv.Close()

				client, err := audiomuse.NewClient(srv.URL+basePath, "test-api-token", srv.Client())
				if err != nil {
					t.Fatalf("NewClient failed: %v", err)
				}
				_, err = client.SearchByText(context.Background(), "ambient piano", 10)
				if err == nil {
					t.Fatal("expected login redirect to be rejected")
				}
				var apiErr *audiomuse.APIError
				if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusUnauthorized {
					t.Errorf("expected *audiomuse.APIError with status 401, got %v", err)
				}
				if got := loginHits.Load(); got != 0 {
					t.Errorf("expected 0 requests to /login, got %d", got)
				}
			})
		}
	})

	t.Run("cross-origin redirect blocked and Authorization header stripped", func(t *testing.T) {
		var foreignHits atomic.Int32
		foreignSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			foreignHits.Add(1)
			writeJSON(t, w, http.StatusOK, searchOK)
		}))
		defer foreignSrv.Close()

		for _, code := range []int{http.StatusFound, http.StatusTemporaryRedirect} {
			originSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Location", foreignSrv.URL+"/steal")
				w.WriteHeader(code)
			}))

			var (
				mu          sync.Mutex
				seenAuth    []string
				seenReferer []string
			)
			callerClient := &http.Client{
				Transport: originSrv.Client().Transport,
				CheckRedirect: func(req *http.Request, _ []*http.Request) error {
					mu.Lock()
					seenAuth = append(seenAuth, req.Header.Get("Authorization"))
					seenReferer = append(seenReferer, req.Header.Get("Referer"))
					mu.Unlock()
					return nil
				},
			}

			client, err := audiomuse.NewClient(originSrv.URL, "test-api-token", callerClient)
			if err != nil {
				originSrv.Close()
				t.Fatalf("NewClient failed: %v", err)
			}

			_, err = client.SearchByText(context.Background(), "ambient piano", 10)
			originSrv.Close()
			if err == nil {
				t.Fatalf("expected cross-origin redirect (%d) to be rejected", code)
			}

			mu.Lock()
			gotAuth := append([]string(nil), seenAuth...)
			gotRef := append([]string(nil), seenReferer...)
			mu.Unlock()
			if len(gotAuth) != 1 || gotAuth[0] != "" {
				t.Errorf("expected Authorization stripped before caller CheckRedirect on %d, got %v", code, gotAuth)
			}
			if len(gotRef) != 1 || gotRef[0] != "" {
				t.Errorf("expected Referer stripped before caller CheckRedirect on %d, got %v", code, gotRef)
			}
		}

		if got := foreignHits.Load(); got != 0 {
			t.Fatalf("expected cross-origin server to receive 0 requests, got %d", got)
		}
	})

	t.Run("injected client CheckRedirect not mutated on cross-origin redirect", func(t *testing.T) {
		foreignSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusOK)
		}))
		defer foreignSrv.Close()

		originSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Location", foreignSrv.URL+"/target")
			w.WriteHeader(http.StatusFound)
		}))
		defer originSrv.Close()

		injected := originSrv.Client()
		client, err := audiomuse.NewClient(originSrv.URL, "test-api-token", injected)
		if err != nil {
			t.Fatalf("NewClient failed: %v", err)
		}
		if err := client.Health(context.Background()); err == nil {
			t.Fatal("expected cross-origin redirect error")
		}
		if injected.CheckRedirect != nil {
			t.Fatal("expected caller-owned http.Client CheckRedirect not to be mutated")
		}
	})
}
