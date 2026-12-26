# Soundcore sign-in

The login container starts `node swt-login.js --serve` and listens only on
pod loopback. A worker requests a new session at startup and when the previous
one expires. A fresh headless Chromium context signs in to the normal Soundcore
website and closes immediately after the first authenticated list request.
Only this container receives the account email and password. No login profile
or session file persists in Kubernetes.

To check the login on a Mac from this directory, install dependencies with
`npm ci --ignore-scripts`, set `CHROMIUM_PATH` to a local Chrome executable,
and supply `SWT_SOUNDCORE_EMAIL` and `SWT_SOUNDCORE_PASSWORD` privately.
Run `node swt-login.js --headless`. The command reports success without
printing the session. For a local session file, pass `--out ../../.env.local`.
It must be a new path. Never commit the result.

A captcha, changed login form, MFA, or a social login can require attention.
The service backs off after failures. It cannot complete interactive challenges.
