// node test_bigzip.js — bsdtar must zip/unzip a 2.6 GB file (Compress-Archive dies at 2 GB). Needs ~6 GB free in %TEMP%.
const fs = require('fs'); const path = require('path'); const os = require('os'); const crypto = require('crypto'); const assert = require('assert');
const { execFileSync } = require('child_process');
const TAR = path.join(process.env.WINDIR, 'System32', 'tar.exe');
const t = fs.mkdtempSync(path.join(os.tmpdir(), 'wcs-big-'));
try {
  const stage = path.join(t, 'stage', 'ext', '0'); fs.mkdirSync(stage, { recursive: true });
  const big = path.join(stage, 'big.bin'); const w = fs.openSync(big, 'w'); const b = crypto.randomBytes(1 << 20);
  for (let i = 0; i < 2600; i++) fs.writeSync(w, b); fs.closeSync(w);
  const zip = path.join(t, 'big.zip'); const t0 = Date.now();
  execFileSync(TAR, ['-a', '-cf', zip, '-C', path.join(t, 'stage'), '.']);
  console.log('zip', fs.statSync(zip).size, 'bytes in', ((Date.now() - t0) / 1000).toFixed(0), 's');
  const out = path.join(t, 'out'); fs.mkdirSync(out);
  execFileSync(TAR, ['-xf', zip, '-C', out]);
  assert.strictEqual(fs.statSync(path.join(out, 'ext', '0', 'big.bin')).size, 2600 * (1 << 20), 'extracted size');
  console.log('BIGZIP_TEST_OK');
} finally { fs.rmSync(t, { recursive: true, force: true }); }
