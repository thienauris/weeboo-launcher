// Run (app closed): npx electron test_wcs.js
// End-to-end backup -> restore -> sync on a FAKE appId (999999) under the real Steam userdata plus a fake external
// save folder in %LOCALAPPDATA%\WcsTest, so no real save is touched. Uses the real cloud API (repo steam-999999).
const { app, safeStorage } = require('electron');
const fs = require('fs');
const path = require('path');
const assert = require('assert');
const wcs = require('./src/main/wcs');
app.setPath('userData', process.env.APPDATA + '\\Weeboo Launcher');

const APP = '999999';
const EXT = path.join(process.env.LOCALAPPDATA, 'WcsTest');
require('./src/main/savepaths.json')[APP] = ['<winLocalAppData>/WcsTest/<storeUserId>/Saves', '<winLocalAppData>/WcsTest/cfg/*.ini', '<winLocalAppData>/WcsTest/Saved/Config/Windows'];

app.whenReady().then(async () => {
  const s = JSON.parse(fs.readFileSync(process.env.APPDATA + '\\Weeboo Launcher\\settings.json', 'utf8'));
  const token = s.authToken && s.authToken.__enc ? safeStorage.decryptString(Buffer.from(s.authToken.v, 'base64')) : s.authToken;
  assert.ok(!(await wcs.steamRunning()), 'close Steam before running this test');
  const roots = await wcs.steamRoots();
  // use whatever account the code itself resolves (Steam may be logged in on this dev box) so paths line up
  const account = (await wcs.resolveAccount(APP, {})).account || fs.readdirSync(path.join(roots[0], 'userdata'))[0];
  const dir = path.join(roots[0], 'userdata', account, APP);
  const remote = path.join(dir, 'remote');
  const saves = path.join(EXT, account, 'Saves');
  const ini = path.join(EXT, 'cfg', 'game.ini');
  const opts = { remembered: account };
  try {
    fs.mkdirSync(path.join(remote, 'sub'), { recursive: true });
    fs.writeFileSync(path.join(remote, 'slot00'), Buffer.alloc(50000, 7));
    fs.writeFileSync(path.join(remote, 'sub', 'settings'), 'abc');
    fs.writeFileSync(path.join(dir, 'remotecache.vdf'), '"999999"\n{\n}\n');
    fs.mkdirSync(saves, { recursive: true }); fs.mkdirSync(path.dirname(ini), { recursive: true });
    fs.writeFileSync(path.join(saves, 'Campaign.sav'), Buffer.alloc(70000, 3));
    fs.writeFileSync(ini, 'x=1');

    const st = await wcs.status(APP, opts);
    assert.strictEqual(st.files.length, 4, 'status sees remote (2) + external (2) files');

    const b = await wcs.backup(token, APP, opts);
    console.log('backup ->', b.versionId, b.files, 'files', b.bytes, 'bytes');
    assert.strictEqual(b.files, 4);

    const same = await wcs.sync(token, APP, opts);
    console.log('sync (unchanged) ->', same.action, same.reason);
    assert.strictEqual(same.action, 'skip', 'nothing to do when local == cloud');

    fs.rmSync(remote, { recursive: true, force: true }); // simulate a fresh machine
    fs.rmSync(EXT, { recursive: true, force: true });
    const r = await wcs.restore(token, APP, b.versionId, opts);
    console.log('restore ->', r.files, 'files');
    assert.strictEqual(fs.statSync(path.join(remote, 'slot00')).size, 50000, 'slot00 restored');
    assert.strictEqual(fs.readFileSync(path.join(remote, 'sub', 'settings'), 'utf8'), 'abc', 'nested file restored');
    assert.strictEqual(fs.statSync(path.join(saves, 'Campaign.sav')).size, 70000, 'external save folder restored to <storeUserId> path');
    assert.strictEqual(fs.readFileSync(ini, 'utf8'), 'x=1', 'external single file (glob) restored');
    assert.ok(!fs.existsSync(path.join(dir, 'remotecache.vdf')), 'remotecache.vdf dropped');

    fs.writeFileSync(path.join(saves, 'Campaign.sav'), Buffer.alloc(80000, 9)); // external local newer than cloud
    const newer = await wcs.sync(token, APP, opts);
    console.log('sync (local newer) ->', newer.action, newer.reason);
    assert.strictEqual(newer.reason, 'local-newer', 'must not overwrite a newer local save');

    await assert.rejects(wcs.restore(token, APP, 'no-such-version', opts), /không thấy version/);
    console.log('WCS_TEST_OK');
  } finally {
    fs.rmSync(dir, { recursive: true, force: true });
    fs.rmSync(EXT, { recursive: true, force: true });
  }
  app.quit();
}).catch((e) => { console.log('FAIL', e); app.exit(1); });
