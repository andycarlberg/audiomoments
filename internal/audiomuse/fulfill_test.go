package audiomuse_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/andycarlberg/audiomoments/internal/audiomuse"
	"github.com/andycarlberg/audiomoments/internal/station"
)

func TestFulfillSeedStations_HappyPathAndCustomLimit(t *testing.T) {
	seeds := station.SeedStations()
	promptToID := make(map[string]string, len(seeds))
	for _, s := range seeds {
		promptToID[s.Prompt] = s.ID
	}

	runCase := func(t *testing.T, trackLimit int, wantSentLimit int) {
		t.Helper()
		var (
			mu         sync.Mutex
			seenLimits []int
		)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/api/clap/search" {
				t.Fatalf("unexpected path %q", r.URL.Path)
			}
			body, err := io.ReadAll(r.Body)
			if err != nil {
				t.Fatalf("read request body: %v", err)
			}
			var req struct {
				Query string `json:"query"`
				Limit int    `json:"limit"`
			}
			if err := json.Unmarshal(body, &req); err != nil {
				t.Fatalf("decode request JSON: %v", err)
			}
			stationID, ok := promptToID[req.Query]
			if !ok {
				t.Fatalf("unexpected prompt %q", req.Query)
			}

			mu.Lock()
			seenLimits = append(seenLimits, req.Limit)
			mu.Unlock()

			results := make([]audiomuse.Track, 6)
			for i := range results {
				results[i] = audiomuse.Track{
					ItemID:     fmt.Sprintf("%s-track-%02d", stationID, i+1),
					Title:      fmt.Sprintf("Song %d", i+1),
					Author:     fmt.Sprintf("Artist %d", i+1),
					Similarity: 0.9 - float64(i)*0.05,
				}
			}

			w.Header().Set("Content-Type", "application/json")
			if err := json.NewEncoder(w).Encode(map[string]any{
				"query":   req.Query,
				"count":   len(results),
				"results": results,
			}); err != nil {
				t.Fatalf("encode response: %v", err)
			}
		}))
		defer srv.Close()

		client, err := audiomuse.NewClient(srv.URL, "test-api-token", srv.Client())
		if err != nil {
			t.Fatalf("NewClient failed: %v", err)
		}

		bankDir := filepath.Join(t.TempDir(), "stations")
		got, err := audiomuse.FulfillSeedStations(context.Background(), client, bankDir, trackLimit)
		if err != nil {
			t.Fatalf("FulfillSeedStations failed: %v", err)
		}

		if len(got) != len(seeds) {
			t.Fatalf("got %d stations, want %d", len(got), len(seeds))
		}
		for i, lim := range seenLimits {
			if lim != wantSentLimit {
				t.Errorf("request %d sent limit %d, want %d", i, lim, wantSentLimit)
			}
		}

		for i, st := range got {
			tmpl := seeds[i]
			if st.ID != tmpl.ID || st.Title != tmpl.Title || st.Prompt != tmpl.Prompt || st.Archetype != tmpl.Archetype {
				t.Errorf("station %d metadata mismatch: got %+v, template %+v", i, st, tmpl)
			}
			if !reflect.DeepEqual(st.Dayparts, tmpl.Dayparts) {
				t.Errorf("station %q dayparts = %v, want %v", st.ID, st.Dayparts, tmpl.Dayparts)
			}
			if len(st.TrackIDs) != 6 {
				t.Errorf("station %q has %d track IDs, want 6", st.ID, len(st.TrackIDs))
			}
		}

		loaded, err := station.LoadBank(bankDir)
		if err != nil {
			t.Fatalf("station.LoadBank failed: %v", err)
		}
		if len(loaded) != len(seeds) {
			t.Fatalf("LoadBank returned %d stations, want %d", len(loaded), len(seeds))
		}

		loadedByID := make(map[string]station.Station, len(loaded))
		for _, st := range loaded {
			loadedByID[st.ID] = st
		}
		for _, st := range got {
			persisted, ok := loadedByID[st.ID]
			if !ok {
				t.Errorf("station %q missing from LoadBank output", st.ID)
				continue
			}
			if !reflect.DeepEqual(persisted, st) {
				t.Errorf("persisted station %q mismatch:\n got: %+v\nwant: %+v", st.ID, persisted, st)
			}
		}

		entries, err := os.ReadDir(bankDir)
		if err != nil {
			t.Fatalf("ReadDir(%q): %v", bankDir, err)
		}
		for _, entry := range entries {
			if strings.HasSuffix(entry.Name(), ".tmp") {
				t.Errorf("leftover temp file in bankDir: %s", entry.Name())
			}
		}
	}

	t.Run("default limit when trackLimit is 0", func(t *testing.T) {
		runCase(t, 0, audiomuse.DefaultTrackLimit)
	})

	t.Run("explicit custom trackLimit", func(t *testing.T) {
		runCase(t, 12, 12)
	})
}

func TestFulfillSeedStations_DeduplicatesTrackIDsPreservingOrder(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Query string `json:"query"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Fatalf("decode request: %v", err)
		}

		ids := []string{"t1", "t2", "t1", "t3", "t4", "t2", "t5"}
		results := make([]audiomuse.Track, len(ids))
		for i, id := range ids {
			results[i] = audiomuse.Track{ItemID: id, Title: "Title", Author: "Author", Similarity: 0.8}
		}

		w.Header().Set("Content-Type", "application/json")
		if err := json.NewEncoder(w).Encode(map[string]any{
			"query":   req.Query,
			"count":   len(results),
			"results": results,
		}); err != nil {
			t.Fatalf("encode response: %v", err)
		}
	}))
	defer srv.Close()

	client, err := audiomuse.NewClient(srv.URL, "", srv.Client())
	if err != nil {
		t.Fatalf("NewClient failed: %v", err)
	}

	bankDir := t.TempDir()
	got, err := audiomuse.FulfillSeedStations(context.Background(), client, bankDir, 10)
	if err != nil {
		t.Fatalf("FulfillSeedStations failed: %v", err)
	}

	wantIDs := []string{"t1", "t2", "t3", "t4", "t5"}
	for _, st := range got {
		if !reflect.DeepEqual(st.TrackIDs, wantIDs) {
			t.Errorf("station %q TrackIDs = %v, want %v", st.ID, st.TrackIDs, wantIDs)
		}
	}

	loaded, err := station.LoadBank(bankDir)
	if err != nil {
		t.Fatalf("LoadBank failed: %v", err)
	}
	if len(loaded) != 6 {
		t.Fatalf("LoadBank returned %d stations, want 6", len(loaded))
	}
}

func TestFulfillSeedStations_IdempotentRepeatExecution(t *testing.T) {
	var runNumber atomic.Int32
	runNumber.Store(1)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Query string `json:"query"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Fatalf("decode request: %v", err)
		}
		prefix := fmt.Sprintf("run%d", runNumber.Load())
		results := make([]audiomuse.Track, 5)
		for i := range results {
			results[i] = audiomuse.Track{
				ItemID:     fmt.Sprintf("%s-tr-%d", prefix, i+1),
				Title:      "Track",
				Author:     "Artist",
				Similarity: 0.75,
			}
		}
		w.Header().Set("Content-Type", "application/json")
		if err := json.NewEncoder(w).Encode(map[string]any{
			"query":   req.Query,
			"count":   len(results),
			"results": results,
		}); err != nil {
			t.Fatalf("encode response: %v", err)
		}
	}))
	defer srv.Close()

	client, err := audiomuse.NewClient(srv.URL, "", srv.Client())
	if err != nil {
		t.Fatalf("NewClient failed: %v", err)
	}

	bankDir := t.TempDir()
	if _, err := audiomuse.FulfillSeedStations(context.Background(), client, bankDir, 10); err != nil {
		t.Fatalf("first FulfillSeedStations failed: %v", err)
	}

	runNumber.Store(2)
	if _, err := audiomuse.FulfillSeedStations(context.Background(), client, bankDir, 10); err != nil {
		t.Fatalf("second FulfillSeedStations failed: %v", err)
	}

	entries, err := os.ReadDir(bankDir)
	if err != nil {
		t.Fatalf("ReadDir failed: %v", err)
	}
	if len(entries) != 6 {
		t.Fatalf("expected exactly 6 files after repeat fulfillment, got %d", len(entries))
	}

	loaded, err := station.LoadBank(bankDir)
	if err != nil {
		t.Fatalf("LoadBank failed: %v", err)
	}
	wantTrackIDs := []string{"run2-tr-1", "run2-tr-2", "run2-tr-3", "run2-tr-4", "run2-tr-5"}
	for _, st := range loaded {
		if !reflect.DeepEqual(st.TrackIDs, wantTrackIDs) {
			t.Errorf("station %q TrackIDs = %v, want %v", st.ID, st.TrackIDs, wantTrackIDs)
		}
	}
}

func TestFulfillSeedStations_AtomicFailureLeavesNoFiles(t *testing.T) {
	seeds := station.SeedStations()
	fourthID := seeds[3].ID

	t.Run("insufficient tracks below MinViableTracks writes zero files", func(t *testing.T) {
		var calls atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			n := calls.Add(1)
			var req struct {
				Query string `json:"query"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Fatalf("decode request: %v", err)
			}
			count := 5
			if n == 4 {
				count = 2
			}
			results := make([]audiomuse.Track, count)
			for i := range results {
				results[i] = audiomuse.Track{ItemID: fmt.Sprintf("tr-%d", i+1)}
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"query": req.Query, "count": count, "results": results})
		}))
		defer srv.Close()

		client, err := audiomuse.NewClient(srv.URL, "", srv.Client())
		if err != nil {
			t.Fatalf("NewClient failed: %v", err)
		}

		bankDir := t.TempDir()
		_, err = audiomuse.FulfillSeedStations(context.Background(), client, bankDir, 10)
		if err == nil {
			t.Fatal("expected error for insufficient tracks, got nil")
		}
		if !strings.Contains(err.Error(), fourthID) {
			t.Errorf("expected error to mention failing station %q, got %q", fourthID, err.Error())
		}

		entries, err := os.ReadDir(bankDir)
		if err != nil {
			t.Fatalf("ReadDir failed: %v", err)
		}
		if len(entries) != 0 {
			t.Errorf("expected 0 files written on failure, found %d", len(entries))
		}
	})

	t.Run("duplicate IDs collapsing below MinViableTracks writes zero files", func(t *testing.T) {
		var calls atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			n := calls.Add(1)
			ids := []string{"t1", "t2", "t3", "t4", "t5"}
			if n == 4 {
				ids = []string{"t1", "t2", "t1", "t3", "t2", "t3"}
			}
			results := make([]audiomuse.Track, len(ids))
			for i, id := range ids {
				results[i] = audiomuse.Track{ItemID: id}
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"query": "q", "count": len(results), "results": results})
		}))
		defer srv.Close()

		client, err := audiomuse.NewClient(srv.URL, "", srv.Client())
		if err != nil {
			t.Fatalf("NewClient failed: %v", err)
		}

		bankDir := t.TempDir()
		_, err = audiomuse.FulfillSeedStations(context.Background(), client, bankDir, 10)
		if err == nil {
			t.Fatal("expected error when unique track IDs fall below MinViableTracks")
		}
		if !strings.Contains(err.Error(), fourthID) {
			t.Errorf("expected error to reference %q, got %q", fourthID, err.Error())
		}

		entries, err := os.ReadDir(bankDir)
		if err != nil {
			t.Fatalf("ReadDir failed: %v", err)
		}
		if len(entries) != 0 {
			t.Errorf("expected 0 files written on failure, found %d", len(entries))
		}
	})

	t.Run("mid-batch APIError writes zero files", func(t *testing.T) {
		var calls atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			if calls.Add(1) == 3 {
				writeFixture(t, w, http.StatusServiceUnavailable, "error_index_empty.json")
				return
			}
			results := make([]audiomuse.Track, 5)
			for i := range results {
				results[i] = audiomuse.Track{ItemID: fmt.Sprintf("tr-%d", i+1)}
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"query": "q", "count": 5, "results": results})
		}))
		defer srv.Close()

		client, err := audiomuse.NewClient(srv.URL, "", srv.Client())
		if err != nil {
			t.Fatalf("NewClient failed: %v", err)
		}

		bankDir := t.TempDir()
		_, err = audiomuse.FulfillSeedStations(context.Background(), client, bankDir, 10)
		var apiErr *audiomuse.APIError
		if !errors.As(err, &apiErr) || apiErr.Code != 3002 {
			t.Fatalf("expected *audiomuse.APIError code 3002, got %v", err)
		}

		entries, err := os.ReadDir(bankDir)
		if err != nil {
			t.Fatalf("ReadDir failed: %v", err)
		}
		if len(entries) != 0 {
			t.Errorf("expected 0 files written on API error, found %d", len(entries))
		}
	})

	t.Run("context cancellation during batch writes zero files", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		var calls atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			if calls.Add(1) == 2 {
				cancel()
			}
			results := make([]audiomuse.Track, 5)
			for i := range results {
				results[i] = audiomuse.Track{ItemID: fmt.Sprintf("tr-%d", i+1)}
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"query": "q", "count": 5, "results": results})
		}))
		defer srv.Close()

		client, err := audiomuse.NewClient(srv.URL, "", srv.Client())
		if err != nil {
			t.Fatalf("NewClient failed: %v", err)
		}

		bankDir := t.TempDir()
		_, err = audiomuse.FulfillSeedStations(ctx, client, bankDir, 10)
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled, got %v", err)
		}

		entries, err := os.ReadDir(bankDir)
		if err != nil {
			t.Fatalf("ReadDir failed: %v", err)
		}
		if len(entries) != 0 {
			t.Errorf("expected 0 files written on context cancellation, found %d", len(entries))
		}
	})
}

func TestFulfillSeedStations_ArgumentValidation(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, _ *http.Request) {
		t.Fatal("unexpected HTTP request on invalid FulfillSeedStations arguments")
	}))
	defer srv.Close()

	client, err := audiomuse.NewClient(srv.URL, "", srv.Client())
	if err != nil {
		t.Fatalf("NewClient failed: %v", err)
	}

	validDir := t.TempDir()
	tests := []struct {
		name       string
		client     *audiomuse.Client
		bankDir    string
		trackLimit int
	}{
		{name: "nil client", client: nil, bankDir: validDir, trackLimit: 10},
		{name: "empty bankDir", client: client, bankDir: "", trackLimit: 10},
		{name: "whitespace bankDir", client: client, bankDir: "   ", trackLimit: 10},
		{name: "negative trackLimit", client: client, bankDir: validDir, trackLimit: -1},
		{name: "trackLimit below MinViableTracks", client: client, bankDir: validDir, trackLimit: 2},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := audiomuse.FulfillSeedStations(context.Background(), tt.client, tt.bankDir, tt.trackLimit); err == nil {
				t.Fatal("expected validation error, got nil")
			}
		})
	}
}
