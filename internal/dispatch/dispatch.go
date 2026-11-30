// Package dispatch resolves active dayparts, selects archetype stations, and syncs OpenSubsonic playlists.
package dispatch

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/andycarlberg/audiomoments/internal/clock"
	"github.com/andycarlberg/audiomoments/internal/station"
	"github.com/andycarlberg/audiomoments/internal/subsonic"
)

// ArchetypeOrder returns the canonical slot ordering used when selecting stations for a daypart.
func ArchetypeOrder() []station.Archetype {
	return []station.Archetype{
		station.ArchetypeUpbeat,
		station.ArchetypeFocus,
		station.ArchetypeMellow,
	}
}

func archetypeDisplayLabel(a station.Archetype) (string, error) {
	switch a {
	case station.ArchetypeUpbeat:
		return "Upbeat", nil
	case station.ArchetypeFocus:
		return "Focus", nil
	case station.ArchetypeMellow:
		return "Mellow", nil
	default:
		return "", fmt.Errorf("invalid archetype %q", a)
	}
}

// FormatPlaylistName builds the Subsonic playlist name "[Moment] <Archetype>: <Title>" for s.
func FormatPlaylistName(s station.Station) (string, error) {
	label, err := archetypeDisplayLabel(s.Archetype)
	if err != nil {
		return "", fmt.Errorf("format playlist name: %w", err)
	}
	if !utf8.ValidString(s.Title) || strings.TrimSpace(s.Title) == "" {
		return "", errors.New("format playlist name: station title must be non-empty valid UTF-8")
	}
	return fmt.Sprintf("[Moment] %s: %s", label, strings.TrimSpace(s.Title)), nil
}

// SelectStations selects up to 3 validated stations matching daypart in canonical archetype order.
// Candidates are sorted by station ID ascending so selection is deterministic regardless of slice order.
func SelectStations(stations []station.Station, daypart clock.Daypart) ([]station.Station, error) {
	if !clock.IsValidDaypart(daypart) {
		return nil, fmt.Errorf("select stations: invalid daypart %q", daypart)
	}

	candidates := make([]station.Station, len(stations))
	copy(candidates, stations)
	for _, s := range candidates {
		if err := s.Validate(); err != nil {
			return nil, fmt.Errorf("select stations: %w", err)
		}
	}

	slices.SortFunc(candidates, func(a, b station.Station) int {
		return cmp.Compare(a.ID, b.ID)
	})

	selected := make([]station.Station, 0, len(ArchetypeOrder()))
	for _, archetype := range ArchetypeOrder() {
		for _, s := range candidates {
			if s.Archetype == archetype && slices.Contains(s.Dayparts, daypart) {
				selected = append(selected, s)
				break
			}
		}
	}
	return selected, nil
}

// Params configures a single contextual playlist dispatch execution.
type Params struct {
	SubsonicClient  *subsonic.Client
	StationBankPath string
	Location        *time.Location
	Now             time.Time
}

// SyncedPlaylist describes a playlist created or updated in OpenSubsonic during dispatch.
type SyncedPlaylist struct {
	StationID  string
	Archetype  station.Archetype
	Name       string
	PlaylistID string
	TrackCount int
	Created    bool
}

// Result reports the evaluated temporal moment and the playlists synchronized during dispatch.
type Result struct {
	Moment    clock.Moment
	Playlists []SyncedPlaylist
}

// Run evaluates the active moment, selects matching archetype stations from disk,
// and idempotently creates or updates matching playlists in OpenSubsonic.
// Callers must serialize concurrent invocations targeting the same OpenSubsonic user.
func Run(ctx context.Context, params Params) (*Result, error) {
	if params.SubsonicClient == nil {
		return nil, errors.New("dispatch: subsonic client is required")
	}
	bankDir := strings.TrimSpace(params.StationBankPath)
	if bankDir == "" {
		return nil, errors.New("dispatch: station bank path is required")
	}
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("dispatch: %w", err)
	}

	loc := params.Location
	if loc == nil {
		loc = time.Local
	}
	now := params.Now
	if now.IsZero() {
		now = time.Now()
	}

	moment := clock.Evaluate(now.In(loc))

	bank, err := station.LoadBank(bankDir)
	if err != nil {
		return nil, fmt.Errorf("dispatch: %w", err)
	}

	selected, err := SelectStations(bank, moment.Daypart)
	if err != nil {
		return nil, fmt.Errorf("dispatch: %w", err)
	}
	if len(selected) == 0 {
		return nil, fmt.Errorf("dispatch: no stations in %q match daypart %q", bankDir, moment.Daypart)
	}

	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("dispatch: %w", err)
	}

	existingPlaylists, err := params.SubsonicClient.GetPlaylists(ctx)
	if err != nil {
		return nil, fmt.Errorf("dispatch: list existing playlists: %w", err)
	}

	ownedByName := indexOwnedPlaylists(existingPlaylists, params.SubsonicClient.User())

	synced := make([]SyncedPlaylist, 0, len(selected))
	for _, st := range selected {
		sp, err := syncStationPlaylist(ctx, params.SubsonicClient, ownedByName, st)
		if err != nil {
			return nil, fmt.Errorf("dispatch: %w", err)
		}
		synced = append(synced, sp)
	}

	return &Result{
		Moment:    moment,
		Playlists: synced,
	}, nil
}

func indexOwnedPlaylists(playlists []subsonic.Playlist, user string) map[string]subsonic.Playlist {
	owned := make(map[string]subsonic.Playlist, len(playlists))
	for _, pl := range playlists {
		if pl.Owner != "" && pl.Owner != user {
			continue
		}
		if _, exists := owned[pl.Name]; exists {
			continue
		}
		owned[pl.Name] = pl
	}
	return owned
}

func syncStationPlaylist(
	ctx context.Context,
	client *subsonic.Client,
	ownedByName map[string]subsonic.Playlist,
	st station.Station,
) (SyncedPlaylist, error) {
	name, err := FormatPlaylistName(st)
	if err != nil {
		return SyncedPlaylist{}, err
	}

	if existing, found := ownedByName[name]; found {
		if strings.TrimSpace(existing.ID) == "" {
			return SyncedPlaylist{}, fmt.Errorf("existing playlist %q has empty ID", name)
		}
		updated, err := client.ReplacePlaylist(ctx, existing.ID, st.TrackIDs)
		if err != nil {
			return SyncedPlaylist{}, fmt.Errorf("replace playlist %q (%s): %w", name, existing.ID, err)
		}
		playlistID := existing.ID
		if updated != nil && strings.TrimSpace(updated.ID) != "" {
			playlistID = updated.ID
		}
		return SyncedPlaylist{
			StationID:  st.ID,
			Archetype:  st.Archetype,
			Name:       name,
			PlaylistID: playlistID,
			TrackCount: len(st.TrackIDs),
			Created:    false,
		}, nil
	}

	created, err := client.CreatePlaylist(ctx, name, st.TrackIDs)
	if err != nil {
		return SyncedPlaylist{}, fmt.Errorf("create playlist %q: %w", name, err)
	}
	playlistID := ""
	if created != nil {
		playlistID = created.ID
	}
	return SyncedPlaylist{
		StationID:  st.ID,
		Archetype:  st.Archetype,
		Name:       name,
		PlaylistID: playlistID,
		TrackCount: len(st.TrackIDs),
		Created:    true,
	}, nil
}
