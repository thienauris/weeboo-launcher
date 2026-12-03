const { app, BrowserWindow, ipcMain, Tray, Menu, globalShortcut, Notification, shell, nativeImage, safeStorage, dialog } = require('electron');
const path = require('path');
const fs = require('fs');
const crypto = require('crypto');
const { spawn, execFile } = require('child_process');
const https = require('https');
const http = require('http');
const { Settings } = require('./src/main/settings');
const { httpRequest } = require('./src/main/api');
const wcs = require('./src/main/wcs');
const r2 = require('./src/main/r2');
const I18N = require('./renderer/i18n');

let win = null;
let tray = null;
let settings = null;

const gotLock = app.requestSingleInstanceLock();
let quitting = !gotLock; // false = X hides to the tray and quitting goes through quitApp()
if (!gotLock) {
  app.quit();
} else {
  app.on('second-instance', () => {
    if (win) {
      if (win.isMinimized()) win.restore();
      win.show(); // may be hidden in the tray
      win.focus();
    }
  });
}

function getHwid() {
  let id = settings && settings.data.hwid;
  if (!id) {
    id = crypto.randomUUID().replace(/-/g, '');
    if (settings) settings.set('hwid', id);
  }
  return crypto.createHash('sha256').update(String(id)).digest('hex').slice(0, 32);
}

function createWindow() {
  win = new BrowserWindow({
    width: 1280,
    height: 820,
    minWidth: 1080,
    minHeight: 700,
    frame: false,
    backgroundColor: '#0b0e14',
    icon: path.join(__dirname, 'assets', 'icon.png'),
    webPreferences: {
      preload: path.join(__dirname, 'preload.js'),
      contextIsolation: true,
      nodeIntegration: false,
      backgroundThrottling: false, // the rental heartbeat runs in this window, also while it is hidden in the tray
    },
  });
  win.loadFile(path.join(__dirname, 'renderer', 'index.html'));
  const sendMax = () => win && win.webContents.send('win:maximized', win.isMaximized());
  win.on('maximize', sendMax);
  win.on('unmaximize', sendMax);
  // X hides to the tray: the save watcher must still be there when the game exits
  let told = false;
  win.on('close', (e) => {
    if (quitting) return;
    e.preventDefault();
    win.hide();
    if (!told && Notification.isSupported()) new Notification({ title: 'Weeboo Launcher', body: T('save.inTray') }).show();
    told = true;
  });
  win.on('closed', () => { win = null; });
}

function createTray() {
  const img = nativeImage.createFromPath(path.join(__dirname, 'assets', 'icon.png')).resize({ width: 16, height: 16 });
  tray = new Tray(img);
  tray.setToolTip('Weeboo Launcher');
  tray.setContextMenu(Menu.buildFromTemplate([
    { label: 'Mở Weeboo Launcher', click: () => { if (win) { win.show(); win.focus(); } } },
    { type: 'separator' },
    { label: 'Thoát', click: () => app.quit() },
  ]));
  tray.on('click', () => { if (win) { win.show(); win.focus(); } });
}

/* ---------- secure token storage (DPAPI via safeStorage) ---------- */
function encryptValue(value) {
  if (value == null) return null;
  if (safeStorage.isEncryptionAvailable()) {
    return { __enc: true, v: safeStorage.encryptString(String(value)).toString('base64') };
  }
  return value;
}
function decryptValue(value) {
  if (value && typeof value === 'object' && value.__enc) {
    try { return safeStorage.decryptString(Buffer.from(value.v, 'base64')); }
    catch { return null; }
  }
  return value;
}

// The user's own Steam account (games they bought): bypasses the rental pool and its 10-players/24h limit.
function ownSteamAccount() {
  const a = settings && settings.data.steamAccount;
  if (!a || !a.username) return null;
  return { username: String(a.username), password: decryptValue(a.password) || null };
}

/* ---------- cloud save (WCS) helpers ---------- */
// With a username only the account proven to belong to it is used (wcs.resolveAccount); the last one seen is a hint for
// the cloud screen when nobody was asked for. The old settings.steamAccounts map could be wrong and is no longer read.
function wcsOpts(username) {
  return { username, remembered: username ? null : settings.data.lastSteamAccount };
}
async function rememberAccount() {
  const au = (await wcs.steamRunning()) && (await wcs.activeAccount());
  if (au) settings.set('lastSteamAccount', au);
}
const sendWcs = (ev) => { console.log('[wcs]', JSON.stringify(ev).slice(0, 300)); if (win) win.webContents.send('wcs:event', ev); };

// hiddenApps: games the user removed with ✕ -> the watcher neither syncs nor backs them up
function watchSaves(token) {
  if (token) wcs.startWatch(token, { hidden: () => settings.data.hiddenApps || [] }, sendWcs);
  else wcs.stopWatch();
}

/* ---------- questions about saves: native dialogs, so they also work while the window is hidden ---------- */
function T(key, vars = {}) {
  const s = (I18N[settings.data.lang] || I18N.vi)[key] || I18N.vi[key] || key;
  return s.replace(/\{(\w+)\}/g, (m, k) => (vars[k] === undefined ? m : vars[k]));
}
// -> index of the button; closing the dialog = the last button, always the one that changes nothing
async function ask(message, detail, buttons) {
  const o = { type: 'warning', title: 'Weeboo Launcher', message, detail, buttons, defaultId: buttons.length - 1, cancelId: buttons.length - 1, noLink: true };
  return (await (win && win.isVisible() ? dialog.showMessageBox(win, o) : dialog.showMessageBox(o))).response;
}

// Closing Steam kills the running game, and the next game must not start before the previous save is in the cloud.
// Waits for pending backups (3 minutes at most, then the user decides). false = the user cancelled.
const BACKUP_WAIT = 180000;
const agreed = new Set(); // what the user already said yes to for this launch: 'close <appId>' / 'skip <appId>'
async function settleGames(closing) {
  for (;;) {
    const open = (await wcs.openGames()).filter((g) => g.state !== 'shader' && !agreed.has('skip ' + g.appId));
    const running = open.filter((g) => g.state === 'running' && !agreed.has('close ' + g.appId));
    if (running.length) {
      const b = await ask(T('save.gameRunning'), T('save.gameRunningDetail'), [T('save.recheck'), T('save.closeGame'), T('save.cancel')]);
      if (b === 2) return false;
      if (b === 1) running.forEach((g) => agreed.add('close ' + g.appId));
      continue;
    }
    const todo = open.filter((g) => closing || g.state !== 'running').map((g) => g.appId);
    if (!todo.length) return true;
    sendWcs({ type: 'backup-wait', appId: todo[0] });
    if (await wcs.finishBackups(todo, BACKUP_WAIT)) return true;
    const b = await ask(T('save.backupStuck'), T('save.backupStuckDetail'), [T('save.retry'), T('save.skipBackup'), T('save.cancel')]);
    if (b === 2) return false;
    if (b === 1) todo.forEach((id) => agreed.add('skip ' + id));
  }
}
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
const killSteam = async () => {
  await new Promise((r) => execFile('taskkill', ['/IM', 'steam.exe', '/T', '/F'], () => r()));
  await sleep(1500);
  for (let i = 0; i < 10 && await wcs.steamRunning(); i++) await sleep(1000);
};
async function closeSteam() {
  const ok = await settleGames(true);
  if (ok) await killSteam();
  agreed.clear();
  return ok;
}

async function quitApp() {
  for (;;) {
    const open = await wcs.openGames();
    if (!open.length) break;
    const b = await ask(T('save.quitTitle'), T(open.some((g) => g.state === 'running') ? 'save.quitRunning' : 'save.quitPending'), [T('save.backupAndQuit'), T('save.quitAnyway'), T('save.cancel')]);
    if (b === 2) return;
    if (b === 1 || await wcs.finishBackups(open.map((g) => g.appId), BACKUP_WAIT)) break;
  }
  quitting = true;
  app.quit();
}

/* ---------- Steam control (original app flow) ---------- */
function regQuery(key, value) {
  return new Promise((resolve) => {
    execFile('reg', ['query', key, '/v', value], (err, stdout) => {
      if (err || !stdout) return resolve(null);
      const m = stdout.match(new RegExp(value + '\\s+REG_SZ\\s+(.*)'));
      resolve(m ? m[1].trim() : null);
    });
  });
}

async function findSteamExe() {
  const candidates = [];
  const install = await regQuery('HKLM\\SOFTWARE\\WOW6432Node\\Valve\\Steam', 'InstallPath');
  if (install) candidates.push(install + '\\steam.exe');
  const steamPath = await regQuery('HKCU\\Software\\Valve\\Steam', 'SteamPath');
  if (steamPath) candidates.push(steamPath.replace(/\//g, '\\') + '\\steam.exe');
  candidates.push('C:\\Program Files (x86)\\Steam\\steam.exe');
  for (const p of candidates) {
    try { if (fs.existsSync(p)) return p; } catch {}
  }
  return null;
}

function registerIpc() {
  ipcMain.handle('win:minimize', () => win && win.minimize());
  ipcMain.handle('win:toggleMaximize', () => {
    if (!win) return;
    win.isMaximized() ? win.unmaximize() : win.maximize();
    return win.isMaximized();
  });
  ipcMain.handle('win:close', () => win && win.close());
  ipcMain.handle('win:isMaximized', () => win ? win.isMaximized() : false);

  // hidden games live on R2 too, so a fresh rental machine (settings.json only has autoLogin) hides the same games
  const HIDDEN_KEY = 'users/639/hidden.json';
  const SYNC_KEYS = ['hiddenGames', 'hiddenApps', 'pinnedGames', 'pinnedApps'];
  ipcMain.handle('settings:get', async () => {
    try {
      const h = JSON.parse((await r2.get(HIDDEN_KEY)).text);
      for (const k of SYNC_KEYS) if (Array.isArray(h[k])) settings.set(k, h[k]);
    } catch (e) { if (!/HTTP 404/.test(e.message)) console.warn('hidden.json', e.message); }
    const all = settings.getAll();
    if (all.authToken) all.authToken = decryptValue(all.authToken);
    if (all.steamAccount && all.steamAccount.password) all.steamAccount = { ...all.steamAccount, password: decryptValue(all.steamAccount.password) };
    return all;
  });
  ipcMain.handle('settings:set', async (_e, key, value) => {
    let v = value;
    if (key === 'authToken' && typeof value === 'string' && value) v = encryptValue(value);
    if (key === 'steamAccount' && value && typeof value === 'object' && value.password) v = { ...value, password: encryptValue(String(value.password)) };
    const r = settings.set(key, v);
    if (key === 'authToken') watchSaves(value);
    if (key === 'hiddenApps' || key === 'pinnedApps') { // *Apps is written last by setHiddenGames/setPinnedGames, so all lists are current here
      const body = JSON.stringify(Object.fromEntries(SYNC_KEYS.map((k) => [k, settings.data[k] || []])));
      await r2.req('PUT', HIDDEN_KEY, { body, headers: { 'content-type': 'application/json' } }).catch((e) => console.warn('hidden.json', e.message));
    }
    return r;
  });

  ipcMain.handle('api:request', async (_e, opts) => {
    try { return await httpRequest(opts); }
    catch (err) { return { status: 0, error: String(err && err.message || err) }; }
  });

  /* cloud save (WCS). token = WeePlay JWT, same one the API accepts */
  const wcsCall = (fn) => async (_e, a) => {
    try { return { ok: true, result: await fn(a) }; }
    catch (err) { return { ok: false, error: String(err && err.message || err) }; }
  };
  ipcMain.handle('wcs:installed', wcsCall(({ username } = {}) => wcs.installedApps(wcsOpts(username))));
  ipcMain.handle('wcs:cloudApps', wcsCall(() => wcs.cloudApps()));
  ipcMain.handle('wcs:status', wcsCall(({ appId, username }) => wcs.status(appId, wcsOpts(username))));
  ipcMain.handle('wcs:versions', wcsCall(({ token, appId }) => wcs.listVersions(token, appId)));
  ipcMain.handle('wcs:backup', wcsCall(async ({ token, appId, username }) => {
    const r = await wcs.backup(token, appId, wcsOpts(username));
    // not based on the newest cloud save: it was stored next to it, only the user may promote it
    if (!r.side || await ask(T('save.makeMain'), T('save.makeMainDetail'), [T('save.yesMain'), T('save.keepApart')]) !== 0) return r;
    return wcs.backup(token, appId, { account: r.account, kind: 'main' });
  }));
  ipcMain.handle('wcs:restore', wcsCall(async ({ token, appId, versionId, username, keepIndex }) => {
    const { account } = await wcs.resolveAccount(appId, wcsOpts(username)); // before Steam is closed: it may be the only one who knows
    if (!account) throw new Error(T('save.unknownAccount', { user: username || '?' }));
    // the launcher owns Steam's lifecycle (it already kills Steam to log in), so close it here too
    agreed.clear();
    if (!(await closeSteam())) throw new Error(T('save.cancelled'));
    return wcs.restore(token, appId, versionId, { account, keepIndex: !!keepIndex });
  }));
  ipcMain.handle('wcs:shaderInfo', wcsCall(async ({ appId }) => ({ gpu: await wcs.gpuKey(), versions: await wcs.shaderVersions(appId) })));
  ipcMain.handle('wcs:deleteVersion', wcsCall(({ appId, versionId }) => wcs.deleteVersion(appId, versionId)));
  ipcMain.handle('wcs:deleteApp', wcsCall(({ appId }) => wcs.deleteApp(appId)));
  const shaderProgress =(appId) => (p) => sendWcs({ type: 'shader-progress', appId, ...p });
  ipcMain.handle('wcs:shaderBackup', wcsCall(({ appId }) => wcs.shaderBackup(appId, { force: true, onProgress: shaderProgress(appId) }))); // manual = opt-in / overwrite
  ipcMain.handle('wcs:shaderRestore', wcsCall(({ appId }) => wcs.shaderRestore(appId, { onProgress: shaderProgress(appId) })));

  // Save sync before play, Steam closed. null = the user cancelled, nothing is launched.
  async function syncBeforePlay({ username, password, app_id, token, name, login, launch }) {
    let account = null, choice;
    for (;;) {
      try {
        account = await wcs.accountByUsername(username);
        // Username never seen on this machine: log Steam in once just to learn its account, close it, then sync.
        // ActiveUser is zeroed first, so a value that appears comes from this login and not from a killed session.
        if (!account && !(await wcs.listVersions(token, app_id)).length) return { action: 'skip', reason: 'no-cloud' };
        if (!account && password) {
          await regAdd('ActiveUser', 'REG_DWORD', '0', '\\ActiveProcess');
          launch(login);
          for (let i = 0; i < 45 && !account; i++) {
            await sleep(2000);
            account = await wcs.accountByUsername(username);
            const live = !account && await wcs.activeAccount();
            if (live && String(await regQuery(STEAM_KEY, 'AutoLoginUser')).toLowerCase() === String(username).toLowerCase()) account = live;
          }
          await killSteam();
        }
        if (!account) throw new Error(T('save.unknownAccount', { user: username }));
        const r = await wcs.sync(token, app_id, { account, choice });
        if (r.action !== 'ask') return r;
        const label = (o) => T(o.id === 'local' ? 'save.optLocal' : o.side ? 'save.optSide' : 'save.optCloud');
        const line = (o) => `• ${label(o)}: ${new Date(o.time).toLocaleString('vi-VN')} · ${(o.bytes / 1024).toFixed(1)} KB`;
        const b = await ask(T('save.which', { name: name || app_id }), r.options.map(line).join('\n') + '\n\n' + T('save.whichDetail'), [...r.options.map(label), T('save.cancel')]);
        if (b === r.options.length) return null;
        choice = r.options[b].id;
      } catch (err) {
        const error = String(err && err.message || err);
        const b = await ask(T('save.syncFailed', { name: name || app_id }), error + '\n\n' + T('save.syncFailedDetail'), [T('save.retry'), T('save.playAnyway'), T('save.cancel')]);
        if (b === 2) return null;
        if (b === 1) { wcs.hold(app_id, account); return { action: 'error', error }; }
      }
    }
  }
  const STEAM_KEY = 'HKCU\\Software\\Valve\\Steam';
  const regAdd = (name, type, val, sub = '') => new Promise((r) => execFile('reg', ['add', STEAM_KEY + sub, '/v', name, '/t', type, '/d', val, '/f'], () => r()));
  async function launchGame({ username, password, app_id, token, name }) {
    const steamExe = await findSteamExe();
    console.log('[steam] launch:', username, 'pass:', !!password, 'app_id:', app_id, 'exe:', steamExe);
    if (!steamExe) return { ok: false, error: 'no_steam' };
    const launch = (args) => { const p = spawn(steamExe, args, { detached: true, stdio: 'ignore' }); p.unref(); };
    if (!(await closeSteam())) return { ok: false, error: 'cancelled' };
    await regAdd('AutoLoginUser', 'REG_SZ', String(username || ''));
    await regAdd('RememberPassword', 'REG_DWORD', '1');
    const login = password ? ['-login', String(username), String(password)] : [];

    // WCS rule #1: restore BEFORE the game first runs, with Steam closed.
    let sync = null;
    if (app_id && token) {
      sync = await syncBeforePlay({ username, password, app_id, token, name, login, launch });
      console.log('[wcs] sync before play:', JSON.stringify(sync).slice(0, 300));
      if (!sync) return { ok: false, error: 'cancelled' };
    }

    // Same single command as the original SteamWorkerWindows.launchGame: -login user pass -applaunch id
    const args = [...login];
    if (app_id) args.push('-applaunch', String(app_id));
    try { launch(args); } catch (err) { return { ok: false, error: String(err && err.message || err) }; }
    setTimeout(rememberAccount, 60000); // Steam is logged in by then
    return { ok: true, exe: steamExe, autoLogin: !!password, sync };
  }
  // first thing on Play, before the rental session is switched -> false = stay with the current game
  ipcMain.handle('steam:prepare', () => { agreed.clear(); return settleGames(false); });
  ipcMain.handle('steam:launchLogin', (_e, o) => launchGame(o));

  // Owned game + the user's own Steam account: no play-request/lock_online, so no rental quota.
  // Steam only allows one session per account, so signing in here kicks whoever else is logged in.
  ipcMain.handle('steam:launchOwn', async (_e, o = {}) => {
    const acc = ownSteamAccount();
    return acc ? launchGame({ ...o, ...acc }) : { ok: false, error: 'no_account' };
  });

  ipcMain.handle('app:info', () => ({
    version: app.getVersion(),
    platform: process.platform,
    electron: process.versions.electron,
    node: process.versions.node,
    hwid: getHwid(),
  }));

  ipcMain.handle('autostart:set', (_e, enabled) => {
    app.setLoginItemSettings({ openAtLogin: !!enabled, path: process.execPath });
    return app.getLoginItemSettings().openAtLogin;
  });
  ipcMain.handle('autostart:get', () => app.getLoginItemSettings().openAtLogin);

  ipcMain.handle('notify', (_e, { title, body }) => {
    if (Notification.isSupported()) new Notification({ title, body, icon: path.join(__dirname, 'assets', 'icon.png') }).show();
  });

  ipcMain.handle('hotkey:register', (_e, accelerator) => {
    const ok = globalShortcut.register(accelerator, () => {
      if (win) win.webContents.send('hotkey:fired', accelerator);
    });
    return ok;
  });
  ipcMain.handle('hotkey:unregisterAll', () => { globalShortcut.unregisterAll(); return true; });

  ipcMain.handle('pay:openWindow', async (_e, url) => {
    if (!/^https?:\/\//i.test(url)) return { ok: false };
    const payWin = new BrowserWindow({
      width: 520,
      height: 760,
      parent: win || null,
      title: 'Thanh toán an toàn',
      autoHideMenuBar: true,
      webPreferences: { contextIsolation: true, nodeIntegration: false },
    });
    payWin.setMenuBarVisibility(false);
    payWin.webContents.setWindowOpenHandler(({ url: popupUrl }) => {
      if (/^https?:\/\//i.test(popupUrl)) shell.openExternal(popupUrl);
      return { action: 'deny' };
    });
    payWin.loadURL(url).catch(() => {});
    await new Promise((resolve) => payWin.on('closed', resolve));
    return { ok: true, closed: true };
  });

  ipcMain.handle('shell:openExternal', (_e, url) => {
    if (/^https?:\/\//i.test(url)) shell.openExternal(url);
  });
}

app.whenReady().then(() => {
  settings = new Settings();
  registerIpc();
  createWindow();
  createTray();
  watchSaves(decryptValue(settings.data.authToken));
  app.on('activate', () => { if (BrowserWindow.getAllWindows().length === 0) createWindow(); });
});

let asking = false;
app.on('before-quit', (e) => {
  if (quitting) return;
  e.preventDefault();
  if (!asking) { asking = true; quitApp().finally(() => { asking = false; }); }
});
app.on('window-all-closed', () => { app.quit(); });
app.on('will-quit', () => { globalShortcut.unregisterAll(); });
