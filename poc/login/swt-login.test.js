'use strict';

const assert = require('node:assert/strict');
const { once } = require('node:events');
const { test } = require('node:test');
const { serve } = require('./swt-login');

async function server(t, signIn) {
  const server = serve(signIn).listen(0, '127.0.0.1');
  await once(server, 'listening');
  t.after(() => server.close());
  return 'http://127.0.0.1:' + server.address().port + '/session';
}

const request = { method: 'POST', headers: { 'X-Swt-Login': '1' } };

test('browser and unauthenticated requests cannot trigger a login', async t => {
  let calls = 0;
  const endpoint = await server(t, async () => { calls++; });
  const crossOrigin = { method: 'POST', headers: { ...request.headers, Origin: 'https://example.org' } };
  for (const options of [{}, { method: 'POST' }, crossOrigin]) {
    const result = await fetch(endpoint, options);
    assert.equal(result.status, 404);
    assert.equal(result.headers.get('access-control-allow-origin'), null);
  }
  assert.equal(calls, 0);
});

test('one login serves simultaneous requests and subsequent attempts back off', async t => {
  let calls = 0;
  const endpoint = await server(t, async () => {
    calls++;
    await new Promise(resolve => setTimeout(resolve, 100));
    return { SWT_TOKEN: 'fixture' };
  });
  const results = await Promise.all([fetch(endpoint, request), fetch(endpoint, request)]);
  for (const result of results) {
    assert.equal(result.status, 200);
    assert.equal(result.headers.get('cache-control'), 'no-store');
    assert.deepEqual(await result.json(), { SWT_TOKEN: 'fixture' });
  }
  const later = await fetch(endpoint, request);
  assert.equal(later.status, 429);
  assert.ok(Number(later.headers.get('retry-after')) > 0);
  assert.equal(calls, 1);
});

test('sign-in failures do not expose browser details', async t => {
  const endpoint = await server(t, async () => { throw new Error('private'); });
  const result = await fetch(endpoint, request);
  assert.equal(result.status, 503);
  assert.equal(await result.text(), '');
});
