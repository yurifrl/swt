# swt · Soundcore Work to Obsidian

One always-running Kubernetes Deployment polls Soundcore Work every two seconds.
When a recording finishes uploading, the worker downloads it, transcribes it in
the original language and creates one Markdown note in Obsidian. It never edits
recordings or asks Soundcore to generate text.

## What lands in the vault

The first successful scan includes recordings from the preceding **24 hours**.
It records older IDs so a later title edit won't import the archive. After that,
each new completed upload is eligible, including recordings with older device
timestamps. The worker checks the newest page immediately and reconciles every
page at startup and every five minutes. Failed requests back off and respect
`Retry-After`.

The default destination is `_Meta/Raw/Transcriptions/Soundcore/`. Filenames
use São Paulo time and a stable ID suffix, for example
`Soundcore 2026-12-26 09_15_00 - 0123456789abcdef.md`. Each note contains the
title, recording time, duration, source link, model and transcript.

The home worker sends the completed transcript to
`http://obsidian.obsidian.svc:27126/recordings`. The [folder writer](internal/obsidian/writer.go)
runs next to Obsidian with just the Soundcore subfolder mounted. It creates a
complete Markdown file in one step, even when desktop plugins are offline.
The caller cannot choose a path, read files, overwrite edits or delete notes.
The worker waits for acknowledgement before clearing the queued text. Sync
to other devices has its own schedule.

Setting `obsidian.githubRepo` (`owner/name`) needs no Obsidian at all: each note
is a commit to the vault's repository, made with the `GITHUB_TOKEN` in the
`obsidian.githubSecret` Secret. An existing note is never replaced.

For other installations, leaving `obsidian.writerURL` empty selects the
[Obsidian Local REST API](https://github.com/coddingtonbear/obsidian-local-rest-api)
on port 27124. That route uses `obsidian.folder` and `OBSIDIAN_API_KEY`.

## Choose the transcriber

The [chart values](chart/values.yaml) default to local Cohere Nano. For the home
cluster, edit `spec.sources[0].helm.valuesObject.transcription` in the
[Argo CD Application](https://github.com/yurifrl/home-systems/blob/main/k8s/applications/swt.yaml).

| Value | Effect |
| --- | --- |
| `backend: local` | A CPU sidecar keeps the selected INT8 model warm. Audio stays inside the pod after download. |
| `backend: openrouter` | The worker sends WAV sections to [OpenRouter STT](https://openrouter.ai/docs/guides/overview/multimodal/stt) with `data_collection: deny` and `zdr: true`. Usage is billed by the provider. |
| `model: cohere` | [Cohere Transcribe 2 Nano](https://huggingface.co/CohereLabs/cohere-transcribe-2.0-nano) |
| `model: parakeet` | [NVIDIA Parakeet TDT 0.6B v3](https://huggingface.co/nvidia/parakeet-tdt-0.6b-v3) |

Both models work with either backend. Local mode omits the OpenRouter key
from the pod environment and never switches providers on failure. The first
local start downloads the selected [ONNX export](local/models.py) and Silero
speech detector, checks pinned hashes and caches the weights on the volume.
Later starts reuse them. Review each model's license for your intended use.

## Deploy through GitOps

1. In 1Password, `Private/swt` supplies `email` and `password`. With the
   personal desktop account unlocked and `PERSONAL_OPENROUTER_API_KEY` or
   `OPENROUTER_API_KEY` set in your environment, run `task provision`.
   It creates or verifies `Kubernetes/swt` with three concealed fields.
   Existing mismatches stop the check. The script never puts values on the
   command line, in a file, or in its output.
2. [Deploy](.github/workflows/deploy.yml) tests each runtime change on
   `main` and publishes the worker, login and local inference images to
   GHCR for Linux amd64 and arm64. After all builds succeed it updates
   `chart/values.yaml` to one commit-specific tag. The nodes need pull access.
3. The home Application combines this chart with the home `support` chart.
   It creates a `swt` namespace, one `ReadWriteOnce` 4 GiB claim and an
   ExternalSecret for `SWT_SOUNDCORE_EMAIL`, `SWT_SOUNDCORE_PASSWORD` and
   `OPENROUTER_API_KEY` from `Kubernetes/swt`.
   The worker and [Obsidian Application](https://github.com/yurifrl/home-systems/blob/main/k8s/applications/obsidian.yaml)
   each use a separate `swt-writer` ExternalSecret. Matching templates derive
   a writer-specific token from the existing high-entropy `OBSIDIAN_API_KEY`
   in `Kubernetes/board-games`. Only `SWT_WRITER_TOKEN` is emitted. The writer
   has no Soundcore, OpenRouter or vault-wide API credential. Its port is
   internal. Its image is pinned separately so worker releases leave the
   shared desktop running.
4. Check live state with the home context. Keep the volume when redeploying.
   Losing it resets the first-run window and removes pending work.

```sh
kubectl --context admin@talos-default -n argocd get application swt
kubectl --context admin@talos-default -n swt get externalsecret,pvc,pods
kubectl --context admin@talos-default -n obsidian get externalsecret swt-writer
kubectl --context admin@talos-default -n swt rollout status deployment/swt
kubectl --context admin@talos-default -n swt logs deployment/swt -c worker --tail=30
```

## Recovery and performance

- Two worker slots let a short recording progress during a long one. Locally,
  a memo up to 28 seconds can run alongside a meeting. Longer sections take
  turns to keep memory bounded. Polls run separately and never overlap.
  The two-second setting controls detection
  after cloud completion. Upload, download, recognition and vault latency vary.
- A [login sidecar](poc/login/README.md) signs in with an ephemeral Chromium
  profile on startup and session expiry. It alone receives the Soundcore
  password. Changed login forms or interactive challenges may require attention.
- Authenticated Ogg downloads up to 256 MiB stay in memory. FFmpeg streams
  mono 16 kHz PCM into sections up to three minutes long, preferring nearby
  pauses. SQLite checkpoints the text of completed sections. On restart the
  worker can download again and skip already recognized sections of the same
  input and model. No audio is saved to the volume.
- The full text is committed before delivery. If the Obsidian connection
  fails, delivery retries after 2, 4, then 8 seconds and every 10 seconds
  thereafter. HTTP errors use exponential backoff and respect `Retry-After`.
  A stable path, ID check and conditional creation protect
  existing notes. After acknowledgement SQLite clears the text and title and
  keeps the ID. Treat the volume and its backups as private.
- `/livez` reports process health. `/readyz` checks discovery, local model
  readiness, persistent job failures and authentication at the selected
  vault endpoint. An unavailable vault makes the pod unready while
  polling, transcription and delivery retries continue. Logs report `download_ms`, `asr_ms`
  and `seen_to_vault_ms` without recording text, login headers or signed URLs.
  After changing a secret, roll the pod through GitOps to reload its environment.

If `library reconciled` continues while `transcript queued` appears, sign-in
and discovery are working. Check the `swt-writer` container and both
ExternalSecrets. The writer's unauthenticated `GET /livez` returns 204.
Its authenticated `GET /` checks the bearer token. A 409 at delivery means
the path is occupied by a different file. Keep the swt volume intact so the
worker can retry. For the plugin route only, check the proxy's connection
to the Local REST API plugin on `127.0.0.1:27124`.

If the writer returns 204 inside the Obsidian pod but kubelet reports a
probe timeout, check the Obsidian NetworkPolicy. [Istio ambient](https://istio.io/latest/docs/ambient/usage/networkpolicy/)
rewrites kubelet probe traffic. In the IPv4 home cluster the policy allows
the probe source `169.254.7.127/32` on the writer port. A failed probe keeps
the pod out of the service's ready endpoints and blocks delivery.

### Moving a pending transcript between workers

If a replacement worker skipped a previously eligible recording because it
aged out before the replacement's first scan, run the following once. Supply
one private JSON object on stdin (8 MiB maximum). Never put it in Git.

```sh
kubectl --context admin@talos-default -n swt exec -i deployment/swt -c worker -- /usr/local/bin/swt restore < private.json
```

The object contains `note_id`, `note_title`, `created_at` (Unix seconds),
`audio_duration` (milliseconds), `audio_status` (`completed`), `Seen` (original
discovery time in RFC 3339), `Model` and `Text`. Restore checks that the recording
was within 24 hours of the supplied discovery time. It only reopens an ID the
replacement skipped at startup. It leaves running and delivered jobs alone.
The worker retries normal delivery without downloading or transcribing again.

## Development

Use Go 1.26 or newer with `CGO_ENABLED=0`, FFmpeg with Opus support, Node 24+,
Python 3.12, staticcheck, Helm and Task. The normal tests use generated silence,
temporary SQLite databases and loopback servers. They require no credentials.

```sh
npm ci --prefix poc/login --ignore-scripts
task check
python3.12 -m venv /tmp/swt-venv
/tmp/swt-venv/bin/python -m pip install -r local/requirements.txt
/tmp/swt-venv/bin/python -m unittest discover -s local
```

The [v0.1 design](docs/design-v0.md) and [original client investigation](docs/soundcore-recon.md)
are historical. The current worker and deployment are described above.
