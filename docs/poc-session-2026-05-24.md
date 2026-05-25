# Soundcore POC — Session Findings (2026-05-24)

Session goal: build a single-file POC proving programmatic access (no
browser at runtime) to `ai.soundcore.com` for list / generate / export.

## What was proven

| # | Capability | Status | Evidence |
|---|------------|--------|----------|
| 1 | List recordings + states (audio / transcript / summary) | ✅ live | `node soundcore-poc.js list` returns 50 notes with state column |
| 2 | Trigger generation programmatically with modal params | ✅ live | `POST /app/audio/transcribe/create_transcribe_summary_task` returns `{code:0, msg:"success!", data:{task_id:"transcribe_<hex>"}}` |
| 3a | Export audio (decrypt) | ✅ verified end-to-end | 46s note → `46s.ogg` 438976 bytes, `Ogg data, Opus audio, 48 kHz stereo, 46.68s` (matches listed duration exactly) |
| 3b | Export transcript as txt + md | ✅ verified end-to-end | 31m32s note → 22 KB txt, 23 KB md, speaker-tagged, timestamps right |
| 3c | Export summary as md | ✅ verified end-to-end | Same note → 9.4 KB md including one-page summary section |

## Key new info captured (vs original recon doc)

### Generate endpoint — was unknown, now nailed down

```
POST https://anka-api-us.soundcore.com/app/audio/transcribe/create_transcribe_summary_task
{
  "note_id":                  "<id>",
  "audio_duration":           <seconds>,
  "record_time":              <unix_seconds>,            // = note.created_at
  "template_id":              "176104140013134",          // "Intelligent Identification" (Last used)
  "language":                 "pt-BR",
  "aes_key":                  null,
  "diarization":              true,                      // = "Identify Speakers"
  "key_prefixs":              [],
  "model_id":                 "",                        // "" = AI Model Auto
  "generate_one_page_summary": true,                     // = "One-page Summary"
  "glossary_domain_id":       "general"
}
```

Plus pre-flight quota check:

```
POST https://speaker.eufylife.com/payment/v1/userbenefits/check_quota
{ "feature": 1, "need_quota": <audio_duration_seconds> }
```

(Optional persistence, fired-and-forgotten by the modal — not required for
generate to work):

```
POST https://anka-api-us.soundcore.com/app/audio/setting/update_transcribe_setting
{ "setting_id":"<settings_id>", "speaker_detect":true, "filter_words":true,
  "language":"pt-BR", "template_id":"176104140013134", "model_id":"",
  "generate_one_page_summary":true }
```

### Special server states

- **`"NoSummaryRequired"`** — observed on the 37-second clip. The server
  decided the audio was too short to summarize and returned this literal
  string in `query_summary.data.content`. Clients should treat this as
  a sentinel "skip", not as content.

### Generation timing

Empirical, single account, `pt-BR`:

| Note duration | `task_id` returned | Summary appeared | Transcript appeared |
|---|---|---|---|
| 37 s    | <1 s | seconds (then `NoSummaryRequired`) | not within 10+ min observed |
| 46 s    | <1 s | not within 10+ min observed | not within 10+ min observed |
| 7m 10s  | <1 s | not within 10+ min observed | not within 10+ min observed |

Conclusion: the API is async and queued. The job dispatcher returns a
`task_id` instantly; actual work runs on a separate pipeline that can
take >>10 min even for short clips. Polling on `note/query_summary` and
`note/query_trans` content (not just the `is_*` flags) is the only
reliable readiness signal.

### Auth headers (live values, this session only)

```
uid:       c7a774bf47eb99ab95b0b45078afdb649a1003a6
token:     550d3f0c87e235343ce6833ad9c74a21452dac828a881cca   (also X-Auth-Token, Token)
gtoken:    e67da598819a1977ff483e7f4eb457da
Openudid:  b6dbc16a-47ce-4633-b702-d89072261888
```

These rotate on logout/re-login. Capture once from DevTools or via the
fetch hook used in this session.

## Files

- `~/Obsidian/.agents/tmp/soundcore-poc.js` — single-file Node CLI (zero deps).
- `~/Obsidian/.agents/tmp/46s.ogg` — proof-of-life decrypted audio (438976 B).
- `~/Obsidian/.agents/tmp/Discussão HWF, Bedrock e AWS.{trans.txt,trans.md,summary.md}` — proof-of-life txt/md exports.
- `~/Obsidian/Docs/Soundcore Share Exploration.md` — recon doc updated with §10 (generate endpoint).

## In-flight tasks left running on the account

Three transcribe+summary tasks dispatched, server-side queued, may complete later:

- `q6VdPv0itieu3eErUnpgK2sNXXn7JiOzZQt0A4veYFlY1qAa` (37s)  — task triggered via browser click
- `p94vOQhRR5re0HIaceZDmlR7dFe0tWg5uAGS1o4I4F7u85SI` (46s)  — task `transcribe_c565a2982ea1f77511467eb2c626b870`
- `mDVBlrQdlNb1UskPG64YHbE3pC8WTJ4x3Va6lto7ME9Psdgl` (7m10s) — task `transcribe_081dcbad951424a98af194122ecb0e90`

Re-run the txt/md export commands later to collect output if/when the
server finishes them.

## Next steps (not done)

- Capture the `setting/list_template` (or equivalent) endpoint to enumerate
  all `template_id`s shown in the modal carousel — currently only the
  "Intelligent Identification" id is known.
- Capture the response body of `create_transcribe_summary_task` past
  the `task_id` to see if there's a status endpoint (`task/query_status`?)
  that could replace the `note/query_*` polling.
- Verify the same generate flow works for a note with `language=""`
  (the recon doc noted language is empty until inferred — does the
  pipeline auto-detect when `language` is omitted from the request?).
