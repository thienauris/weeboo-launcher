// Restore of the old Ludusavi-format cloud versions (8 games, every version) into a SANDBOX: fake home folder, fake
// Steam root and fake install dirs under %TEMP%. Read-only on R2 (list + GET only). Nothing real is touched.
// Steam must be closed (restore refuses otherwise). Run: node test_ludusavi.js
const assert = require('assert');
const fs = require('fs');
const os = require('os');
const path = require('path');
const crypto = require('crypto');
const { execFileSync } = require('child_process');

const BOX = fs.mkdtempSync(path.join(os.tmpdir(), 'ludbox-'));
const HOME = path.join(BOX, 'home'), STEAM = path.join(BOX, 'steam'), BASES = path.join(BOX, 'bases'), RAW = path.join(BOX, 'raw');
for (const d of [HOME, path.join(STEAM, 'userdata'), BASES, RAW]) fs.mkdirSync(d, { recursive: true });
process.env.WCS_STEAM_ROOT = STEAM; // seams in wcs.js
process.env.LOCALAPPDATA = path.join(BOX, 'lad'); // the "based on version" records
os.homedir = () => HOME;            // <home>/<winDocuments> resolve through os.homedir() at call time
const r2 = require('./src/main/r2');
const wcs = require('./src/main/wcs');
for (const k of ['put', 'del']) r2[k] = async () => { throw new Error('test must not write to R2'); };
const realReq = r2.req;
r2.req = (method, ...a) => { if (method !== 'GET') throw new Error('test must not write to R2'); return realReq(method, ...a); };
const TAR = path.join(process.env.WINDIR, 'System32', 'tar.exe');
const id64 = (a) => String(BigInt(a) + 76561197960265728n);
const walk = (d) => { const o = []; const rec = (x) => { for (const e of fs.readdirSync(x, { withFileTypes: true })) { const p = path.join(x, e.name); if (e.isDirectory()) rec(p); else o.push(p); } }; if (fs.existsSync(d)) rec(d); return o; };
const wipe = () => { for (const d of [HOME, path.join(STEAM, 'userdata')]) { fs.rmSync(d, { recursive: true, force: true }); fs.mkdirSync(d, { recursive: true }); } for (const d of fs.readdirSync(BASES)) fs.rmSync(path.join(BASES, d), { recursive: true, force: true }); };
const rejects = async (p, re, what) => { const e = await p.then(() => null, (x) => x); assert(e && re.test(e.message), `${what}: ${e ? e.message : 'no error'}`); return e.message; };

// Where each game's pack must land, written out by hand (NOT derived from wcs.js). ACCOUNT = the account restoring.
const GAMES = {
  '750920': { name: 'Shadow of the Tomb Raider', account: '716090471', registry: true,
    map: (p, a) => p.replace(/^C:\/Users\/Administrator\/Documents\/Shadow of the Tomb Raider\/76561198676356199\//, `${HOME}/Documents/Shadow of the Tomb Raider/${id64(a)}/`).replace(/^C:\/Users\/Administrator\//, `${HOME}/`) },
  '242640': { name: 'Styx: Master of Shadows', account: '716090471', map: (p) => p.replace(/^C:\/Users\/Admin\//, `${HOME}/`) },
  '698670': { name: 'Scorn', account: '716090471', map: (p, a) => p.replace(/^C:\/Users\/Administrator\//, `${HOME}/`).replace(/^E:\/Games\/Steams\/userdata\/1444869293\/760\/remote\/698670\//, `${STEAM}/userdata/${a}/760/remote/698670/`) },
  '1659420': { name: 'Uncharted: Legacy of Thieves Collection', account: '716090471', base: 'Uncharted Legacy of Thieves Collection',
    map: (p, a, b) => p.replace(/^C:\/Users\/Administrator\/Saved Games\/Uncharted Legacy of Thieves Collection\/users\/1428737881\//, `${HOME}/Saved Games/Uncharted Legacy of Thieves Collection/users/${a}/`).replace(/^E:\/Games\/Steam\/steamapps\/common\/Uncharted Legacy of Thieves Collection\//, `${b}/`) },
  '2050650': { name: 'Resident Evil 4 (2023)', account: '716090471', base: 'RESIDENT EVIL 4  BIOHAZARD RE4',
    map: (p, a, b) => p.replace(/^E:\/Games\/Steam\/steamapps\/common\/RESIDENT EVIL 4 {2}BIOHAZARD RE4\//, `${b}/`).replace(/^E:\/Games\/Steams\/userdata\/1692070128\/2050650\/remote\//, `${STEAM}/userdata/${a}/2050650/remote/`) },
  '3764200': { name: 'Resident Evil Requiem', account: '716090471', base: 'RESIDENT EVIL requiem BIOHAZARD requiem',
    map: (p, a, b) => p.replace(/^E:\/Games\/Steam\/steamapps\/common\/RESIDENT EVIL requiem BIOHAZARD requiem\//, `${b}/`).replace(/^E:\/Games\/Steams\/userdata\/1693842789\/3764200\/remote\//, `${STEAM}/userdata/${a}/3764200/remote/`) },
  // two accounts in one pack: restored as is, and only for an account that is in the pack (76561199670075775)
  '2358720': { name: 'Black Myth: Wukong', account: String(76561199670075775n - 76561197960265728n), base: 'BlackMythWukong',
    map: (p, a, b) => p.replace(/^E:\/Games\/Steam\/steamapps\/common\/BlackMythWukong\//, `${b}/`) },
  '1057090': { name: 'Ori and the Will of the Wisps', account: '716090471', refuse: /chỉ chứa dữ liệu registry/ }, // pack = registry.reg only
};

// the pack's own file list, read independently of wcs.js: raw zip -> mapping.yaml -> [{ path, size }]
async function packList(appId, versionId) {
  const d = path.join(RAW, `${appId}-${versionId}`); fs.mkdirSync(d, { recursive: true });
  await r2.get(`users/639/games/steam-${appId}/versions/${versionId}.zip`, path.join(d, 'v.zip'));
  execFileSync(TAR, ['-xf', path.join(d, 'v.zip'), '-C', d]);
  const y = fs.readFileSync(walk(d).find((f) => /mapping\.yaml$/.test(f)), 'utf8').split(/\r?\n/);
  const out = [];
  y.forEach((l, i) => { const m = l.match(/^ {6}"(.+)":$/); if (m) out.push({ path: m[1], size: Number(y[i + 2].match(/size: (\d+)/)[1]) }); });
  fs.rmSync(d, { recursive: true, force: true });
  return out;
}

(async () => {
  assert.ok(!(await wcs.steamRunning()), 'close Steam before running this test');
  let versions = 0, filesTotal = 0;
  for (const [appId, g] of Object.entries(GAMES)) {
    const vs = await wcs.listVersions(null, appId);
    const base = g.base ? path.join(BASES, g.base) : null;
    for (const v of vs) {
      wipe();
      delete process.env['WCS_BASE_' + appId];
      if (base) { fs.mkdirSync(base, { recursive: true }); process.env['WCS_BASE_' + appId] = base; }
      if (g.refuse) { await rejects(wcs.restore(null, appId, v.versionId, { remembered: g.account }), g.refuse, `${appId} ${v.versionId} refused`); assert.strictEqual(walk(HOME).length + walk(STEAM).length, 0, 'refused = nothing written'); versions++; continue; }
      const want = await packList(appId, v.versionId);
      const r = await wcs.restore(null, appId, v.versionId, { remembered: g.account });
      assert.strictEqual(r.ludusavi, true); assert.strictEqual(r.account, g.account);
      assert.strictEqual(!!r.registry, !!g.registry, `${appId} registry flag`);
      assert.strictEqual(r.files, want.length, `${appId} ${v.versionId}: restored ${r.files} of ${want.length} files in the pack`);
      const expect = new Set();
      for (const f of want) {
        const dest = path.normalize(g.map(f.path, g.account, base));
        assert(dest.toLowerCase().startsWith(BOX.toLowerCase() + path.sep), `${f.path} is mapped by the test table (got ${dest})`);
        assert(fs.existsSync(dest), `${appId} ${v.versionId}: missing ${dest}`);
        assert.strictEqual(fs.statSync(dest).size, f.size, `size of ${dest}`);
        expect.add(dest.toLowerCase());
      }
      const written = [...walk(HOME), ...walk(STEAM), ...walk(BASES)].map((p) => p.toLowerCase());
      assert.deepStrictEqual(written.filter((p) => !expect.has(p)), [], `${appId} ${v.versionId}: nothing written besides the pack's files`);
      versions++; filesTotal += r.files;
    }
    console.log(`${appId} ${g.name}: ${vs.length} version(s) ${g.refuse ? 'refused (registry only), nothing written' : 'restored into the sandbox, every file at its expected place'}`);
  }
  console.log(`-> ${versions} versions, ${filesTotal} files checked`);

  // --- refusals on real packs ---
  wipe();
  const tr = (await wcs.listVersions(null, '750920'))[0], re4 = (await wcs.listVersions(null, '2050650'))[1], wk = (await wcs.listVersions(null, '2358720'))[0];
  delete process.env.WCS_BASE_2050650;
  console.log('game not installed ->', await rejects(wcs.restore(null, '2050650', re4.versionId, { remembered: '716090471' }), /game chưa cài/, 'install dir unknown'));
  fs.mkdirSync(path.join(BASES, 'Some Other Game'), { recursive: true }); process.env.WCS_BASE_2050650 = path.join(BASES, 'Some Other Game');
  console.log('other install dir  ->', await rejects(wcs.restore(null, '2050650', re4.versionId, { remembered: '716090471' }), /thư mục cài game trên máy này .* khác trong gói/, 'install dir name differs'));
  fs.mkdirSync(path.join(BASES, 'BlackMythWukong'), { recursive: true }); process.env.WCS_BASE_2358720 = path.join(BASES, 'BlackMythWukong');
  console.log('account not in pack->', await rejects(wcs.restore(null, '2358720', wk.versionId, { remembered: '716090471' }), /không có tài khoản đang dùng/, 'multi-account pack, other account'));
  assert.strictEqual(walk(HOME).length + walk(STEAM).length + walk(BASES).length, 0, 'the three refusals wrote nothing');

  // --- a local save of unknown origin is never replaced without asking ---
  wipe(); fs.rmSync(process.env.LOCALAPPDATA, { recursive: true, force: true });
  const game = path.join(HOME, 'Documents', 'Shadow of the Tomb Raider'), mine = path.join(game, id64('716090471'), 'save1.dat');
  fs.mkdirSync(path.dirname(mine), { recursive: true }); fs.writeFileSync(mine, 'LOCAL NEWER');
  let s = await wcs.sync(null, '750920', { remembered: '716090471' });
  assert.strictEqual(s.action, 'ask'); assert.strictEqual(fs.readFileSync(mine, 'utf8'), 'LOCAL NEWER');
  console.log('sync, unknown local->', s.action, s.options.map((o) => o.id).join(' / '), '(local save untouched)');
  const kept = []; const noPut = r2.put;
  r2.put = async (key) => { kept.push(key); }; // the replaced local save would go to the cloud first
  s = await wcs.sync(null, '750920', { remembered: '716090471', choice: tr.versionId });
  r2.put = noPut; assert(kept.length === 1 && /\/old-/.test(kept[0]));
  assert.strictEqual(s.action, 'restored'); assert.strictEqual(s.files, 8); assert.strictEqual(fs.statSync(mine).size, 98777);
  const bak = fs.readdirSync(path.dirname(game)).find((n) => /^Shadow of the Tomb Raider\.wcsbak-\d{14}$/.test(n));
  assert(bak && fs.readFileSync(path.join(path.dirname(game), bak, id64('716090471'), 'save1.dat'), 'utf8') === 'LOCAL NEWER', 'previous local folder kept as .wcsbak-*');
  console.log('user picked cloud  ->', s.action, s.files, 'files; previous local kept in', bak);
  s = await wcs.sync(null, '750920', { remembered: '716090471' });
  assert.strictEqual(s.action, 'skip');
  console.log('sync again         ->', s.action, s.reason);
  // another account: the account folder from the pack is renamed
  wipe();
  await wcs.restore(null, '750920', tr.versionId, { remembered: '123456789' });
  assert.strictEqual(fs.statSync(path.join(game, id64('123456789'), 'save2.dat')).size, 121499); assert(!fs.existsSync(path.join(game, '76561198676356199')));
  console.log('other account      -> SteamID64 folder renamed to', id64('123456789'));
  // restore and backup/status must agree on where the saves are: what the old pack restored is what status finds
  wipe();
  await wcs.restore(null, '750920', tr.versionId, { remembered: '716090471' });
  let st = await wcs.status('750920', { remembered: '716090471' });
  assert.strictEqual(st.files.length, 7, 'status sees the 7 files restored into the account folder (the .log beside it is not a save)');
  process.env.WCS_BASE_2358720 = path.join(BASES, 'BlackMythWukong'); fs.mkdirSync(process.env.WCS_BASE_2358720, { recursive: true });
  await wcs.restore(null, '2358720', wk.versionId, { remembered: GAMES['2358720'].account });
  const stw = await wcs.status('2358720', { remembered: GAMES['2358720'].account });
  assert.strictEqual(stw.files.length, 7, 'status sees the Wukong saves restored into the install dir');
  console.log('restore vs status  -> Tomb Raider', st.files.length, 'files, Wukong', stw.files.length, 'files visible to backup after restore');

  // --- hostile / unsupported packs (synthetic, built here; never uploaded) ---
  const sha1 = (b) => crypto.createHash('sha1').update(b).digest('hex');
  const mk = (files, { yaml, extra = {}, children = '[]', backups = 1 } = {}) => {
    const t = fs.mkdtempSync(path.join(BOX, 'syn-')), ex = path.join(t, 'x'), G = path.join(ex, 'Game');
    const body = Buffer.from('save');
    const entry = (p) => `      "${p}":\n        hash: ${sha1(body)}\n        size: ${body.length}\n`;
    const one = `  - name: "."\n    when: "2026-01-01T00:00:00Z"\n    os: windows\n    files:\n${Object.keys(files).map(entry).join('')}    registry:\n      hash: ~\n    children: ${children}\n`;
    fs.mkdirSync(G, { recursive: true });
    fs.writeFileSync(path.join(G, 'mapping.yaml'), yaml || `---\nname: Game\ndrives:\n  drive-C: "C:"\nbackups:\n${one.repeat(backups)}`);
    for (const [p, rel] of Object.entries({ ...files, ...extra })) { if (!rel) continue; const f = path.join(G, rel); fs.mkdirSync(path.dirname(f), { recursive: true }); fs.writeFileSync(f, rel.endsWith('!bad') ? 'evil' : body); }
    return [ex, t];
  };
  const ok = 'drive-C/Users/u/Documents/Game/save.dat';
  const cases = [
    ['path with ..', mk({ 'C:/Users/u/Documents/Game/../../../../Windows/x.dll': 'drive-C/Users/u/x.dll' }), /đường dẫn không hợp lệ/],
    ['file not in mapping.yaml', mk({ 'C:/Users/u/Documents/Game/save.dat': ok }, { extra: { x: 'drive-C/Users/u/Documents/Game/extra.exe' } }), /không có trong mapping\.yaml/],
    ['content differs from sha1', mk({ 'C:/Users/u/Documents/Game/save.dat': ok }, { yaml: `---\nname: Game\ndrives:\n  drive-C: "C:"\nbackups:\n  - name: "."\n    when: "x"\n    os: windows\n    files:\n      "C:/Users/u/Documents/Game/save.dat":\n        hash: ${'0'.repeat(40)}\n        size: 4\n    registry:\n      hash: ~\n    children: []\n` }), /sai size\/sha1/],
    ['unmappable location', mk({ 'C:/Windows/System32/x.dll': 'drive-C/Windows/System32/x.dll' }), /không ánh xạ được/],
    ['file straight in Documents', mk({ 'C:/Users/u/Documents/76561198676356199/save.dat': 'drive-C/Users/u/Documents/76561198676356199/save.dat' }), /quá sát gốc/],
    ['userdata of another app', mk({ 'C:/Steam/userdata/1/42/remote/s.dat': 'drive-C/Steam/userdata/1/42/remote/s.dat' }), /app khác/],
    ['differential chain', mk({ 'C:/Users/u/Documents/Game/save.dat': ok }, { children: '\n      - name: diff' }), /differential|không hiểu được/],
    ['two backups in one pack', mk({ 'C:/Users/u/Documents/Game/save.dat': ok }, { backups: 2 }), /2 bản backup/],
    ['unknown mapping.yaml line', mk({ 'C:/Users/u/Documents/Game/save.dat': ok }, { yaml: '---\nname: Game\nsurprise: true\n' }), /không hiểu được/],
  ];
  for (const [what, [ex, t], re] of cases) console.log(`synthetic: ${what.padEnd(26)} ->`, await rejects(wcs.ludusaviStage(ex, t, '999998'), re, what));
  const [ex, t] = mk({ 'C:/Users/u/Documents/Game/save.dat': ok });
  const good = await wcs.ludusaviStage(ex, t, '999998');
  assert.deepStrictEqual(good.manifest.ext, [{ p: '<home>/Documents/Game', file: false }]);
  console.log('synthetic: well-formed pack           -> staged as', JSON.stringify(good.manifest.ext));

  console.log('test_ludusavi OK');
})().catch((e) => { console.error(e); process.exitCode = 1; }).finally(() => fs.rmSync(BOX, { recursive: true, force: true }));
