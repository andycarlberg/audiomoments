package audiomuse

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/andycarlberg/audiomoments/internal/station"
)

// FulfillSeedStations resolves library track IDs from AudioMuse-AI for all seed station templates,
// validates every resulting station in memory, and atomically writes them into bankDir.
// When trackLimit is 0, DefaultTrackLimit is used.
func FulfillSeedStations(ctx context.Context, client *Client, bankDir string, trackLimit int) ([]station.Station, error) {
	if client == nil {
		return nil, errors.New("fulfill seed stations: audiomuse client is required")
	}
	trimmedDir := strings.TrimSpace(bankDir)
	if trimmedDir == "" {
		return nil, errors.New("fulfill seed stations: station bank directory is required")
	}
	if trackLimit < 0 {
		return nil, fmt.Errorf("fulfill seed stations: trackLimit must be >= 0, got %d", trackLimit)
	}

	limit := trackLimit
	if limit == 0 {
		limit = DefaultTrackLimit
	}

	seeds := station.SeedStations()
	for _, tmpl := range seeds {
		if limit < tmpl.MinViableTracks {
			return nil, fmt.Errorf(
				"fulfill seed stations: trackLimit %d is below min_viable_tracks %d for station %q",
				limit, tmpl.MinViableTracks, tmpl.ID,
			)
		}
	}

	fulfilled := make([]station.Station, 0, len(seeds))
	for _, tmpl := range seeds {
		if err := ctx.Err(); err != nil {
			return nil, fmt.Errorf("fulfill seed stations: %w", err)
		}

		tracks, err := client.SearchByText(ctx, tmpl.Prompt, limit)
		if err != nil {
			return nil, fmt.Errorf("fulfill seed stations: search station %q: %w", tmpl.ID, err)
		}

		s := tmpl
		s.TrackIDs = deduplicateTrackIDs(tracks)
		if err := s.Validate(); err != nil {
			return nil, fmt.Errorf("fulfill seed stations: validate station %q: %w", tmpl.ID, err)
		}
		fulfilled = append(fulfilled, s)
	}

	for _, s := range fulfilled {
		if err := station.SaveFile(trimmedDir, s); err != nil {
			return nil, fmt.Errorf("fulfill seed stations: %w", err)
		}
	}

	return fulfilled, nil
}

func deduplicateTrackIDs(tracks []Track) []string {
	seen := make(map[string]struct{}, len(tracks))
	ids := make([]string, 0, len(tracks))
	for _, tr := range tracks {
		if _, exists := seen[tr.ItemID]; exists {
			continue
		}
		seen[tr.ItemID] = struct{}{}
		ids = append(ids, tr.ItemID)
	}
	return ids
}
