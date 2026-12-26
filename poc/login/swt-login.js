#!/usr/bin/env node
// On-demand, headless Soundcore login. Only this container gets the account
// password. A session is handed directly to the worker over pod loopback.
'use strict';

const fs = require('node:fs');
const http = require('node:http');
const { chromium } = require('playwright');

const origin = 'https://ai.soundcore.com';
const listURL = 'https://anka-api-us.soundcore.com/app/audio/note/list';

async function login({ headless = true, timeout = 60000 } = {}) {
  const { SWT_SOUNDCORE_EMAIL: email, SWT_SOUNDCORE_PASSWORD: password } = process.env;
  if (!email || !password) throw new Error('missing login credentials');

  // Always start with an empty profile. Leave credentials out of the browser
  // process environment, the filesystem and diagnostic output.
  const browser = await chromium.launch({
    headless,
    executablePath: process.env.CHROMIUM_PATH,
    env: { HOME: process.env.HOME, PATH: process.env.PATH, LANG: 'en_US.UTF-8' },
    args: ['--disable-dev-shm-usage'],
    timeout,
  });
  try {
    const page = await browser.newPage();
    page.setDefaultTimeout(timeout);
    await page.goto(origin + '/login', { waitUntil: 'domcontentloaded' });
    await page.locator('#email').waitFor();
    if (new URL(page.url()).origin !== origin) throw new Error('unexpected login origin');
    const consent = page.locator('.custom-checkbox-wrapper').first();
    if (await consent.count()) await consent.click();
    await page.locator('#email').fill(email);
    await page.locator('#password').fill(password);

    const [request] = await Promise.all([
      page.waitForRequest(req => req.method() === 'POST' && req.url().split('?')[0] === listURL),
      page.getByRole('button', { name: /^log in$/i }).click(),
    ]);
    const h = await request.allHeaders();
    const session = {
      SWT_UID: h.uid,
      SWT_TOKEN: h.token || h['x-auth-token'],
      SWT_GTOKEN: h.gtoken,
      SWT_OPENUDID: h.openudid,
    };
    if (Object.values(session).some(value => !value)) throw new Error('incomplete session');
    return session;
  } finally {
    await browser.close();
  }
}

function serve(signIn = login) {
  let active;
  let nextLogin = 0;
  return http.createServer(async (req, res) => {
    // Require a non-simple request so a web page cannot trigger a login.
    res.setHeader('Cache-Control', 'no-store');
    if (req.method !== 'POST' || req.url !== '/session' ||
        req.headers['x-swt-login'] !== '1' || req.headers.origin) {
      return res.writeHead(404).end();
    }
    if (!active && Date.now() < nextLogin) {
      return res.writeHead(429, { 'Retry-After': '60' }).end();
    }
    if (!active) {
      nextLogin = Date.now() + 60000;
      active = signIn().finally(() => { active = undefined; });
    }
    try {
      const session = await active;
      res.writeHead(200, { 'Content-Type': 'application/json' }).end(JSON.stringify(session));
    } catch {
      console.error('Soundcore login failed. Check credentials or an interactive challenge.');
      res.writeHead(503, { 'Retry-After': '60' }).end();
    }
  });
}

async function main(args) {
  if (args.includes('--serve')) {
    serve().listen(18788, '127.0.0.1');
    return;
  }
  const value = flag => args.includes(flag) ? args[args.indexOf(flag) + 1] : undefined;
  const session = await login({
    headless: args.includes('--headless'),
    timeout: Number(value('--timeout') || 60000),
  });
  const out = value('--out');
  if (out) {
    // Refuse to replace the credentials file (or follow an existing symlink).
    const lines = Object.entries(session).map(([key, value]) => key + '=' + JSON.stringify(value));
    fs.writeFileSync(out, lines.join('\n') + '\n', { mode: 0o600, flag: 'wx' });
  } else {
    console.log('Soundcore login succeeded. Use --out with a new private file to save the session.');
  }
}

module.exports = { login, serve };
if (require.main === module) main(process.argv.slice(2)).catch(() => {
  console.error('Login failed. Check credentials, login challenges and the output path.');
  process.exitCode = 1;
});
