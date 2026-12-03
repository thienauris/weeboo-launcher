// Cloud save rules: never lose real progress, never let a fresh save replace it (0.4.2).
//   node test_saves.js            every case, each in its own process
//   node test_saves.js <name>     one case
//   WCS_SRC=<folder>              run the same cases against another checkout (how the bugs were confirmed on 0.4.1)
// Drives the real main.js + wcs.js with Electron, Steam, the registry and R2 all simulated: safe while Steam or a game
// is running, no network, nothing written outside one temp folder. Only tar.exe is real. Waits run 50x faster.
const assert = require('assert');
const fs = require('fs');
const os = require('os');
const path = require('path');
const cp = require('child_process');
const SRC = path.resolve(process.env.WCS_SRC || __dirname);
const APP = '999999', OTHER_APP = '888888';
const A = '1001', B = '1002'; // userdata account ids of the Steam users "alice" and "bob"
const id64 = (a) => String(BigInt(a) + 76561197960265728n);

/* ---------- the simulated machine ---------- */
function makeWorld() {
  const EventEmitter = require('events');
  const Module = require('module');
  const BOX = fs.mkdtempSync(path.join(os.tmpdir(), 'saves-'));
  process.on('exit', () => { try { fs.rmSync(BOX, { recursive: true, force: true }); } catch {} });
  const STEAM = path.join(BOX, 'steam'), BIN = path.join(BOX, 'r2');
  for (const d of [path.join(STEAM, 'userdata'), path.join(STEAM, 'config'), BIN, path.join(BOX, 'ud')]) fs.mkdirSync(d, { recursive: true });
  fs.writeFileSync(path.join(STEAM, 'steam.exe'), '');
  process.env.WCS_STEAM_ROOT = STEAM;
  process.env.LOCALAPPDATA = path.join(BOX, 'lad');
  process.env.APPDATA = path.join(BOX, 'appdata');
  os.homedir = () => path.join(BOX, 'home');

  const w = { BOX, STEAM, log: [], events: [], asked: [], steam: false, activeUser: '0', autoLogin: '', flags: new Set(), users: { alice: A, bob: B },
    loginWorks: true, writesConfig: true, down: false, putFails: false, store: new Map(), answers: [], notes: [], quit: false };
  const real = { setTimeout, setInterval, execFile: cp.execFile };
  global.setTimeout = (f, ms, ...a) => real.setTimeout(f, (ms || 0) / 50, ...a);
  global.setInterval = (f, ms, ...a) => real.setInterval(f, (ms || 0) / 50, ...a);
  w.wait = (ms) => new Promise((r) => real.setTimeout(r, ms));
  w.until = async (f, what, ms = 15000) => { for (const t = Date.now(); Date.now() - t < ms;) { const v = await f(); if (v) return v; await w.wait(20); } throw new Error('timed out waiting for: ' + what); };

  // Steam's own username -> SteamID record, written when somebody logs in
  w.vdf = true;
  w.knows = (...names) => {
    if (w.vdf) fs.writeFileSync(path.join(STEAM, 'config', 'loginusers.vdf'), `"users"\n{\n${names.map((n) => `"${id64(w.users[n])}"\n{\n"AccountName"\t\t"${n}"\n}\n`).join('')}}\n`);
    fs.writeFileSync(path.join(STEAM, 'config', 'config.vdf'), `"Accounts"\n{\n${names.map((n) => `"${n}"\n{\n"SteamID"\t\t"${id64(w.users[n])}"\n}\n`).join('')}}\n`);
  };
  const row = (n, t, v) => `\r\nHKEY\r\n    ${n}    ${t}    ${v}\r\n`;
  cp.execFile = (cmd, args, o, cb) => {
    if (typeof o === 'function') { cb = o; o = {}; }
    const out = (s, err = null) => setImmediate(() => cb(err, s, ''));
    const exe = path.basename(cmd).toLowerCase().replace('.exe', '');
    if (exe === 'tar') return real.execFile(cmd, args, o, cb);
    if (exe === 'tasklist') return out(w.steam ? 'steam.exe   1 Console' : 'INFO: No tasks');
    // a killed Steam takes the game with it and leaves its registry values behind (ActiveUser, Running)
    if (exe === 'taskkill') { w.log.push('kill'); w.steam = false; return out(''); }
    if (exe === 'reg') {
      const [op, key] = args, name = args[args.indexOf('/v') + 1];
      if (op === 'add') { const v = args[args.indexOf('/d') + 1]; if (name === 'AutoLoginUser') w.autoLogin = v; if (name === 'ActiveUser') w.activeUser = v; return out(''); }
      if (op !== 'query') throw new Error('unexpected reg ' + op);
      if (name === 'ActiveUser') return out(row(name, 'REG_DWORD', '0x' + Number(w.activeUser).toString(16)));
      if (name === 'AutoLoginUser') return out(row(name, 'REG_SZ', w.autoLogin));
      if (name === 'InstallPath' || name === 'SteamPath') return out(row(name, 'REG_SZ', STEAM));
      if (name === 'Running' && args.includes('/s')) return out([...w.flags].map((i) => `\r\nHKEY_CURRENT_USER\\Software\\Valve\\Steam\\Apps\\${i}\r\n    Running    REG_DWORD    0x1`).join('\r\n'));
      if (name === 'Running') return out(w.flags.has(key.split('\\').pop()) ? row(name, 'REG_DWORD', '0x1') : row(name, 'REG_DWORD', '0x0'));
    }
    if (exe === 'nvidia-smi') return out('Fake GPU, 1.0\n');
    return out('', new Error('blocked: ' + cmd));
  };
  cp.spawn = (cmd, args) => {
    const user = args.includes('-login') ? args[args.indexOf('-login') + 1] : w.autoLogin, game = args.includes('-applaunch') ? args[args.indexOf('-applaunch') + 1] : null;
    w.log.push(game ? 'play ' + game : 'login');
    w.steam = true; w.flags.clear();
    setTimeout(() => {
      if (!w.steam || !w.loginWorks) return;
      w.activeUser = w.users[user];
      if (w.writesConfig) w.knows(user);
      if (game) { w.flags.add(String(game)); if (w.onGame) w.onGame(game); }
    }, 3000);
    return { unref() {}, on() {} };
  };
  // only the GitHub release list answers (manual packs); everything else is offline
  require('https').request = (url, o, cb) => {
    const r = new EventEmitter(); r.end = r.write = r.destroy = () => {};
    setImmediate(() => {
      if (!w.github || !/releases\/tags\/saves$/.test(String(url))) return r.emit('error', new Error('offline'));
      const res = Object.assign(new EventEmitter(), { statusCode: 200, headers: {} });
      cb(res); res.emit('data', Buffer.from(JSON.stringify({ assets: w.github }))); res.emit('end');
    });
    return r;
  };

  const r2 = require(path.join(SRC, 'src', 'main', 'r2'));
  const up = () => { if (w.down) throw new Error('R2 unreachable'); };
  r2.list = async (pre) => { up(); return [...w.store.keys()].filter((k) => k.startsWith(pre)).map((k) => ({ key: k, size: fs.statSync(w.store.get(k)).size, lastModified: fs.statSync(w.store.get(k)).mtime.toISOString() })); };
  r2.put = async (key, file) => { up(); if (w.putFails) throw new Error('R2 refused the upload'); const f = path.join(BIN, String(w.store.size)); fs.copyFileSync(file, f); w.store.set(key, f); w.log.push('upload ' + key.split('/')[3].slice(6)); };
  r2.get = async (key, to) => { up(); if (!w.store.has(key)) throw new Error('R2 HTTP 404 NoSuchKey'); if (to) fs.copyFileSync(w.store.get(key), to); return { text: to ? '' : fs.readFileSync(w.store.get(key), 'utf8') }; };
  r2.del = async () => { throw new Error('a test must never delete'); };
  r2.req = async () => { throw new Error('R2 HTTP 404'); };

  const app = Object.assign(new EventEmitter(), { requestSingleInstanceLock: () => true, whenReady: () => Promise.resolve(), getPath: () => path.join(BOX, 'ud'), getVersion: () => '0', setLoginItemSettings() {},
    quit() { let stop = false; app.emit('before-quit', { preventDefault: () => { stop = true; } }); if (stop) return; for (const x of wins) if (!x.gone && !x.close()) return; app.emit('will-quit', {}); w.quit = true; } });
  const wins = [];
  class BrowserWindow extends EventEmitter {
    constructor() { super(); this.visible = true; wins.push(this); w.win = this; this.webContents = { send: (ch, ev) => { if (ch === 'wcs:event') w.events.push(ev); } }; }
    loadFile() {} isMaximized() { return false; } isMinimized() { return false; } restore() {} focus() {}
    show() { this.visible = true; } hide() { this.visible = false; } isVisible() { return this.visible; }
    close() { let stop = false; this.emit('close', { preventDefault: () => { stop = true; } }); if (stop) return false; this.gone = true; this.emit('closed'); if (wins.every((x) => x.gone)) app.emit('window-all-closed'); return true; }
    static getAllWindows() { return wins.filter((x) => !x.gone); }
  }
  const handlers = {};
  const electron = { app, BrowserWindow, ipcMain: { handle: (n, f) => { handlers[n] = f; } }, Menu: { buildFromTemplate: (t) => t },
    Tray: class { setToolTip() {} setContextMenu(t) { w.tray = t; } on() {} }, globalShortcut: { unregisterAll() {}, register() {} }, shell: {}, safeStorage: { isEncryptionAvailable: () => false },
    Notification: class { constructor(o) { w.notes.push(o.title + ' ' + o.body); } show() {} static isSupported() { return true; } }, nativeImage: { createFromPath: () => ({ resize: () => ({}) }) },
    dialog: { showMessageBox: async (...a) => {
      const o = a[a.length - 1], want = w.answers.shift();
      w.asked.push(o);
      const i = want === undefined ? o.cancelId : o.buttons.findIndex((b) => want.test(b));
      if (i < 0 || i === undefined) { console.error(`no button ${want} in`, o); process.exit(1); }
      return { response: i };
    } } };
  const load = Module._load;
  Module._load = function (n, ...r) { return n === 'electron' ? electron : load.call(this, n, ...r); };

  w.save = (acc, app, name, body) => { const f = path.join(STEAM, 'userdata', acc, app, 'remote', name); fs.mkdirSync(path.dirname(f), { recursive: true }); fs.writeFileSync(f, body); };
  w.read = (acc, app, name) => { try { return fs.readFileSync(path.join(STEAM, 'userdata', acc, app, 'remote', name), 'utf8'); } catch { return null; } };
  w.wipe = () => { fs.rmSync(path.join(STEAM, 'userdata'), { recursive: true, force: true }); fs.mkdirSync(path.join(STEAM, 'userdata')); fs.rmSync(process.env.LOCALAPPDATA, { recursive: true, force: true }); }; // the rented PC was reset
  // put a version in the cloud the way 0.4.1 wrote it; hoursAgo orders them
  w.cloud = (app, files, hoursAgo = 24) => {
    const d = fs.mkdtempSync(path.join(BOX, 'p-')), zip = path.join(BOX, 'p.zip');
    for (const [n, body] of Object.entries({ ...Object.fromEntries(Object.entries(files).map(([k, v]) => ['remote/' + k, v])), 'wcs.json': '{"ext":[]}' })) { fs.mkdirSync(path.dirname(path.join(d, n)), { recursive: true }); fs.writeFileSync(path.join(d, n), body); }
    return w.cloudDir(app, d, zip, hoursAgo);
  };
  w.cloudDir = (app, d, zip, hoursAgo = 24) => {
    fs.rmSync(zip, { force: true });
    cp.execFileSync(path.join(process.env.WINDIR, 'System32', 'tar.exe'), ['-a', '-cf', zip, '-C', d, '.']);
    return w.cloudZip(app, fs.readFileSync(zip), hoursAgo);
  };
  w.cloudZip = (app, body, hoursAgo = 24) => {
    const sha = require('crypto').createHash('sha256').update(body).digest('hex').slice(0, 8);
    const id = new Date(Date.now() - hoursAgo * 3600e3).toISOString().replace(/[-:.]/g, '').slice(0, 18) + 'Z-' + sha;
    const f = path.join(BIN, 'seed' + w.store.size); fs.writeFileSync(f, body);
    w.store.set(`users/639/games/steam-${app}/versions/${id}.zip`, f);
    return id;
  };
  // what a launcher on another machine would restore by itself: the newest version whose key has the plain 0.4.1 form
  w.main = (app) => {
    const k = [...w.store.keys()].filter((x) => new RegExp(`/steam-${app}/versions/\\d{8}T\\d+Z-[0-9a-f]{8}\\.zip$`).test(x)).sort().pop();
    if (!k) return null;
    const d = fs.mkdtempSync(path.join(BOX, 'm-'));
    cp.execFileSync(path.join(process.env.WINDIR, 'System32', 'tar.exe'), ['-xf', w.store.get(k), '-C', d]);
    const r = path.join(d, 'remote');
    return fs.existsSync(r) ? Object.fromEntries(fs.readdirSync(r).map((n) => [n, fs.readFileSync(path.join(r, n), 'utf8')])) : {};
  };
  w.call = (n, ...a) => handlers[n]({}, ...a);
  w.has = (n) => !!handlers[n];
  w.ev = (type, app = APP) => w.events.find((e) => e.type === type && String(e.appId) === app);
  w.play = (username = 'alice', app = APP) => w.call('steam:launchLogin', { username, password: 'x', app_id: app, token: 'tok' });
  w.started = (app = APP) => w.until(() => w.ev('game-start', app), 'the watcher to see ' + app + ' start');
  w.exit = async (app = APP) => { const n = w.events.length; w.flags.delete(app); await w.until(() => w.events.slice(n).some((e) => ['backup', 'backup-giveup'].includes(e.type) && String(e.appId) === app && e.ok !== false), 'the exit backup of ' + app); await w.wait(100); };
  w.boot = async (settings = {}) => {
    fs.writeFileSync(path.join(BOX, 'ud', 'settings.json'), JSON.stringify({ authToken: 'tok', ...settings }));
    console.log = () => {};
    require(path.join(SRC, 'main.js'));
    await w.wait(30);
    return w;
  };
  return w;
}

const REAL = { slot1: 'REAL PROGRESS '.repeat(200), slot2: 'REAL PROGRESS TOO '.repeat(200) };
const FRESH = { slot1: 'fresh' };
const NAMES = Object.fromEntries(['L\u1ef1u.sav', 'L\u01b0\u0323u.sav', 'L\u01b0u.sav', '存档一.sav', '存档二.sav', 'Сейв.sav', 'café.sav', '😀.sav', 'thư mục/존재.sav', 'plain.sav'].map((n) => [n, 'content of ' + n]));
// a stored zip with the names exactly as given: [[name bytes, flags]]
function rawZip(list) {
  const local = [], central = []; let off = 0;
  for (const [name, flags] of list) {
    const h = Buffer.alloc(30), c = Buffer.alloc(46), d = Buffer.from('x');
    h.writeUInt32LE(0x04034b50); h.writeUInt16LE(20, 4); h.writeUInt16LE(flags, 6); h.writeUInt16LE(0x5c21, 12); h.writeUInt32LE(require('zlib').crc32(d), 14); h.writeUInt32LE(1, 18); h.writeUInt32LE(1, 22); h.writeUInt16LE(name.length, 26);
    c.writeUInt32LE(0x02014b50); c.writeUInt16LE(20, 4); h.copy(c, 6, 4, 30); c.writeUInt32LE(off, 42);
    local.push(h, name, d); central.push(c, name); off += 31 + name.length;
  }
  const cd = Buffer.concat(central), e = Buffer.alloc(22);
  e.writeUInt32LE(0x06054b50); e.writeUInt16LE(list.length, 8); e.writeUInt16LE(list.length, 10); e.writeUInt32LE(cd.length, 12); e.writeUInt32LE(off, 16);
  return Buffer.concat([...local, cd, e]);
}
const put = (w, acc, files, app = APP) => { for (const [k, v] of Object.entries(files)) w.save(acc, app, k, v); };
const same = (w, acc, files, app = APP) => { for (const [k, v] of Object.entries(files)) assert.strictEqual(w.read(acc, app, k), v, `${k} of account ${acc}`); };
const clickTray = (w) => w.tray.filter((x) => x.click).pop().click();

/* ---------- cases ---------- */
const cases = {
  // --- bug 1: wrong Steam account ---
  async 'account-other-user-logged-in'(w) { // alice is logged in, bob is asked for
    w.knows('alice', 'bob'); w.steam = true; w.activeUser = A; w.cloud(APP, REAL);
    await w.boot();
    await w.play('bob');
    same(w, B, REAL); assert.strictEqual(w.read(A, APP, 'slot1'), null, 'nothing written to the account that happened to be logged in');
  },
  async 'account-wrong-remembered-map'(w) { // 0.4.1 already stored a wrong mapping; bob never logged in here
    w.activeUser = A; w.cloud(APP, REAL);
    await w.boot({ steamAccounts: { bob: A }, lastSteamAccount: A });
    await w.play('bob');
    same(w, B, REAL); assert.strictEqual(w.read(A, APP, 'slot1'), null);
  },
  async 'account-first-login-no-vdf'(w) { // Steam has not written config.vdf yet: the live login is the proof, the stale ActiveUser is not
    w.activeUser = A; w.writesConfig = false; w.cloud(APP, REAL);
    await w.boot();
    await w.play('bob');
    same(w, B, REAL); assert.strictEqual(w.read(A, APP, 'slot1'), null);
  },
  async 'account-own-steam'(w) {
    w.activeUser = A; w.cloud(APP, REAL);
    await w.boot({ steamAccount: { username: 'bob', password: 'x' }, lastSteamAccount: A });
    await w.call('steam:launchOwn', { app_id: APP, token: 'tok' });
    same(w, B, REAL); assert.strictEqual(w.read(A, APP, 'slot1'), null);
  },
  async 'account-manual-restore'(w) {
    w.vdf = false; w.knows('alice', 'bob'); w.steam = true; w.activeUser = A; const v = w.cloud(APP, REAL);
    await w.boot();
    const r = await w.call('wcs:restore', { token: 'tok', appId: APP, versionId: v, username: 'bob' });
    assert.ok(r.ok, r.error); same(w, B, REAL); assert.strictEqual(w.read(A, APP, 'slot1'), null);
  },
  async 'account-unknown-stops'(w) { // login fails: never guess, never launch silently
    w.activeUser = A; w.loginWorks = false; w.cloud(APP, REAL);
    await w.boot({ lastSteamAccount: A });
    const r = await w.play('bob');
    assert.strictEqual(w.read(A, APP, 'slot1'), null, 'nothing written to a guessed account');
    assert.strictEqual(r.ok, false); assert.ok(!w.log.includes('play ' + APP));
  },
  async 'account-backup-follows-the-player'(w) { // bob pressed Play, then alice logged in through Steam and played
    w.knows('alice', 'bob'); await w.boot();
    await w.play('bob'); await w.started(); w.save(B, APP, 'slot1', 'bob'); await w.exit();
    w.events.length = 0; w.activeUser = A; w.save(A, OTHER_APP, 'slot1', 'alice'); w.flags.add(OTHER_APP);
    await w.started(OTHER_APP); await w.exit(OTHER_APP);
    assert.deepStrictEqual(w.main(OTHER_APP), { slot1: 'alice' });
  },

  // --- bug 2: a fresh save wins over the real one ---
  async 'fresh-config-file-asks'(w) {
    w.knows('alice'); w.cloud(APP, REAL); put(w, A, { 'settings.ini': 'new' });
    w.answers = [/đám mây/];
    await w.boot();
    await w.play();
    assert.strictEqual(w.asked.length, 1, 'the user was asked'); assert.match(w.asked[0].detail, /\d+[.,]\d KB/, 'with sizes');
    same(w, A, REAL);
    assert.ok([...w.store.keys()].some((k) => /\/old-/.test(k)), 'the replaced local save is kept in the cloud too');
    await w.started(); await w.exit();
    assert.strictEqual(w.main(APP).slot1, REAL.slot1, 'the cloud still has the real progress');
  },
  async 'fresh-save-cancel-changes-nothing'(w) {
    w.knows('alice'); w.cloud(APP, REAL); put(w, A, FRESH);
    await w.boot();
    const r = await w.play();
    assert.strictEqual(r.ok, false); same(w, A, FRESH); assert.deepStrictEqual(w.main(APP), REAL); assert.ok(!w.log.includes('play ' + APP));
  },
  async 'no-local-restores-then-keeps'(w) { // the normal rented PC flow must not ask anything
    w.knows('alice'); w.cloud(APP, REAL);
    await w.boot();
    await w.play(); same(w, A, REAL);
    await w.started(); w.save(A, APP, 'slot1', 'MORE ' + REAL.slot1); await w.exit();
    assert.strictEqual(w.main(APP).slot1, 'MORE ' + REAL.slot1, 'normal exit backup becomes the latest');
    w.events.length = 0; w.steam = false;
    w.save(A, APP, 'slot1', 'EVEN MORE ' + REAL.slot1); // played offline since
    await w.play(); assert.strictEqual(w.read(A, APP, 'slot1'), 'EVEN MORE ' + REAL.slot1, 'based on the latest: local kept');
    await w.started(); await w.exit();
    w.events.length = 0; w.steam = false; w.wipe();
    await w.play('bob'); assert.strictEqual(w.read(B, APP, 'slot1'), 'EVEN MORE ' + REAL.slot1, 'next rented PC, other account');
    assert.strictEqual(w.asked.length, 0);
  },
  async 'upgrade-identical-save-is-silent'(w) {
    w.knows('alice'); w.cloud(APP, REAL); put(w, A, REAL);
    await w.boot(); await w.play();
    assert.strictEqual(w.asked.length, 0); await w.started(); w.save(A, APP, 'slot1', 'MORE ' + REAL.slot1); await w.exit();
    assert.strictEqual(w.main(APP).slot1, 'MORE ' + REAL.slot1);
  },
  async 'untouched-older-save-updates-silently'(w) { // home PC, played elsewhere in between
    w.knows('alice'); w.cloud(APP, FRESH, 48); await w.boot(); await w.play(); same(w, A, FRESH);
    await w.started(); w.steam = false; w.flags.clear(); await w.until(() => w.ev('backup'), 'backup'); await w.wait(100);
    w.cloud(APP, REAL, -1);
    await w.play(); same(w, A, REAL); assert.strictEqual(w.asked.length, 0);
  },
  async 'both-changed-keep-local'(w) {
    w.knows('alice'); w.cloud(APP, FRESH, 48); await w.boot(); await w.play(); await w.started(); await w.exit();
    w.steam = false; w.events.length = 0; w.cloud(APP, REAL, 0); await w.wait(5); w.save(A, APP, 'slot1', 'OFFLINE PROGRESS');
    const n = w.store.size; w.answers = [/máy này/];
    await w.play(); assert.strictEqual(w.asked.length, 1); assert.strictEqual(w.read(A, APP, 'slot1'), 'OFFLINE PROGRESS');
    assert.strictEqual(w.store.size, n, 'the other version stays in the cloud');
    await w.started(); await w.exit(); assert.strictEqual(w.main(APP).slot1, 'OFFLINE PROGRESS');
  },
  async 'reinstalled-game-started-from-steam'(w) { // record says "latest", but the save itself was wiped with the game
    w.knows('alice'); w.cloud(APP, REAL); await w.boot(); await w.play(); await w.started(); await w.exit();
    w.events.length = 0; fs.rmSync(path.join(w.STEAM, 'userdata', A, APP), { recursive: true }); put(w, A, FRESH);
    w.flags.add(APP); await w.started(); await w.exit();
    assert.strictEqual(w.main(APP).slot1, REAL.slot1);
  },
  async 'deleted-latest-does-not-roll-back'(w) {
    w.knows('alice'); w.cloud(APP, FRESH, 48); const v = w.cloud(APP, REAL, 24); await w.boot(); await w.play(); same(w, A, REAL);
    w.store.delete(`users/639/games/steam-${APP}/versions/${v}.zip`); w.steam = false; w.flags.clear();
    await w.play(); same(w, A, REAL);
  },
  async 'manual-restore-of-old-version-sticks'(w) {
    w.knows('alice'); const v = w.cloud(APP, { slot1: 'OLD BUT WANTED' }, 48); w.cloud(APP, REAL, 24); await w.boot();
    assert.ok((await w.call('wcs:restore', { token: 'tok', appId: APP, versionId: v, username: 'alice' })).ok);
    await w.play(); assert.strictEqual(w.read(A, APP, 'slot1'), 'OLD BUT WANTED'); assert.strictEqual(w.asked.length, 0);
  },
  async 'old-manual-pack-is-not-the-latest'(w) { // "manual-..." used to sort above every dated version, for ever
    w.knows('alice'); w.cloud(APP, REAL); w.github = [{ name: `steam-${APP}-manual-20250101Z-00000000.zip`, updated_at: '2025-01-01T00:00:00Z', size: 1, browser_download_url: 'x' }];
    await w.boot(); await w.play(); same(w, A, REAL); assert.strictEqual(w.asked.length, 0);
  },
  async 'manual-backup-of-fresh-save'(w) { // the Back up button on a PC that never had the real save
    w.knows('alice'); w.cloud(APP, REAL); put(w, A, FRESH); await w.boot();
    const r = await w.call('wcs:backup', { token: 'tok', appId: APP, username: 'alice' });
    assert.ok(r.ok, r.error); assert.deepStrictEqual(w.main(APP), REAL);
  },

  // --- bug 3: a failed sync still launches the game ---
  async 'sync-failed-cancel'(w) {
    w.knows('alice'); w.cloud(APP, REAL); w.down = true; await w.boot();
    const r = await w.play();
    assert.strictEqual(w.asked.length, 1); assert.strictEqual(r.ok, false); assert.ok(!w.log.includes('play ' + APP));
  },
  async 'sync-failed-retry'(w) {
    w.knows('alice'); w.cloud(APP, REAL); w.down = true; await w.boot(); w.answers = [/Thử lại/];
    const p = w.play(); await w.until(() => w.asked.length, 'the question'); w.down = false; await p;
    same(w, A, REAL); assert.ok(w.log.includes('play ' + APP));
  },
  async 'sync-failed-play-anyway'(w) {
    w.knows('alice'); w.cloud(APP, REAL); w.down = true; await w.boot(); w.answers = [/Vẫn chơi/];
    w.onGame = () => put(w, A, { slot1: 'PLAYED WITHOUT SYNC' });
    await w.play(); assert.ok(w.log.includes('play ' + APP)); w.down = false;
    await w.started(); await w.exit();
    assert.deepStrictEqual(w.main(APP), REAL, 'other machines still restore the real save');
    assert.ok([...w.store.keys()].some((k) => /\/side-/.test(k)), 'the session is in the cloud, kept apart');
    // the next (reset) rented PC must not ignore those hours silently either
    w.steam = false; w.events.length = 0; w.onGame = null; w.wipe(); w.answers = [/riêng/];
    await w.play('bob'); assert.strictEqual(w.read(B, APP, 'slot1'), 'PLAYED WITHOUT SYNC');
    await w.started(); await w.exit(); assert.strictEqual(w.main(APP).slot1, 'PLAYED WITHOUT SYNC', 'chosen by the user: now the main one');
    w.steam = false; w.wipe(); const n = w.asked.length; await w.play(); assert.strictEqual(w.asked.length, n, 'settled: never asked again');
  },

  // --- bug 4: started from Steam itself ---
  async 'started-from-steam'(w) { // nobody pressed Play in the launcher
    w.knows('alice'); w.cloud(APP, REAL); put(w, A, FRESH); w.steam = true; w.activeUser = A;
    await w.boot(); w.flags.add(APP);
    await w.started(); const e = await w.until(() => w.ev('sync'), 'the cloud check');
    assert.deepStrictEqual([e.ok, e.action], [true, 'newer'], 'told that the cloud has another save'); same(w, A, FRESH);
    w.save(A, APP, 'slot1', 'fresh, played a bit'); await w.exit(); assert.deepStrictEqual(w.main(APP), REAL);
  },
  async 'started-from-steam-continues'(w) {
    w.knows('alice'); w.cloud(APP, REAL); put(w, A, REAL); w.steam = true; w.activeUser = A;
    await w.boot(); w.flags.add(APP); await w.started(); await w.until(() => w.ev('sync'), 'the cloud check');
    w.save(A, APP, 'slot1', 'MORE ' + REAL.slot1); await w.exit(); assert.strictEqual(w.main(APP).slot1, 'MORE ' + REAL.slot1);
  },
  async 'hidden-game-is-ignored'(w) {
    put(w, A, REAL); w.steam = true; w.activeUser = A; await w.boot({ hiddenApps: [APP] }); w.flags.add(APP); await w.wait(600); w.flags.clear(); await w.wait(600);
    assert.strictEqual(w.events.length, 0); assert.strictEqual(w.store.size, 0);
  },
  async 'log-out-keeps-the-running-game'(w) {
    w.knows('alice'); put(w, A, REAL); w.steam = true; w.activeUser = A; await w.boot(); w.flags.add(APP); await w.started();
    await w.call('settings:set', 'authToken', null); await w.exit(); assert.deepStrictEqual(w.main(APP), REAL);
    w.events.length = 0; w.flags.add(OTHER_APP); await w.wait(600); assert.ok(!w.ev('game-start', OTHER_APP), 'logged out: new games are not watched');
  },

  // --- bug 5: closing the window ---
  async 'x-hides'(w) {
    await w.boot(); await w.call('win:close');
    assert.strictEqual(w.quit, false, 'still running'); assert.strictEqual(w.win.visible, false); assert.ok(!w.win.gone);
    w.tray.find((x) => x.click).click(); assert.strictEqual(w.win.visible, true);
  },
  async 'tray-quit-idle'(w) { await w.boot(); clickTray(w); await w.until(() => w.quit, 'quit'); assert.strictEqual(w.asked.length, 0); },
  async 'tray-quit-while-playing'(w) {
    w.knows('alice'); put(w, A, REAL); w.steam = true; w.activeUser = A; await w.boot(); w.flags.add(APP); await w.started();
    clickTray(w); await w.until(() => w.asked.length, 'a warning'); await w.wait(100); assert.strictEqual(w.quit, false, 'cancel keeps it running');
    w.answers = [/Sao lưu/]; clickTray(w); await w.until(() => w.quit, 'quit'); assert.deepStrictEqual(w.main(APP), REAL);
  },
  async 'tray-quit-backup-fails'(w) { // never hangs, never quits behind the user's back
    w.knows('alice'); put(w, A, REAL); w.steam = true; w.activeUser = A; await w.boot(); w.flags.add(APP); await w.started();
    w.putFails = true; w.answers = [/Sao lưu/, /Vẫn thoát/]; clickTray(w); await w.until(() => w.quit, 'quit'); assert.strictEqual(w.asked.length, 2);
  },

  // --- bug 6: starting another game ---
  async 'next-game-waits-for-backup'(w) {
    w.knows('alice'); await w.boot(); await w.play(); await w.started(); put(w, A, REAL);
    w.flags.delete(APP); w.log.length = 0; // exits; the next game is started right away
    await w.play('alice', OTHER_APP);
    assert.ok(w.log.includes('upload ' + APP) && w.log.indexOf('upload ' + APP) < w.log.indexOf('kill'), 'order: ' + w.log.join(', '));
    assert.deepStrictEqual(w.main(APP), REAL); assert.ok(w.ev('backup-wait'), 'the user is told');
  },
  async 'next-game-previous-still-running'(w) {
    w.knows('alice'); await w.boot(); await w.play(); await w.started(); put(w, A, REAL); w.log.length = 0;
    let r = await w.play('alice', OTHER_APP); // cancel
    assert.strictEqual(r.ok, false); assert.ok(!w.log.includes('kill'), 'the running game was not killed');
    w.answers = [/Đóng game/]; r = await w.play('alice', OTHER_APP);
    assert.ok(r.ok); assert.ok(w.log.indexOf('upload ' + APP) >= 0 && w.log.indexOf('upload ' + APP) < w.log.indexOf('kill'), 'order: ' + w.log.join(', '));
  },
  async 'next-game-backup-fails'(w) { // bounded wait, then the user decides
    w.knows('alice'); await w.boot(); await w.play(); await w.started(); put(w, A, REAL); w.putFails = true; w.flags.delete(APP);
    w.answers = [/Bỏ qua/]; const r = await w.play('alice', OTHER_APP);
    assert.ok(r.ok); assert.strictEqual(w.asked.length, 1); assert.ok(w.log.includes('play ' + OTHER_APP));
    w.putFails = false;
  },
  async 'next-game-previous-has-no-save'(w) { // nothing to lose: no questions
    w.knows('alice'); await w.boot(); await w.play(); await w.started(); w.flags.delete(APP);
    const r = await w.play('alice', OTHER_APP); assert.ok(r.ok); assert.strictEqual(w.asked.length, 0);
  },

  // --- file names (real tar.exe) ---
  async 'names-survive-a-round-trip'(w) { // same letters, composed and as the Windows Vietnamese keyboard types them, are two names
    w.knows('alice'); await w.boot(); await w.play(); await w.started();
    put(w, A, NAMES); await w.exit();
    w.steam = false; w.wipe(); await w.play('bob');
    assert.deepStrictEqual(fs.readdirSync(path.join(w.STEAM, 'userdata', B, APP, 'remote'), { recursive: true }).length, Object.keys(NAMES).length + 1);
    same(w, B, NAMES);
  },
  async 'names-user-folder'(w) { // Windows user "Nhật": %TEMP% is inside that folder
    process.env.TEMP = process.env.TMP = path.join(w.BOX, 'Nhật 存'); fs.mkdirSync(process.env.TEMP);
    w.knows('alice'); w.cloud(APP, REAL); await w.boot(); await w.play(); same(w, A, REAL);
    await w.started(); w.save(A, APP, 'slot1', 'MORE ' + REAL.slot1); await w.exit();
    assert.strictEqual(w.main(APP).slot1, 'MORE ' + REAL.slot1);
  },
  async 'names-in-packs-of-other-tools'(w) {
    w.knows('alice'); await w.boot();
    const cases = [ // [bytes of the name, zip flags, name on disk]
      [[Buffer.from('remote/Lưu.sav'), 2048, 'Lưu.sav'], [Buffer.from('remote/存档.sav'), 2048, '存档.sav']], // Go, .NET, Ludusavi
      [[Buffer.from('remote/Lưu.sav'), 0, 'Lưu.sav'], [Buffer.from('remote\\存档.sav'), 0, '存档.sav']], // UTF-8 without saying so
      [[Buffer.from('remote/a?b.sav'), 0, 'a_b.sav']], // launcher up to 0.4.1
      [[Buffer.from([...Buffer.from('remote/caf'), 0x82]), 0, 'café']], // the system code page (437 and 850 agree on é)
    ];
    for (const c of cases) {
      w.wipe(); const id = w.cloudZip(APP, rawZip(c));
      const r = await w.call('wcs:restore', { token: 'tok', appId: APP, versionId: id, username: 'alice' });
      assert.ok(r.ok, r.error); assert.deepStrictEqual(fs.readdirSync(path.join(w.STEAM, 'userdata', A, APP, 'remote')).sort(), c.map((x) => x[2]).sort());
    }
    for (const bad of ['remote/../../../evil', '/evil', 'C:/evil', 'remote/a:b']) {
      const r = await w.call('wcs:restore', { token: 'tok', appId: APP, versionId: w.cloudZip(APP, rawZip([[Buffer.from(bad), 2048], [Buffer.from('remote/ok'), 2048]])), username: 'alice' });
      assert.ok(!r.ok, bad + ' refused'); assert.strictEqual(w.read(A, APP, 'ok'), null);
    }
  },

  // --- old cloud formats ---
  async 'old-formats-restore'(w) {
    w.knows('alice'); await w.boot();
    const mk = (files) => { const d = fs.mkdtempSync(path.join(w.BOX, 'f-')); for (const [n, b] of Object.entries(files)) { fs.mkdirSync(path.dirname(path.join(d, n)), { recursive: true }); fs.writeFileSync(path.join(d, n), b); } return w.cloudDir(APP, d, path.join(w.BOX, 'f.zip')); };
    for (const v of [mk({ slot1: 'FORMAT' }), mk({ 'x/remote/slot1': 'FORMAT' }), w.cloud(APP, { slot1: 'FORMAT' })]) {
      w.wipe(); const r = await w.call('wcs:restore', { token: 'tok', appId: APP, versionId: v, username: 'alice' });
      assert.ok(r.ok, r.error); assert.strictEqual(w.read(A, APP, 'slot1'), 'FORMAT');
    }
  },
  async 'new-texts-in-four-languages'() {
    const I18N = new Function(fs.readFileSync(path.join(SRC, 'renderer', 'i18n.js'), 'utf8') + ';return I18N;')();
    const used = [...new Set((['main.js', 'renderer/app.js'].map((f) => fs.readFileSync(path.join(SRC, f), 'utf8')).join('').match(/'save\.\w+'/g) || []).map((s) => s.slice(1, -1)))];
    assert.ok(used.length > 10);
    for (const l of ['vi', 'en', 'ru', 'zh']) for (const k of new Set([...used, ...Object.keys(I18N.vi).filter((x) => x.startsWith('save.'))])) {
      assert.ok(I18N[l][k], `${l} ${k}`);
      assert.deepStrictEqual((I18N[l][k].match(/\{\w+\}/g) || []).sort(), (I18N.vi[k].match(/\{\w+\}/g) || []).sort(), `placeholders of ${l} ${k}`);
    }
  },
};

const name = process.argv[2];
if (name) {
  const w = makeWorld();
  cases[name](w).then(() => process.exit(0), (e) => { console.error(String(e.stack).split('\n').slice(0, 6).join('\n')); if (process.env.VERBOSE) console.error(w.log, w.events, w.asked); process.exit(1); });
} else {
  let bad = 0;
  for (const n of Object.keys(cases)) {
    const r = cp.spawnSync(process.execPath, [__filename, n], { encoding: 'utf8', timeout: 90000, windowsHide: true });
    if (r.status) bad++;
    console.log(`${r.status === 0 ? 'ok  ' : 'FAIL'} ${n}${r.status === 0 ? '' : '\n       ' + (r.stderr || 'timed out').trim().split('\n').slice(0, 2).join(' ').slice(0, 230)}`);
  }
  console.log(bad ? `${bad} of ${Object.keys(cases).length} FAILED` : `all ${Object.keys(cases).length} passed`);
  process.exit(bad ? 1 : 0);
}
