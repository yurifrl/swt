#!/usr/bin/env node
// soundcore-poc.js — single-file POC for Soundcore Online Hub (ai.soundcore.com)
//
// What this proves: you can list recordings, trigger generation, and export
// audio/txt/md programmatically — no browser at runtime. Auth comes from
// env vars (copy once from DevTools after logging into ai.soundcore.com).
//
// Usage:
//   node soundcore-poc.js list
//   node soundcore-poc.js show     <note_id>
//   node soundcore-poc.js generate <note_id> [--body file.json]
//   node soundcore-poc.js export   <note_id> --type audio|txt|md [--out path]
//
// Env (required):
//   SOUNDCORE_UID
//   SOUNDCORE_TOKEN
//   SOUNDCORE_GTOKEN
//   SOUNDCORE_OPENUDID
// Env (optional):
//   SOUNDCORE_GENERATE_PATH   override generate endpoint path (default guess
//                             below; capture once from DevTools to confirm)
//   SOUNDCORE_DEBUG=1         dump request/response

'use strict';

const https = require('https');
const fs    = require('fs');
const path  = require('path');
const crypto = require('crypto');
const { URL } = require('url');

// ---------- config ----------

const ANKA = 'anka-api-us.soundcore.com';
const SPKR = 'speaker.eufylife.com';

// Best-effort guess. Recon doc §8 didn't exercise this. Override via env
// once you capture the real call by clicking Generate while DevTools is open.
const GENERATE_PATH = process.env.SOUNDCORE_GENERATE_PATH || '/app/audio/transcribe/create_transcribe_summary_task';

const DEBUG = !!process.env.SOUNDCORE_DEBUG;

function authHeaders() {
  const uid = process.env.SOUNDCORE_UID;
  const tok = process.env.SOUNDCORE_TOKEN;
  const gtk = process.env.SOUNDCORE_GTOKEN;
  const ud  = process.env.SOUNDCORE_OPENUDID;
  if (!uid || !tok || !gtk || !ud) {
    die('missing env: need SOUNDCORE_UID, SOUNDCORE_TOKEN, SOUNDCORE_GTOKEN, SOUNDCORE_OPENUDID');
  }
  return {
    'Content-Type':     'application/json',
    'uid':              uid,
    'token':            tok,
    'X-Auth-Token':     tok,
    'Anker-X-User-Id':  uid,
    'X-Aiot-Auth':      'soundcore',
    'App-name':         'soundcore_app',
    'Model-type':       'WEB',
    'Language':         '',
    'Openudid':         ud,
    'gtoken':           gtk,
  };
}

// ---------- http ----------

function request(host, pathStr, body, { method = 'POST', extraHeaders = {}, raw = false } = {}) {
  return new Promise((resolve, reject) => {
    const data = body == null ? '' : (typeof body === 'string' ? body : JSON.stringify(body));
    const headers = { ...authHeaders(), ...extraHeaders };
    if (data) headers['Content-Length'] = Buffer.byteLength(data);
    const opts = { host, path: pathStr, method, headers };
    if (DEBUG) console.error(`>>> ${method} https://${host}${pathStr}`);
    const req = https.request(opts, (res) => {
      const chunks = [];
      res.on('data', (c) => chunks.push(c));
      res.on('end', () => {
        const buf = Buffer.concat(chunks);
        if (DEBUG) console.error(`<<< ${res.statusCode} (${buf.length} bytes)`);
        if (raw) return resolve({ status: res.statusCode, headers: res.headers, body: buf });
        const text = buf.toString('utf8');
        if (res.statusCode >= 400) return reject(new Error(`HTTP ${res.statusCode}: ${text}`));
        try { resolve(JSON.parse(text)); } catch (e) { reject(new Error(`bad json: ${text.slice(0,200)}`)); }
      });
    });
    req.on('error', reject);
    if (data) req.write(data);
    req.end();
  });
}

// Follow a presigned URL (no auth headers, plain GET, follow redirects).
function fetchUrl(urlStr, redirectsLeft = 5) {
  return new Promise((resolve, reject) => {
    const u = new URL(urlStr);
    const opts = {
      host: u.hostname,
      path: u.pathname + u.search,
      method: 'GET',
      headers: { 'User-Agent': 'soundcore-poc/0.1' },
    };
    const req = https.request(opts, (res) => {
      if ([301,302,303,307,308].includes(res.statusCode) && res.headers.location && redirectsLeft > 0) {
        res.resume();
        return fetchUrl(res.headers.location, redirectsLeft - 1).then(resolve, reject);
      }
      if (res.statusCode >= 400) {
        const c = []; res.on('data',x=>c.push(x));
        return res.on('end', () => reject(new Error(`HTTP ${res.statusCode}: ${Buffer.concat(c).toString('utf8').slice(0,200)}`)));
      }
      const chunks = [];
      let total = 0;
      res.on('data', (c) => { chunks.push(c); total += c.length; });
      res.on('end', () => resolve(Buffer.concat(chunks)));
    });
    req.on('error', reject);
    req.end();
  });
}

// ---------- API wrappers ----------

const api = {
  list:     ({ page=1, page_size=50 } = {}) =>
    request(ANKA, '/app/audio/note/list', { page, page_size, sort_by:'updated_at', order:'desc', is_recycled:false }),
  query:    (note_id) => request(ANKA, '/app/audio/note/query',         { note_id }),
  trans:    (note_id) => request(ANKA, '/app/audio/note/query_trans',   { note_id }),
  summary:  (note_id) => request(ANKA, '/app/audio/note/query_summary', { note_id }),
  download: (note_id) => request(ANKA, '/app/audio/note/download_audio',{ note_id }),
  generate: (body)    => request(ANKA, GENERATE_PATH, body),
};

// ---------- helpers ----------

function die(msg, code=1) { console.error('error: ' + msg); process.exit(code); }

function fmtMs(ms) {
  const s = Math.floor(ms/1000), h = Math.floor(s/3600), m = Math.floor((s%3600)/60), sec = s%60;
  return `${String(h).padStart(2,'0')}:${String(m).padStart(2,'0')}:${String(sec).padStart(2,'0')}`;
}
function fmtDur(ms) {
  const s = Math.floor(ms/1000), h = Math.floor(s/3600), m = Math.floor((s%3600)/60);
  return h ? `${h}h${String(m).padStart(2,'0')}m` : `${m}m${String(s%60).padStart(2,'0')}s`;
}
function ymdhms(unixSec) {
  const d = new Date(unixSec*1000);
  const p = n => String(n).padStart(2,'0');
  return `${d.getFullYear()}-${p(d.getMonth()+1)}-${p(d.getDate())} ${p(d.getHours())}:${p(d.getMinutes())}:${p(d.getSeconds())}`;
}

// ---------- commands ----------

async function cmdList() {
  const r = await api.list();
  const items = r?.data?.items || [];
  // pad columns
  const rows = items.map(it => ({
    id:    it.note_id,
    state: [
      it.audio_status === 'completed' ? 'A' : 'a',  // audio
      it.is_trans   ? 'T' : '-',                    // transcript
      it.is_summary ? 'S' : '-',                    // summary
    ].join(''),
    dur:   fmtDur(it.audio_duration || 0),
    lang:  it.language || '-',
    title: it.note_title,
  }));
  const wId = Math.max(2, ...rows.map(r=>r.id.length));
  const wDur= Math.max(3, ...rows.map(r=>r.dur.length));
  const wLg = Math.max(4, ...rows.map(r=>r.lang.length));
  console.log(`${'STATE'.padEnd(5)}  ${'DUR'.padEnd(wDur)}  ${'LANG'.padEnd(wLg)}  ${'NOTE_ID'.padEnd(wId)}  TITLE`);
  console.log(`${'-----'.padEnd(5)}  ${'---'.padEnd(wDur)}  ${'----'.padEnd(wLg)}  ${'-------'.padEnd(wId)}  -----`);
  for (const r of rows) {
    console.log(`${r.state.padEnd(5)}  ${r.dur.padEnd(wDur)}  ${r.lang.padEnd(wLg)}  ${r.id.padEnd(wId)}  ${r.title}`);
  }
  console.log(`\n(${items.length}/${r?.data?.total ?? '?'} notes)  state legend: A=audio T=transcript S=summary  (lower = pending)`);
}

async function cmdShow(note_id) {
  if (!note_id) die('show: missing note_id');
  const r = await api.query(note_id);
  console.log(JSON.stringify(r?.data ?? r, null, 2));
}

async function cmdGenerate(note_id, opts) {
  if (!note_id) die('generate: missing note_id');

  // Real endpoint + body shape captured live from a Generate click on a 37s note
  // (2026-05-24). Endpoint: /app/audio/transcribe/create_transcribe_summary_task
  // template_id 176104140013134 = "Intelligent Identification" (Last used).
  // audio_duration / record_time are auto-filled from note/query if not set.
  let body = {
    note_id,
    audio_duration: opts.audioDuration ?? null,   // seconds; filled from query if null
    record_time:    opts.recordTime    ?? null,   // unix seconds; filled from query if null
    template_id:    opts.templateId    || '176104140013134',
    language:       opts.language      || 'pt-BR',
    aes_key:        null,
    diarization:    opts.diarization   ?? true,   // "Identify Speakers" toggle
    key_prefixs:    [],
    model_id:       '',                            // "AI Model: Auto"
    generate_one_page_summary: opts.onePageSummary ?? true,
    glossary_domain_id: opts.glossary  || 'general',
  };
  if (body.audio_duration == null || body.record_time == null) {
    const q = await api.query(note_id);
    const d = q?.data || {};
    if (body.audio_duration == null) body.audio_duration = Math.round((d.audio_duration||0)/1000);
    if (body.record_time    == null) body.record_time    = d.created_at;
  }
  if (opts.bodyFile) {
    const raw = JSON.parse(fs.readFileSync(opts.bodyFile, 'utf8'));
    body = { note_id, ...raw };
  }
  if (opts.set) for (const [k,v] of Object.entries(opts.set)) body[k] = v;

  console.error(`POST https://${ANKA}${GENERATE_PATH}`);
  console.error('body:', JSON.stringify(body, null, 2));
  const r = await api.generate(body);
  console.log(JSON.stringify(r, null, 2));

  // Poll until done (cheap) — checks is_trans/is_summary on note/query.
  if (opts.wait) {
    const start = Date.now();
    process.stderr.write('waiting');
    while (Date.now() - start < 20*60*1000) {
      await new Promise(r => setTimeout(r, 5000));
      process.stderr.write('.');
      const q = await api.query(note_id);
      const d = q?.data || {};
      if (d.is_summary && d.is_trans) {
        console.error('\ngenerated.');
        return;
      }
    }
    console.error('\ntimed out after 20 min');
  }
}

// ---- export: audio (AES-256-GCM decrypt) ----
async function exportAudio(note_id, outPath) {
  const r = await api.download(note_id);
  const { download_url, audio_key } = r?.data || {};
  if (!download_url || !audio_key) die('download_audio: missing download_url/audio_key in response');

  console.error('GET (presigned S3) ...');
  const enc = await fetchUrl(download_url);
  console.error(`encrypted bytes: ${enc.length}`);

  const key = Buffer.from(audio_key, 'hex');
  if (key.length !== 32) die(`audio_key length unexpected: ${key.length} (want 32)`);
  const iv  = enc.slice(0, 12);
  const tag = enc.slice(enc.length - 16);
  const ct  = enc.slice(12, enc.length - 16);

  const dec = crypto.createDecipheriv('aes-256-gcm', key, iv);
  dec.setAuthTag(tag);
  const pt = Buffer.concat([dec.update(ct), dec.final()]);

  const out = outPath || `${note_id}.ogg`;
  fs.writeFileSync(out, pt);
  console.error(`wrote ${out} (${pt.length} bytes, OggS=${pt.slice(0,4).toString('hex')})`);
}

// ---- export: transcript / summary as txt or md (no HTTP magic) ----
function buildTranscriptTxt(note, segments) {
  const head = `${note.note_title}\n${ymdhms(note.created_at)}\n\n`;
  const body = segments.map(s =>
    `${s.speaker}: [${fmtMs(s.start_time)} - ${fmtMs(s.end_time)}]\n${s.content}\n`
  ).join('\n');
  return head + body;
}
function buildTranscriptMd(note, segments) {
  const head = `# ${note.note_title}\n${ymdhms(note.created_at)}\n\n---\n\n`;
  const body = segments.map(s =>
    `### ${s.speaker}: [${fmtMs(s.start_time)} - ${fmtMs(s.end_time)}]\n${s.content}\n`
  ).join('\n');
  return head + body;
}
function buildSummaryMd(note, content) {
  return `# ${note.note_title}\n${ymdhms(note.created_at)}\n\n---\n\n${content || ''}\n`;
}

async function exportTextual(note_id, type, what /* 'trans'|'summary'|'auto' */, outPath) {
  const [q, t, s] = await Promise.all([api.query(note_id), api.trans(note_id), api.summary(note_id)]);
  const note = q?.data || {};
  const segments = t?.data?.segments || [];
  const summary  = s?.data?.content || '';

  let body, ext = type === 'md' ? 'md' : 'txt';
  const pickWhat = what === 'auto'
    ? (segments.length ? 'trans' : (summary ? 'summary' : null))
    : what;
  if (!pickWhat) die('nothing to export: note has no transcript and no summary');

  if (pickWhat === 'trans') {
    if (!segments.length) die('no transcript segments — run generate first');
    body = type === 'md' ? buildTranscriptMd(note, segments) : buildTranscriptTxt(note, segments);
  } else {
    if (!summary) die('no summary content — run generate first');
    // TXT summary: strip the markdown headings the way the bundle does (§7).
    body = type === 'md'
      ? buildSummaryMd(note, summary)
      : `${note.note_title}\n${ymdhms(note.created_at)}\n\n${summary.replace(/^#+\s*/gm, '')}\n`;
  }

  const safeTitle = (note.note_title || note_id).replace(/[\/\\:*?"<>|]/g, '_');
  const out = outPath || `${safeTitle}.${pickWhat}.${ext}`;
  fs.writeFileSync(out, body);
  console.error(`wrote ${out} (${Buffer.byteLength(body)} bytes)`);
}

async function cmdExport(note_id, opts) {
  if (!note_id)    die('export: missing note_id');
  if (!opts.type)  die('export: --type audio|txt|md required');
  if (opts.type === 'audio') return exportAudio(note_id, opts.out);
  // txt|md — default to "trans" if available, else summary; user can pin via --what.
  const what = opts.what || 'auto';
  return exportTextual(note_id, opts.type, what, opts.out);
}

// ---------- CLI ----------

function parseArgs(argv) {
  const out = { _: [], flags: {} };
  for (let i = 0; i < argv.length; i++) {
    const a = argv[i];
    if (a.startsWith('--')) {
      const k = a.slice(2);
      const v = (argv[i+1] && !argv[i+1].startsWith('--')) ? argv[++i] : true;
      out.flags[k] = v;
    } else out._.push(a);
  }
  return out;
}

async function main() {
  const [, , cmd, ...rest] = process.argv;
  const { _: pos, flags } = parseArgs(rest);
  switch (cmd) {
    case 'list':     return cmdList();
    case 'show':     return cmdShow(pos[0]);
    case 'generate': return cmdGenerate(pos[0], { bodyFile: flags.body || null, wait: !!flags.wait });
    case 'export':   return cmdExport(pos[0], { type: flags.type, what: flags.what, out: flags.out });
    default:
      console.error(`usage:
  soundcore-poc.js list
  soundcore-poc.js show     <note_id>
  soundcore-poc.js generate <note_id> [--body file.json] [--wait]
  soundcore-poc.js export   <note_id> --type audio|txt|md [--what trans|summary] [--out path]

env: SOUNDCORE_UID, SOUNDCORE_TOKEN, SOUNDCORE_GTOKEN, SOUNDCORE_OPENUDID
opt: SOUNDCORE_GENERATE_PATH (default ${GENERATE_PATH}), SOUNDCORE_DEBUG=1`);
      process.exit(2);
  }
}

main().catch(e => { console.error(e.stack || e.message); process.exit(1); });
