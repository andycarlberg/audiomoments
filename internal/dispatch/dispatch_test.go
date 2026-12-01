package dispatch_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/andycarlberg/audiomoments/internal/clock"
	"github.com/andycarlberg/audiomoments/internal/dispatch"
	"github.com/andycarlberg/audiomoments/internal/station"
	"github.com/andycarlberg/audiomoments/internal/subsonic"
)

type memPlaylist struct {
	ID      string
	Name    string
	Owner   string
	Public  bool
	SongIDs []string
}

type fakeSubsonicServer struct {
	mu          sync.Mutex
	nextID      int
	playlists   []*memPlaylist
	calls       []string
	legacyOmit  bool
	failGetErr  *subsonic.APIError
	failSaveErr *subsonic.APIError
	srv         *httptest.Server
}

func newFakeSubsonicServer(t *testing.T) *fakeSubsonicServer {
	t.Helper()
	fs := &fakeSubsonicServer{}
	fs.srv = httptest.NewServer(http.HandlerFunc(fs.handle))
	t.Cleanup(fs.srv.Close)
	return fs
}

func (f *fakeSubsonicServer) handle(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.calls = append(f.calls, r.URL.Path)
	w.Header().Set("Content-Type", "application/json")

	switch r.URL.Path {
	case "/rest/getPlaylists.view":
		if f.failGetErr != nil {
			f.writeError(w, f.failGetErr)
			return
		}
		list := make([]subsonic.Playlist, 0, len(f.playlists))
		for _, pl := range f.playlists {
			list = append(list, subsonic.Playlist{
				ID:        pl.ID,
				Name:      pl.Name,
				Owner:     pl.Owner,
				Public:    pl.Public,
				SongCount: len(pl.SongIDs),
			})
		}
		f.writeOK(w, map[string]any{
			"playlists": map[string]any{
				"playlist": list,
			},
		})
	case "/rest/createPlaylist.view":
		if f.failSaveErr != nil {
			f.writeError(w, f.failSaveErr)
			return
		}
		q := r.URL.Query()
		playlistID := q.Get("playlistId")
		name := q.Get("name")
		songIDs := append([]string(nil), q["songId"]...)

		var target *memPlaylist
		if playlistID != "" {
			for _, pl := range f.playlists {
				if pl.ID == playlistID {
					if pl.Owner != "" && pl.Owner != q.Get("u") {
						f.writeError(w, &subsonic.APIError{Code: 50, Message: "permission denied"})
						return
					}
					pl.SongIDs = songIDs
					target = pl
					break
				}
			}
			if target == nil {
				f.writeError(w, &subsonic.APIError{Code: 70, Message: "playlist not found"})
				return
			}
		} else {
			f.nextID++
			target = &memPlaylist{
				ID:      fmt.Sprintf("pl-%03d", f.nextID),
				Name:    name,
				Owner:   q.Get("u"),
				Public:  false,
				SongIDs: songIDs,
			}
			f.playlists = append(f.playlists, target)
		}

		if f.legacyOmit {
			f.writeOK(w, map[string]any{"version": "1.14.0"})
			return
		}
		f.writeOK(w, map[string]any{
			"playlist": subsonic.Playlist{
				ID:        target.ID,
				Name:      target.Name,
				Owner:     target.Owner,
				Public:    target.Public,
				SongCount: len(target.SongIDs),
			},
		})
	default:
		http.Error(w, "not found", http.StatusNotFound)
	}
}

func (f *fakeSubsonicServer) writeOK(w http.ResponseWriter, extra map[string]any) {
	body := map[string]any{
		"status":       "ok",
		"version":      "1.16.1",
		"openSubsonic": true,
	}
	for k, v := range extra {
		body[k] = v
	}
	_ = json.NewEncoder(w).Encode(map[string]any{
		"subsonic-response": body,
	})
}

func (f *fakeSubsonicServer) writeError(w http.ResponseWriter, apiErr *subsonic.APIError) {
	_ = json.NewEncoder(w).Encode(map[string]any{
		"subsonic-response": map[string]any{
			"status":  "failed",
			"version": "1.16.1",
			"error": map[string]any{
				"code":    apiErr.Code,
				"message": apiErr.Message,
			},
		},
	})
}

func (f *fakeSubsonicServer) snapshot() []*memPlaylist {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]*memPlaylist, 0, len(f.playlists))
	for _, pl := range f.playlists {
		cp := *pl
		cp.SongIDs = append([]string(nil), pl.SongIDs...)
		out = append(out, &cp)
	}
	return out
}

func (f *fakeSubsonicServer) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls)
}

func seedStationsWithTracks(t *testing.T) []station.Station {
	t.Helper()
	seeds := station.SeedStations()
	for i := range seeds {
		tracks := make([]string, seeds[i].MinViableTracks)
		for j := range tracks {
			tracks[j] = fmt.Sprintf("%s-tr-%02d", seeds[i].ID, j+1)
		}
		seeds[i].TrackIDs = tracks
	}
	return seeds
}

func writeStationBank(t *testing.T, dir string, stations []station.Station) {
	t.Helper()
	for _, s := range stations {
		if err := station.SaveFile(dir, s); err != nil {
			t.Fatalf("SaveFile(%q): %v", s.ID, err)
		}
	}
}

func mustLoadLocation(t *testing.T, name string) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation(name)
	if err != nil {
		t.Fatalf("LoadLocation(%q): %v", name, err)
	}
	return loc
}

func TestFormatPlaylistName(t *testing.T) {
	tests := []struct {
		name    string
		station station.Station
		want    string
		wantErr bool
	}{
		{
			name:    "upbeat archetype",
			station: station.Station{Archetype: station.ArchetypeUpbeat, Title: "Espresso & Indie Drive"},
			want:    "[Moment] Upbeat: Espresso & Indie Drive",
		},
		{
			name:    "focus archetype with surrounding whitespace",
			station: station.Station{Archetype: station.ArchetypeFocus, Title: "  Deep Work Synth & Pulse  "},
			want:    "[Moment] Focus: Deep Work Synth & Pulse",
		},
		{
			name:    "mellow archetype",
			station: station.Station{Archetype: station.ArchetypeMellow, Title: "Acoustic Sunrise"},
			want:    "[Moment] Mellow: Acoustic Sunrise",
		},
		{
			name:    "invalid archetype",
			station: station.Station{Archetype: station.Archetype("party"), Title: "Friday Night"},
			wantErr: true,
		},
		{
			name:    "blank title",
			station: station.Station{Archetype: station.ArchetypeUpbeat, Title: "   "},
			wantErr: true,
		},
		{
			name:    "invalid utf8 title",
			station: station.Station{Archetype: station.ArchetypeFocus, Title: "bad\xfftitle"},
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := dispatch.FormatPlaylistName(tt.station)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("expected error, got %q", got)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got != tt.want {
				t.Fatalf("FormatPlaylistName() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestSelectStations(t *testing.T) {
	t.Run("selects all 3 archetypes across all 5 dayparts for fulfilled seed bank", func(t *testing.T) {
		bank := seedStationsWithTracks(t)
		tests := []struct {
			daypart clock.Daypart
			wantIDs []string
		}{
			{daypart: clock.DaypartMorning, wantIDs: []string{"morning-upbeat", "workday-focus", "morning-mellow"}},
			{daypart: clock.DaypartMidday, wantIDs: []string{"evening-upbeat", "workday-focus", "morning-mellow"}},
			{daypart: clock.DaypartAfternoon, wantIDs: []string{"morning-upbeat", "workday-focus", "evening-mellow"}},
			{daypart: clock.DaypartEvening, wantIDs: []string{"evening-upbeat", "evening-focus", "evening-mellow"}},
			{daypart: clock.DaypartNight, wantIDs: []string{"evening-upbeat", "evening-focus", "evening-mellow"}},
		}

		for _, tt := range tests {
			t.Run(string(tt.daypart), func(t *testing.T) {
				selected, err := dispatch.SelectStations(bank, tt.daypart)
				if err != nil {
					t.Fatalf("SelectStations(%q) error: %v", tt.daypart, err)
				}
				gotIDs := make([]string, 0, len(selected))
				for _, s := range selected {
					gotIDs = append(gotIDs, s.ID)
				}
				if !reflect.DeepEqual(gotIDs, tt.wantIDs) {
					t.Fatalf("SelectStations(%q) = %v, want %v", tt.daypart, gotIDs, tt.wantIDs)
				}
			})
		}
	})

	t.Run("partial archetype coverage returns available slots in canonical order", func(t *testing.T) {
		bank := []station.Station{
			{
				ID:              "night-mellow",
				Title:           "Quiet Echoes",
				Prompt:          "Quiet ambient folk",
				Dayparts:        []clock.Daypart{clock.DaypartNight},
				Archetype:       station.ArchetypeMellow,
				MinViableTracks: 2,
				TrackIDs:        []string{"tr-1", "tr-2"},
			},
			{
				ID:              "night-upbeat",
				Title:           "Midnight Neon",
				Prompt:          "Driving synthwave",
				Dayparts:        []clock.Daypart{clock.DaypartNight},
				Archetype:       station.ArchetypeUpbeat,
				MinViableTracks: 2,
				TrackIDs:        []string{"tr-3", "tr-4"},
			},
		}

		selected, err := dispatch.SelectStations(bank, clock.DaypartNight)
		if err != nil {
			t.Fatalf("SelectStations failed: %v", err)
		}
		if len(selected) != 2 {
			t.Fatalf("expected 2 stations, got %d", len(selected))
		}
		if selected[0].ID != "night-upbeat" || selected[1].ID != "night-mellow" {
			t.Fatalf("expected [night-upbeat night-mellow], got [%s %s]", selected[0].ID, selected[1].ID)
		}
	})

	t.Run("deterministic tie-breaking by station ID regardless of input slice order", func(t *testing.T) {
		stB := station.Station{
			ID:              "b-morning-upbeat",
			Title:           "Beta Beats",
			Prompt:          "Upbeat prompt B",
			Dayparts:        []clock.Daypart{clock.DaypartMorning},
			Archetype:       station.ArchetypeUpbeat,
			MinViableTracks: 1,
			TrackIDs:        []string{"tr-b"},
		}
		stA := station.Station{
			ID:              "a-morning-upbeat",
			Title:           "Alpha Beats",
			Prompt:          "Upbeat prompt A",
			Dayparts:        []clock.Daypart{clock.DaypartMorning},
			Archetype:       station.ArchetypeUpbeat,
			MinViableTracks: 1,
			TrackIDs:        []string{"tr-a"},
		}

		selected, err := dispatch.SelectStations([]station.Station{stB, stA}, clock.DaypartMorning)
		if err != nil {
			t.Fatalf("SelectStations failed: %v", err)
		}
		if len(selected) != 1 || selected[0].ID != "a-morning-upbeat" {
			t.Fatalf("expected a-morning-upbeat, got %+v", selected)
		}
	})

	t.Run("validation errors", func(t *testing.T) {
		bank := seedStationsWithTracks(t)
		if _, err := dispatch.SelectStations(bank, clock.Daypart("brunch")); err == nil {
			t.Fatal("expected invalid daypart error, got nil")
		}

		invalid := []station.Station{{ID: "broken", Title: "Broken"}}
		if _, err := dispatch.SelectStations(invalid, clock.DaypartMorning); err == nil {
			t.Fatal("expected invalid station error, got nil")
		}
	})
}

func TestRun_TimezoneEvaluationAndIdempotentSync(t *testing.T) {
	bankDir := t.TempDir()
	seeds := seedStationsWithTracks(t)
	writeStationBank(t, bankDir, seeds)

	fs := newFakeSubsonicServer(t)
	client, err := subsonic.NewClient(fs.srv.URL, "admin", "secret", fs.srv.Client())
	if err != nil {
		t.Fatalf("NewClient failed: %v", err)
	}

	chicago := mustLoadLocation(t, "America/Chicago")
	// 2026-11-30T15:00:00Z = 09:00 CST (Monday morning in America/Chicago; afternoon in UTC).
	morningInstant := time.Date(2026, 11, 30, 15, 0, 0, 0, time.UTC)

	res1, err := dispatch.Run(context.Background(), dispatch.Params{
		SubsonicClient:  client,
		StationBankPath: bankDir,
		Location:        chicago,
		Now:             morningInstant,
	})
	if err != nil {
		t.Fatalf("first dispatch.Run failed: %v", err)
	}

	if res1.Moment != (clock.Moment{DayType: clock.DayTypeWeekday, Daypart: clock.DaypartMorning}) {
		t.Fatalf("expected weekday/morning in Chicago, got %+v", res1.Moment)
	}
	if len(res1.Playlists) != 3 {
		t.Fatalf("expected 3 synced playlists, got %d", len(res1.Playlists))
	}

	wantFirst := []struct {
		stationID string
		archetype station.Archetype
		name      string
		created   bool
	}{
		{"morning-upbeat", station.ArchetypeUpbeat, "[Moment] Upbeat: Espresso & Indie Drive", true},
		{"workday-focus", station.ArchetypeFocus, "[Moment] Focus: Deep Work Synth & Pulse", true},
		{"morning-mellow", station.ArchetypeMellow, "[Moment] Mellow: Acoustic Sunrise", true},
	}
	for i, w := range wantFirst {
		got := res1.Playlists[i]
		if got.StationID != w.stationID || got.Archetype != w.archetype || got.Name != w.name || got.Created != w.created || got.TrackCount != 5 || got.PlaylistID == "" {
			t.Fatalf("playlist[%d] = %+v, want %+v", i, got, w)
		}
	}

	snap1 := fs.snapshot()
	if len(snap1) != 3 {
		t.Fatalf("expected 3 playlists on server after first dispatch, got %d", len(snap1))
	}
	if !reflect.DeepEqual(snap1[0].SongIDs, seeds[0].TrackIDs) {
		t.Fatalf("morning-upbeat server tracks = %v, want %v", snap1[0].SongIDs, seeds[0].TrackIDs)
	}

	// Update track_ids in the morning-upbeat station file before second same-daypart dispatch.
	refreshed := seeds[0]
	refreshed.TrackIDs = []string{"new-tr-1", "new-tr-2", "new-tr-3", "new-tr-4", "new-tr-5"}
	if err := station.SaveFile(bankDir, refreshed); err != nil {
		t.Fatalf("SaveFile refreshed failed: %v", err)
	}

	res2, err := dispatch.Run(context.Background(), dispatch.Params{
		SubsonicClient:  client,
		StationBankPath: bankDir,
		Location:        chicago,
		Now:             morningInstant.Add(15 * time.Minute),
	})
	if err != nil {
		t.Fatalf("second dispatch.Run failed: %v", err)
	}

	if len(res2.Playlists) != 3 {
		t.Fatalf("expected 3 synced playlists on repeat dispatch, got %d", len(res2.Playlists))
	}
	for i, got := range res2.Playlists {
		if got.Created {
			t.Fatalf("expected playlist[%d] (%s) Created=false on repeat dispatch", i, got.Name)
		}
		if got.PlaylistID != res1.Playlists[i].PlaylistID {
			t.Fatalf("playlist[%d] ID changed from %q to %q", i, res1.Playlists[i].PlaylistID, got.PlaylistID)
		}
	}

	snap2 := fs.snapshot()
	if len(snap2) != 3 {
		t.Fatalf("expected 3 playlists (no duplicates) after repeat dispatch, got %d", len(snap2))
	}
	if !reflect.DeepEqual(snap2[0].SongIDs, refreshed.TrackIDs) {
		t.Fatalf("expected updated track_ids %v, got %v", refreshed.TrackIDs, snap2[0].SongIDs)
	}

	// Verify UTC instant at 15:00Z evaluates as afternoon when Location is time.UTC.
	resUTC, err := dispatch.Run(context.Background(), dispatch.Params{
		SubsonicClient:  client,
		StationBankPath: bankDir,
		Location:        time.UTC,
		Now:             morningInstant,
	})
	if err != nil {
		t.Fatalf("UTC dispatch.Run failed: %v", err)
	}
	if resUTC.Moment != (clock.Moment{DayType: clock.DayTypeWeekday, Daypart: clock.DaypartAfternoon}) {
		t.Fatalf("expected weekday/afternoon in UTC, got %+v", resUTC.Moment)
	}
}

func TestRun_DaypartTransitionPreservesTitleTrackIntegrity(t *testing.T) {
	bankDir := t.TempDir()
	seeds := seedStationsWithTracks(t)
	writeStationBank(t, bankDir, seeds)

	fs := newFakeSubsonicServer(t)
	client, err := subsonic.NewClient(fs.srv.URL, "admin", "secret", fs.srv.Client())
	if err != nil {
		t.Fatalf("NewClient failed: %v", err)
	}

	chicago := mustLoadLocation(t, "America/Chicago")
	morning := time.Date(2026, 11, 30, 8, 0, 0, 0, chicago)
	midday := time.Date(2026, 11, 30, 10, 0, 0, 0, chicago)

	if _, err := dispatch.Run(context.Background(), dispatch.Params{
		SubsonicClient:  client,
		StationBankPath: bankDir,
		Location:        chicago,
		Now:             morning,
	}); err != nil {
		t.Fatalf("morning dispatch failed: %v", err)
	}

	resMidday, err := dispatch.Run(context.Background(), dispatch.Params{
		SubsonicClient:  client,
		StationBankPath: bankDir,
		Location:        chicago,
		Now:             midday,
	})
	if err != nil {
		t.Fatalf("midday dispatch failed: %v", err)
	}

	if resMidday.Moment != (clock.Moment{DayType: clock.DayTypeWeekday, Daypart: clock.DaypartMidday}) {
		t.Fatalf("expected weekday/midday, got %+v", resMidday.Moment)
	}
	if len(resMidday.Playlists) != 3 {
		t.Fatalf("expected 3 midday playlists, got %d", len(resMidday.Playlists))
	}
	if !resMidday.Playlists[0].Created || resMidday.Playlists[0].Name != "[Moment] Upbeat: Golden Hour Groove" {
		t.Fatalf("expected created Golden Hour Groove, got %+v", resMidday.Playlists[0])
	}
	if resMidday.Playlists[1].Created || resMidday.Playlists[1].Name != "[Moment] Focus: Deep Work Synth & Pulse" {
		t.Fatalf("expected updated Deep Work Synth & Pulse, got %+v", resMidday.Playlists[1])
	}
	if resMidday.Playlists[2].Created || resMidday.Playlists[2].Name != "[Moment] Mellow: Acoustic Sunrise" {
		t.Fatalf("expected updated Acoustic Sunrise, got %+v", resMidday.Playlists[2])
	}

	snap := fs.snapshot()
	if len(snap) != 4 {
		t.Fatalf("expected 4 total playlists after morning -> midday transition, got %d", len(snap))
	}
	byName := make(map[string][]string, len(snap))
	for _, pl := range snap {
		byName[pl.Name] = pl.SongIDs
	}

	if !reflect.DeepEqual(byName["[Moment] Upbeat: Espresso & Indie Drive"], seeds[0].TrackIDs) {
		t.Fatalf("morning upbeat tracks corrupted after midday dispatch: %v", byName["[Moment] Upbeat: Espresso & Indie Drive"])
	}
	if !reflect.DeepEqual(byName["[Moment] Upbeat: Golden Hour Groove"], seeds[1].TrackIDs) {
		t.Fatalf("midday upbeat tracks mismatch: %v", byName["[Moment] Upbeat: Golden Hour Groove"])
	}
}

func TestRun_OwnershipIsolationAndLegacyServer(t *testing.T) {
	t.Run("ignores foreign and case-distinct public playlists while matching empty owner", func(t *testing.T) {
		bankDir := t.TempDir()
		seeds := seedStationsWithTracks(t)
		writeStationBank(t, bankDir, seeds)

		fs := newFakeSubsonicServer(t)
		fs.playlists = []*memPlaylist{
			{
				ID:      "foreign-upbeat",
				Name:    "[Moment] Upbeat: Espresso & Indie Drive",
				Owner:   "listener",
				Public:  true,
				SongIDs: []string{"foreign-1"},
			},
			{
				ID:      "foreign-focus-case",
				Name:    "[Moment] Focus: Deep Work Synth & Pulse",
				Owner:   "Admin",
				Public:  true,
				SongIDs: []string{"other-case-focus"},
			},
			{
				ID:      "owned-mellow-empty",
				Name:    "[Moment] Mellow: Acoustic Sunrise",
				Owner:   "",
				Public:  false,
				SongIDs: []string{"old-mellow"},
			},
		}

		client, err := subsonic.NewClient(fs.srv.URL, "admin", "secret", fs.srv.Client())
		if err != nil {
			t.Fatalf("NewClient failed: %v", err)
		}

		chicago := mustLoadLocation(t, "America/Chicago")
		res, err := dispatch.Run(context.Background(), dispatch.Params{
			SubsonicClient:  client,
			StationBankPath: bankDir,
			Location:        chicago,
			Now:             time.Date(2026, 11, 30, 8, 0, 0, 0, chicago),
		})
		if err != nil {
			t.Fatalf("dispatch.Run failed: %v", err)
		}

		if !res.Playlists[0].Created || res.Playlists[0].PlaylistID == "foreign-upbeat" {
			t.Fatalf("expected new playlist for admin instead of modifying foreign playlist: %+v", res.Playlists[0])
		}
		if !res.Playlists[1].Created || res.Playlists[1].PlaylistID == "foreign-focus-case" {
			t.Fatalf("expected new playlist for admin instead of modifying case-distinct Admin playlist: %+v", res.Playlists[1])
		}
		if res.Playlists[2].Created || res.Playlists[2].PlaylistID != "owned-mellow-empty" {
			t.Fatalf("expected update to owned-mellow-empty, got %+v", res.Playlists[2])
		}

		snap := fs.snapshot()
		if len(snap) != 5 {
			t.Fatalf("expected 5 playlists (2 foreign untouched + 3 admin-accessible playlists), got %d", len(snap))
		}
		if !reflect.DeepEqual(snap[0].SongIDs, []string{"foreign-1"}) {
			t.Fatalf("foreign listener playlist mutated: %+v", snap[0])
		}
		if !reflect.DeepEqual(snap[1].SongIDs, []string{"other-case-focus"}) {
			t.Fatalf("case-distinct Admin playlist mutated: %+v", snap[1])
		}
	})

	t.Run("legacy Subsonic omitting playlist object in createPlaylist succeeds", func(t *testing.T) {
		bankDir := t.TempDir()
		seeds := seedStationsWithTracks(t)
		writeStationBank(t, bankDir, seeds)

		fs := newFakeSubsonicServer(t)
		fs.legacyOmit = true
		fs.playlists = []*memPlaylist{
			{
				ID:      "legacy-focus-id",
				Name:    "[Moment] Focus: Deep Work Synth & Pulse",
				Owner:   "admin",
				SongIDs: []string{"old"},
			},
		}

		client, err := subsonic.NewClient(fs.srv.URL, "admin", "secret", fs.srv.Client())
		if err != nil {
			t.Fatalf("NewClient failed: %v", err)
		}

		chicago := mustLoadLocation(t, "America/Chicago")
		res, err := dispatch.Run(context.Background(), dispatch.Params{
			SubsonicClient:  client,
			StationBankPath: bankDir,
			Location:        chicago,
			Now:             time.Date(2026, 11, 30, 8, 0, 0, 0, chicago),
		})
		if err != nil {
			t.Fatalf("legacy dispatch.Run failed: %v", err)
		}
		if res.Playlists[0].PlaylistID != "" || !res.Playlists[0].Created {
			t.Fatalf("expected empty PlaylistID on legacy create, got %+v", res.Playlists[0])
		}
		if res.Playlists[1].PlaylistID != "legacy-focus-id" || res.Playlists[1].Created {
			t.Fatalf("expected preserved existing ID on legacy update, got %+v", res.Playlists[1])
		}
	})
}

func TestRun_ValidationAndErrors(t *testing.T) {
	t.Run("nil SubsonicClient and blank StationBankPath fail fast", func(t *testing.T) {
		fs := newFakeSubsonicServer(t)
		client, err := subsonic.NewClient(fs.srv.URL, "admin", "secret", fs.srv.Client())
		if err != nil {
			t.Fatalf("NewClient failed: %v", err)
		}

		if _, err := dispatch.Run(context.Background(), dispatch.Params{StationBankPath: t.TempDir()}); err == nil {
			t.Fatal("expected error for nil SubsonicClient")
		}
		if _, err := dispatch.Run(context.Background(), dispatch.Params{SubsonicClient: client, StationBankPath: "   "}); err == nil {
			t.Fatal("expected error for blank StationBankPath")
		}
		if got := fs.callCount(); got != 0 {
			t.Fatalf("expected 0 HTTP calls on validation error, got %d", got)
		}
	})

	t.Run("missing or empty station bank fails before Subsonic calls", func(t *testing.T) {
		fs := newFakeSubsonicServer(t)
		client, err := subsonic.NewClient(fs.srv.URL, "admin", "secret", fs.srv.Client())
		if err != nil {
			t.Fatalf("NewClient failed: %v", err)
		}

		if _, err := dispatch.Run(context.Background(), dispatch.Params{
			SubsonicClient:  client,
			StationBankPath: t.TempDir(),
		}); err == nil {
			t.Fatal("expected error for empty station bank")
		}
		if got := fs.callCount(); got != 0 {
			t.Fatalf("expected 0 HTTP calls when station bank empty, got %d", got)
		}
	})

	t.Run("zero matching stations for active daypart fails before Subsonic calls", func(t *testing.T) {
		bankDir := t.TempDir()
		writeStationBank(t, bankDir, []station.Station{{
			ID:              "night-only",
			Title:           "Night Signal",
			Prompt:          "Late night ambient",
			Dayparts:        []clock.Daypart{clock.DaypartNight},
			Archetype:       station.ArchetypeFocus,
			MinViableTracks: 1,
			TrackIDs:        []string{"tr-1"},
		}})

		fs := newFakeSubsonicServer(t)
		client, err := subsonic.NewClient(fs.srv.URL, "admin", "secret", fs.srv.Client())
		if err != nil {
			t.Fatalf("NewClient failed: %v", err)
		}

		chicago := mustLoadLocation(t, "America/Chicago")
		_, err = dispatch.Run(context.Background(), dispatch.Params{
			SubsonicClient:  client,
			StationBankPath: bankDir,
			Location:        chicago,
			Now:             time.Date(2026, 11, 30, 8, 0, 0, 0, chicago),
		})
		if err == nil || !strings.Contains(err.Error(), "morning") {
			t.Fatalf("expected error mentioning morning daypart, got %v", err)
		}
		if got := fs.callCount(); got != 0 {
			t.Fatalf("expected 0 HTTP calls when no stations match daypart, got %d", got)
		}
	})

	t.Run("Subsonic getPlaylists and createPlaylist errors propagate", func(t *testing.T) {
		bankDir := t.TempDir()
		writeStationBank(t, bankDir, seedStationsWithTracks(t))

		fs := newFakeSubsonicServer(t)
		fs.failGetErr = &subsonic.APIError{Code: 40, Message: "Wrong username or password"}
		client, err := subsonic.NewClient(fs.srv.URL, "admin", "secret", fs.srv.Client())
		if err != nil {
			t.Fatalf("NewClient failed: %v", err)
		}

		chicago := mustLoadLocation(t, "America/Chicago")
		now := time.Date(2026, 11, 30, 8, 0, 0, 0, chicago)
		_, err = dispatch.Run(context.Background(), dispatch.Params{
			SubsonicClient:  client,
			StationBankPath: bankDir,
			Location:        chicago,
			Now:             now,
		})
		var apiErr *subsonic.APIError
		if !errors.As(err, &apiErr) || apiErr.Code != 40 {
			t.Fatalf("expected *subsonic.APIError code 40 from getPlaylists, got %v", err)
		}

		fs.mu.Lock()
		fs.failGetErr = nil
		fs.failSaveErr = &subsonic.APIError{Code: 50, Message: "permission denied"}
		fs.mu.Unlock()

		_, err = dispatch.Run(context.Background(), dispatch.Params{
			SubsonicClient:  client,
			StationBankPath: bankDir,
			Location:        chicago,
			Now:             now,
		})
		if !errors.As(err, &apiErr) || apiErr.Code != 50 {
			t.Fatalf("expected *subsonic.APIError code 50 from createPlaylist, got %v", err)
		}
	})

	t.Run("malformed existing playlist with empty ID fails fast", func(t *testing.T) {
		bankDir := t.TempDir()
		writeStationBank(t, bankDir, seedStationsWithTracks(t))

		var createCalls atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/rest/getPlaylists.view":
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(map[string]any{
					"subsonic-response": map[string]any{
						"status": "ok",
						"playlists": map[string]any{
							"playlist": []subsonic.Playlist{
								{
									ID:    "",
									Name:  "[Moment] Upbeat: Espresso & Indie Drive",
									Owner: "admin",
								},
							},
						},
					},
				})
			case "/rest/createPlaylist.view":
				createCalls.Add(1)
				http.Error(w, "unexpected", http.StatusInternalServerError)
			default:
				http.Error(w, "unexpected", http.StatusNotFound)
			}
		}))
		defer srv.Close()

		client, err := subsonic.NewClient(srv.URL, "admin", "secret", srv.Client())
		if err != nil {
			t.Fatalf("NewClient failed: %v", err)
		}

		chicago := mustLoadLocation(t, "America/Chicago")
		_, err = dispatch.Run(context.Background(), dispatch.Params{
			SubsonicClient:  client,
			StationBankPath: bankDir,
			Location:        chicago,
			Now:             time.Date(2026, 11, 30, 8, 0, 0, 0, chicago),
		})
		if err == nil || !strings.Contains(err.Error(), "empty ID") {
			t.Fatalf("expected empty ID error, got %v", err)
		}
		if createCalls.Load() != 0 {
			t.Fatalf("expected 0 createPlaylist calls, got %d", createCalls.Load())
		}
	})

	t.Run("canceled context and nil Location/zero Now defaults", func(t *testing.T) {
		bankDir := t.TempDir()
		writeStationBank(t, bankDir, seedStationsWithTracks(t))

		fs := newFakeSubsonicServer(t)
		client, err := subsonic.NewClient(fs.srv.URL, "admin", "secret", fs.srv.Client())
		if err != nil {
			t.Fatalf("NewClient failed: %v", err)
		}

		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		_, err = dispatch.Run(ctx, dispatch.Params{
			SubsonicClient:  client,
			StationBankPath: bankDir,
		})
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled, got %v", err)
		}
		if got := fs.callCount(); got != 0 {
			t.Fatalf("expected 0 HTTP calls on canceled context, got %d", got)
		}

		res, err := dispatch.Run(context.Background(), dispatch.Params{
			SubsonicClient:  client,
			StationBankPath: bankDir,
		})
		if err != nil {
			t.Fatalf("dispatch.Run with defaults failed: %v", err)
		}
		if len(res.Playlists) == 0 {
			t.Fatal("expected at least one playlist synced with default Location/Now")
		}
		for _, pl := range res.Playlists {
			if !strings.HasPrefix(pl.Name, "[Moment] ") || pl.PlaylistID == "" || !pl.Created {
				t.Fatalf("unexpected synced playlist %+v", pl)
			}
		}
	})
}
