# Soundcore Online Hub — Share / Export reverse engineering

URL explored: `https://ai.soundcore.com/file/<note_id>`
Date: 2026-05-23
Scope: catalogue every API call behind the file-detail UI, the share-link
dropdown, the share modal and the export-audio flow, and document the exact
shape of the body that hits `POST /v1/sharelink/get_link` so a `fetch`
command can reproduce it.

---

## 1. UI map

Top-right of file-detail view has two icon buttons:

| # | Class | Behavior |
|---|-------|----------|
| 1 | `button.icon-btn.ant-dropdown-trigger` | Opens the **share/export menu** (Ant Design dropdown) |
| 2 | `button.icon-btn` | Unrelated (likely "open in app") |

The dropdown menu (`.ant-dropdown-menu-item`) always contains the same six
items, in this order:

1. `Share Link`
2. `Copy Transcription`
3. `Copy Summary`
4. `Export Audio`
5. `Export Transcription`
6. `Export Summary`

Items 2,3,5,6 are disabled (`ant-dropdown-menu-item-disabled`) when the note
has no transcription or summary yet. Items 1 and 4 are always enabled
because every note has audio.

Clicking **Share Link** opens a modal:

- Title: "Share Link"
- Section "Share Content" with three checkboxes:
  - `Recording`
  - `Transcription`
  - `Summary`
- Footer text: "The shared link is valid for 7 days. Anyone with the link
  can access it before it expires."
- Button: `Copy Link`

Each checkbox is independently disabled when its source is missing on the
note. On a fresh ungenerated note all three are disabled and the button
produces nothing useful. On a generated note, Transcription and Summary are
typically enabled; Recording is disabled in the sample tested (likely tied
to whether the audio was uploaded as a "sharable" recording — needs further
testing on a recording-only note).

Clicking **Export Audio** opens a smaller modal:

- Title: "Export Audio"
- "Audio format" with one radio: `OGG` (only option observed)
- Button: `Export`

Clicking Export starts a streaming download of the OGG file directly from
S3 via a presigned URL (no extra API call beyond the one already done at
page load — see §3).

---

## 2. Auth surface

All `anka-api-us.soundcore.com` and `speaker.eufylife.com` requests carry
the same header bundle. Captured live (PII-trimmed) example:

```
Content-Type: application/json
uid:                 <user_id, hex 40>
token:               <session_token, hex 48>
X-Auth-Token:        <same as token>
Anker-X-User-Id:     <same as uid>
X-Aiot-Auth:         soundcore
App-name:            soundcore_app
Model-type:          WEB
Language:            <empty in observed traffic>
Openudid:            <random uuid generated client-side, persisted>
gtoken:              <hex 32>
```

Plus optional Sentry trace headers (`sentry-trace`, `baggage`) that are not
required.

`uid`, `token`, `gtoken`, `Openudid` are produced by the soundcore login
flow (`POST aiot-api-pr.eufylife.com/passport/get_profile` is called on
every page load and refreshes part of this material). To script anything
non-trivially you need a real login session; copy these four values from
your browser's DevTools after logging in to `https://ai.soundcore.com`.

---

## 3. Endpoints used by the file-detail page

Base host: `https://anka-api-us.soundcore.com`

All calls below are `POST` with `application/json` body and the auth
headers from §2.

### 3.1 List notes

```
POST /app/audio/note/list
{ "page": 1, "page_size": 50, "sort_by": "updated_at", "order": "desc", "is_recycled": false }
```

Returns `{ code, msg, data: { items: [...], total }, trace_id }`. Each
`item` has the canonical note shape used everywhere else. Most useful
fields:

| Field | Meaning |
|-------|---------|
| `note_id` | Stable opaque ID. The URL slug `/file/<note_id>` is exactly this. |
| `app_note_id` | Numeric ID also embedded in `audio_full_name` (e.g. `1779538549.ogg`). |
| `note_title` | Title — defaults to `YYYY-MM-DD HH:MM:SS` until summarized. |
| `note_tag[]` | Array of tag strings (only set after summarization). |
| `audio_full_name` | `<app_note_id>.ogg` — used as `file_name` in share payload. |
| `audio_duration` | **Milliseconds.** Divide by 1000 for `audio_duration` in share payload (seconds). |
| `audio_size` | Bytes. |
| `created_at`, `updated_at` | Unix seconds. `created_at` is used as `timestamp` in share payload. |
| `is_summary`, `is_trans` | Booleans. Drive the share-modal checkbox enabled state. |
| `audio_status` | `completed` once audio upload is done. |
| `language` | e.g. `pt-BR`, empty until inferred. |

### 3.2 Note metadata

```
POST /app/audio/note/query
{ "note_id": "<id>" }
```

Same shape as a single `list` item.

### 3.3 Summary + one-page HTML

```
POST /app/audio/note/query_summary
{ "note_id": "<id>" }
```

Response data:
- `content`: markdown summary (multi-section).
- `html_report`: alternative HTML report (observed empty/not-rendered in this UI).
- `one_page_summary`: full standalone HTML document (`<html>...</html>`)
  rendered as a "one-page card view".

For an ungenerated note all three strings are empty.

### 3.4 Transcript

```
POST /app/audio/note/query_trans
{ "note_id": "<id>" }
```

Response: `data.segments[]` where each segment is:

```json
{ "speaker": "speaker3", "start_time": 22520, "end_time": 29400, "content": "..." }
```

`start_time` / `end_time` are **milliseconds** from the start of the audio.
For an ungenerated note `segments` is `[]`.

### 3.5 HLS playback URL (audio player)

```
POST /app/audio/playbackurl
{ "note_id": "<id>" }
```

Response: `data.m3u8_url` (cloudfront, JWT-signed, ~60 s expiry),
`data.token`, `data.expires_at`, `data.expires_in`. The page's video.js
player consumes this directly. Nothing share-relevant.

### 3.6 Direct audio download

```
POST /app/audio/note/download_audio
{ "note_id": "<id>" }
```

Response: `data.download_url` — an S3 presigned URL valid for ~7 days
(`X-Amz-Expires=604800`) pointing at
`edge-aiot-ohi-prod.s3.dualstack.us-east-2.amazonaws.com/soundcore_app/edge/insight_audio/default/<uid>/upload_<hash>.ogg`.
Plus `data.audio_key` (re-stated from the note metadata). Same call drives
the Export Audio button — the modal just `<a download>`s this URL.

### 3.7 User benefits / quota (sidebar)

```
POST https://speaker.eufylife.com/payment/v1/userbenefits/info
```

Not relevant to share flow.

### 3.8 Folder list

```
POST /app/audio/folder/list
```

Sidebar only.

---

## 4. The share endpoint — `get_link`

This is the actual target of the "Copy Link" button.

```
POST https://speaker.eufylife.com/v1/sharelink/get_link
```

Same auth headers as §2 (host changes from `anka-api-us.soundcore.com` to
`speaker.eufylife.com`).

### Request body shape

```json
{
  "title": "<note_title>",
  "timestamp": <created_at_unix_seconds>,
  "file_name": "<audio_full_name>",        // e.g. "1779538549.ogg"
  "transcript": "<formatted markdown>",     // see §4.1
  "summary": "<query_summary.data.content>",
  "audio_duration": <seconds, integer>,    // = round(audio_duration_ms / 1000)
  "one_page_summary": "<query_summary.data.one_page_summary>"
}
```

All seven keys are present in the payload regardless of which checkboxes
were ticked in the modal. The server (or the consumer of the share link)
appears to use the `summary`, `transcript`, and audio metadata to decide
what to render. Whether unticking a checkbox actually clears the field
client-side or just hides it on the share page wasn't testable without a
ticked-Recording note; assume the client passes everything for now.

Observed body length on a 2h53m recording with full transcript+summary:
~148 KB.

### Response

```json
{
  "res_code": 1,
  "message": "SUCCESS",
  "data": { "link": "https://speaker.eufylife.com/knowledge/sharelink/<8-char-slug>" }
}
```

The slug is alnum, ~8 chars, opaque. Calling `get_link` twice generates a
new slug each time (the share is generated, not idempotent).

### 4.1 How `transcript` is built

The frontend takes the segments array from `query_trans` and concatenates:

```
### <speaker> <HH:MM:SS>
<content>

```

Notes:
- The timestamp uses the **start_time** of each segment, formatted as
  `HH:MM:SS` (zero-padded; hours can stay `00`).
- Speaker label is the raw `speaker1..N` string from the API.
- Two `\n\n` between blocks; one `\n` between the header line and content.
- No leading whitespace, no trailing trailing newline beyond the last
  segment's blank line.

### 4.2 How `summary` is built

Verbatim copy of `query_summary.data.content`. Markdown, with `##` headings.

### 4.3 How `one_page_summary` is built

Verbatim copy of `query_summary.data.one_page_summary`. A full standalone
HTML5 document with inline CSS — meant to be rendered inside an iframe on
the share page.

### 4.4 How `audio_duration` is built

`Math.round(item.audio_duration / 1000)`. The note metadata stores
duration in **ms**; the share payload expects **seconds**.

---

## 5. Reproducing the share link with a single fetch

Conceptual pipeline (do NOT execute here — this is a write-up):

1. `POST /app/audio/note/query` with `{note_id}` → grab `note_title`,
   `audio_full_name`, `audio_duration`, `created_at`.
2. `POST /app/audio/note/query_trans` with `{note_id}` → fold
   `data.segments` into the `### speakerN HH:MM:SS\n<content>\n\n` shape.
3. `POST /app/audio/note/query_summary` with `{note_id}` → take
   `data.content` (markdown) and `data.one_page_summary` (HTML) verbatim.
4. `POST https://speaker.eufylife.com/v1/sharelink/get_link` with body:
   ```json
   {
     "title":            <step1.note_title>,
     "timestamp":        <step1.created_at>,
     "file_name":        <step1.audio_full_name>,
     "transcript":       <step2 folded markdown>,
     "summary":          <step3.content>,
     "audio_duration":   round(step1.audio_duration / 1000),
     "one_page_summary": <step3.one_page_summary>
   }
   ```
5. Read `data.link` from the response. Done.

All four POSTs use the same auth header bundle from §2. Steps 1–3 are
independent and can be `Promise.all`-fired.

If you only want the audio file (no share), step 1 isn't even required —
hit `POST /app/audio/note/download_audio` with `{note_id}` and follow
`data.download_url`. The note_id is exactly the path segment after
`/file/` in the soundcore URL.

---

## 6. Generated vs ungenerated note — observed differences

Tested:
- Generated: `pCQbP0Ju1rcEiik1rSwIOKcdr7mg4uYT4XMdXF14mSp25T5w`
  ("Rapport e PNL Treinamento", `is_summary:true, is_trans:true`)
- Ungenerated: `LjGbg0HoJgRTDsrhX765wVTm43pm3CBEkGR6H9nKLCB3bMgS`
  (`2026-05-20 22:13:08`, `is_summary:false, is_trans:false`)

| Endpoint | Generated | Ungenerated |
|----------|-----------|-------------|
| `note/query` | populated | populated, `is_summary/is_trans = false`, `language=""` |
| `query_summary` | `content`, `one_page_summary`, `html_report` filled | all three return `""` |
| `query_trans` | `segments[]` populated | `segments: []` |
| `playbackurl` | works | works |
| `download_audio` | works | works |
| `note/list` | both notes appear identically — flagged via `is_summary`/`is_trans` |

UI consequences on the ungenerated note:
- Page shows a big `Generate` button instead of summary/transcription tabs.
- Dropdown items "Copy Transcription", "Copy Summary", "Export
  Transcription", "Export Summary" are visually disabled.
- Share Link modal opens but every checkbox is disabled.
- Export Audio still works fully.

---

## 7. Export Transcription / Export Summary / Export Audio — confirmed flows

All three Export menu items open a small modal with a format picker, then
run their work entirely on the client. Tested formats and HTTP behavior:

### Export Transcription

Format picker: TXT, Word, PDF, Markdown. Default TXT.

- **TXT** and **Markdown** (the formats that matter): zero HTTP requests.
  The bundle reads the already-loaded `transcriptionSegments` (from
  `query_trans`) and the `noteData` (from `query`), serializes locally,
  wraps in a `Blob`, calls `URL.createObjectURL` and triggers a `<a
  download>`. The browser then renders the blob URL
  (`blob:https://ai.soundcore.com/<uuid>`).
- **Word / PDF**: not exercised — user said only TXT and Markdown matter.

Observed TXT layout:

```
<title>
<YYYY-MM-DD HH:MM:SS local timestamp>

speakerN: [HH:MM:SS - HH:MM:SS]
<content>

speakerN: [HH:MM:SS - HH:MM:SS]
<content>
...
```

Observed Markdown layout:

```
# <title>
<YYYY-MM-DD HH:MM:SS local timestamp>

---

### speakerN: [HH:MM:SS - HH:MM:SS]
<content>

### speakerN: [HH:MM:SS - HH:MM:SS]
<content>
...
```

Note that the **share-link** format uses yet a third shape:
`### speakerN HH:MM:SS\n<content>` (no brackets, only start time).

Segment time format: zero-padded `HH:MM:SS`, derived from `start_time` and
`end_time` in milliseconds.

### Export Summary

Format picker: TXT, Word, PDF, Markdown. Default TXT. Zero HTTP requests
for TXT/Markdown.

- **TXT**: header (title + datetime), then a flattened plain-text version
  of the markdown summary (headings stripped, paragraphs preserved).
  Source: `query_summary.data.content`.
- **Markdown**: title prepended as `# <title>`, then a `---` divider, then
  `query_summary.data.content` verbatim plus the `one_page_summary` HTML
  rendered to a Markdown image data-URL (huge base64 blob — observed
  artifact in the export screenshot).

### Export Audio

Format picker: OGG only.

Clicking Export triggers exactly **two** HTTP calls:

1. `POST https://anka-api-us.soundcore.com/app/audio/note/download_audio`
   with `{ "note_id": "<id>" }` and the standard auth headers.
   Response body: `{ data: { download_url, audio_key } }`. The URL is an
   S3 presigned GET (`X-Amz-Expires=604800`, 7 days) pointing at
   `edge-aiot-ohi-prod.s3.dualstack.us-east-2.amazonaws.com/soundcore_app/edge/insight_audio/default/<uid>/upload_<hash>.ogg`.
   (In this run the call was already cached from page load and not
   re-fired.)

2. `GET <download_url>` via XHR. Observed response:
   `200 OK`, `Content-Type: application/octet-stream`,
   `Content-Length: 97690088` (matches the note's `audio_size`). No
   custom headers required — all auth lives in the presigned query
   string. The page navigates to `blob:https://ai.soundcore.com/<uuid>`
   when the download completes.

### Audio is encrypted at rest in S3 — AES-256-GCM (verified)

The S3 download is not a playable OGG. The `audio_key` returned alongside
`download_url` is a 32-byte AES-256 key (hex). The encryption scheme,
found in the bundle's `validateEncryptedFormat` helper:

```
[ 12-byte IV ][ ciphertext ][ 16-byte GCM auth tag ]
```

Total envelope overhead: **28 bytes** (matches the observed delta between
raw S3 size 97,690,088 and exported blob size 97,690,060). The bundle
uses `crypto.subtle` with `AES-GCM`/256.

Verified end-to-end: hooking `URL.createObjectURL` during the Export
Audio click yielded a `Blob{type:audio/ogg, size:97690060}` whose first
bytes were `4f 67 67 53` (`OggS`) followed by an `OpusHead` page — i.e.
the page does decrypt the file fully in-browser before saving.

Independent decryption with Node's `crypto`:

```js
const data = fs.readFileSync('note.raw.ogg');           // raw S3 bytes
const key  = Buffer.from(audio_key, 'hex');             // 32 bytes
const iv   = data.slice(0, 12);
const tag  = data.slice(data.length - 16);
const ct   = data.slice(12, data.length - 16);
const d = crypto.createDecipheriv('aes-256-gcm', key, iv);
d.setAuthTag(tag);
const pt = Buffer.concat([d.update(ct), d.final()]);
fs.writeFileSync('note.ogg', pt);
```

Resulting file: valid OGG/Opus, 48 kHz stereo, duration matches
`audio_duration / 1000` exactly. Played successfully with `afplay`.

The related `decryptUrl` helper in the bundle is a separate path: it
rewrites QA-bucket URLs (`edge-aiot-ore-qa...`) to an S3 Object Lambda
(`decrypt-ap-account-id.s3-object-lambda...?aes_key=<base64(audio_key)>`)
that decrypts server-side. Prod URLs are returned untouched, so prod
clients are required to do the AES-GCM dance themselves.

### Reproducing audio download + decrypt with fetch

```
# 1. Get the presigned URL + key
curl -sS -X POST 'https://anka-api-us.soundcore.com/app/audio/note/download_audio' \
  -H 'Content-Type: application/json' \
  -H 'uid: <UID>' -H 'token: <TOKEN>' \
  -H 'X-Auth-Token: <TOKEN>' -H 'Anker-X-User-Id: <UID>' \
  -H 'X-Aiot-Auth: soundcore' -H 'App-name: soundcore_app' \
  -H 'Model-type: WEB' -H 'Openudid: <UDID>' -H 'gtoken: <GTOKEN>' \
  --data '{"note_id":"<note_id>"}'
# response: { data: { download_url, audio_key } }

# 2. Pull encrypted blob from S3 (no auth headers, presigned URL)
curl -L -o note.raw.ogg '<download_url>'

# 3. Decrypt with AES-256-GCM (12-byte IV prefix, 16-byte tag suffix)
node -e '
  const fs=require("fs"),c=require("crypto");
  const d=fs.readFileSync("note.raw.ogg");
  const k=Buffer.from("<audio_key_hex>","hex");
  const dec=c.createDecipheriv("aes-256-gcm",k,d.slice(0,12));
  dec.setAuthTag(d.slice(-16));
  fs.writeFileSync("note.ogg",Buffer.concat([dec.update(d.slice(12,-16)),dec.final()]));'

# 4. Play it
afplay note.ogg     # macOS
ffplay note.ogg     # cross-platform
```

---

## 8. Things not exhaustively tested

- The "Generate" button — **CAPTURED 2026-05-24**. See §10.

- The Recording checkbox enabled state — when does the API consider audio
  "shareable" as a recording vs not? Sample of one is not enough.
- The `Export Transcription` / `Export Summary` items (greyed in this
  account's content) — they probably re-use the same `query_*` endpoints
  client-side and serialize to file without touching the server.
- The format selector under Export Audio only offered OGG. It may offer
  MP3/WAV when `audio_speed_supported` differs or for other product codes.
- Share-link revocation / list-existing-shares endpoints (not exercised
  from this UI).

---

## 10. Generate endpoint — captured live

Captured 2026-05-24 by hooking `fetch` + `XMLHttpRequest` on the file-detail
page (cmux WKWebView) and clicking the inner Generate button in the
Intelligent Summary modal on a 37-second note.

### 10.1 Click sequence on the wire

Three calls fire in order, all `POST` with the standard auth bundle (§2):

1. `POST https://speaker.eufylife.com/payment/v1/userbenefits/check_quota`
   ```json
   { "feature": 1, "need_quota": <audio_duration_seconds> }
   ```
   Pre-flight quota check. Server returns whether the account can afford
   the generation. If this fails, the next two calls are not made.

2. `POST https://anka-api-us.soundcore.com/app/audio/transcribe/create_transcribe_summary_task`
   **This is the actual generate trigger.** Body:
   ```json
   {
     "note_id":                  "<note_id>",
     "audio_duration":           38,
     "record_time":              1778628414,
     "template_id":              "176104140013134",
     "language":                 "pt-BR",
     "aes_key":                  null,
     "diarization":              true,
     "key_prefixs":              [],
     "model_id":                 "",
     "generate_one_page_summary": true,
     "glossary_domain_id":       "general"
   }
   ```
   Field map vs the modal:

   | Modal control            | Wire field                  | Notes |
   |--------------------------|-----------------------------|-------|
   | Identify Speakers        | `diarization`               | bool |
   | One-page Summary         | `generate_one_page_summary` | bool |
   | Recording Language       | `language`                  | e.g. `pt-BR` |
   | AI Model = Auto          | `model_id`                  | empty string for Auto |
   | Industry-Specific Glossary | `glossary_domain_id`      | `general` default |
   | Summary Template ("Last used") | `template_id`         | opaque numeric string. `176104140013134` = "Intelligent Identification" |
   | (auto)                   | `audio_duration`            | seconds, from `note/query.audio_duration / 1000` |
   | (auto)                   | `record_time`               | from `note/query.created_at` (unix seconds) |
   | (always)                 | `aes_key`                   | always `null` here |
   | (always)                 | `key_prefixs`               | always `[]` here |

   No response body shape captured beyond the HTTP 200; the page reacts to
   it by polling `note/query`.

3. `POST https://anka-api-us.soundcore.com/app/audio/setting/update_transcribe_setting`
   ```json
   {
     "setting_id":                "2051462517795852288",
     "speaker_detect":            true,
     "filter_words":              true,
     "language":                  "pt-BR",
     "template_id":               "176104140013134",
     "model_id":                  "",
     "generate_one_page_summary": true
   }
   ```
   Persists the modal selections as the user's defaults so the next note
   opens with them pre-checked. **Optional** for programmatic generate —
   not required for the actual job to start.

### 10.2 Minimum viable generate request

Only call #2 is required. A single POST with `note_id` + the six
toggles (rest are `null` / `""` / `[]` / auto-derived) starts the
transcribe+summary pipeline. The page then polls `note/query` until
`is_trans=true` and `is_summary=true`.

### 10.3 Template IDs observed

- `176104140013134` — "Intelligent Identification" (Last used in this account)

Other template IDs (Meeting Minutes, Discussion, etc.) shown in the modal
were not captured. They appear in `setting/list_template` or similar (not
exercised — fetch the modal's template carousel data once and they'll
show up).

### 10.4 Polling loop

Loop `POST /app/audio/note/query { note_id }` every ~5 s. Done condition:
`data.is_trans && data.is_summary`. Observed timing on a 37-second note:
`is_summary` flipped within ~5 s, `is_trans` followed minutes later (the
transcript pipeline is slower than the summary one).

---

## 9. Quick cURL skeleton for the share call

(Pseudocode — fill in `<...>` with real session values before using.)

```
curl -sS -X POST 'https://speaker.eufylife.com/v1/sharelink/get_link' \
  -H 'Content-Type: application/json' \
  -H 'uid: <UID>' \
  -H 'token: <TOKEN>' \
  -H 'X-Auth-Token: <TOKEN>' \
  -H 'Anker-X-User-Id: <UID>' \
  -H 'X-Aiot-Auth: soundcore' \
  -H 'App-name: soundcore_app' \
  -H 'Model-type: WEB' \
  -H 'Openudid: <UDID>' \
  -H 'gtoken: <GTOKEN>' \
  --data-binary @body.json
```

Where `body.json` is the seven-key object from §4.
