// Package cli implements the command-line subcommands for AudioMoments.
package cli

import (
	"context"
	"errors"
	"fmt"
	"io"

	"github.com/andycarlberg/audiomoments/internal/audiomuse"
	"github.com/andycarlberg/audiomoments/internal/config"
	"github.com/andycarlberg/audiomoments/internal/dispatch"
	"github.com/andycarlberg/audiomoments/internal/subsonic"
)

const rootUsage = `Usage: audiomoments <command>

Commands:
  seed       Fulfill seed station prompts via AudioMuse-AI into STATION_BANK_PATH
  dispatch   Evaluate active daypart and synchronize playlists to OpenSubsonic
  help       Show this help message
`

const seedUsage = `Usage: audiomoments seed

Fulfill the 6 built-in seed station prompts via AudioMuse-AI and save them into STATION_BANK_PATH.

Required environment:
  AUDIOMUSE_URL        Base URL of AudioMuse-AI

Optional environment:
  AUDIOMUSE_API_TOKEN  Bearer API token for AudioMuse-AI
  STATION_BANK_PATH    Target station directory (default: ./stations)
`

const dispatchUsage = `Usage: audiomoments dispatch

Evaluate the active moment in TIMEZONE, select up to 3 matching archetype stations,
and idempotently create or update playlists on the OpenSubsonic server.

Required environment:
  SUBSONIC_URL         Base URL of OpenSubsonic server
  SUBSONIC_USER        Subsonic username
  SUBSONIC_PASSWORD    Subsonic password

Optional environment:
  STATION_BANK_PATH    Station bank directory (default: ./stations)
  TIMEZONE             IANA timezone name (default: system local)
`

// Run executes the AudioMoments CLI subcommand specified by args.
func Run(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	if stdout == nil {
		stdout = io.Discard
	}
	if stderr == nil {
		stderr = io.Discard
	}

	if len(args) == 0 {
		if _, err := io.WriteString(stderr, rootUsage); err != nil {
			return err
		}
		return errors.New("command is required (expected \"seed\" or \"dispatch\")")
	}

	switch args[0] {
	case "help", "-h", "--help":
		_, err := io.WriteString(stdout, rootUsage)
		return err
	case "seed":
		if len(args) == 2 && (args[1] == "-h" || args[1] == "--help") {
			_, err := io.WriteString(stdout, seedUsage)
			return err
		}
		if len(args) > 1 {
			return fmt.Errorf("seed accepts no positional arguments or flags (unexpected %q)", args[1])
		}
		return runSeed(ctx, stdout)
	case "dispatch":
		if len(args) == 2 && (args[1] == "-h" || args[1] == "--help") {
			_, err := io.WriteString(stdout, dispatchUsage)
			return err
		}
		if len(args) > 1 {
			return fmt.Errorf("dispatch accepts no positional arguments or flags (unexpected %q)", args[1])
		}
		return runDispatch(ctx, stdout)
	default:
		if _, err := io.WriteString(stderr, rootUsage); err != nil {
			return err
		}
		return fmt.Errorf("unknown command %q (expected \"seed\" or \"dispatch\")", args[0])
	}
}

func runSeed(ctx context.Context, stdout io.Writer) error {
	cfg, err := config.LoadSeed()
	if err != nil {
		return fmt.Errorf("load seed config: %w", err)
	}

	client, err := audiomuse.NewClient(cfg.AudioMuseURL, cfg.AudioMuseAPIToken, nil)
	if err != nil {
		return fmt.Errorf("init audiomuse client: %w", err)
	}

	fulfilled, err := audiomuse.FulfillSeedStations(ctx, client, cfg.StationBankPath, audiomuse.DefaultTrackLimit)
	if err != nil {
		return err
	}

	if _, err := fmt.Fprintf(stdout, "Seeded %d stations into %s\n", len(fulfilled), cfg.StationBankPath); err != nil {
		return err
	}
	return nil
}

func runDispatch(ctx context.Context, stdout io.Writer) error {
	cfg, err := config.Load()
	if err != nil {
		return fmt.Errorf("load config: %w", err)
	}

	client, err := subsonic.NewClient(cfg.SubsonicURL, cfg.SubsonicUser, cfg.SubsonicPassword, nil)
	if err != nil {
		return fmt.Errorf("init subsonic client: %w", err)
	}

	res, err := dispatch.Run(ctx, dispatch.Params{
		SubsonicClient:  client,
		StationBankPath: cfg.StationBankPath,
		Location:        cfg.Location,
	})
	if err != nil {
		return err
	}

	if _, err := fmt.Fprintf(stdout, "Moment: %s/%s (%s)\n", res.Moment.DayType, res.Moment.Daypart, cfg.Timezone); err != nil {
		return err
	}
	for _, pl := range res.Playlists {
		action := "updated"
		if pl.Created {
			action = "created"
		}
		if pl.PlaylistID != "" {
			if _, err := fmt.Fprintf(stdout, "%s %s (%s, %d tracks)\n", action, pl.Name, pl.PlaylistID, pl.TrackCount); err != nil {
				return err
			}
			continue
		}
		if _, err := fmt.Fprintf(stdout, "%s %s (%d tracks)\n", action, pl.Name, pl.TrackCount); err != nil {
			return err
		}
	}
	return nil
}
