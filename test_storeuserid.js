// Where backup/status look for saves vs where the games really keep them (27/11: after-game backup of Shadow of the
// Tomb Raider said "không thấy file save nào" although the saves were in Documents\...\<SteamID64>).
// Sandbox only: fake home, fake Steam root, fake install dir, R2 stubbed in memory (no network writes, no real saves).
// Steam must be closed (restore refuses otherwise). Run: node test_storeuserid.js
const assert = require('assert');
const fs = require('fs');
const os = require('os');
const path = require('path');
const { execFileSync } = require('child_process');

const BOX = fs.mkdtempSync(path.join(os.tmpdir(), 'suid-'));
const HOME = path.join(BOX, 'home'), STEAM = path.join(BOX, 'steam'), BASE = path.join(BOX, 'BlackMythWukong'), BIN = path.join(BOX, 'r2');
for (const d of [HOME, path.join(STEAM, 'userdata'), BASE, BIN]) fs.mkdirSync(d, { recursive: true });
process.env.WCS_STEAM_ROOT = STEAM;
process.env.LOCALAPPDATA = path.join(HOME, 'AppData', 'Local');
process.env.WCS_BASE_2358720 = BASE;
os.homedir = () => HOME;
const r2 = require('./src/main/r2');
const wcs = require('./src/main/wcs');
const store = new Map(); // key -> file copy
r2.list = async (pre) => [...store.keys()].filter((k) => k.startsWith(pre)).map((k) => ({ key: k, size: fs.statSync(store.get(k)).size, lastModified: new Date().toISOString() }));
r2.put = async (key, file) => { const f = path.join(BIN, String(store.size)); fs.copyFileSync(file, f); store.set(key, f); };
r2.get = async (key, to) => { if (!store.has(key)) throw new Error('R2 HTTP 404 NoSuchKey'); if (to) fs.copyFileSync(store.get(key), to); return { text: to ? '' : fs.readFileSync(store.get(key), 'utf8') }; };
r2.del = async () => { throw new Error('test must not delete'); };
r2.req = async () => { throw new Error('unexpected raw R2 request'); };

const TAR = path.join(process.env.WINDIR, 'System32', 'tar.exe');
const id64 = (a) => String(BigInt(a) + 76561197960265728n);
const put = (p, body) => { fs.mkdirSync(path.dirname(p), { recursive: true }); fs.writeFileSync(p, body); };
const manifestOf = (appId, versionId) => { const d = fs.mkdtempSync(path.join(BOX, 'z-')); execFileSync(TAR, ['-xf', store.get(`users/639/games/steam-${appId}/versions/${versionId}.zip`), '-C', d]); return JSON.parse(fs.readFileSync(path.join(d, 'wcs.json'), 'utf8')); };
const ME = '716090471', OTHER = '123456789';

(async () => {
  assert.ok(!(await wcs.steamRunning()), 'close Steam before running this test');

  // --- 1. Shadow of the Tomb Raider: the account folder is the SteamID64 (paths from the old cloud pack's mapping.yaml) ---
  const TR = '750920', trDir = path.join(HOME, 'Documents', 'Shadow of the Tomb Raider');
  await assert.rejects(wcs.backup(null, TR, { remembered: ME }), /không thấy file save nào/, 'no save on the machine: refuse, upload nothing');
  assert.strictEqual(store.size, 0, 'an empty backup is never uploaded');
  put(path.join(trDir, id64(ME), 'save1.dat'), Buffer.alloc(98777, 1));
  put(path.join(trDir, id64(ME), 'profile.dat'), Buffer.alloc(387, 2));
  put(path.join(trDir, id64(OTHER), 'save1.dat'), 'someone else'); // another account's folder must not ride along
  let st = await wcs.status(TR, { remembered: ME });
  assert.deepStrictEqual(st.files.map((f) => f.rel).sort(), ['profile.dat', 'save1.dat'], 'status sees the saves in the SteamID64 folder');
  const b = await wcs.backup(null, TR, { remembered: ME });
  assert.strictEqual(b.files, 2);
  assert.deepStrictEqual(manifestOf(TR, b.versionId).ext, [{ p: '<winDocuments>/Shadow of the Tomb Raider/<storeUserId64>', file: false }]);
  console.log('Tomb Raider: status sees', st.files.length, 'files in', path.relative(HOME, st.dir), '-> backup', b.versionId, 'with', b.files, 'files');
  fs.rmSync(trDir, { recursive: true, force: true });
  let r = await wcs.restore(null, TR, b.versionId, { remembered: ME });
  assert.strictEqual(r.files, 2); assert.strictEqual(fs.statSync(path.join(trDir, id64(ME), 'save1.dat')).size, 98777);
  assert.strictEqual((await wcs.sync(null, TR, { remembered: ME })).action, 'skip', 'backup -> restore -> sync agree: nothing to do');
  fs.rmSync(trDir, { recursive: true, force: true });
  r = await wcs.restore(null, TR, b.versionId, { remembered: OTHER });
  assert.strictEqual(fs.statSync(path.join(trDir, id64(OTHER), 'save1.dat')).size, 98777, 'restored under the restoring account');
  assert(!fs.existsSync(path.join(trDir, id64(ME))), 'not under the account that made the backup');
  console.log('Tomb Raider: restore puts them back under', id64(ME), '; as another account under', id64(OTHER));

  // --- 2. a game whose folder is the 32-bit account id keeps working (Uncharted: users\<account>) ---
  const UN = '1659420', unDir = path.join(HOME, 'Saved Games', 'Uncharted Legacy of Thieves Collection', 'users');
  put(path.join(unDir, ME, 'Uncharted4', 'saves', 'P.save'), 'p');
  st = await wcs.status(UN, { remembered: ME });
  assert.strictEqual(st.files.length, 1);
  const bu = await wcs.backup(null, UN, { remembered: ME });
  assert.deepStrictEqual(manifestOf(UN, bu.versionId).ext, [{ p: '<home>/Saved Games/Uncharted Legacy of Thieves Collection/users/<storeUserId>', file: false }]);
  console.log('Uncharted: 32-bit account folder still found and recorded as <storeUserId>');

  // --- 3. Black Myth: Wukong: saves inside the install dir, one folder per SteamID64 ---
  const WK = '2358720', wkDir = path.join(BASE, 'b1', 'Saved', 'SaveGames');
  await assert.rejects(wcs.backup(null, WK, { remembered: ME }), /không thấy file save nào/);
  put(path.join(wkDir, id64(ME), 'ArchiveSaveFile.1.sav'), Buffer.alloc(5000, 3));
  st = await wcs.status(WK, { remembered: ME });
  assert.strictEqual(st.files.length, 1, 'status sees the save in the install dir');
  const bw = await wcs.backup(null, WK, { remembered: ME });
  fs.rmSync(path.join(BASE, 'b1'), { recursive: true, force: true });
  await wcs.restore(null, WK, bw.versionId, { remembered: OTHER });
  assert.strictEqual(fs.statSync(path.join(wkDir, id64(OTHER), 'ArchiveSaveFile.1.sav')).size, 5000, 'id folder renamed to the restoring account');
  console.log('Wukong: install-dir save found, backed up, restored under the restoring account');

  console.log('test_storeuserid OK');
})().catch((e) => { console.error(e); process.exitCode = 1; }).finally(() => fs.rmSync(BOX, { recursive: true, force: true }));
