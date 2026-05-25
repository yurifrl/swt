# Soundcore Backup Tool — Draft Design

> A super-reliable, open-source, plug-and-play backup + sync tool for
> recordings on `ai.soundcore.com`. Go daemon, mac menubar, CLI everywhere
> else. Auto-sync, bulk ops, customizable export per-item and globally.

---

## 0. One-liner

> "Syncthing for your Soundcore recordings."
>
> A tiny background daemon that mirrors every recording, transcript, and
> summary from your Soundcore account into a folder on your machine,
> reliably, in formats you control.

---

## 1. Naming (pick one or override)

| Name        | Vibe                                | Domain check needed |
|-------------|-------------------------------------|---------------------|
| `corepull`  | descriptive, neutral, available-ish | likely ok           |
| `recpull`   | shorter, less brand-tied            | likely ok           |
| `auralog`   | poetic                              | check               |
| `notesync`  | generic, may collide                | likely taken        |
| `coreback`  | "Soundcore backup"                  | ok                  |

I'll use `corepull` as a placeholder throughout. Bikeshed later.

---

## 2. Surfaces

```
┌─────────────────────────────────────────────────────────────┐
│                         User                                │
└──┬──────────┬─────────────┬─────────────────────┬───────────┘
   │          │             │                     │
   ▼          ▼             ▼                     ▼
┌─────────┐ ┌─────┐ ┌─────────────────┐ ┌──────────────────┐
│ menubar │ │ CLI │ │ TUI dashboard   │ │ HTTP/JSON API    │
│ (mac)   │ │     │ │ (bubbletea)     │ │ (localhost:7766) │
└────┬────┘ └──┬──┘ └────────┬────────┘ └────────┬─────────┘
     └─────────┴─────────────┴───────────────────┘
                          │
                          ▼
                ┌──────────────────┐
                │   Daemon (corepulld) │
                └──────────────────┘
```

- **Menubar (mac only)** — status icon, recent items, quick actions.
- **CLI** — primary interface on linux/windows, also full-power on mac.
- **TUI** — `corepull tui`, an htop-like live view, optional. Cross-platform.
- **HTTP API** — localhost only, JSON, used by menubar/TUI/scripts.
- **Webhook out (optional)** — POST to user URL on events (`note.synced`, `note.generated`, `error`).

All optional except CLI + daemon.

---

## 3. Architecture

```
┌──────────────────────── corepulld (Go binary) ────────────────────────┐
│                                                                       │
│   ┌────────────────┐    ┌─────────────────┐    ┌──────────────────┐   │
│   │  Sync engine   │ ── │   Job queue    │ ── │   Workers (n)    │   │
│   │  (scheduler)   │    │  (SQLite)       │    │ • download       │   │
│   └────────────────┘    └─────────────────┘    │ • decrypt        │   │
│           │                     ▲              │ • generate        │   │
│           │                     │              │ • poll-generate  │   │
│           ▼                     │              │ • export          │   │
│   ┌────────────────┐    ┌─────────────────┐    └──────────────────┘   │
│   │  Provider API  │    │   State DB      │                           │
│   │  (interface)   │    │   SQLite + FTS5 │                           │
│   └────────┬───────┘    └─────────────────┘                           │
│            │                                                          │
│            ├── Soundcore (default, built-in)                          │
│            ├── Plaud  (future)                                        │
│            └── Limitless / Bee / VoiceMemos (future)                  │
│                                                                       │
└───────────────────────────────────────────────────────────────────────┘
                       │                          │
                       ▼                          ▼
               ┌────────────────┐         ┌──────────────────┐
               │  Output dir(s) │         │  OS keychain     │
               │  files + meta  │         │  (auth secrets)  │
               └────────────────┘         └──────────────────┘
```

Key idea: **provider is pluggable**. The Soundcore implementation is the
first one. `Provider` is an interface so you can plug Plaud, Limitless,
Bee, etc. later without touching the sync engine.

```go
type Provider interface {
    Name() string
    Auth(ctx, secrets) error
    List(ctx, since time.Time) ([]Note, error)
    Download(ctx, noteID) (io.ReadCloser, audioMeta, error)
    Transcript(ctx, noteID) ([]Segment, error)
    Summary(ctx, noteID) (Summary, error)
    Generate(ctx, noteID, params) (taskID, error)
    Watch(ctx) (<-chan Event, error)   // optional; falls back to polling
}
```

---

## 4. Data model (SQLite, WAL mode, single file)

```
notes            (note_id PK, provider, title, language, duration_ms,
                  size_bytes, audio_hash, audio_status,
                  is_trans, is_summary, created_at, updated_at,
                  last_seen_at, raw_json BLOB)

audio_files      (note_id PK, local_path, sha256, decrypted_at, size_bytes)

transcripts      (note_id, segment_idx, speaker, start_ms, end_ms,
                  content TEXT, PRIMARY KEY(note_id, segment_idx))

transcripts_fts  -- FTS5 over content for search

summaries        (note_id PK, content TEXT, one_page_html TEXT,
                  generated_at)

exports          (id PK, note_id, format, template, path, sha256,
                  exported_at)

jobs             (id PK, kind, payload JSON, attempts, max_attempts,
                  next_run_at, last_error, created_at)

per_note_config  (note_id PK, formats JSON, output_dir, template,
                  generate_params JSON)

config           (key TEXT PK, value TEXT)
auth             (provider PK, encrypted_blob BLOB, updated_at)
```

Stored under `~/.local/share/corepull/db.sqlite` (or platform equivalent).

---

## 5. Sync state machine (per note)

```
                    ┌─────────────┐
                    │  DISCOVERED │ ← list endpoint sees a new note_id
                    └──────┬──────┘
                           │
                ┌──────────┴──────────┐
                ▼                     ▼
       ┌──────────────────┐   ┌──────────────────┐
       │ AUDIO_PENDING    │   │ META_FETCHED     │
       └────────┬─────────┘   └────────┬─────────┘
                │                      │
                ▼                      │
       ┌──────────────────┐            │
       │ AUDIO_DOWNLOADED │ ←──────────┘
       │   (decrypted)    │
       └────────┬─────────┘
                │
        ┌───────┴───────┐
        │               │
        ▼               ▼
  ┌──────────┐   ┌──────────────────┐
  │ NO_GEN   │   │ GEN_REQUESTED    │ ← user opted-in, quota check passed
  │ (skip)   │   └────────┬─────────┘
  └────┬─────┘            │
       │                  ▼
       │         ┌──────────────────┐
       │         │ GEN_POLLING      │ ← server-side queue (slow!)
       │         └────────┬─────────┘
       │                  │
       │                  ▼
       │         ┌──────────────────┐
       │         │ GEN_DONE         │ (transcript+summary present)
       │         └────────┬─────────┘
       │                  │
       └────────┬─────────┘
                ▼
       ┌──────────────────┐
       │ EXPORTING        │
       └────────┬─────────┘
                │
                ▼
       ┌──────────────────┐
       │ EXPORTED         │  ← terminal; ETag/hash recorded
       └──────────────────┘

   any state ─error→ ┌──────────────┐ ─backoff→ retry source state
                     │ FAILED_RETRY │
                     └──────────────┘
```

States are persisted. Daemon crash mid-flight = pick up exactly where it left off.

---

## 6. Auth strategy (the hard part)

Soundcore has no OAuth / PAT. Three options, ranked:

| Option | UX                                     | Effort | Reliability | Risk          |
|--------|----------------------------------------|--------|-------------|---------------|
| A. Token paste | First run: paste 4 values from DevTools | low    | depends on rotation | medium |
| B. Headless login | First run: enter email/password, daemon performs login flow | high — needs ECDH/sign reverse-eng | high       | high (signing scheme may change) |
| C. Embedded webview | First run: tiny window opens login page, captures cookies | medium | high | medium (extra dep)    |

Captured `get_profile` headers showed `X-Encryption-Info: algo_ecdh`,
`X-Signature: ...`, `X-Key-Ident: ...`, `X-Request-Once`,
`X-Request-Ts` — login flow is signed with ECDH key exchange.
Reverse-engineering that for Option B is non-trivial.

**Recommendation:** ship A first (works for MVP), C as a v1 niceness,
B as a long-term goal once the signing scheme is understood.

Stored in OS keychain:
- macOS: Keychain via `keybase/go-keychain`
- Linux: libsecret via `zalando/go-keyring`
- Windows: DPAPI / Credential Manager via same library

Auto-detect 401, pause sync, surface a system notification + menubar
red dot. CLI shows actionable error: `corepull auth refresh`.

---

## 7. Configuration: global + per-item + CLI

Three layers, deep-merged in this order (later wins):

```
┌────────────────────────────────────────────┐
│  1. Built-in defaults (compiled in)         │
└──────────────────┬─────────────────────────┘
                   ▼
┌────────────────────────────────────────────┐
│  2. ~/.config/corepull/config.yaml          │
│     (global config)                         │
└──────────────────┬─────────────────────────┘
                   ▼
┌────────────────────────────────────────────┐
│  3. <output_dir>/.corepull.yaml             │
│     (folder-scoped overrides)               │
└──────────────────┬─────────────────────────┘
                   ▼
┌────────────────────────────────────────────┐
│  4. per_note_config table (SQLite)          │
│     (per-note overrides, set via UI/CLI)   │
└──────────────────┬─────────────────────────┘
                   ▼
┌────────────────────────────────────────────┐
│  5. CLI flags (one-shot overrides)          │
└────────────────────────────────────────────┘
```

### Sample global config

```yaml
# ~/.config/corepull/config.yaml
output_dir: ~/Soundcore
template:   "{date:2006-01-02}/{title}"     # path template, no extension
auto_sync:  true
sync_interval: 5m

audio:
  enabled: true
  format: ogg                # ogg | mp3 | wav (mp3/wav need ffmpeg)
  keep_encrypted: false      # also keep raw S3 blob

transcript:
  enabled: true
  formats: [md, txt, json]   # any subset
  speaker_labels: true
  timestamps: true

summary:
  enabled: true
  formats: [md, html]
  include_one_page: true

generate:
  auto: false                # CRITICAL: never burn quota by default
  language: pt-BR
  template_id: "176104140013134"
  diarization: true
  one_page_summary: true
  glossary: general

filters:
  min_duration: 30s          # skip clips shorter than this
  exclude_folders: [Recycled]

retry:
  max_attempts: 6
  backoff: exponential        # base 30s, cap 1h

webhook:
  url: ""                    # POST events here if set
```

### Per-note override (set via `corepull tag <note_id> ...` or UI)

```yaml
# stored in per_note_config table
note_id: pCQbP0Ju1rcEiik1rSwIOKcdr7mg4uYT4XMdXF14mSp25T5w
output_dir: ~/Obsidian/Trainings
template: "Trainings/{title}"
formats: [md]                # only md, no audio
generate_params:
  language: pt-BR
  template_id: "176104140013135"   # use Meeting Minutes for this one
```

### CLI override

```bash
corepull export <id> --format md,ogg --out ~/tmp/foo --template "{title}"
```

---

## 8. Output templating

Path templates use Go-style placeholders:

```
{date:2006-01-02}    note.created_at formatted
{year}, {month}, {day}
{title}               sanitized for filesystem (replace / \ : ? * etc)
{note_id}             stable opaque id
{language}            e.g. pt-BR
{duration:hms}        2h53m
{provider}            soundcore | plaud | ...
{ext}                 added automatically per format
```

Example:

```yaml
template: "{year}/{month}/{date:01-02} {title}"
# → ~/Soundcore/2026/05/05-23 Rapport e PNL Treinamento.ogg
# → ~/Soundcore/2026/05/05-23 Rapport e PNL Treinamento.trans.md
# → ~/Soundcore/2026/05/05-23 Rapport e PNL Treinamento.summary.md
```

Sidecar metadata (always written):

```
<base>.corepull.json    # {note_id, provider, hashes, exported_at, source_etag}
```

So a re-export can detect "nothing changed" and skip in O(stat).

---

## 9. Bulk actions

```bash
corepull list --filter "is_summary=false AND duration<10m"
corepull export --filter "language=pt-BR" --format md,ogg --to ~/Notes
corepull download --filter "duration>1h"
corepull generate --filter "is_summary=false AND duration<2h" --confirm
corepull retag <id1> <id2> --formats md
corepull purge --filter "is_recycled=true" --older-than 30d
corepull resync --filter "..." --force         # re-download even if hash matches
```

Filter DSL: simple `key op value` clauses joined with `AND`/`OR`. Maps
to SQL `WHERE` over `notes` table. Quoted values for strings.

`--confirm` required for actions that consume quota or delete.
`--dry-run` shows what would happen.

---

## 10. Reliability features

```
┌─────────────────────────────────────────────────────────────┐
│  Crash safety                                               │
│    • All state in SQLite (WAL, fsync on commit)             │
│    • All file writes: write to .tmp → fsync → atomic rename │
│    • Resume from any state on startup                       │
├─────────────────────────────────────────────────────────────┤
│  Network safety                                             │
│    • Exponential backoff with jitter, per-job              │
│    • Circuit breaker on 5xx storms                          │
│    • Resumable HTTP downloads (Range)                       │
│    • Hash-verify after decrypt (AES-GCM tag IS the verify)  │
├─────────────────────────────────────────────────────────────┤
│  Idempotency                                                │
│    • Notes keyed by note_id                                 │
│    • Exports keyed by (note_id, format, template)           │
│    • Re-running anything is a no-op if hashes match         │
├─────────────────────────────────────────────────────────────┤
│  Observability                                              │
│    • Structured JSON logs (file) + pretty stderr            │
│    • Prom metrics on /metrics                               │
│    • /healthz + /readyz                                     │
│    • Last-error surfaced in menubar + notifications         │
├─────────────────────────────────────────────────────────────┤
│  Quota / safety rails                                       │
│    • generate.auto=false by default                         │
│    • Per-day generate budget (config)                       │
│    • Confirm prompt on bulk-generate                        │
│    • Pre-flight quota check before every generate           │
└─────────────────────────────────────────────────────────────┘
```

---

## 11. Cross-platform packaging

| Platform | Distribution                                          | UI surfaces                         |
|----------|-------------------------------------------------------|-------------------------------------|
| macOS    | Homebrew tap + signed/notarized .pkg + brew cask app  | menubar + CLI + TUI                 |
| Linux    | apt/yum repos, AUR, static tarball                    | systemd unit + CLI + TUI            |
| Windows  | scoop / winget + .msi + service                       | tray icon + CLI + TUI               |

Build matrix produces 6 binaries (mac arm/intel, linux arm/x86, windows arm/x86).
Menubar code lives behind `// +build darwin` build tag — non-mac builds
don't include `systray` dep at all → tiny binaries (~12 MB target).

---

## 12. Plug-and-play install flow

```
$ brew install corepull
$ corepull init
  ┌──────────────────────────────────────────────────────────┐
  │ Welcome. corepull syncs your Soundcore recordings.       │
  │                                                          │
  │ Pick auth method:                                        │
  │   1) Paste tokens (advanced; from DevTools)              │
  │   2) Open login window (opens a browser briefly)         │
  └──────────────────────────────────────────────────────────┘

$ corepull init    # picks (2)
  → opens https://ai.soundcore.com in embedded webview
  → user logs in
  → daemon captures uid/token/gtoken/openudid
  → stores in keychain
  → "Default output: ~/Soundcore  ✓"
  → "Auto-sync every 5 min  ✓"
  → "Run on login  ✓"  (installs launchd plist)

$ corepull start
  ✓ daemon running (pid 12345)
  ✓ menubar visible
  ✓ first sync in progress: 0 / 47 notes
```

Any sub-step can be `--non-interactive`-ed for CI / Ansible / dotfiles.

---

## 13. Provider plugin architecture (future-proof)

Built-in: `soundcore`. Designed so adding `plaud` is ~500 lines + tests.

```go
// internal/provider/soundcore/provider.go
func init() {
    provider.Register("soundcore", New)
}
```

User's config picks one or many:

```yaml
providers:
  - name: soundcore
    output_dir: ~/Soundcore
  - name: plaud
    output_dir: ~/Plaud
  - name: voicememos
    output_dir: ~/VoiceMemos
    folder_filter: "Imported"
```

Single daemon, multiple providers, one DB. Search across all of them.

---

## 14. Search & query (bonus, low cost given SQLite is already there)

```bash
corepull search "rapport pnl"
# → returns note_id, timestamp, ±20 word snippet, link to local file

corepull search --speaker speaker3 --in pCQ... "amaleico"
corepull search --since 2026-01-01 --lang pt-BR "AWS"

# JSON for piping into other tools
corepull search "..." --json | jq ...
```

FTS5 over `transcripts.content`. Tokenizer: `unicode61 remove_diacritics 2`.

---

## 15. Privacy & ToS posture

- All decrypt happens locally; the AES key never leaves your machine.
- Tokens in OS keychain, never in plaintext on disk.
- No telemetry. No "cloud" backend for the tool itself.
- README ships with a clear ToS disclaimer: this is an unofficial
  client; Soundcore can change/break things at any time; use at own
  risk; respect their rate limits.
- `corepull rate-limit` is configurable; defaults are conservative.

---

## 16. Tech stack (proposed)

| Concern        | Pick                                    | Why                                  |
|----------------|-----------------------------------------|--------------------------------------|
| Daemon         | pure Go stdlib + a few small libs       | tiny, fast, single binary            |
| HTTP           | `net/http` + `retryablehttp`            | retries, backoff, well-tested        |
| DB             | `mattn/go-sqlite3` or `modernc.org/sqlite` (CGO-free!) | single binary on linux ARM trivial   |
| Keychain       | `99designs/keyring`                     | cross-platform secret storage        |
| Menubar (mac)  | `getlantern/systray`                    | mature, simple                       |
| TUI            | `charmbracelet/bubbletea` + `lipgloss`  | beautiful, easy                      |
| CLI            | `spf13/cobra` + `urfave/cli` (pick one) | standard                             |
| Config         | `knadh/koanf`                           | layered config, YAML+env+flags       |
| Logging        | `log/slog` (stdlib)                     | structured, modern                   |
| Webhook srv    | stdlib                                  | -                                    |
| HTTP API       | stdlib                                  | -                                    |
| Service install| `kardianos/service`                     | one API, all 3 OSes                  |
| Webview (auth) | `webview/webview_go`                    | tiny Cocoa/GTK/Edge wrapper          |

Single binary target: ≤ 15 MB on darwin/arm64.
RAM target: ≤ 50 MB idle.

---

## 17. Phased roadmap

### MVP (v0.1) — "it works for me"
- [ ] CLI only, no menubar
- [ ] Soundcore provider (list, download, decrypt, query_trans, query_summary)
- [ ] Token-paste auth (Option A)
- [ ] SQLite state, jobs, retry
- [ ] Manual `corepull sync` and `corepull export`
- [ ] Global config only
- [ ] Output templates with 4-5 placeholders
- [ ] OGG audio + md transcript + md summary

### v0.2 — "auto, reliable, plug-and-play"
- [ ] Daemon mode (`corepull start`)
- [ ] Auto-sync on interval
- [ ] Service install (launchd/systemd)
- [ ] Per-note overrides
- [ ] Bulk filters
- [ ] Webhook out

### v0.3 — "the menubar release"
- [ ] macOS menubar
- [ ] First-run init flow
- [ ] System notifications on errors
- [ ] Embedded webview auth (Option C)
- [ ] Homebrew tap

### v0.4 — "the search release"
- [ ] FTS5 search across transcripts
- [ ] TUI dashboard
- [ ] Generate + poll-generate workflow with quota guard

### v1.0 — "stable + extensible"
- [ ] Provider plugin docs
- [ ] Plaud provider as second proof
- [ ] Windows tray + service
- [ ] Linux AppIndicator (optional)
- [ ] Auto-update (sparkle / selfupdate)

### v2 — "the dream"
- [ ] Headless login (Option B) once signing scheme RE'd
- [ ] More providers: Limitless, Bee, VoiceMemos
- [ ] Obsidian plugin that talks to corepull HTTP API
- [ ] iOS Shortcut → corepull HTTP API
- [ ] Local LLM post-processing pipeline (whisper-cpp re-transcribe, llama.cpp re-summarize, store both side-by-side)

---

## 18. Open questions / spikes needed before code

| # | Question | How to find out |
|---|----------|-----------------|
| 1 | How often does Soundcore rotate uid/token? | Capture token at T0, T+1d, T+7d on same browser |
| 2 | Is there a rate limit on `note/list`? | Hit it 100x in 60s on a throwaway account |
| 3 | Can we omit `language` and have the server detect? | Try generate with `language: ""` |
| 4 | How long does generation actually take for 10m / 1h / 3h? | Run timed tests on existing recordings |
| 5 | What's in `setting/list_template`? | Capture a settings page load |
| 6 | Does Soundcore have a webhook / push channel? | Network tab on app refresh / WebSocket sniff |
| 7 | Does Recycled bin restore work via API? | Try `note/recover` or similar |
| 8 | Is the AES audio key per-note or per-account? | Decrypt 2 notes; compare keys |
| 9 | Are there shared/team accounts that change auth shape? | Out of scope unless user has one |

---

## 19. What I'd cut for an even faster MVP

If you want to ship in a weekend:

- Drop menubar (v0.3 problem)
- Drop multi-provider (just hardcode soundcore)
- Drop webhook
- Drop search/FTS
- Drop TUI
- Drop service install (let user run `nohup corepull start &`)
- Keep: list, download+decrypt, txt/md export, retry, SQLite state, token-paste auth, global YAML config, per-note override

That's `corepull` v0.1 — probably ~2000 LOC of Go. Everything else is
incremental on top of that core.

---

## 20. Decision points for the user

Before any code:

1. **Name?** corepull / recpull / something else?
2. **License?** MIT vs Apache-2.0 vs AGPL (AGPL if you want to deter SaaS clones).
3. **Repo location?** Personal GitHub? An org?
4. **Auth strategy for v0.1?** A (paste), C (webview), or both?
5. **Menubar in v0.1 or punt to v0.3?**
6. **Do you want generate exposed at all in v0.1?** (Quota = real money. Default off.)
7. **Sync mode default?** Pull-only (read), or also push (rename, retag, delete-on-soundcore)? Push is risky — recommend pull-only forever.
8. **Output format priorities?** OGG+MD only, or include WAV/MP3 (needs ffmpeg) from day 1?
9. **Do you want this in YOUR Obsidian vault as the default output?** Or a sibling folder?
10. **Distribution channel?** GitHub Releases only, or do we want brew/scoop tap from v0.1?

---

## 21. Risks I want flagged early

```
🔴 HIGH
  • Soundcore changes auth/signing scheme → tool breaks until updated
  • Soundcore deprecates the unofficial API entirely → tool dies
  • Account ban risk if rate limits violated → use conservative defaults

🟡 MEDIUM
  • Token rotation more aggressive than expected → user re-auth fatigue
  • Generate pipeline async + slow → users think tool is broken (UX msg matters)
  • Decryption key format changes → versioned schema in DB

🟢 LOW
  • SQLite corruption (mitigated by WAL + backup snapshot every N hrs)
  • Cross-platform menubar quirks (fall back to CLI gracefully)
```

---

## 22. The "one screen" mental model

```
   ai.soundcore.com (cloud)
            │
            │  (poll every 5m, list + per-note metadata)
            ▼
    ┌──────────────────┐
    │   corepulld      │  ← single Go binary
    │  (background)    │
    └────────┬─────────┘
             │
             │  AES-GCM decrypt + format + write
             ▼
    ┌──────────────────┐
    │   ~/Soundcore/   │  ← your filesystem, your formats, your folders
    │   2026/05/...    │
    │   2026/04/...    │
    └──────────────────┘
             │
             ▼
        you / Obsidian / scripts / grep / git
```

The whole point: **your recordings should live on your disk in formats
you can grep, ignoring whatever Soundcore decides to do with their
website.** Everything else is polish.
