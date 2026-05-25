# swt — Soundcore Work Tool

> One-way mirror of your Soundcore Work recordings to local disk.
> Pure-Go daemon (no CGO) + Swift menubar (mac) over loopback HTTP.

**Status:** v0.1 design phase. See `docs/` and `bd ready` for tasks.

## Quick links

- Architecture & decisions: `docs/design.md`
- Reverse-engineering recon: `docs/soundcore-recon.md`
- Working POC (JS): `poc/soundcore-poc.js`
- Issue tracker: `bd ready`, `bd show <id>`

## Scope (v0.1)

list + parallel download (audio only) + menubar status. Pull-only.
Files are transient — cloud is the source of truth, local DB is a cache.

Not in v0.1: generate, transcribe, summarize, multi-source, push.
