// node test_manual.js — the GitHub "saves" release must show up as a version and download with a matching sha8
const assert = require('assert'); const fs = require('fs'); const os = require('os'); const path = require('path'); const crypto = require('crypto');
const wcs = require('./src/main/wcs');
(async () => {
  const vs = await wcs.listVersions('', '3008130');
  const m = vs.filter((v) => v.versionId.startsWith('manual-'));
  console.log('versions:', vs.map((v) => v.versionId + ' ' + v.sizeBytes));
  assert.ok(m.length >= 1, 'manual pack listed');
  const tmp = fs.mkdtempSync(path.join(os.tmpdir(), 'wcs-manual-t-'));
  const zip = path.join(tmp, 'v.zip');
  await wcs.downloadVersion('', '3008130', m[0].versionId, zip);
  const h = crypto.createHash('sha256').update(fs.readFileSync(zip)).digest('hex');
  assert.strictEqual(fs.statSync(zip).size, m[0].sizeBytes, 'size matches');
  assert.ok(h.startsWith(m[0].versionId.split('-').pop()), 'sha8 matches');
  fs.rmSync(tmp, { recursive: true, force: true });
  console.log('MANUAL_TEST_OK');
})().catch((e) => { console.error('FAIL', e.message); process.exit(1); });
