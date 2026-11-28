// WCS - Weeboo Cloud Save. Port of D:\Ospace\Esta\Estalium\wcs\wcs.ps1 (+ wcs-watch.ps1) to the launcher.
// Rules kept from the original: check before write, never delete a version on our own (only the user's Xoá button does),
// Steam must be closed to restore,
// back up the local 'remote' folder before overwriting, drop remotecache.vdf so Steam rebuilds the index.
const fs = require('fs');
const path = require('path');
const os = require('os');
const https = require('https');
const crypto = require('crypto');
const { execFile } = require('child_process');

const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
const run = (cmd, args) => new Promise((resolve) =>
  execFile(cmd, args, { windowsHide: true, maxBuffer: 16 << 20 }, (err, stdout, stderr) =>
    resolve({ err, stdout: String(stdout || ''), stderr: String(stderr || '') })));
// bsdtar ships with Windows 10+; Compress-Archive dies at 2 GB ("Stream was too long", 13/10)
const TAR = process.env.WCS_TAR || path.join(process.env.WINDIR || 'C:\\Windows', 'System32', 'tar.exe'); // WCS_TAR: test seam, the dev box (Windows Lite) has no bsdtar
async function zipDir(stage, zip) {
  const r = await run(TAR, ['-a', '-cf', zip, '-C', stage, '.']);
  if (!fs.existsSync(zip) || !fs.statSync(zip).size) throw new Error('nén thất bại: ' + (r.stderr || r.stdout || (r.err && r.err.message) || '').slice(0, 200));
}
async function unzip(zip, dest) {
  fs.mkdirSync(dest, { recursive: true });
  const r = await run(TAR, ['-xf', zip, '-C', dest]);
  if (r.err) throw new Error('giải nén thất bại: ' + (r.stderr || r.err.message).slice(0, 200));
}

/* ---------- registry / steam ---------- */
async function regValue(key, name) {
  const r = await run('reg', ['query', key, '/v', name]);
  const m = r.stdout.match(new RegExp(name + '\\s+(REG_\\w+)\\s+(.*)'));
  if (!m) return null;
  const v = m[2].trim();
  return m[1] === 'REG_DWORD' ? String(parseInt(v, 16)) : v;
}

async function steamRoots() {
  if (process.env.WCS_STEAM_ROOT) return [process.env.WCS_STEAM_ROOT]; // test seam, like WCS_TAR: keeps tests out of the real Steam userdata
  const cands = [];
  const sp = await regValue('HKCU\\Software\\Valve\\Steam', 'SteamPath');
  if (sp) cands.push(sp.replace(/\//g, '\\'));
  const ip = await regValue('HKLM\\SOFTWARE\\WOW6432Node\\Valve\\Steam', 'InstallPath');
  if (ip) cands.push(ip);
  for (let c = 67; c <= 90; c++) { // C..Z, same folder names wcs.ps1 probes
    const d = String.fromCharCode(c) + ':\\';
    for (const s of ['Games\\Steams', 'Games\\Steam', 'Steams', 'Steam', 'Program Files (x86)\\Steam']) cands.push(d + s);
  }
  const out = [];
  for (const p of cands) {
    try { if (fs.existsSync(path.join(p, 'userdata')) && !out.some((x) => x.toLowerCase() === p.toLowerCase())) out.push(p); } catch {}
  }
  return out;
}

async function activeAccount() {
  const au = await regValue('HKCU\\Software\\Valve\\Steam\\ActiveProcess', 'ActiveUser');
  return au && au !== '0' ? au : null;
}

// loginusers.vdf maps Steam AccountName -> SteamID64; userdata folder = SteamID64 - 76561197960265728.
// Lets us know the account BEFORE Steam is started (the launcher knows the username from get-account).
async function accountByUsername(username) {
  if (!username) return null;
  for (const r of await steamRoots()) {
    let txt = '';
    try { txt = fs.readFileSync(path.join(r, 'config', 'loginusers.vdf'), 'utf8'); } catch { continue; }
    const re = /"(\d{17})"\s*\{[^}]*?"AccountName"\s+"([^"]+)"/g;
    let m;
    while ((m = re.exec(txt))) {
      if (m[2].toLowerCase() === String(username).toLowerCase()) return String(BigInt(m[1]) - 76561197960265728n);
    }
  }
  return null;
}

// Order (from wcs.ps1 Resolve-Account): registry -> username map -> remembered -> the only userdata dir that has <appid>.
async function resolveAccount(appId, { username, remembered } = {}) {
  const au = await activeAccount();
  if (au) return { account: au, how: 'steam' };
  const byName = await accountByUsername(username);
  if (byName) return { account: byName, how: 'loginusers' };
  if (remembered) return { account: String(remembered), how: 'remembered' };
  const cands = [];
  for (const r of await steamRoots()) {
    let dirs = [];
    try { dirs = fs.readdirSync(path.join(r, 'userdata')); } catch {}
    for (const a of dirs) if (fs.existsSync(path.join(r, 'userdata', a, String(appId))) && !cands.includes(a)) cands.push(a);
  }
  if (cands.length === 1) return { account: cands[0], how: 'only-dir' };
  return { account: null, how: cands.length > 1 ? `${cands.length} accounts have ${appId}` : 'unknown' };
}

async function gameDir(account, appId, create) {
  const roots = await steamRoots();
  for (const r of roots) {
    const g = path.join(r, 'userdata', String(account), String(appId));
    if (fs.existsSync(g)) return g;
  }
  if (!create || !roots.length) return null;
  // brand-new machine: pick the root where most other accounts have this app (wcs.ps1 New-GameDir)
  let best = roots[0], bestCount = -1;
  for (const r of roots) {
    let n = 0;
    try { n = fs.readdirSync(path.join(r, 'userdata')).filter((a) => fs.existsSync(path.join(r, 'userdata', a, String(appId)))).length; } catch {}
    if (n > bestCount) { bestCount = n; best = r; }
  }
  const g = path.join(best, 'userdata', String(account), String(appId));
  fs.mkdirSync(g, { recursive: true });
  return g;
}

/* ---------- save locations outside Steam Cloud (Ludusavi manifest, see gen_savepaths.js) ---------- */
// hand-added games missing from Ludusavi (kept here so re-running gen_savepaths.js does not drop them)
const SAVEPATHS = {
  ...require('./savepaths.json'),
  '4115450': ['<base>/ProjectPBZ/Saved/SaveGames'], // Phantom Blade Zero: saves inside the install dir
  // Horizon Forbidden West: Ludusavi says .../<storeUserId>, but the folder is the SteamID64, not our 32-bit id;
  // take the parent so the id folder rides in the zip and steamIdRemapper renames it on restore (10/11 MAY-229)
  '2420110': ['<winDocuments>/Horizon Forbidden West Complete Edition'],
  // Black Myth: Wukong: Ludusavi only lists the config folder; the saves are inside the install dir, one folder per
  // SteamID64 (seen in the old cloud pack). Parent folder, so the id folder is renamed on restore like PBZ (27/11)
  '2358720': ['<base>/b1/Saved/SaveGames', '<winLocalAppData>/b1/Saved/Config/Windows'],
};
const steamId64 = (account) => { try { return String(BigInt(account) + 76561197960265728n); } catch { return ''; } };
function placeholders(account, base) {
  // ponytail: <winDocuments> assumes the default Documents folder; a redirected Documents (OneDrive) is not resolved.
  return {
    '<home>': os.homedir(), '<winLocalAppData>': process.env.LOCALAPPDATA, '<winAppData>': process.env.APPDATA,
    '<winDocuments>': path.join(os.homedir(), 'Documents'), '<winProgramData>': process.env.ProgramData,
    '<winPublic>': process.env.PUBLIC, '<winDir>': process.env.WINDIR, '<storeUserId>': String(account),
    // Ludusavi's <storeUserId> means "the store's user id, in whatever form the game uses": some games name the folder
    // after the 32-bit account id (userdata style), others after the SteamID64 (Shadow of the Tomb Raider, 27/11).
    // expandManifestPath tries both; a path found under the 64-bit form is recorded with this placeholder.
    '<storeUserId64>': steamId64(account),
    ...(base ? { '<base>': base } : {}), // game install dir; absent when not installed -> paths using it are dropped
  };
}
// every steamapps folder: each Steam root plus the extra libraries in libraryfolders.vdf (rental PCs keep games on E:)
async function steamLibs() {
  const libs = [];
  for (const r of await steamRoots()) {
    libs.push(path.join(r, 'steamapps'));
    try { for (const m of fs.readFileSync(path.join(r, 'steamapps', 'libraryfolders.vdf'), 'utf8').matchAll(/"path"\s+"([^"]+)"/g)) libs.push(path.join(m[1].replace(/\\\\/g, '\\'), 'steamapps')); } catch {}
  }
  return [...new Set(libs)];
}
async function installDir(appId) {
  if (process.env['WCS_BASE_' + appId]) return process.env['WCS_BASE_' + appId]; // test seam, like WCS_TAR
  for (const lib of await steamLibs()) {
    try {
      const m = fs.readFileSync(path.join(lib, `appmanifest_${appId}.acf`), 'utf8').match(/"installdir"\s+"([^"]+)"/);
      if (m && fs.existsSync(path.join(lib, 'common', m[1]))) return path.join(lib, 'common', m[1]);
    } catch {}
  }
  return null;
}
// Expand one manifest path on this machine: substitute placeholders, expand '*' segments by listing directories.
// Returns [{ ph, abs }] for entries that exist; ph keeps the placeholders but has '*' replaced by the matched name,
// so a backup made here can be restored on a machine with a different user/account.
function expandManifestPath(p, account, base) {
  const ph = placeholders(account, base);
  const segs = p.split('/');
  let cands = [{ ph: '', abs: '' }];
  for (const seg of segs) {
    const next = [];
    for (const c of cands) {
      if (seg.includes('*')) {
        let names = [];
        try { names = fs.readdirSync(c.abs); } catch {}
        const re = new RegExp('^' + seg.replace(/[.+?^${}()|[\]\\]/g, '\\$&').replace(/\*/g, '.*') + '$', 'i');
        for (const n of names.filter((n) => re.test(n))) next.push({ ph: c.ph + '/' + n, abs: path.join(c.abs, n) });
      } else {
        if (ph[seg] === undefined && /^<\w+>$/.test(seg)) { next.length = 0; break; } // unknown placeholder: drop
        // <storeUserId>: the folder may be the 32-bit account id or the SteamID64; whichever exists is kept below
        for (const s of seg === '<storeUserId>' && ph['<storeUserId64>'] ? ['<storeUserId>', '<storeUserId64>'] : [seg]) {
          const real = ph[s] !== undefined ? ph[s] : s;
          next.push({ ph: c.ph ? c.ph + '/' + s : s, abs: c.abs ? path.join(c.abs, real) : real });
        }
      }
    }
    cands = next;
    if (!cands.length) break;
  }
  return cands.filter((c) => c.abs && fs.existsSync(c.abs));
}
// Everything that counts as this game's save on this machine: Steam Cloud 'remote' first, then manifest paths.
async function collect(account, appId) {
  const out = [];
  const dir = await gameDir(account, appId, false);
  if (dir && fs.existsSync(path.join(dir, 'remote'))) out.push({ key: 'remote', abs: path.join(dir, 'remote'), file: false });
  const paths = SAVEPATHS[String(appId)] || [];
  const base = paths.some((p) => p.startsWith('<base>')) ? await installDir(appId) : null;
  for (const p of paths) {
    for (const m of expandManifestPath(p, account, base)) out.push({ key: m.ph, abs: m.abs, file: fs.statSync(m.abs).isFile() });
  }
  return out.map((s) => ({ ...s, files: s.file ? [{ rel: path.basename(s.abs), abs: s.abs, ...stat(s.abs) }] : walk(s.abs) }));
}
const stat = (p) => { const st = fs.statSync(p); return { size: st.size, mtime: st.mtimeMs }; };
const resolvePh = (phPath, account, base) => { const ph = placeholders(account, base); return phPath.split('/').map((s) => (ph[s] !== undefined ? ph[s] : s)).join('\\'); };
// UE/Steam saves live under ...\SaveGames\Steam\<SteamID64>\; a rental account has a different SteamID64 each time,
// so the backup's id folder must be renamed to the current account or the game reads an empty folder (29/10 PBZ MAY#45).
// Only remap when the backup has exactly one such folder, so a pack with several accounts is left untouched.
const STEAM_ID_RE = /^7656119\d{10}$/; // individual SteamID64 (AccountID32 + 76561197960265728)
function steamIdRemapper(rels, curSteamId64) {
  const ids = [...new Set(rels.flatMap((r) => r.split('\\').filter((s) => STEAM_ID_RE.test(s))))];
  if (ids.length !== 1 || ids[0] === curSteamId64) return (rel) => rel;
  return (rel) => rel.split('\\').map((s) => (s === ids[0] ? curSteamId64 : s)).join('\\');
}

function walk(dir) {
  const out = [];
  const rec = (d, rel) => {
    let entries = [];
    try { entries = fs.readdirSync(d, { withFileTypes: true }); } catch { return; }
    for (const e of entries) {
      const r = rel ? rel + '\\' + e.name : e.name;
      if (e.isDirectory()) rec(path.join(d, e.name), r);
      else { const st = fs.statSync(path.join(d, e.name)); out.push({ rel: r, abs: path.join(d, e.name), size: st.size, mtime: st.mtimeMs }); }
    }
  };
  rec(dir, '');
  return out;
}
const newest = (files) => files.reduce((a, f) => (!a || f.mtime > a.mtime ? f : a), null);

async function steamRunning() {
  const r = await run('tasklist', ['/FI', 'IMAGENAME eq steam.exe', '/NH']);
  return /steam\.exe/i.test(r.stdout);
}
async function gameRunning(appId) {
  return (await regValue(`HKCU\\Software\\Valve\\Steam\\Apps\\${appId}`, 'Running')) === '1';
}
// every Steam app currently running (one rental account owns many games; the user may start any of them from Steam)
async function runningApps() {
  const r = await run('reg', ['query', 'HKCU\\Software\\Valve\\Steam\\Apps', '/s', '/v', 'Running']);
  const out = [];
  let cur = null;
  for (const line of r.stdout.split(/\r?\n/)) {
    const k = line.match(/\\Apps\\(\d+)\s*$/); if (k) { cur = k[1]; continue; }
    if (cur && /Running\s+REG_DWORD\s+0x1\b/.test(line)) out.push(cur);
  }
  return out;
}
// installed Steam games: appmanifest_<id>.acf under every library folder -> { id: name }
// installed games the current Steam account has actually run (userdata/<acct>/<appid> exists); rental machines
// (RevoltG) ship 340 preinstalled games, so the raw appmanifest list is noise
async function installedApps(opts = {}) {
  const out = {};
  const roots = await steamRoots();
  const { account } = await resolveAccount(null, opts);
  const ran = (id) => account && roots.some((r) => fs.existsSync(path.join(r, 'userdata', account, id)));
  for (const lib of await steamLibs()) {
    let names = []; try { names = fs.readdirSync(lib); } catch { continue; }
    for (const n of names) {
      const m = n.match(/^appmanifest_(\d+)\.acf$/); if (!m || m[1] === '228980' || !ran(m[1])) continue; // 228980 = Steamworks redistributables
      try { const t = fs.readFileSync(path.join(lib, n), 'utf8'); const nm = t.match(/"name"\s+"([^"]+)"/); out[m[1]] = nm ? nm[1] : m[1]; } catch {}
    }
  }
  return out;
}

/* ---------- API ---------- */
// Blob/CDN hiccups: retry like curl --retry
async function retry(fn, tries = 4) {
  let last;
  for (let i = 0; i < tries; i++) {
    try { return await fn(); } catch (e) { last = e; await sleep(3000); }
  }
  throw last;
}

// Saves live on Vercel Blob since 2026-10-15: weeboo-cloud-save.onrender.com is Weeboo's own service and they
// suspended it (503 x-render-routing: suspend-by-user). Layout: wcs/save/<appid>/<versionId>.zip, never deleted.
// versionId = <utc stamp>-<sha256 prefix>, so the list API alone gives {versionId, createdAtUtc, sizeBytes, sha256}.
// 2026-10-19: storage is the user's own Cloudflare R2 bucket (weeboo-cloud-saves) - the same bucket Weeboo's Render
// API wrote to, so every old version is still there under users/639/games/<repo>/{versions,metadata}/<versionId>.*
const r2 = require('./r2');
const R2_USER = 'users/639/games';
const spath = (appId, name) => `${R2_USER}/steam-${appId}/versions/${name}`;
async function listVersions(token, appId) {
  const out = [];
  for (const x of await retry(() => r2.list(spath(appId, '')), 3)) {
    const m = x.key.match(/\/(\d{8}T\d{6}\d*Z-[0-9a-f]{8})\.zip$/);
    if (m) out.push({ versionId: m[1], createdAtUtc: x.lastModified, sizeBytes: x.size, sha256: null });
  }
  // fallback source: manual packs on the public GitHub release "saves" (made with pack_manual_save.js while the
  // Blob store was suspended, 17/10). Asset name steam-<appid>-<versionId>.zip, versionId = manual-<date>Z-<sha8>.
  try {
    const r = await blobReq('GET', 'https://api.github.com/repos/thienauris/weeboo-launcher/releases/tags/saves', { headers: { 'User-Agent': 'weeboo-launcher' } });
    for (const a of JSON.parse(r.text).assets || []) {
      const m = a.name.match(new RegExp('^steam-' + appId + '-(manual-[0-9]{8}Z-[0-9a-f]{8})[.]zip$'));
      if (m) out.push({ versionId: m[1], createdAtUtc: a.updated_at, sizeBytes: a.size, sha256: null, url: a.browser_download_url });
    }
  } catch {}
  return out.sort((x, y) => (x.versionId < y.versionId ? 1 : -1)); // newest first, like the old API
}

// apps that have at least one save on R2 (e.g. Dying Light played on the Hellblade account, not in the library and not
// installed on this machine) -> { appId: name }; names from the public Steam store API, cached for the process
// names are also cached on R2 (users/639/appnames.json): the store API does not answer from rental machines (20/10)
const NAMES_KEY = 'users/639/appnames.json';
let appNames = null;
async function cloudApps() {
  const ids = new Set();
  for (const x of await retry(() => r2.list(`${R2_USER}/steam-`), 3)) { const m = x.key.match(/\/steam-(\d+)\/versions\/.+\.zip$/); if (m && m[1] !== '999999') ids.add(m[1]); } // 999999 = test_wcs fake app
  // a game with only a shader pack (no save yet) must still be pickable on a fresh machine to press "Tải shader về"
  for (const x of await retry(() => r2.list(`${R2_USER}/shader-`), 3)) { const m = x.key.match(/\/shader-(\d+)\/[^/]+\/[^/]+\.zip$/); if (m && m[1] !== '999999') ids.add(m[1]); }
  if (!appNames) { try { appNames = JSON.parse((await r2.get(NAMES_KEY)).text); } catch { appNames = {}; } }
  let learned = false;
  await Promise.all([...ids].filter((id) => !appNames[id]).map(async (id) => {
    try { const r = await blobReq('GET', `https://store.steampowered.com/api/appdetails?appids=${id}&filters=basic`); appNames[id] = JSON.parse(r.text)[id].data.name; learned = true; } catch {}
  }));
  if (learned) r2.req('PUT', NAMES_KEY, { body: JSON.stringify(appNames), headers: { 'content-type': 'application/json' } }).catch(() => {});
  return Object.fromEntries([...ids].map((id) => [id, appNames[id] || `App ${id}`]));
}

async function downloadVersion(token, appId, versionId, dest) {
  if (versionId.startsWith('manual-')) {
    const url = `https://github.com/thienauris/weeboo-launcher/releases/download/saves/steam-${appId}-${versionId}.zip`;
    await retry(() => blobReq('GET', url, { toFile: dest }), 3); // GitHub answers 302 to a CDN: follow it
    return dest;
  }
  await retry(() => r2.get(spath(appId, versionId + '.zip'), dest), 3);
  return dest;
}

const sha256 = (file) => crypto.createHash('sha256').update(fs.readFileSync(file)).digest('hex');

// Upload one save zip, return the NEW versionId.
async function sendSave(token, appId, zip) {
  const versionId = `${new Date().toISOString().replace(/[-:.]/g, '').slice(0, 15)}${String(Date.now() % 1000).padStart(3, '0')}Z-${sha256(zip).slice(0, 8)}`;
  await retry(() => r2.put(spath(appId, versionId + '.zip'), zip), 3);
  return versionId;
}

// User-requested deletes (29/10): the launcher itself still never deletes a save version on its own.
// appId/versionId come from the renderer: validate, or a bad value widens the prefix (e.g. 'steam-' = every game).
const checkIds = (appId, versionId) => {
  if (!/^\d+$/.test(String(appId))) throw new Error(`appId không hợp lệ: ${appId}`);
  if (versionId !== undefined && !/^[\w.-]+$/.test(String(versionId))) throw new Error(`versionId không hợp lệ: ${versionId}`);
};
async function deleteVersion(appId, versionId) {
  checkIds(appId, versionId);
  if (versionId.startsWith('manual-')) throw new Error('bản manual nằm trên GitHub Release "saves", launcher không xoá được');
  const pre = `${R2_USER}/steam-${appId}/`;
  // the zip plus the old Render API metadata/<versionId>.* sidecar, if any
  const keys = (await retry(() => r2.list(pre), 3)).map((x) => x.key).filter((k) => k === `${pre}versions/${versionId}.zip` || k.startsWith(`${pre}metadata/${versionId}.`));
  if (!keys.length) throw new Error(`không thấy bản ${versionId} trên đám mây`);
  for (const k of keys) await retry(() => r2.del(k), 3);
  return { deleted: keys.length };
}
// every save version and shader pack of one game -> it drops out of cloudApps (manual GitHub packs stay, not listed there)
async function deleteApp(appId) {
  checkIds(appId);
  const keys = [];
  for (const pre of [`${R2_USER}/steam-${appId}/`, `${R2_USER}/shader-${appId}/`]) keys.push(...(await retry(() => r2.list(pre), 3)).map((x) => x.key));
  for (const k of keys) await retry(() => r2.del(k), 3);
  return { deleted: keys.length };
}

/* ---------- commands ---------- */
async function status(appId, opts) {
  const { account, how } = await resolveAccount(appId, opts);
  if (!account) return { account: null, how, files: [], newest: null, dir: null };
  const sources = await collect(account, appId);
  const files = sources.flatMap((s) => s.files);
  return { account, how, dir: sources.map((s) => s.abs).join(' ; '), files: files.map((f) => ({ rel: f.rel, size: f.size, mtime: f.mtime })), newest: newest(files) };
}

// Zip layout: remote/ (Steam Cloud) + ext/<i>/ (manifest paths) + wcs.json {ext:[{p,file}]} mapping i -> placeholder path.
async function backup(token, appId, opts) {
  const { account } = await resolveAccount(appId, opts);
  if (!account) throw new Error('không xác định được account Steam (mở Steam qua nút Chơi một lần)');
  const sources = (await collect(account, appId)).filter((s) => s.files.length);
  if (!sources.length) throw new Error('không thấy file save nào (userdata/remote rỗng và không có thư mục save ngoài)');
  // ponytail: no per-game slot-size floor (wcs -GoodSlot); a fresh "new game" save can be uploaded. Versions are never deleted, so recoverable.
  const tmp = fs.mkdtempSync(path.join(os.tmpdir(), 'wcs-backup-'));
  const stage = path.join(tmp, 'stage');
  const zip = path.join(tmp, 'up.zip');
  try {
    const ext = [];
    for (const s of sources) {
      let dest;
      if (s.key === 'remote') dest = path.join(stage, 'remote');
      else { dest = path.join(stage, 'ext', String(ext.length)); ext.push({ p: s.key, file: s.file }); }
      if (s.file) { fs.mkdirSync(dest, { recursive: true }); fs.copyFileSync(s.abs, path.join(dest, path.basename(s.abs))); }
      else fs.cpSync(s.abs, dest, { recursive: true });
    }
    fs.writeFileSync(path.join(stage, 'wcs.json'), JSON.stringify({ ext, appId: String(appId), account }));
    await zipDir(stage, zip);
    const versionId = await sendSave(token, appId, zip);
    return { versionId, files: sources.reduce((n, s) => n + s.files.length, 0), bytes: fs.statSync(zip).size, account };
  } finally { fs.rmSync(tmp, { recursive: true, force: true }); }
}

// What the zip of one version must hash to -> { sha, sizeBytes, from }.
// Versions written by Weeboo's old Render API (everything before 2026-10) end in a RANDOM 8-hex id, not a sha256
// prefix; their real hash is in the sidecar metadata/<versionId>.json {Sha256, SizeBytes}. Versions written by this
// launcher (sendSave) and the manual GitHub packs have no sidecar and end in the first 8 hex of the zip's sha256.
// Only a 404 means "no sidecar": any other failure throws, so a network hiccup never downgrades the check.
async function expectedHash(appId, versionId) {
  if (!versionId.startsWith('manual-')) {
    let text = null;
    try { text = (await retry(() => r2.get(`${R2_USER}/steam-${appId}/metadata/${versionId}.json`).catch((e) => { if (/R2 HTTP 404/.test(e.message)) return { text: null }; throw e; }), 3)).text; }
    catch (e) { throw new Error(`không đọc được metadata của bản ${versionId}: ${e.message} - không ghi gì`); }
    if (text !== null) {
      let m = null; try { m = JSON.parse(text); } catch {}
      const sha = m && String(m.Sha256 || m.sha256 || '').toLowerCase();
      if (!sha || !/^[0-9a-f]{64}$/.test(sha)) throw new Error(`metadata của bản ${versionId} không có sha256 hợp lệ - không ghi gì`);
      const sz = m.SizeBytes ?? m.sizeBytes;
      return { sha, sizeBytes: sz == null ? null : Number(sz), from: 'metadata' };
    }
  }
  return { sha: versionId.split('-').pop().toLowerCase(), sizeBytes: null, from: 'versionId' };
}
// Throws a message naming exactly what differs (size, sha256 or both) with both values.
function verifyZip(versionId, size, hash, listedSize, want) {
  const bad = [];
  if (size !== Number(listedSize)) bad.push(`size tải về ${size} byte ≠ cloud ${listedSize} byte`);
  if (want.sizeBytes != null && size !== want.sizeBytes) bad.push(`size tải về ${size} byte ≠ metadata ${want.sizeBytes} byte`);
  if (!/^[0-9a-f]{8,64}$/.test(want.sha) || !hash.startsWith(want.sha)) bad.push(`sha256 tải về ${hash.slice(0, 16)}… ≠ ${want.from === 'metadata' ? 'metadata' : 'mã trong tên bản'} ${want.sha.slice(0, 16)}${want.sha.length > 16 ? '…' : ''}`);
  if (bad.length) throw new Error(`bản ${versionId} không khớp: ${bad.join('; ')} - không ghi gì`);
}

/* ---------- Ludusavi packs (written by the old Weeboo client, everything on R2 before 2026-10) ---------- */
// What the real packs hold (46 versions of 8 games, checked 27/11): <Game>/mapping.yaml plus EITHER one nested
// <Game>/backup-<stamp>.zip ("zip" format) OR the files directly under <Game>/drive-X/... ("simple" format, backup
// name "."). Always exactly one full backup, never a differential child. Files are stored under drive-X/<the absolute
// path on the machine that made the pack>; some zips also carry registry.reg (HKCU settings of the game).
// mapping.yaml lists every file with its size and sha1.
// The pack is re-staged into the wcs.json layout (remote/ + ext/<i>/ + manifest) so restore() and sync() treat it like
// any other version. Nothing is ever written to a path copied from the pack: every file must match one of these
// rules, otherwise the whole restore is refused.
//   .../userdata/<any account>/<this appId>/remote/...  -> Steam Cloud 'remote' folder of the CURRENT account
//   .../userdata/<any account>/760/remote/<this appId>/... -> Steam screenshot folder of this game, CURRENT account
//   .../steamapps/common/<install dir>/...               -> <base>  (this machine's install dir; its folder name must match)
//   X:/Users/Public/...                                  -> <winPublic>
//   X:/Users/<any user>/...                              -> <home>
//   X:/ProgramData/...                                   -> <winProgramData>
// Account folders (a SteamID64 anywhere, or the number sitting where the game's manifest path has <storeUserId>) are
// replaced by LUD_ID and resolved to the current account at restore. A pack holding several accounts is restored
// as is, and only when one of them is the current account.
// registry.reg is NOT restored (the launcher does not write the registry): the result carries registry:true so the UI
// says so, and a pack with nothing but registry data is refused.
const LUD_ID = '__WCS_ACCOUNT_ID__';
const SEG_OK = /^[^<>:"|?*\\/\x00-\x1f]+$/; // one Windows path segment: no separators, drive colons, wildcards
const sha1 = (file) => crypto.createHash('sha1').update(fs.readFileSync(file)).digest('hex');
const inside = (parent, child) => { const p = path.resolve(parent), c = path.resolve(child); return c.toLowerCase().startsWith(p.toLowerCase() + path.sep); };
const ludRefuse = (why) => new Error(`gói Ludusavi: ${why} - không ghi gì`);

// mapping.yaml as Ludusavi (serde_yaml) writes it; any line outside this fixed shape refuses the pack.
function parseLudusaviMapping(text) {
  const unq = (s) => {
    s = s.trim();
    if (s.startsWith('"')) return JSON.parse(s);
    if (s.startsWith("'")) return s.slice(1, -1).replace(/''/g, "'");
    return s;
  };
  const out = { drives: {}, backups: [] };
  let sec = '', b = null, file = null, m;
  for (const line of text.split(/\r?\n/)) {
    if (!line.trim() || line === '---' || /^name:/.test(line)) continue;
    if (/^drives:\s*(\{\})?\s*$/.test(line)) { sec = 'drives'; continue; }
    if (/^backups:\s*$/.test(line)) { sec = 'backups'; continue; }
    if (sec === 'drives' && (m = line.match(/^ {2}([\w-]+):\s*(.+)$/))) { out.drives[m[1]] = unq(m[2]); continue; }
    if (sec !== 'drives' && sec !== '' && (m = line.match(/^ {2}- name:\s*(.+)$/))) { b = { name: unq(m[1]), os: '', files: [], registry: false, children: false }; out.backups.push(b); file = null; sec = 'backup'; continue; }
    if (b && /^ {4}when:/.test(line)) continue;
    if (b && (m = line.match(/^ {4}os:\s*(.+)$/))) { b.os = unq(m[1]); continue; }
    if (b && /^ {4}files:\s*(\{\})?\s*$/.test(line)) { sec = 'files'; continue; }
    if (b && /^ {4}registry:\s*$/.test(line)) { sec = 'registry'; continue; }
    if (b && (m = line.match(/^ {4}children:\s*(\[\])?\s*$/))) { if (!m[1]) b.children = true; sec = 'children'; continue; }
    if (sec === 'registry' && (m = line.match(/^ {6}hash:\s*(.+)$/))) { b.registry = m[1].trim() !== '~'; continue; }
    if (sec === 'files' && (m = line.match(/^ {6}(\S.*):\s*$/))) { file = { path: unq(m[1]), hash: null, size: null }; b.files.push(file); continue; }
    if (sec === 'files' && file && (m = line.match(/^ {8}hash:\s*([0-9a-f]{40})\s*$/))) { file.hash = m[1]; continue; }
    if (sec === 'files' && file && (m = line.match(/^ {8}size:\s*(\d+)\s*$/))) { file.size = Number(m[1]); continue; }
    throw ludRefuse(`mapping.yaml có dòng không hiểu được ("${line.trim().slice(0, 60)}")`);
  }
  return out;
}

// the game's manifest paths, re-rooted the way the pack rules above root files -> [[root, seg, seg, ...]]
function ludManifestPaths(appId) {
  const first = { '<winDocuments>': ['<home>', 'Documents'], '<winAppData>': ['<home>', 'AppData', 'Roaming'], '<winLocalAppData>': ['<home>', 'AppData', 'Local'],
    '<home>': ['<home>'], '<base>': ['<base>'], '<winPublic>': ['<winPublic>'], '<winProgramData>': ['<winProgramData>'] };
  return (SAVEPATHS[String(appId)] || []).map((p) => { const s = p.split('/'); return first[s[0]] ? [...first[s[0]], ...s.slice(1)] : null; }).filter(Boolean);
}

async function ludusaviStage(ex, tmp, appId) {
  const maps = walk(ex).filter((f) => /(^|\\)mapping\.yaml$/i.test(f.rel));
  if (!maps.length) return null;
  if (maps.length > 1 || maps[0].rel.split('\\').length !== 2) throw ludRefuse('mapping.yaml không nằm ở <Game>/mapping.yaml');
  const G = path.dirname(maps[0].abs);
  const map = parseLudusaviMapping(fs.readFileSync(maps[0].abs, 'utf8'));
  if (map.backups.length !== 1) throw ludRefuse(`có ${map.backups.length} bản backup trong một gói (chỉ hỗ trợ đúng 1 bản full)`);
  const b = map.backups[0];
  if (b.children) throw ludRefuse('có bản differential (children) - chưa hỗ trợ');
  if (b.os && b.os !== 'windows') throw ludRefuse(`bản backup của hệ điều hành "${b.os}"`);
  let root = G;
  if (b.name !== '.') {
    if (!/^backup-[\w.-]+\.zip$/.test(b.name) || !fs.existsSync(path.join(G, b.name))) throw ludRefuse(`không thấy file backup "${b.name}"`);
    root = path.join(tmp, 'l');
    await unzip(path.join(G, b.name), root); // bsdtar refuses '..' and absolute member names on extract
  }
  const hasRegistry = fs.existsSync(path.join(root, 'registry.reg'));
  if (b.registry !== hasRegistry) throw ludRefuse('mapping.yaml và registry.reg không khớp nhau');

  // 1. the extracted tree must be exactly what mapping.yaml lists: same paths, sizes and sha1
  const actual = new Map(walk(root).filter((f) => f.rel !== 'registry.reg' && !(root === G && (/^mapping\.yaml$/i.test(f.rel) || /^backup-[^\\]*\.zip$/i.test(f.rel)))).map((f) => [f.rel.toLowerCase(), f]));
  const drive = Object.fromEntries(Object.entries(map.drives).map(([k, v]) => [String(v).toLowerCase(), k]));
  const files = [];
  for (const f of b.files) {
    const m = String(f.path).match(/^([A-Za-z]:)\/(.+)$/);
    const seg = m ? m[2].split('/') : [];
    const dk = m && drive[m[1].toLowerCase()];
    if (!m || !dk || !/^drive-[\w-]+$/.test(dk) || seg.some((s) => !SEG_OK.test(s) || s === '.' || s === '..' || s === LUD_ID))
      throw ludRefuse(`đường dẫn không hợp lệ trong mapping.yaml ("${String(f.path).slice(0, 80)}")`);
    const rel = [dk, ...seg].join('\\');
    const a = actual.get(rel.toLowerCase());
    if (!a) throw ludRefuse(`thiếu file "${f.path}" so với mapping.yaml`);
    if (!inside(root, a.abs)) throw ludRefuse(`file "${f.path}" nằm ngoài gói`);
    if (a.size !== f.size || (f.hash && sha1(a.abs) !== f.hash)) throw ludRefuse(`file "${f.path}" sai size/sha1 so với mapping.yaml`);
    actual.delete(rel.toLowerCase());
    files.push({ src: a.abs, seg, orig: f.path });
  }
  if (actual.size) throw ludRefuse(`có ${actual.size} file không có trong mapping.yaml (vd "${[...actual.values()][0].rel}")`);
  if (!files.length) throw ludRefuse(hasRegistry ? 'gói chỉ chứa dữ liệu registry (registry.reg), không có file save nào; launcher không khôi phục registry' : 'gói không có file nào');

  // 2. root every file by the rules above
  let baseDir = null;
  for (const f of files) {
    const low = f.seg.map((s) => s.toLowerCase());
    const u = low.indexOf('userdata'), c = low.indexOf('common');
    if (u >= 0 && /^\d+$/.test(f.seg[u + 1] || '') && f.seg[u + 2] === '760' && low[u + 3] === 'remote' && f.seg[u + 4] === String(appId) && f.seg.length > u + 5) {
      f.root = 'shots'; f.rest = f.seg.slice(u + 5); // Steam screenshot library (app 760) of this game
    } else if (u >= 0 && /^\d+$/.test(f.seg[u + 1] || '') && /^\d+$/.test(f.seg[u + 2] || '')) {
      if (f.seg[u + 2] !== String(appId) || low[u + 3] !== 'remote' || f.seg.length < u + 5) throw ludRefuse(`"${f.orig}" là dữ liệu Steam userdata của app khác hoặc nằm ngoài thư mục remote`);
      f.root = 'remote'; f.rest = f.seg.slice(u + 4);
    } else if (c >= 1 && low[c - 1] === 'steamapps' && f.seg.length > c + 2) {
      if (baseDir && baseDir.toLowerCase() !== low[c + 1]) throw ludRefuse('file nằm trong hai thư mục cài game khác nhau');
      baseDir = f.seg[c + 1]; f.root = '<base>'; f.rest = f.seg.slice(c + 2);
    } else if (low[0] === 'users' && f.seg.length > 2) { f.root = low[1] === 'public' ? '<winPublic>' : '<home>'; f.rest = f.seg.slice(2); }
    else if (low[0] === 'programdata' && f.seg.length > 1) { f.root = '<winProgramData>'; f.rest = f.seg.slice(1); }
    else throw ludRefuse(`không ánh xạ được "${f.orig}" sang máy này (không thuộc thư mục người dùng, thư mục cài game hay Steam userdata)`);
  }

  // 3. account folders: SteamID64 anywhere, or the number where the manifest has <storeUserId>; folders only
  const mpaths = ludManifestPaths(appId);
  const ids = new Set();
  for (const f of files) {
    f.idAt = new Set();
    if (f.root === 'remote' || f.root === 'shots') continue;
    f.rest.forEach((s, j) => { if (j < f.rest.length - 1 && STEAM_ID_RE.test(s)) f.idAt.add(j); });
    for (const mp of mpaths.filter((x) => x[0] === f.root)) {
      for (let j = 0; j < mp.length - 1 && j < f.rest.length - 1; j++) {
        const ms = mp[j + 1];
        if (ms === '<storeUserId>') { if (/^\d+$/.test(f.rest[j])) f.idAt.add(j); else break; }
        else if (!new RegExp('^' + ms.replace(/[.+?^${}()|[\]\\]/g, '\\$&').replace(/\*/g, '.*') + '$', 'i').test(f.rest[j])) break;
      }
    }
    for (const j of f.idAt) ids.add(f.rest[j]);
  }
  const single = ids.size === 1 ? [...ids][0] : null;
  if (single) for (const f of files) for (const j of f.idAt) f.rest[j] = LUD_ID;

  // 4. stage. User-profile files: one entry per game folder, never wider (restore copies the existing dest to
  //    .wcsbak-* first). Install-dir files: one entry per FILE, so that backup copy is the file, not game data.
  const stage = path.join(tmp, 's');
  const groups = new Map(); // placeholder path -> { i, file }
  let remote = false, shots = false;
  for (const f of files) {
    let to;
    if (f.root === 'remote') { remote = true; to = path.join(stage, 'remote', ...f.rest); }
    else if (f.root === 'shots') { shots = true; to = path.join(stage, 'shots', ...f.rest); }
    else {
      const depth = f.root === '<base>' ? Infinity : f.root === '<winProgramData>' ? 1 : /^appdata$/i.test(f.rest[0]) || /^my games$/i.test(f.rest[1] || '') ? 3 : 2;
      if (f.root !== '<base>' && [...f.idAt].some((j) => j < depth)) throw ludRefuse(`thư mục tài khoản nằm quá sát gốc trong "${f.orig}"`);
      const isFile = f.rest.length <= depth;
      const key = f.root + '/' + (isFile ? f.rest : f.rest.slice(0, depth)).join('/');
      if (groups.has(key) && isFile) throw ludRefuse(`hai file trùng đích "${key}"`);
      if (!groups.has(key)) groups.set(key, { i: groups.size, file: isFile });
      to = path.join(stage, 'ext', String(groups.get(key).i), ...(isFile ? [f.rest[f.rest.length - 1]] : f.rest.slice(depth)));
    }
    if (!inside(stage, to)) throw ludRefuse(`"${f.orig}" thoát khỏi thư mục tạm`);
    fs.mkdirSync(path.dirname(to), { recursive: true });
    fs.renameSync(f.src, to); // same temp volume; keeps the mtime sync compares
  }
  return { src: stage, manifest: { ludusavi: true, ext: [...groups].map(([p, g]) => ({ p, file: g.file })), remote, shots, registry: hasRegistry, baseDir,
    idKind: single ? (STEAM_ID_RE.test(single) ? 'id64' : 'id32') : null, idFrom: single, ids: ids.size > 1 ? [...ids] : null } };
}
// where a staged Ludusavi pack goes on this machine for this account -> { remote, entries: [{ i, dest, file }], map }
async function ludusaviTargets(appId, account, manifest, create) {
  const cur64 = String(BigInt(account) + 76561197960265728n);
  if (manifest.ids && !manifest.ids.includes(String(account)) && !manifest.ids.includes(cur64))
    throw ludRefuse(`gói chứa save của ${manifest.ids.length} tài khoản (${manifest.ids.join(', ')}), không có tài khoản đang dùng (${account} / ${cur64})`);
  const map = (s) => (s === LUD_ID ? (manifest.idKind === 'id64' ? cur64 : String(account)) : s);
  let base = null;
  if (manifest.baseDir) {
    base = await installDir(appId);
    if (!base) throw new Error('game chưa cài trên máy này - không biết thư mục để khôi phục save');
    if (path.basename(base).toLowerCase() !== manifest.baseDir.toLowerCase()) throw ludRefuse(`thư mục cài game trên máy này ("${path.basename(base)}") khác trong gói ("${manifest.baseDir}")`);
  }
  const entries = manifest.ext.map((e, i) => {
    const segs = e.p.split('/').map(map);
    const rootAbs = resolvePh(segs[0], account, base), dest = resolvePh(segs.join('/'), account, base);
    if (!rootAbs || !path.isAbsolute(rootAbs) || !inside(rootAbs, dest)) throw ludRefuse(`đích "${e.p}" không nằm trong thư mục cho phép`);
    return { i, dest, file: !!e.file };
  });
  const dir = manifest.remote || manifest.shots ? await gameDir(account, appId, create) : null;
  return { remote: dir && manifest.remote ? path.join(dir, 'remote') : null, shots: dir && manifest.shots ? path.join(path.dirname(dir), '760', 'remote', String(appId)) : null, entries, map };
}

// Download + verify + extract one version into a temp dir; returns { src, files, tmp, meta }.
async function fetchVersion(token, appId, versionId) {
  const meta = (await listVersions(token, appId)).find((v) => v.versionId === versionId);
  if (!meta) throw new Error(`không thấy version ${versionId} trên cloud`);
  const want = await expectedHash(appId, versionId);
  const tmp = fs.mkdtempSync(path.join(os.tmpdir(), 'wcs-restore-'));
  const zip = path.join(tmp, 'v.zip');
  try {
    await downloadVersion(token, appId, versionId, zip);
    verifyZip(versionId, fs.statSync(zip).size, sha256(zip), meta.sizeBytes, want);
  } catch (e) {
    fs.rmSync(tmp, { recursive: true, force: true });
    throw e;
  }
  const ex = path.join(tmp, 'x');
  await unzip(zip, ex);
  // four layouts: wcs.json (remote/ + ext/<i>/), Ludusavi (mapping.yaml), nested 'remote' folder (old wcs), or files flat at the root
  if (fs.existsSync(path.join(ex, 'wcs.json'))) {
    const manifest = JSON.parse(fs.readFileSync(path.join(ex, 'wcs.json'), 'utf8'));
    const files = walk(ex).filter((f) => f.rel !== 'wcs.json');
    if (!files.length) {
      fs.rmSync(tmp, { recursive: true, force: true });
      throw new Error('gói không có file nào - từ chối khôi phục');
    }
    return { src: ex, files, tmp, meta, manifest };
  }
  let lud = null;
  try { lud = await ludusaviStage(ex, tmp, appId); } catch (e) { fs.rmSync(tmp, { recursive: true, force: true }); throw e; }
  if (lud) return { src: lud.src, files: walk(lud.src), tmp, meta, manifest: lud.manifest };
  const dirs = [];
  const findRemote = (d) => { for (const e of fs.readdirSync(d, { withFileTypes: true })) { if (!e.isDirectory()) continue; if (e.name === 'remote') dirs.push(path.join(d, e.name)); findRemote(path.join(d, e.name)); } };
  findRemote(ex);
  let src;
  if (dirs.length === 1) src = dirs[0];
  else if (dirs.length === 0 && fs.readdirSync(ex, { withFileTypes: true }).every((e) => !e.isDirectory())) src = ex;
  else { fs.rmSync(tmp, { recursive: true, force: true }); throw new Error(`gói có ${dirs.length} thư mục 'remote' - không nhận dạng được`); }
  const files = walk(src);
  if (!files.length) { fs.rmSync(tmp, { recursive: true, force: true }); throw new Error('gói không có file nào - từ chối khôi phục'); }
  return { src, files, tmp, meta };
}

async function restore(token, appId, versionId, opts = {}) {
  if (await steamRunning()) throw new Error('Steam đang chạy - phải thoát Steam hẳn trước khi khôi phục');
  const { account } = await resolveAccount(appId, opts);
  if (!account) throw new Error('không xác định được account Steam');
  const { src, files, tmp, manifest } = await fetchVersion(token, appId, versionId);
  const ts = new Date().toISOString().replace(/[-:T]/g, '').slice(0, 14); // 14, not 15: the 15th char is the '.' before the ms, and a name ending in '.' is hard to open or delete on Windows
  const curSteamId64 = String(BigInt(account) + 76561197960265728n);
  // copy a tree (or one file) into dest, keeping a .wcsbak-<ts> copy of what was there; verify sizes
  // segMap (Ludusavi packs): per-segment rename decided when the pack was staged; otherwise the lone-SteamID64 rule
  const writeTree = (from, dest, isFile, segMap) => {
    if (fs.existsSync(dest)) fs.cpSync(dest, `${dest}.wcsbak-${ts}`, { recursive: true });
    fs.mkdirSync(isFile ? path.dirname(dest) : dest, { recursive: true });
    const list = isFile ? [{ rel: '', abs: from, size: fs.statSync(from).size }] : walk(from);
    const remap = segMap ? (rel) => rel.split('\\').map(segMap).join('\\') : steamIdRemapper(list.map((f) => f.rel), curSteamId64);
    for (const f of list) {
      const to = isFile ? dest : path.join(dest, remap(f.rel));
      if (!isFile && !inside(dest, to)) throw new Error(`đường dẫn ${f.rel} thoát khỏi thư mục đích - không ghi`);
      fs.mkdirSync(path.dirname(to), { recursive: true });
      fs.copyFileSync(f.abs, to);
      if (fs.statSync(to).size !== f.size) throw new Error(`ghi ${f.rel || path.basename(dest)} sai kích thước`);
    }
    return list.length;
  };
  try {
    let n = 0, dir;
    if (manifest && manifest.ludusavi) {
      // every destination is resolved and checked BEFORE the first byte is written
      const t = await ludusaviTargets(appId, account, manifest, true);
      dir = await gameDir(account, appId, true);
      if (t.remote) n += writeTree(path.join(src, 'remote'), t.remote, false, (s) => s);
      if (t.shots) n += writeTree(path.join(src, 'shots'), t.shots, false, (s) => s);
      for (const e of t.entries) {
        const from = path.join(src, 'ext', String(e.i));
        n += writeTree(e.file ? path.join(from, fs.readdirSync(from)[0]) : from, e.dest, e.file, t.map);
      }
    } else {
      dir = await gameDir(account, appId, true);
      const remote = path.join(dir, 'remote');
      if (!manifest) n = writeTree(src, remote, false);
      else {
        if (fs.existsSync(path.join(src, 'remote'))) n += writeTree(path.join(src, 'remote'), remote, false);
        const base = manifest.ext.some((e) => e.p.startsWith('<base>')) ? await installDir(appId) : null;
        manifest.ext.forEach((e, i) => {
          const from = path.join(src, 'ext', String(i));
          if (!fs.existsSync(from)) return;
          if (e.p.startsWith('<base>') && !base) throw new Error('game chưa cài trên máy này - không biết thư mục để khôi phục save');
          const dest = resolvePh(e.p, account, base);
          n += writeTree(e.file ? path.join(from, fs.readdirSync(from)[0]) : from, dest, !!e.file);
        });
      }
    }
    const rc = path.join(dir, 'remotecache.vdf');
    if (!opts.keepIndex && fs.existsSync(rc)) fs.renameSync(rc, `${rc}.wcsbak-${ts}`);
    return { account, dir, files: n, versionId, ...(manifest && manifest.ludusavi ? { ludusavi: true, registry: !!manifest.registry } : {}) };
  } finally { fs.rmSync(tmp, { recursive: true, force: true }); }
}

// Compare newest local file with newest file in the latest cloud version; restore only when local is older.
// ponytail: wcs.ps1 compares the game's main slot file (per-game pattern). We compare any file, so a settings
// file touched at launch makes local look "newer" and skips restore - the safe direction. Manual restore still works.
async function sync(token, appId, opts = {}) {
  const { account, how } = await resolveAccount(appId, opts);
  if (!account) return { action: 'skip', reason: 'no-account', how };
  const versions = await listVersions(token, appId);
  if (!versions.length) return { action: 'skip', reason: 'no-cloud' };
  const latest = versions[0];
  let local = newest((await collect(account, appId)).flatMap((s) => s.files));
  const { files, tmp, manifest } = await fetchVersion(token, appId, latest.versionId);
  const cloud = newest(files);
  fs.rmSync(tmp, { recursive: true, force: true });
  if (manifest && manifest.ludusavi) {
    // "local" for a Ludusavi pack = whatever already sits where the pack would be written (collect() can miss it:
    // e.g. Tomb Raider's folder is the SteamID64 while the manifest path resolves to the 32-bit id), so a newer
    // local save is never rolled back by an automatic restore.
    const t = await ludusaviTargets(appId, account, manifest, false);
    const here = [];
    if (t.remote) here.push(...walk(t.remote));
    if (t.shots) here.push(...walk(t.shots));
    for (const e of t.entries) { if (!fs.existsSync(e.dest)) continue; if (e.file) here.push({ rel: path.basename(e.dest), abs: e.dest, ...stat(e.dest) }); else here.push(...walk(e.dest)); }
    const n2 = newest(here);
    if (n2 && (!local || n2.mtime > local.mtime)) local = n2;
  }
  if (local && local.mtime > cloud.mtime + 2000) return { action: 'skip', reason: 'local-newer', local, cloud };
  // zip timestamps are 2-second DOS time, so "same" means newest mtimes within 2 s (the newest file may differ)
  if (local && Math.abs(local.mtime - cloud.mtime) <= 2000) return { action: 'skip', reason: 'same', local, cloud };
  const r = await restore(token, appId, latest.versionId, opts);
  return { action: 'restored', ...r, local, cloud };
}

// plain https helper (follows redirects); used for GitHub and the Steam store API
function blobReq(method, url, { headers = {}, body, file, toFile } = {}) {
  return new Promise((resolve, reject) => {
    const req = https.request(url, { method, headers, timeout: 1800000 }, (res) => {
      if ((res.statusCode === 301 || res.statusCode === 302) && res.headers.location) { res.resume(); return blobReq(method, res.headers.location, { headers: {}, body, file, toFile }).then(resolve, reject); }
      if (res.statusCode >= 300 && res.statusCode !== 304) { let t = ''; res.on('data', (c) => { t += c; }); res.on('end', () => reject(new Error(/store_suspended/.test(t) ? 'kho đám mây bị khoá: hết hạn mức gói Vercel Blob (1 GB free) - cần nâng gói hoặc đổi kho' : `Blob HTTP ${res.statusCode} ${t.slice(0, 160)}`))); return; }
      if (toFile) { const ws = fs.createWriteStream(toFile); res.pipe(ws); ws.on('finish', () => resolve({ status: res.statusCode })); ws.on('error', reject); return; }
      const chunks = []; res.on('data', (c) => chunks.push(c)); res.on('end', () => resolve({ status: res.statusCode, text: Buffer.concat(chunks).toString('utf8') }));
    });
    req.on('timeout', () => req.destroy(new Error('timeout'))); req.on('error', reject);
    if (file) { const rs = fs.createReadStream(file); rs.on('error', reject); rs.pipe(req); return; }
    if (body) req.write(body);
    req.end();
  });
}
/* ---------- shader cache: driver PSO cache + Unreal Saved, so a rented machine skips "Compiling Shaders" ---------- */
// 29/10 (Phantom Blade Zero: ~30 min compile, cache 6.6 GB raw / 3.8 GB zipped). Only reusable on the same GPU + driver,
// so the R2 key holds both: users/639/games/shader-<appid>/<gpu>_<driver>/<versionId>.zip, one version per key.
// Opt-in per game: the first upload is the manual button; after that the watcher re-uploads on exit, but only when
// this machine started from the latest cloud version (marker), so a fresh partial cache never replaces a full one.
const LAD = process.env.LOCALAPPDATA || '';
const SHADER_DIRS = ['NVIDIA\\DXCache', 'NVIDIA\\GLCache', 'AMD\\DxCache', 'AMD\\DxcCache', 'AMD\\VkCache', 'Intel\\ShaderCache', 'D3DSCache'];
const SKIP_SAVED = /\\(SaveGames|Logs|[^\\]*Crash[^\\]*)\\/i; // never ship saves (WCS owns them), logs or crash dumps
const shPrefix = (appId) => `${R2_USER}/shader-${appId}/`;
const markerPath = (appId) => path.join(LAD, 'WeebooLauncher', `shader-${appId}.json`);
const readMarker = (appId) => { try { return JSON.parse(fs.readFileSync(markerPath(appId), 'utf8')); } catch { return null; } };
const writeMarker = (appId, m) => { fs.mkdirSync(path.dirname(markerPath(appId)), { recursive: true }); fs.writeFileSync(markerPath(appId), JSON.stringify(m)); };

let gpu = null;
async function gpuKey() {
  if (gpu) return gpu;
  // Win32_VideoController left DriverVersion empty for the RTX 4060 on MAY#232, nvidia-smi did not
  let r = await run('nvidia-smi', ['--query-gpu=name,driver_version', '--format=csv,noheader']);
  let line = r.err ? '' : r.stdout.split(/\r?\n/)[0].trim();
  if (!line) {
    r = await run('powershell', ['-NoProfile', '-Command', "Get-CimInstance Win32_VideoController | ? { $_.Name -notmatch 'Virtual|Basic|Remote|Parsec|Meta' -and $_.DriverVersion } | % { $_.Name + ',' + $_.DriverVersion } | select -First 1"]);
    line = r.stdout.trim();
  }
  const [name, drv] = line.split(',').map((s) => (s || '').trim());
  if (!name || !drv) throw new Error('không đọc được GPU/driver của máy');
  return (gpu = `${name.replace(/[^\w.]+/g, '-')}_${drv}`);
}

async function shaderVersions(appId) { // every GPU key, newest first
  const pre = shPrefix(appId);
  return (await retry(() => r2.list(pre), 3)).map((x) => {
    const m = x.key.slice(pre.length).match(/^([^/]+)\/(\d{8}T\d{6}Z-[0-9a-f]{8})\.zip$/);
    return m && { gpu: m[1], versionId: m[2], key: x.key, size: x.size, createdAtUtc: x.lastModified };
  }).filter(Boolean).sort((a, b) => (a.versionId < b.versionId ? 1 : -1));
}

// files (relative to LOCALAPPDATA) written since `since`, plus the ones a restore put here (their mtime is the old one)
function shaderFiles(since, extra = []) {
  const out = new Set(extra.filter((r) => fs.existsSync(path.join(LAD, r))));
  const add = (dir) => { for (const f of walk(dir)) if (f.mtime >= since && !SKIP_SAVED.test('\\' + f.rel)) out.add(path.relative(LAD, f.abs)); };
  for (const d of SHADER_DIRS) add(path.join(LAD, d));
  let names = []; try { names = fs.readdirSync(LAD); } catch {}
  for (const n of names) { const s = path.join(LAD, n, 'Saved'); if (fs.existsSync(s)) add(s); } // Unreal: *.upipelinecache, Config
  return [...out].sort();
}
const zipList = async (zip) => (await run(TAR, ['-tf', zip])).stdout.split(/\r?\n/).filter((l) => l && !l.endsWith('/')).map((l) => l.replace(/\//g, '\\'));

// onProgress({ phase: zip|up|down|unzip, done, total, speed }) at most once a second; done = () => bytes so far
function meter(phase, total, done, onProgress) {
  if (!onProgress) return { tick() {}, stop() {} };
  let last = { t: Date.now(), b: 0 };
  const emit = () => { const t = Date.now(), b = done(); onProgress({ phase, done: b, total, speed: (b - last.b) / Math.max(1, (t - last.t) / 1000) }); last = { t, b }; };
  emit();
  const timer = setInterval(emit, 1000);
  return { stop() { clearInterval(timer); } };
}

async function shaderBackup(appId, { since = Date.now() - os.uptime() * 1000, force = false, onStart, onProgress } = {}) {
  if (await gameRunning(appId)) throw new Error('game đang chạy - thoát game để driver ghi xong cache');
  const key = await gpuKey();
  const all = await shaderVersions(appId);
  const mine = all.filter((v) => v.gpu === key);
  const marker = readMarker(appId);
  if (!force && !all.length) return { action: 'skip', reason: 'not-enabled', gpu: key };
  if (!force && mine.length && (!marker || marker.versionId !== mine[0].versionId)) return { action: 'skip', reason: 'not-restored', gpu: key };
  // files the driver of another running app holds exclusively (Steam, the rental client) cannot be read: leave them out
  const readable = (r) => { try { fs.closeSync(fs.openSync(path.join(LAD, r), 'r')); return true; } catch { return false; } };
  const found = shaderFiles(since, marker && marker.gpu === key ? marker.files : []);
  const rels = found.filter(readable);
  if (!rels.length) return { action: 'skip', reason: 'no-files', gpu: key };
  // shortcut: change detection by name+size+mtime (2 s, zip time) instead of hashing GBs; a touched-but-same file re-uploads
  const fp = crypto.createHash('sha256').update(JSON.stringify(rels.map((r) => { const s = fs.statSync(path.join(LAD, r)); return [r, s.size, Math.floor(s.mtimeMs / 2000)]; }))).digest('hex').slice(0, 8);
  if (mine.length && mine[0].versionId.endsWith('-' + fp)) return { action: 'skip', reason: 'same', gpu: key };
  if (onStart) onStart();
  const tmp = fs.mkdtempSync(path.join(os.tmpdir(), 'wcs-shader-'));
  const list = path.join(tmp, 'files.txt'), zip = path.join(tmp, 'shader.zip');
  try {
    fs.writeFileSync(list, rels.map((r) => r.replace(/\\/g, '/')).join('\n'));
    const raw = rels.reduce((s, r) => s + fs.statSync(path.join(LAD, r)).size, 0);
    // zip progress = compressed bytes so far vs raw size, so it ends below 100 % (cache files are mostly zeros)
    const mz = meter('zip', raw, () => { try { return fs.statSync(zip).size; } catch { return 0; } }, onProgress);
    const r = await run(TAR, ['-a', '-cf', zip, '-C', LAD, '-T', list]).finally(() => mz.stop()); // straight from LOCALAPPDATA: no 6 GB staging copy
    // tar skips an unreadable file and still writes the zip; an incomplete pack must not replace the cloud version
    const n = fs.existsSync(zip) ? (await zipList(zip)).length : 0;
    if (n !== rels.length) throw new Error(`nén shader thiếu file (${n}/${rels.length}): ` + (r.stderr || (r.err && r.err.message) || '').slice(0, 200));
    const bytes = fs.statSync(zip).size;
    // shortcut: one S3 PUT caps at 5 GB on R2; switch r2.put to multipart if a game's cache zips bigger
    if (bytes > 4.9e9) throw new Error(`gói shader ${(bytes / 1e9).toFixed(1)} GB vượt giới hạn 5 GB một lần tải lên`);
    const versionId = `${new Date().toISOString().replace(/[-:]/g, '').slice(0, 15)}Z-${fp}`;
    let sent = 0;
    const mu = meter('up', bytes, () => sent, onProgress);
    await retry(() => { sent = 0; return r2.put(`${shPrefix(appId)}${key}/${versionId}.zip`, zip, (n) => { sent += n; }); }, 3).finally(() => mu.stop());
    for (const v of mine) await r2.del(v.key).catch(() => {}); // one version per GPU key: R2 free tier is 10 GB
    writeMarker(appId, { gpu: key, versionId, files: rels });
    return { action: 'uploaded', gpu: key, versionId, files: rels.length, bytes, locked: found.length - rels.length };
  } finally { fs.rmSync(tmp, { recursive: true, force: true }); }
}

// 8 ranged GETs into one pre-sized file, like setup-launcher.ps1: one TCP stream to R2 from a rental machine is slow (29/10 MAY#16)
async function getParallel(key, dest, size, parts = 8, onProgress) {
  fs.writeFileSync(dest, ''); fs.truncateSync(dest, size);
  const c = Math.ceil(size / parts);
  const got = Array(parts).fill(0); // per part, reset on retry so a re-download is not counted twice
  const m = meter('down', size, () => got.reduce((s, n) => s + n, 0), onProgress);
  await Promise.all([...Array(parts)].map((_, i) => {
    const a = i * c, b = Math.min(size, a + c) - 1;
    return a > b ? null : retry(async () => {
      got[i] = 0;
      const r = await r2.req('GET', key, { headers: { range: `bytes=${a}-${b}` }, toFile: dest, start: a, onProgress: (n) => { got[i] += n; } });
      if (r.status !== 206 || r.bytes !== b - a + 1) throw new Error(`phần ${i + 1}/${parts} tải thiếu (${r.status}, ${r.bytes}/${b - a + 1} byte)`);
    }, 3);
  })).finally(() => m.stop());
}

async function shaderRestore(appId, { onProgress } = {}) {
  if (await gameRunning(appId)) throw new Error('game đang chạy - thoát game trước khi tải shader');
  const key = await gpuKey();
  const all = await shaderVersions(appId);
  const v = all.find((x) => x.gpu === key);
  if (!v) throw new Error(`chưa có shader cho ${key}` + (all.length ? ` (đám mây chỉ có: ${[...new Set(all.map((x) => x.gpu))].join(', ')})` : ''));
  const tmp = fs.mkdtempSync(path.join(os.tmpdir(), 'wcs-shader-'));
  const zip = path.join(tmp, 'shader.zip');
  try {
    await getParallel(v.key, zip, v.size, 8, onProgress); // every part checks its own byte count: the file is pre-sized, so size alone proves nothing
    const files = await zipList(zip);
    if (onProgress) onProgress({ phase: 'unzip', done: 0, total: v.size, speed: 0 });
    // a cache file another running app holds open fails to extract; the rest still lands, so report instead of throw
    const r = await run(TAR, ['-xf', zip, '-C', LAD]);
    writeMarker(appId, { gpu: key, versionId: v.versionId, files });
    return { gpu: key, versionId: v.versionId, files: files.length, bytes: v.size, warn: r.err ? (r.stderr || r.err.message).trim().split(/\r?\n/).slice(0, 3).join(' | ') : '' };
  } finally { fs.rmSync(tmp, { recursive: true, force: true }); }
}

/* ---------- watcher: back up when the game exits (wcs-watch.ps1) ---------- */
// Watches EVERY running Steam app, not just the one launched from the library: the rented account owns many
// games (13/10: Hellblade's account also has Uncharted). A game started from Steam itself gets sync on start
// (game is still loading, saves are read later) and backup on exit, then the shader cache (opt-in, see above).
let watcher = null;
function startWatch(token, appId, opts, onEvent) {
  stopWatch();
  const synced = new Set(appId ? [String(appId)] : []); // launched app was synced before Steam started
  const state = new Map(); // appId -> startedAt
  let busy = false;
  const timer = setInterval(async () => {
    if (busy) return;
    const hidden = opts.hidden ? opts.hidden() : [];
    const now = new Set((await runningApps()).filter((id) => !hidden.includes(String(id))));
    for (const id of now) if (!state.has(id)) {
      state.set(id, Date.now());
      onEvent({ type: 'game-start', appId: id });
      if (!synced.has(id)) {
        synced.add(id);
        busy = true;
        try { const r = await sync(token, id, opts); onEvent({ type: 'sync', ok: true, appId: id, ...r }); }
        catch (e) { onEvent({ type: 'sync', ok: false, appId: id, error: String(e.message || e) }); }
        busy = false;
      }
    }
    for (const [id, startedAt] of state) if (!now.has(id)) {
      state.delete(id);
      const appId = id;
      busy = true;
      onEvent({ type: 'game-exit', appId });
      await sleep(20000); // grace: let the game flush its save
      let ok = false;
      for (const delay of [0, 10000, 30000, 60000]) {
        await sleep(delay);
        try { const r = await backup(token, appId, opts); onEvent({ type: 'backup', ok: true, appId, ...r }); ok = true; break; }
        catch (e) { onEvent({ type: 'backup', ok: false, appId, error: String(e.message || e) }); }
      }
      if (!ok) onEvent({ type: 'backup-giveup', appId });
      try {
        const r = await shaderBackup(appId, { since: startedAt - 60000, onStart: () => onEvent({ type: 'shader-start', appId }), onProgress: (p) => onEvent({ type: 'shader-progress', appId, ...p }) });
        if (r.action !== 'skip' || r.reason === 'not-restored') onEvent({ type: 'shader', ok: true, appId, ...r });
      } catch (e) { onEvent({ type: 'shader', ok: false, appId, error: String(e.message || e) }); }
      busy = false;
    }
  }, 10000);
  watcher = { appId, timer };
}
function stopWatch() { if (watcher) { clearInterval(watcher.timer); watcher = null; } }

module.exports = { steamRoots, installedApps, cloudApps, runningApps, downloadVersion, activeAccount, resolveAccount, status, listVersions, backup, restore, sync, startWatch, stopWatch, steamRunning, gameRunning, gpuKey, shaderVersions, shaderFiles, shaderBackup, shaderRestore, getParallel, deleteVersion, deleteApp, expandManifestPath, steamIdRemapper, fetchVersion, expectedHash, verifyZip, ludusaviStage, parseLudusaviMapping, LUD_ID };
