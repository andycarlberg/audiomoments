# AudioMuse CLAP Text Search for Seed Station Fulfillment

* Status: accepted
* Date: 2026-11-30

## Context and Problem Statement

Story 1 requires fulfilling the 6 seed station prompt templates (`station.SeedStations()`) against a user's AudioMuse-AI indexed library to resolve native OpenSubsonic/Navidrome `item_id`s into `STATION_BANK_PATH`. Inspecting upstream `NeptuneHub/AudioMuse-AI` identified two real REST endpoints that return native media-server `item_id`s directly (`POST /api/clap/search` and `POST /chat/api/chatPlaylist`), along with default-enabled authentication (`AUTH_ENABLED=True`, M2M `Authorization: Bearer <API_TOKEN>`).

## Considered Options

* **Option 1: `POST /api/clap/search` (Chosen)** — Local CLAP text-to-audio cosine similarity search over AudioMuse-AI's in-memory IVF embedding index (`app_clap_search.py`), enabled by default (`CLAP_ENABLED=true`), with native per-artist diversity (`MAX_SONGS_PER_ARTIST`) and duplicate track filtering (`tasks/clap_text_search.py`).
* **Option 2: `POST /chat/api/chatPlaylist`** — MCP agentic planner (`app_chat.py`, mounted under `/chat`) combining SQL metadata filters (`instrumental`, genre, mood, voice, calibrated energy), CLAP `text_match`, artist diversity caps, and `order_playlist` transition ordering. Requires a configured LLM (`AI_MODEL_PROVIDER != NONE`; the default `NONE` returns HTTP `200 OK` with `"query_results": null`), incurs higher latency and compute/API cost, can starve to `null` when strict SQL filters match nothing, and redirects unauthenticated `/chat/api/*` requests to `/login` rather than emitting JSON `401`.
* **Option 3: Dual-Endpoint / Automatic Fallback** — Query `/chat/api/chatPlaylist` first and silently fall back to `/api/clap/search` when no LLM is configured or results are empty. Rejected for doubling the wire and fixture surface (YAGNI) and masking misconfigured LLM setups (Fail Fast).

## Decision Outcome

Chosen option: **Option 1: `POST /api/clap/search`**, for the following reasons:

1. **Zero-LLM Out-of-the-Box Compatibility**: Works on stock CLAP-indexed AudioMuse-AI installations without requiring local Ollama models or cloud LLM API credentials.
2. **Built-in Diversity & Low Starvation Risk**: Enforces `MAX_SONGS_PER_ARTIST` and duplicate filtering natively while reliably returning nearest acoustic neighbors across sparse-tag or specialized personal libraries.
3. **Fast, Deterministic Wire & Auth Contract**: Completes all 6 seed prompts quickly after text-encoder warmup, returns structured JSON error codes (`error_code` `1003`/`1005`/`3002`/`3003`), and pairs cleanly with optional `AUDIOMUSE_API_TOKEN` (`Authorization: Bearer`) and optional `AUDIOMUSE_URL` in `config.Load()` (required only by `audiomuse.NewClient` so dispatch-only runs do not depend on AudioMuse).

### Reversibility (Two-Way Door)

* All AudioMuse HTTP and JSON wire details remain encapsulated inside `internal/audiomuse`. Adding `POST /chat/api/chatPlaylist` later as an explicit opt-in or alternative fulfillment mode requires no changes to `internal/station` or the dispatcher.

### Consequences

* **Good:** Zero LLM dependency, zero token cost, deterministic fulfillment, low starvation risk on niche libraries, and clean JSON error/authentication semantics.
* **Good:** Keeps Story 1 narrow while preserving a clean path to opt-in LLM-planned fulfillment in a later story.
* **Bad:** Negative or structural prompt constraints (such as `"lyric-free"` in focus seed stations) act as soft acoustic matches rather than hard SQL `instrumental=true` filters, and tracks are ordered by CLAP similarity without `order_playlist` tempo/energy-arc smoothing.
