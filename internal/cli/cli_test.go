package cli_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/andycarlberg/audiomoments/internal/cli"
	"github.com/andycarlberg/audiomoments/internal/station"
	"github.com/andycarlberg/audiomoments/internal/subsonic"
)

func clearAllEnv(t *testing.T) {
	t.Helper()
	for _, key := range []string{
		"SUBSONIC_URL",
		"SUBSONIC_USER",
		"SUBSONIC_PASSWORD",
		"AUDIOMUSE_URL",
		"AUDIOMUSE_API_TOKEN",
		"STATION_BANK_PATH",
		"TIMEZONE",
	} {
		t.Setenv(key, "")
	}
}

type statefulSubsonicMock struct {
	mu        sync.Mutex
	nextID    int
	playlists []struct {
		id      string
		name    string
		owner   string
		songIDs []string
	}
	srv *httptest.Server
}

func newStatefulSubsonicMock(t *testing.T) *statefulSubsonicMock {
	t.Helper()
	m := &statefulSubsonicMock{}
	m.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		m.mu.Lock()
		defer m.mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/rest/getPlaylists.view":
			out := make([]subsonic.Playlist, 0, len(m.playlists))
			for _, pl := range m.playlists {
				out = append(out, subsonic.Playlist{
					ID:        pl.id,
					Name:      pl.name,
					Owner:     pl.owner,
					SongCount: len(pl.songIDs),
				})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"subsonic-response": map[string]any{
					"status": "ok",
					"playlists": map[string]any{
						"playlist": out,
					},
				},
			})
		case "/rest/createPlaylist.view":
			q := r.URL.Query()
			playlistID := q.Get("playlistId")
			songIDs := append([]string(nil), q["songId"]...)
			if playlistID != "" {
				for i := range m.playlists {
					if m.playlists[i].id == playlistID {
						m.playlists[i].songIDs = songIDs
						_ = json.NewEncoder(w).Encode(map[string]any{
							"subsonic-response": map[string]any{
								"status": "ok",
								"playlist": subsonic.Playlist{
									ID:        m.playlists[i].id,
									Name:      m.playlists[i].name,
									Owner:     m.playlists[i].owner,
									SongCount: len(songIDs),
								},
							},
						})
						return
					}
				}
				_ = json.NewEncoder(w).Encode(map[string]any{
					"subsonic-response": map[string]any{
						"status": "failed",
						"error":  map[string]any{"code": 70, "message": "not found"},
					},
				})
				return
			}

			m.nextID++
			id := fmt.Sprintf("cli-pl-%d", m.nextID)
			name := q.Get("name")
			owner := q.Get("u")
			m.playlists = append(m.playlists, struct {
				id      string
				name    string
				owner   string
				songIDs []string
			}{
				id:      id,
				name:    name,
				owner:   owner,
				songIDs: songIDs,
			})
			_ = json.NewEncoder(w).Encode(map[string]any{
				"subsonic-response": map[string]any{
					"status": "ok",
					"playlist": subsonic.Playlist{
						ID:        id,
						Name:      name,
						Owner:     owner,
						SongCount: len(songIDs),
					},
				},
			})
		default:
			http.Error(w, "not found", http.StatusNotFound)
		}
	}))
	t.Cleanup(m.srv.Close)
	return m
}

func (m *statefulSubsonicMock) playlistCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.playlists)
}

func TestRun_HelpAndArgumentValidation(t *testing.T) {
	t.Run("help invocations succeed and write usage to stdout", func(t *testing.T) {
		tests := []struct {
			name    string
			args    []string
			wantSub string
		}{
			{name: "help", args: []string{"help"}, wantSub: "audiomoments"},
			{name: "-h", args: []string{"-h"}, wantSub: "dispatch"},
			{name: "--help", args: []string{"--help"}, wantSub: "seed"},
			{name: "seed -h", args: []string{"seed", "-h"}, wantSub: "audiomoments seed"},
			{name: "seed --help", args: []string{"seed", "--help"}, wantSub: "audiomoments seed"},
			{name: "dispatch -h", args: []string{"dispatch", "-h"}, wantSub: "audiomoments dispatch"},
			{name: "dispatch --help", args: []string{"dispatch", "--help"}, wantSub: "audiomoments dispatch"},
		}

		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				var stdout, stderr bytes.Buffer
				if err := cli.Run(context.Background(), tt.args, &stdout, &stderr); err != nil {
					t.Fatalf("cli.Run(%v) unexpected error: %v", tt.args, err)
				}
				if stderr.Len() != 0 {
					t.Fatalf("expected empty stderr for help, got %q", stderr.String())
				}
				if !strings.Contains(stdout.String(), tt.wantSub) {
					t.Fatalf("expected stdout to contain %q, got %q", tt.wantSub, stdout.String())
				}
			})
		}
	})

	t.Run("missing, unknown, and extra arguments fail", func(t *testing.T) {
		tests := []struct {
			name       string
			args       []string
			wantStderr bool
		}{
			{name: "missing command", args: nil, wantStderr: true},
			{name: "empty args", args: []string{}, wantStderr: true},
			{name: "unknown command", args: []string{"unknown"}, wantStderr: true},
			{name: "seed extra arg", args: []string{"seed", "extra"}, wantStderr: false},
			{name: "dispatch unknown flag", args: []string{"dispatch", "--bad"}, wantStderr: false},
		}

		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				var stdout, stderr bytes.Buffer
				if err := cli.Run(context.Background(), tt.args, &stdout, &stderr); err == nil {
					t.Fatalf("cli.Run(%v) expected error, got nil", tt.args)
				}
				if stdout.Len() != 0 {
					t.Fatalf("expected empty stdout on error, got %q", stdout.String())
				}
				if tt.wantStderr && stderr.Len() == 0 {
					t.Fatalf("expected usage on stderr for %v", tt.args)
				}
			})
		}
	})
}

func TestRun_SeedAndDispatchWorkflow(t *testing.T) {
	t.Run("seed populates station bank without Subsonic env and dispatch syncs idempotently", func(t *testing.T) {
		bankDir := t.TempDir()
		var searchSeq atomic.Int32

		audioMuseSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/api/clap/search" {
				http.Error(w, "not found", http.StatusNotFound)
				return
			}
			if got := r.Header.Get("Authorization"); got != "Bearer cli-test-token" {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}

			var req struct {
				Query string `json:"query"`
				Limit int    `json:"limit"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}

			seq := searchSeq.Add(1)
			results := make([]map[string]any, 0, 5)
			for i := 1; i <= 5; i++ {
				results = append(results, map[string]any{
					"item_id":    fmt.Sprintf("track-%d-%d", seq, i),
					"title":      fmt.Sprintf("Track %d", i),
					"author":     fmt.Sprintf("Artist %d", i),
					"similarity": 0.9 - float64(i)*0.05,
				})
			}

			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"query":   req.Query,
				"count":   len(results),
				"results": results,
			})
		}))
		defer audioMuseSrv.Close()

		clearAllEnv(t)
		t.Setenv("AUDIOMUSE_URL", audioMuseSrv.URL)
		t.Setenv("AUDIOMUSE_API_TOKEN", "cli-test-token")
		t.Setenv("STATION_BANK_PATH", bankDir)

		var seedOut, seedErr bytes.Buffer
		if err := cli.Run(context.Background(), []string{"seed"}, &seedOut, &seedErr); err != nil {
			t.Fatalf("cli.Run(seed) failed: %v", err)
		}
		if seedErr.Len() != 0 {
			t.Fatalf("expected empty stderr on seed success, got %q", seedErr.String())
		}
		if !strings.Contains(seedOut.String(), "6") || !strings.Contains(seedOut.String(), bankDir) {
			t.Fatalf("unexpected seed stdout: %q", seedOut.String())
		}

		loaded, err := station.LoadBank(bankDir)
		if err != nil {
			t.Fatalf("LoadBank after seed failed: %v", err)
		}
		if len(loaded) != 6 {
			t.Fatalf("expected 6 seeded stations, got %d", len(loaded))
		}

		subsonicMock := newStatefulSubsonicMock(t)
		clearAllEnv(t)
		t.Setenv("SUBSONIC_URL", subsonicMock.srv.URL)
		t.Setenv("SUBSONIC_USER", "admin")
		t.Setenv("SUBSONIC_PASSWORD", "secret")
		t.Setenv("STATION_BANK_PATH", bankDir)
		t.Setenv("TIMEZONE", "America/Chicago")

		var dispatchOut1, dispatchErr1 bytes.Buffer
		if err := cli.Run(context.Background(), []string{"dispatch"}, &dispatchOut1, &dispatchErr1); err != nil {
			t.Fatalf("first cli.Run(dispatch) failed: %v", err)
		}
		if dispatchErr1.Len() != 0 {
			t.Fatalf("expected empty stderr on dispatch success, got %q", dispatchErr1.String())
		}
		if !strings.Contains(dispatchOut1.String(), "created") {
			t.Fatalf("expected 'created' in first dispatch stdout, got %q", dispatchOut1.String())
		}
		if !strings.Contains(dispatchOut1.String(), "America/Chicago") {
			t.Fatalf("expected timezone in dispatch stdout, got %q", dispatchOut1.String())
		}
		if got := subsonicMock.playlistCount(); got != 3 {
			t.Fatalf("expected 3 playlists after first dispatch, got %d", got)
		}

		var dispatchOut2, dispatchErr2 bytes.Buffer
		if err := cli.Run(context.Background(), []string{"dispatch"}, &dispatchOut2, &dispatchErr2); err != nil {
			t.Fatalf("second cli.Run(dispatch) failed: %v", err)
		}
		if !strings.Contains(dispatchOut2.String(), "updated") {
			t.Fatalf("expected 'updated' in second dispatch stdout, got %q", dispatchOut2.String())
		}
		if got := subsonicMock.playlistCount(); got != 3 {
			t.Fatalf("expected 3 playlists (zero duplicates) after second dispatch, got %d", got)
		}
	})

	t.Run("seed validation and HTTP errors", func(t *testing.T) {
		clearAllEnv(t)
		t.Setenv("STATION_BANK_PATH", t.TempDir())

		var stdout, stderr bytes.Buffer
		err := cli.Run(context.Background(), []string{"seed"}, &stdout, &stderr)
		if err == nil || !strings.Contains(err.Error(), "AUDIOMUSE_URL") {
			t.Fatalf("expected AUDIOMUSE_URL error, got %v", err)
		}

		failingSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"error":"index unavailable"}`))
		}))
		defer failingSrv.Close()

		t.Setenv("AUDIOMUSE_URL", failingSrv.URL)
		if err := cli.Run(context.Background(), []string{"seed"}, &stdout, &stderr); err == nil {
			t.Fatal("expected seed error on HTTP 500 from AudioMuse")
		}
	})

	t.Run("dispatch configuration and unseeded bank errors", func(t *testing.T) {
		clearAllEnv(t)
		var stdout, stderr bytes.Buffer
		err := cli.Run(context.Background(), []string{"dispatch"}, &stdout, &stderr)
		if err == nil || !strings.Contains(err.Error(), "SUBSONIC_URL") {
			t.Fatalf("expected SUBSONIC_URL error, got %v", err)
		}

		subsonicMock := newStatefulSubsonicMock(t)
		t.Setenv("SUBSONIC_URL", subsonicMock.srv.URL)
		t.Setenv("SUBSONIC_USER", "admin")
		t.Setenv("SUBSONIC_PASSWORD", "secret")
		t.Setenv("STATION_BANK_PATH", t.TempDir())

		if err := cli.Run(context.Background(), []string{"dispatch"}, &stdout, &stderr); err == nil {
			t.Fatal("expected dispatch error for unseeded station bank")
		}
	})
}
