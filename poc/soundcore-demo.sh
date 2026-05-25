#!/bin/bash
# Soundcore POC — one-shot demo. Runs everything proven in this session.
#
#   bash ~/Obsidian/.agents/tmp/soundcore-demo.sh
#
# Auth values are baked in (live this session). Replace if/when they rotate.

set -e
cd "$(dirname "$0")"

export SOUNDCORE_UID=c7a774bf47eb99ab95b0b45078afdb649a1003a6
export SOUNDCORE_TOKEN=550d3f0c87e235343ce6833ad9c74a21452dac828a881cca
export SOUNDCORE_GTOKEN=e67da598819a1977ff483e7f4eb457da
export SOUNDCORE_OPENUDID=b6dbc16a-47ce-4633-b702-d89072261888

POC=./soundcore-poc.js
GEN_NID=kPf23xItCVXlZKPGVHW9GdgF3VSCjowxgQ80wv6mq7ekj97x   # 31m32s, generated
PEND_NIDS=(
  q6VdPv0itieu3eErUnpgK2sNXXn7JiOzZQt0A4veYFlY1qAa  # 37s
  p94vOQhRR5re0HIaceZDmlR7dFe0tWg5uAGS1o4I4F7u85SI  # 46s
  mDVBlrQdlNb1UskPG64YHbE3pC8WTJ4x3Va6lto7ME9Psdgl  # 7m10s
)

bar() { printf '\n\033[1;36m== %s ==\033[0m\n' "$*"; }

bar "1.  LIST recordings (note state column = ATS / lowercase=pending)"
node $POC list | head -25

bar "2.  EXPORT audio (decrypt) from 31m32s note → demo.ogg"
node $POC export $GEN_NID --type audio --out demo.ogg
file demo.ogg
ffprobe -v error -show_entries format=duration:stream=codec_name,sample_rate,channels -of default=nw=1 demo.ogg 2>/dev/null | sed 's/^/   /'

bar "3.  EXPORT transcript (md) and summary (md)"
node $POC export $GEN_NID --type md --what trans   --out demo.trans.md
node $POC export $GEN_NID --type md --what summary --out demo.summary.md
echo
echo "   --- demo.trans.md (first 12 lines) ---"
head -12 demo.trans.md | sed 's/^/   /'
echo
echo "   --- demo.summary.md (first 12 lines) ---"
head -12 demo.summary.md | sed 's/^/   /'

bar "4.  In-flight GENERATE tasks (status check)"
for id in "${PEND_NIDS[@]}"; do
  st=$(node $POC show "$id" 2>/dev/null | grep -E '"is_(trans|summary)"|"note_title"|"audio_duration"' | tr '\n' ' ')
  printf '   %s\n      %s\n' "$id" "$st"
done

bar "5.  Files produced"
ls -la demo.ogg demo.trans.md demo.summary.md 46s.ogg 2>/dev/null | sed 's/^/   /'

bar "DONE"
echo "  • script  : .agents/tmp/soundcore-poc.js"
echo "  • findings: Docs/Soundcore POC Session 2026-05-24.md"
echo "  • recon   : Docs/Soundcore Share Exploration.md  (§10 = new generate endpoint)"
echo
echo "  Play audio:  afplay demo.ogg"
echo "  Open notes:  open Docs/'Soundcore POC Session 2026-05-24.md'"
