// Cloud delete with R2 stubbed in memory (no network). Run: node test_delete.js
const assert = require('assert');
const r2 = require('./src/main/r2');
const wcs = require('./src/main/wcs');

const U = 'users/639/games';
const store = new Set([
  `${U}/steam-999999/versions/20260101T000000000Z-aaaaaaaa.zip`, `${U}/steam-999999/metadata/20260101T000000000Z-aaaaaaaa.json`,
  `${U}/steam-999999/versions/20260102T000000000Z-bbbbbbbb.zip`,
  `${U}/shader-999999/GPU_1/20260101T000000Z-cccccccc.zip`,
  `${U}/steam-9999990/versions/20260101T000000000Z-dddddddd.zip`, // same prefix digits: must survive
  `${U}/shader-9999990/GPU_1/20260101T000000Z-eeeeeeee.zip`,
]);
r2.list = async (pre) => [...store].filter((k) => k.startsWith(pre)).map((key) => ({ key, size: 1, lastModified: '' }));
r2.del = async (k) => { store.delete(k); };

(async () => {
  await assert.rejects(wcs.deleteApp(''), /appId/, 'empty appId would match every game');
  await assert.rejects(wcs.deleteApp('9999*'), /appId/);
  await assert.rejects(wcs.deleteVersion('999999', '../x'), /versionId/);
  await assert.rejects(wcs.deleteVersion('999999', 'manual-20260101Z-ffffffff'), /GitHub/);

  assert.strictEqual((await wcs.deleteVersion('999999', '20260101T000000000Z-aaaaaaaa')).deleted, 2, 'zip + metadata sidecar');
  assert(store.has(`${U}/steam-999999/versions/20260102T000000000Z-bbbbbbbb.zip`), 'other versions stay');
  await assert.rejects(wcs.deleteVersion('999999', '20260101T000000000Z-aaaaaaaa'), /không thấy/, 'second delete reports missing');

  assert.strictEqual((await wcs.deleteApp('999999')).deleted, 2, 'remaining save + shader pack');
  assert.deepStrictEqual([...store].sort(), [`${U}/shader-9999990/GPU_1/20260101T000000Z-eeeeeeee.zip`, `${U}/steam-9999990/versions/20260101T000000000Z-dddddddd.zip`], 'app 9999990 untouched');
  console.log('test_delete OK');
})().catch((e) => { console.error(e); process.exit(1); });
