---
title: Soundcore Work to Obsidian
date: 2026-12-26
description: Deliver a transcript as soon as Soundcore exposes a completed cloud upload.
tags: [swt, kubernetes, transcription, obsidian]
---

# Soundcore Work to Obsidian

The first run covers the last 24 hours. Then each new recording gets its own original-language Markdown transcript with recording details. The cloud keeps the original audio. The worker discards its copy. Leave Soundcore state untouched.

## Path to first text

1. Check the newest Soundcore uploads immediately on startup and every two seconds while healthy. Back off on rate limits. Scan older pages during catch-up.
2. Save eligible work by recording ID. Fetch audio through the authorized download endpoint as soon as the upload completes. Never forward session headers to the storage origin.
3. Use one selected model per recording. Parakeet TDT v3 and Cohere Transcribe 2 Nano support Portuguese and English. Keep transcription independent of delivery.
4. Save the transcript before its first delivery attempt. Publish a deterministic Markdown path through the internal Obsidian REST API. Keep user edits on retry. Remove the queued text after acknowledgement and keep the recording ID.

## Deployment and verification

Use a single long-running Kubernetes Deployment, the existing home support Helm chart, External Secrets, and a Longhorn volume for SQLite. Keep the worker private. Build for the home cluster's two CPU architectures. Follow the app repositories' GitOps release pattern.

Check pagination, initial cutoff, late uploads, missed polls, restarts, corrupt or expired downloads, provider limits, retry after Obsidian outages, and duplicate delivery. Measure from first sight of a completed upload to Obsidian acknowledgement. Soundcore upload and downstream Git sync take additional time outside the worker.

## Decisions

Use local Cohere Transcribe 2 Nano by default. Offer Parakeet and explicit OpenRouter routing. Keep all audio local on a local failure. Write one note under the Soundcore subfolder of the vault's raw transcription directory using São Paulo time. Limit the account password to the ephemeral browser login service. Use the existing Obsidian token from the home secret store.

The owner approved GitOps rollout and requested that preparation continue while the home cluster is unreachable. Preserve this Mac's network settings. Verify secret synchronization, pod health and the first real vault write once the cluster is reachable.
