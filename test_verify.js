// Restore verification against the REAL bucket, read-only (list + GET only, nothing is written or deleted on R2 and
// nothing is restored into Steam: fetchVersion only downloads into a temp dir). Run: node test_verify.js
const assert = require('assert');
const fs = require('fs');
const r2 = require('./src/main/r2');
const wcs = require('./src/main/wcs');
for (const k of ['put', 'del']) r2[k] = async () => { throw new Error('test_verify must not write to R2'); };
const realGet = r2.get, realReq = r2.req;
r2.req = (method, ...a) => { if (method !== 'GET') throw new Error('test_verify must not write to R2'); return realReq(method, ...a); };

(async () => {
  // 1. old Render-API versions (random id suffix, sha256 in the metadata sidecar)
  // 1a. Shadow of the Tomb Raider, newest: the version that showed "size/sha256 không khớp (570122/570122)".
  //     The hash check must pass; this pack is a Ludusavi full backup, a layout restore does not know yet (separate limit).
  const TR = '750920';
  const tr = (await wcs.listVersions(null, TR))[0];
  const trWant = await wcs.expectedHash(TR, tr.versionId);
  assert.strictEqual(trWant.from, 'metadata');
  assert(!trWant.sha.startsWith(tr.versionId.split('-').pop()), 'the id suffix is not a sha256 prefix: this was the bug');
  let e = await wcs.fetchVersion(null, TR, tr.versionId).then((r) => { fs.rmSync(r.tmp, { recursive: true, force: true }); return null; }, (x) => x);
  assert(!e || (e.message.includes("đã kiểm size + sha256 đúng") && !/không khớp/.test(e.message)), 'hash check passes: ' + (e && e.message));
  console.log('Tomb Raider', tr.versionId, tr.sizeBytes, 'byte -> hash verified;', e ? e.message : 'extracted');
  // 1b. an old-API version in a layout restore understands: passes end to end
  const OLD = '752590';
  const v = (await wcs.listVersions(null, OLD))[0];
  const want = await wcs.expectedHash(OLD, v.versionId);
  assert.strictEqual(want.from, 'metadata');
  const ok = await wcs.fetchVersion(null, OLD, v.versionId);
  console.log('old-API version', OLD, v.versionId, v.sizeBytes, 'byte -> verified,', ok.files.length, 'files; sha256', want.sha);
  fs.rmSync(ok.tmp, { recursive: true, force: true });

  // 2. same version, one byte flipped in transit (size unchanged): must be refused, message names sha256 only
  r2.get = async (key, toFile) => { const r = await realGet(key, toFile); if (toFile) { const b = fs.readFileSync(toFile); b[b.length >> 1] ^= 0xff; fs.writeFileSync(toFile, b); } return r; };
  e = await wcs.fetchVersion(null, OLD, v.versionId).then(() => null, (x) => x);
  assert(e && /sha256 tải về .* ≠ metadata/.test(e.message) && !/size/.test(e.message), 'corrupt zip refused: ' + (e && e.message));
  console.log('corrupt bytes   ->', e.message);

  // 3. truncated download: message names size (and sha256), with both values
  r2.get = async (key, toFile) => { const r = await realGet(key, toFile); if (toFile) fs.truncateSync(toFile, v.sizeBytes - 100); return r; };
  e = await wcs.fetchVersion(null, OLD, v.versionId).then(() => null, (x) => x);
  assert(e && e.message.includes(`size tải về ${v.sizeBytes - 100} byte ≠ cloud ${v.sizeBytes} byte`), 'short zip refused: ' + (e && e.message));
  console.log('truncated       ->', e.message);

  // 4. sidecar claims a different hash (deliberately wrong hash): refused
  r2.get = async (key, toFile) => { const r = await realGet(key, toFile); if (/\/metadata\//.test(key)) r.text = r.text.replace(/"Sha256":"[0-9a-f]{8}/, '"Sha256":"00000000'); return r; };
  e = await wcs.fetchVersion(null, OLD, v.versionId).then(() => null, (x) => x);
  assert(e && /sha256 tải về .* ≠ metadata 00000000/.test(e.message), 'wrong expected hash refused: ' + (e && e.message));
  console.log('wrong hash      ->', e.message);

  // 5. sidecar unreadable for a reason other than 404: refuse, never fall back to the weaker check
  r2.get = async (key, toFile) => { if (/\/metadata\//.test(key)) throw new Error('R2 HTTP 500 boom'); return realGet(key, toFile); };
  e = await wcs.fetchVersion(null, OLD, v.versionId).then(() => null, (x) => x);
  assert(e && /không đọc được metadata/.test(e.message), 'metadata outage refused: ' + (e && e.message));
  console.log('metadata 500    ->', e.message);
  r2.get = realGet;

  // 6. launcher-made version (no sidecar, id suffix = sha256 prefix): still verified by the prefix; a flipped byte is refused
  const NEW = '999999'; // test_wcs fake app
  const n = (await wcs.listVersions(null, NEW))[0];
  if (n) {
    assert.strictEqual((await wcs.expectedHash(NEW, n.versionId)).from, 'versionId');
    const ok2 = await wcs.fetchVersion(null, NEW, n.versionId);
    console.log('launcher version', n.versionId, '-> verified,', ok2.files.length, 'files');
    fs.rmSync(ok2.tmp, { recursive: true, force: true });
    r2.get = async (key, toFile) => { const r = await realGet(key, toFile); if (toFile) { const b = fs.readFileSync(toFile); b[b.length >> 1] ^= 0xff; fs.writeFileSync(toFile, b); } return r; };
    e = await wcs.fetchVersion(null, NEW, n.versionId).then(() => null, (x) => x);
    assert(e && /sha256 tải về .* ≠ mã trong tên bản/.test(e.message), 'corrupt launcher zip refused: ' + (e && e.message));
    console.log('corrupt bytes   ->', e.message);
  }
  console.log('test_verify OK');
})().catch((e) => { console.error(e); process.exit(1); });
