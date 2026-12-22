import { createHash, createHmac } from 'node:crypto';

// Opt-in smoke check for a Makers domain; never print the URL, cookies or keys.
const site = new URL(process.env.EO_BLOB_TEST_URL);
if (site.protocol !== 'https:' || site.port || site.username || site.password || !/^[a-z0-9.-]+\.[a-z][a-z0-9-]*$/.test(site.hostname)) {
  throw Error('Expected a Makers HTTPS domain');
}
const key = createHmac('sha256', process.env.MY_PG_SECRET_KEY).update('memos-eo/blob/v1').digest();
const gateway = {};
if (/^[a-z0-9-]+\.edgeone\.(run|cool|site)$/.test(site.hostname) && site.searchParams.has('eo_token')) {
  gateway.cookie = ['eo_token','eo_time'].map(k => `${k}=${site.searchParams.get(k)}`).join('; ');
}
const sha = createHash('sha256').update('memos-eo blob healthcheck v1').digest('hex');
async function check(path, expected, headers = {}) {
  const res = await fetch(site.origin + path, {redirect:'manual', headers: {...gateway, ...headers}, signal: AbortSignal.timeout(75000)});
  const ok = res.status === expected;
  console.log(path, res.status, ok ? 'OK' : 'FAILED');
  if (!ok) {
    if (res.status === 424) console.log((await res.text()).slice(0, 80));
    process.exitCode = 1;
  }
  if (!res.bodyUsed) await res.body?.cancel();
}
await check('/',200);
await check('/healthz',200);
await check('/objects/'+sha,401);
await check('/api/auth/me',401);
await check('/healthz',403,{'x-memos-blob-check':'invalid'});
const stamp = String(Math.floor(Date.now()/1000));
const signature = createHmac('sha256',key).update(['health',site.hostname,stamp].join('\n')).digest('hex');
await check('/healthz',204,{'x-memos-time':stamp,'x-memos-blob-check':signature});
