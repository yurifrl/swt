#!/bin/bash
# Run with a private session in the environment and a recording ID as $1.
# Optionally pass more note IDs to check their transcript status.
set -eu
cd "$(dirname "$0")"

export SOUNDCORE_UID="${SOUNDCORE_UID:-${SWT_UID:?Missing Soundcore user ID}}"
export SOUNDCORE_TOKEN="${SOUNDCORE_TOKEN:-${SWT_TOKEN:?Missing Soundcore token}}"
export SOUNDCORE_GTOKEN="${SOUNDCORE_GTOKEN:-${SWT_GTOKEN:?Missing Soundcore gtoken}}"
export SOUNDCORE_OPENUDID="${SOUNDCORE_OPENUDID:-${SWT_OPENUDID:?Missing device ID}}"

POC=./soundcore-poc.js
GEN_NID=${1:?Usage: soundcore-demo.sh NOTE_ID [PENDING_ID ...]}
shift

bar() { printf '\n\033[1;36m== %s ==\033[0m\n' "$*"; }

bar "1.  LIST recordings (note state column = ATS / lowercase=pending)"
node $POC list | head -25

bar "2.  EXPORT audio (decrypt) from selected note → demo.ogg"
node $POC export "$GEN_NID" --type audio --out demo.ogg
file demo.ogg
ffprobe -v error -show_entries format=duration:stream=codec_name,sample_rate,channels -of default=nw=1 demo.ogg 2>/dev/null | sed 's/^/   /'

bar "3.  EXPORT transcript (md) and summary (md)"
node $POC export "$GEN_NID" --type md --what trans   --out demo.trans.md
node $POC export "$GEN_NID" --type md --what summary --out demo.summary.md
echo
echo "   --- demo.trans.md (first 12 lines) ---"
head -12 demo.trans.md | sed 's/^/   /'
echo
echo "   --- demo.summary.md (first 12 lines) ---"
head -12 demo.summary.md | sed 's/^/   /'

bar "4.  In-flight GENERATE tasks (status check)"
for id in "$@"; do
  st=$(node $POC show "$id" 2>/dev/null | grep -E '"is_(trans|summary)"|"note_title"|"audio_duration"' | tr '\n' ' ')
  printf '   %s\n      %s\n' "$id" "$st"
done

bar "5.  Files produced"
ls -la demo.ogg demo.trans.md demo.summary.md 2>/dev/null | sed 's/^/   /'

bar "DONE"
