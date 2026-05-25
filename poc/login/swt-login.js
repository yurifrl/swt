#!/usr/bin/env node
// swt-login.js — POC: headless soundcore login → captures session tokens.
//
// Drives Playwright's Chromium against ai.soundcore.com:
//   • Fills email + password from env (SWT_SOUNDCORE_EMAIL, SWT_SOUNDCORE_PASSWORD)
//   • Hooks window.fetch BEFORE navigation so we see the auth headers Soundcore
//     attaches to its first authed XHR
//   • Waits for /home (post-login redirect) + a real authed XHR to fly
//   • Extracts uid / token / gtoken / openudid from those headers
//   • Prints them as `export ...` lines (or writes to a file with --out)
//
// Persistent context lives in ./.pw-data so re-runs reuse cookies.
//
// Usage:
//   SWT_SOUNDCORE_EMAIL=you@x  SWT_SOUNDCORE_PASSWORD=...  node swt-login.js
//   node swt-login.js --headless --out ../../.env
//   node swt-login.js --debug
//
// Flags:
//   --headless       run without a visible window (default: headed first time
//                    so you can see captchas, MFA, etc.)
//   --out FILE       write KEY=VALUE lines to FILE (.env style); skip the
//                    `export ` prefix; default is to print export lines to stdout
//   --timeout MS     overall timeout (default 90s)
//   --debug          dump every captured request URL
//   --reset          delete ./.pw-data first (force fresh login)

'use strict';

const fs   = require('fs');
const path = require('path');
const { chromium } = require('playwright');

// ---------- args ----------

const args = process.argv.slice(2);
const opt = (k, dflt) => {
  const i = args.indexOf(k);
  if (i < 0) return dflt;
  const v = args[i+1];
  if (v === undefined || v.startsWith('--')) return true;
  return v;
};
const flags = {
  headless: !!opt('--headless', false),
  out:      opt('--out', null),
  timeout:  Number(opt('--timeout', 90_000)),
  debug:    !!opt('--debug', false),
  reset:    !!opt('--reset', false),
};

// ---------- env ----------

const EMAIL = process.env.SWT_SOUNDCORE_EMAIL;
const PASS  = process.env.SWT_SOUNDCORE_PASSWORD;
if (!EMAIL || !PASS) {
  console.error('error: set SWT_SOUNDCORE_EMAIL and SWT_SOUNDCORE_PASSWORD');
  process.exit(2);
}

// ---------- run ----------

const STATE_DIR = path.join(__dirname, '.pw-data');

(async () => {
  if (flags.reset) {
    fs.rmSync(STATE_DIR, { recursive: true, force: true });
    if (flags.debug) console.error('reset: removed', STATE_DIR);
  }

  const ctx = await chromium.launchPersistentContext(STATE_DIR, {
    headless: flags.headless,
    viewport: { width: 1280, height: 800 },
    args: ['--disable-blink-features=AutomationControlled'],
  });

  // First page (Playwright opens one with the persistent context).
  const page = ctx.pages()[0] || await ctx.newPage();

  // Hook fetch + XHR BEFORE we navigate, so we catch the very first authed call.
  await ctx.addInitScript(() => {
    window.__cap = [];
    const origFetch = window.fetch;
    window.fetch = async function (input, init) {
      try {
        const url = typeof input === 'string' ? input : input.url;
        const headers = {};
        if (init && init.headers) {
          if (init.headers instanceof Headers) init.headers.forEach((v, k) => headers[k] = v);
          else if (Array.isArray(init.headers)) init.headers.forEach(([k, v]) => headers[k] = v);
          else Object.assign(headers, init.headers);
        }
        window.__cap.push({ kind: 'fetch', url, headers });
      } catch (_) {}
      return origFetch.apply(this, arguments);
    };
    const OX = window.XMLHttpRequest.prototype;
    const origOpen = OX.open, origSetH = OX.setRequestHeader, origSend = OX.send;
    OX.open = function (m, u) { this.__cap = { kind: 'xhr', method: m, url: u, headers: {} }; return origOpen.apply(this, arguments); };
    OX.setRequestHeader = function (k, v) { if (this.__cap) this.__cap.headers[k] = v; return origSetH.apply(this, arguments); };
    OX.send = function () { if (this.__cap) window.__cap.push(this.__cap); return origSend.apply(this, arguments); };
  });

  let extracted = null;

  try {
    if (flags.debug) console.error('navigating to ai.soundcore.com ...');
    await page.goto('https://ai.soundcore.com', { waitUntil: 'domcontentloaded', timeout: flags.timeout });

    // The site does a JS-based redirect to /login when unauthed. After goto we
    // might be on `/` momentarily before that fires. Wait for one of two things:
    //   (a) the email input appears  → we need to log in
    //   (b) the URL matches /home or /file/  → we're already authed
    if (flags.debug) console.error('waiting for form-or-authed signal ...');
    await Promise.race([
      page.waitForSelector('#email', { timeout: flags.timeout }),
      page.waitForURL((u) => /\/(home|file)\b/.test(u.toString()), { timeout: flags.timeout }),
    ]);
    const url = page.url();
    const onLogin = await page.locator('#email').count() > 0;
    if (flags.debug) console.error('settled at', url, '— login form present:', onLogin);

    if (onLogin) {
      if (flags.debug) console.error('login form detected, accepting consent + filling ...');
      // The password input is `disabled` until the "By continuing, you agree"
      // consent checkbox (.custom-checkbox-wrapper) is clicked. Click it first.
      const consent = page.locator('.custom-checkbox-wrapper').first();
      if (await consent.count()) {
        await consent.click();
        if (flags.debug) console.error('clicked consent checkbox');
      }
      await page.locator('#email').fill(EMAIL);
      await page.locator('#password').fill(PASS);
      // The "Log In" button is type=submit, label "Log In". Use role+name to be robust.
      await page.getByRole('button', { name: /^log in$/i }).click();
      // Wait for redirect off /login.
      await page.waitForURL((u) => !/\/login\b/.test(u.toString()), { timeout: flags.timeout });
      if (flags.debug) console.error('post-login url:', page.url());
    }

    // Now wait for any authed XHR to soundcore/eufylife so we can grab the headers.
    // Trigger one cheaply by visiting /home (which fires note/list etc.)
    if (!/\/home\b|\/file\b/.test(page.url())) {
      await page.goto('https://ai.soundcore.com/home', { waitUntil: 'domcontentloaded', timeout: flags.timeout });
    }

    // Poll window.__cap up to <timeout> for any call carrying the auth header bundle.
    const deadline = Date.now() + flags.timeout;
    while (Date.now() < deadline) {
      const cap = await page.evaluate(() => window.__cap || []);
      const hit = cap.find(c =>
        c.url && (/anka-api-us\.soundcore\.com\/app\//.test(c.url) || /speaker\.eufylife\.com\//.test(c.url)) &&
        c.headers && (c.headers.uid || c.headers.Uid || c.headers.UID)
      );
      if (flags.debug && cap.length) console.error(`captured ${cap.length} requests, soundcore-authed: ${cap.filter(c=>/soundcore|eufylife/.test(c.url||'')).length}`);
      if (hit) {
        const h = Object.fromEntries(Object.entries(hit.headers).map(([k, v]) => [k.toLowerCase(), v]));
        extracted = {
          SWT_UID:      h['uid'],
          SWT_TOKEN:    h['token'] || h['x-auth-token'],
          SWT_GTOKEN:   h['gtoken'],
          SWT_OPENUDID: h['openudid'],
        };
        if (extracted.SWT_UID && extracted.SWT_TOKEN && extracted.SWT_GTOKEN && extracted.SWT_OPENUDID) break;
      }
      await page.waitForTimeout(500);
    }
  } finally {
    await ctx.close();
  }

  if (!extracted || !extracted.SWT_UID) {
    console.error('error: could not capture auth headers within timeout');
    console.error('hint: rerun with --debug, or run without --headless to inspect captcha/MFA');
    process.exit(1);
  }

  const lines = Object.entries(extracted).map(([k, v]) => `${k}=${JSON.stringify(v)}`);
  if (flags.out) {
    fs.writeFileSync(flags.out, lines.join('\n') + '\n');
    console.error(`wrote ${flags.out}`);
  } else {
    for (const line of lines) console.log(`export ${line}`);
  }
})().catch(e => { console.error(e.stack || e.message); process.exit(1); });
