# AGENTS.md — swt

Project conventions for AI agents working on this repo.

## Stack
- Go ≥1.22, **CGO_ENABLED=0 always** (cross-compilation matters)
- SQLite via `modernc.org/sqlite` (pure Go)
- Keychain access via `security` CLI subprocess (no CGO)
- 1Password via `op` CLI subprocess
- Menubar (mac only): separate Swift app, talks to daemon over loopback HTTP

## Beads
This repo uses beads for task tracking. Use `bd` for ALL task tracking,
not TodoWrite or markdown TODO lists. Run `bd prime` for full workflow.

```bash
bd ready              # what's actionable now
bd show <id>          # detail
bd update <id> --claim
bd close <id>
```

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

<!-- BEGIN BEADS INTEGRATION v:1 profile:minimal hash:7510c1e2 -->
## Beads Issue Tracker

This project uses **bd (beads)** for issue tracking. Run `bd prime` to see full workflow context and commands.

### Quick Reference

```bash
bd ready              # Find available work
bd show <id>          # View issue details
bd update <id> --claim  # Claim work
bd close <id>         # Complete work
```

### Rules

- Use `bd` for ALL task tracking — do NOT use TodoWrite, TaskCreate, or markdown TODO lists
- Run `bd prime` for detailed command reference and session close protocol
- Use `bd remember` for persistent knowledge — do NOT use MEMORY.md files

**Architecture in one line:** issues live in a local Dolt DB; sync uses `refs/dolt/data` on your git remote; `.beads/issues.jsonl` is a passive export. See https://github.com/gastownhall/beads/blob/main/docs/SYNC_CONCEPTS.md for details and anti-patterns.

## Session Completion

**When ending a work session**, you MUST complete ALL steps below. Work is NOT complete until `git push` succeeds.

**MANDATORY WORKFLOW:**

1. **File issues for remaining work** - Create issues for anything that needs follow-up
2. **Run quality gates** (if code changed) - Tests, linters, builds
3. **Update issue status** - Close finished work, update in-progress items
4. **PUSH TO REMOTE** - This is MANDATORY:
   ```bash
   git pull --rebase
   git push
   git status  # MUST show "up to date with origin"
   ```
5. **Clean up** - Clear stashes, prune remote branches
6. **Verify** - All changes committed AND pushed
7. **Hand off** - Provide context for next session

**CRITICAL RULES:**
- Work is NOT complete until `git push` succeeds
- NEVER stop before pushing - that leaves work stranded locally
- NEVER say "ready to push when you are" - YOU must push
- If push fails, resolve and retry until it succeeds
<!-- END BEADS INTEGRATION -->
