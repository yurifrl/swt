# AGENTS.md — swt

Project conventions for AI agents working on this repo.

## Stack
- Go ≥1.22, **CGO_ENABLED=0 always** (cross-compilation matters)
- SQLite via `modernc.org/sqlite` (pure Go)
- Keychain access via `security` CLI subprocess (no CGO)
- 1Password via `op` CLI subprocess
- Menubar (mac only): separate Swift app, talks to daemon over loopback HTTP

## Scope discipline (v0.1)
- list + download + menubar status. That's it.
- Holes left for transcribe/summarize/generate. Don't fill them in v0.1.
- Pull-only. NEVER modify Soundcore-side state.
- Files in output dir are transient. Don't treat them as authoritative.

## Session completion (mandatory)
1. File issues for remaining work
2. Run quality gates (go test, vet, staticcheck)
3. Update bd status
4. PUSH: `git pull --rebase && bd dolt push && git push`
5. Verify: `git status` shows up-to-date with origin
