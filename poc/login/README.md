# swt-login — POC

Headless soundcore login → captures session tokens (uid/token/gtoken/openudid).

## Why this exists

Soundcore's login API is ECDH-signed and not realistically reproducible in
pure code. But we can drive a real browser with email+password and grab the
tokens off the first authed XHR.

This POC proves the flow. Production swt will likely port this to Go via
`playwright-go` or keep it as a Node sidecar invoked by the daemon.

## Setup (once)

```bash
cd poc/login
npm install              # installs playwright + downloads chromium (~150 MB)
```

## Run

```bash
export SWT_SOUNDCORE_EMAIL='you@example.com'
export SWT_SOUNDCORE_PASSWORD='...'

# headed first time so you can see captcha/MFA if any:
node swt-login.js

# headless once you trust it works:
node swt-login.js --headless

# write straight into a .env-style file:
node swt-login.js --headless --out ../../.env

# debug if something goes wrong:
node swt-login.js --debug
```

Output (stdout) is shell-eval-able:

```bash
eval "$(node swt-login.js --headless)"
echo "$SWT_UID"   # → c7a774bf...
```

## What it does

1. Launches Chromium with a persistent context (`./.pw-data/`) — cookies
   survive across runs, so subsequent runs typically skip the login form.
2. Hooks `window.fetch` + `XMLHttpRequest` BEFORE any navigation.
3. Goes to `https://ai.soundcore.com`. If redirected to `/login`, fills the
   form (`#email`, `#password`) and clicks "Log In".
4. Waits for redirect off `/login`, then visits `/home` to trigger a real
   authed XHR (the `note/list` call).
5. Reads headers off that XHR — extracts `uid`, `token`, `gtoken`, `openudid`.
6. Prints them as `export ...` lines or writes to `--out FILE`.

## Flags

| Flag             | Default            | Effect                                            |
|------------------|--------------------|---------------------------------------------------|
| `--headless`     | off (headed)       | run without a window                              |
| `--out FILE`     | stdout             | write `KEY="VAL"` lines to FILE                   |
| `--timeout MS`   | 90000              | overall timeout                                   |
| `--debug`        | off                | dump captured request URLs to stderr              |
| `--reset`        | off                | wipe `./.pw-data/` first (force a fresh login)    |

## Known limits

- Soundcore may show a captcha on suspicious logins. This POC isn't smart
  enough to solve them. Run headed once, click through, and the persistent
  context will keep you logged in for future headless runs.
- "Log in with Amazon" / "Log in with Apple" social paths are not handled.
- This POC doesn't refresh tokens on its own. When the captured tokens
  expire, just re-run.
