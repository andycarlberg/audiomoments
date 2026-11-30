package audiomuse

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/andycarlberg/audiomoments/internal/station"
)

// FulfillSeedStations resolves library track IDs from AudioMuse-AI for all seed station templates,
// validates every resulting station in memory, and atomically writes them into bankDir.
// When trackLimit is 0, DefaultTrackLimit is used.
// Callers must serialize concurrent invocations targeting the same bankDir.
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

	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("fulfill seed stations: %w", err)
	}

	if err := commitStations(ctx, trimmedDir, fulfilled); err != nil {
		return nil, fmt.Errorf("fulfill seed stations: %w", err)
	}

	return fulfilled, nil
}

type committedStation struct {
	dst           string
	existed       bool
	data          []byte
	perm          os.FileMode
	committedInfo os.FileInfo
}

func commitStations(ctx context.Context, bankDir string, stations []station.Station) error {
	if err := os.MkdirAll(bankDir, 0o750); err != nil {
		return fmt.Errorf("create station bank dir %q: %w", bankDir, err)
	}

	stageDir, err := os.MkdirTemp(bankDir, ".fulfill-*")
	if err != nil {
		return fmt.Errorf("create staging dir in %q: %w", bankDir, err)
	}
	defer func() {
		_ = os.RemoveAll(stageDir)
	}()

	for _, s := range stations {
		if err := station.SaveFile(stageDir, s); err != nil {
			return err
		}
	}

	if err := ctx.Err(); err != nil {
		return err
	}

	committed := make([]committedStation, 0, len(stations))
	for _, s := range stations {
		name := s.ID + ".json"
		src := filepath.Join(stageDir, name)
		dst := filepath.Join(bankDir, name)

		var entry committedStation
		entry.dst = dst
		info, statErr := os.Lstat(dst)
		switch {
		case statErr == nil && info.Mode().IsRegular():
			prevData, readErr := os.ReadFile(dst)
			if readErr != nil {
				return rollbackStations(bankDir, committed, fmt.Errorf("snapshot existing station %q: %w", dst, readErr))
			}
			entry.existed = true
			entry.data = prevData
			entry.perm = info.Mode().Perm()
		case statErr == nil:
			return rollbackStations(bankDir, committed, fmt.Errorf("existing station path %q is not a regular file", dst))
		case !errors.Is(statErr, os.ErrNotExist):
			return rollbackStations(bankDir, committed, fmt.Errorf("stat existing station %q: %w", dst, statErr))
		}

		srcInfo, srcErr := os.Lstat(src)
		if srcErr != nil {
			return rollbackStations(bankDir, committed, fmt.Errorf("stat staged station %q: %w", src, srcErr))
		}
		if err := os.Rename(src, dst); err != nil {
			return rollbackStations(bankDir, committed, fmt.Errorf("commit station %q: %w", dst, err))
		}
		entry.committedInfo = srcInfo
		committed = append(committed, entry)
	}

	return nil
}

func rollbackStations(bankDir string, committed []committedStation, commitErr error) error {
	var rollbackErrs []error
	for i := len(committed) - 1; i >= 0; i-- {
		entry := committed[i]
		curInfo, statErr := os.Lstat(entry.dst)
		if statErr != nil {
			if errors.Is(statErr, os.ErrNotExist) {
				continue
			}
			rollbackErrs = append(rollbackErrs, fmt.Errorf("stat %q during rollback: %w", entry.dst, statErr))
			continue
		}
		if !os.SameFile(entry.committedInfo, curInfo) {
			continue
		}
		if !entry.existed {
			if err := os.Remove(entry.dst); err != nil && !errors.Is(err, os.ErrNotExist) {
				rollbackErrs = append(rollbackErrs, fmt.Errorf("remove %q: %w", entry.dst, err))
			}
			continue
		}
		if err := writeFileAtomic(bankDir, entry.dst, entry.data, entry.perm); err != nil {
			rollbackErrs = append(rollbackErrs, fmt.Errorf("restore %q: %w", entry.dst, err))
		}
	}
	if len(rollbackErrs) > 0 {
		return fmt.Errorf("%w (rollback errors: %w)", commitErr, errors.Join(rollbackErrs...))
	}
	return commitErr
}

func writeFileAtomic(dir, dst string, data []byte, perm os.FileMode) error {
	tmpFile, err := os.CreateTemp(dir, ".rollback-*.tmp")
	if err != nil {
		return fmt.Errorf("create temp file in %q: %w", dir, err)
	}
	tmpPath := tmpFile.Name()
	cleanupTmp := true
	defer func() {
		if cleanupTmp {
			_ = os.Remove(tmpPath)
		}
	}()

	if _, err := tmpFile.Write(data); err != nil {
		_ = tmpFile.Close()
		return fmt.Errorf("write temp file %q: %w", tmpPath, err)
	}
	if err := tmpFile.Chmod(perm); err != nil {
		_ = tmpFile.Close()
		return fmt.Errorf("chmod temp file %q: %w", tmpPath, err)
	}
	if err := tmpFile.Close(); err != nil {
		return fmt.Errorf("close temp file %q: %w", tmpPath, err)
	}
	if err := os.Rename(tmpPath, dst); err != nil {
		return fmt.Errorf("replace %q: %w", dst, err)
	}
	cleanupTmp = false
	return nil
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
