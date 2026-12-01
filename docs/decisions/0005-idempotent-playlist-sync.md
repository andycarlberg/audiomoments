# Exact-Name Playlist Matching and Single-Request Subsonic Track Replacement

* Status: accepted
* Date: 2026-11-30

## Context and Problem Statement

`audiomoments dispatch` synchronizes up to 3 active `[Moment] <Archetype>: <Title>` playlists into OpenSubsonic servers (Navidrome, Gonic, Airsonic) on repeated runs within a daypart and across daypart transitions. Two wire-level synchronization decisions govern correctness and idempotency:

1. **Playlist Matching Key**: How `dispatch` identifies an existing OpenSubsonic playlist from `getPlaylists.view` before updating it vs. creating a new one—matching by exact full name (`[Moment] <Archetype>: <Title>`) or matching by archetype slot prefix (`[Moment] <Archetype>: `) and renaming in place across dayparts.
2. **Track List Replacement Primitive**: How `dispatch` replaces the ordered track list of an existing playlist—calling `createPlaylist.view?playlistId=<id>&songId=...` or issuing delta edits via `updatePlaylist.view` (`songIndexToRemove` + `songIdToAdd`).

## Considered Options

### Playlist Matching

* **Option 1: Exact-Name + Case-Sensitive Owner Matching (Chosen)** — Index existing playlists where `Owner == ""` or `Owner == subsonicUser` by exact `[Moment] <Archetype>: <Title>`. Across serialized dispatches, same-daypart re-runs (and re-dispatches after re-seeding) update the matching playlist ID in place with zero duplicates; daypart transitions create or update only the newly selected station titles without renaming prior daypart playlists. Exact owner equality avoids colliding with distinct case-variant accounts (such as `"admin"` vs. `"Admin"` on Gonic).
* **Option 2: Archetype-Prefix Slot Reuse (`[Moment] <Archetype>: `)** — Maintain exactly 3 playlists in Navidrome by renaming each archetype slot in place when a new daypart selects a different station title. Rejected for Story 1 because renaming and overwriting an active playlist ID across daypart boundaries interrupts listeners mid-stream (conflicting with the planned `DRAINING`/`EXPIRED` `getNowPlaying` + `deletePlaylist` lifecycle) and behaves poorly on file-backed servers such as Gonic where `playlistId` encodes the on-disk `.m3u` filename.

### Track Replacement

* **Option 1: `createPlaylist.view?playlistId=<id>&songId=...` via `subsonic.Client.ReplacePlaylist` (Chosen)** — Uses the OpenSubsonic/Subsonic whole-playlist overwrite semantic supported across Navidrome, Gonic, and Airsonic to replace a playlist's ordered track list in a single non-replayable request without knowing prior `songCount`.
* **Option 2: `updatePlaylist.view` (`songIndexToRemove` + `songIdToAdd`)** — Rejected for full sync because combining positional removals and additions in a single request has server-dependent execution ordering, while splitting them into two requests briefly empties the playlist mid-sync and races if `songCount` is stale.

## Decision Outcome

Chosen options: **Exact-Name + Case-Sensitive Owner Matching** with **`createPlaylist.view?playlistId=<id>` single-request replacement** inside `internal/dispatch` and `internal/subsonic`:

1. **Strict Title-to-Track Integrity**: Because `[Moment] <Archetype>: <Title>` matches strictly by full name, a playlist's tracks always belong exclusively to that station title.
2. **Multi-User Safety on Shared Servers**: Filtering `getPlaylists` by exact `Owner` equality (or empty `Owner` on legacy servers) prevents `dispatch` from attempting to mutate another user's `public: true` playlist (including case-distinct usernames) and failing with Subsonic error `50`.
3. **Single-Request Track Sync**: `ReplacePlaylist` overwrites existing track lists in one request without client-side multi-request empty windows or index-shift hazards.

### Reversibility (Two-Way Door)

* Playlist matching and synchronization live exclusively inside `internal/dispatch`, and HTTP transport details stay inside `internal/subsonic`. Adding `getNowPlaying` stream protection and `deletePlaylist` reaping for prior daypart playlists in a follow-up story extends `internal/dispatch` and `internal/subsonic` additively without rewriting Story 1 playlist naming or replacement semantics.

### Consequences

* **Good:** Serialized same-daypart re-dispatches are strictly idempotent without duplicate playlists or client multi-request race windows.
* **Good:** Tracks under a playlist title never drift to a different station's tracks across daypart boundaries, preserving compatibility with future `DRAINING` playback protection.
* **Good:** Ignores read-only public playlists owned by other Subsonic users, including case-distinct usernames.
* **Bad:** OpenSubsonic `createPlaylist` has no conditional create-if-absent-by-name primitive, so overlapping concurrent `dispatch` processes targeting the same user can create duplicate initial playlists; callers/schedulers must serialize invocations (e.g., `systemd` `Type=oneshot` or `flock(1)`).
* **Bad:** Server-side errors during `createPlaylist?playlistId=` do not guarantee previous tracks remain intact on all backends (for example, file-backed servers such as Gonic truncate the `.m3u` playlist file before writing replacement entries).
* **Bad:** Until a follow-up story implements `DRAINING`/`EXPIRED` reaping via `getNowPlaying` and `deletePlaylist`, cycling through all dayparts leaves up to all 6 `[Moment]` seed playlists present in Navidrome (one per seeded station title, with zero duplicates).
