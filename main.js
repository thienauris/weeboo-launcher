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

let win = null;
let tray = null;
let settings = null;

const gotLock = app.requestSingleInstanceLock();
if (!gotLock) {
  app.quit();
} else {
  app.on('second-instance', () => {
    if (win) {
      if (win.isMinimized()) win.restore();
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
    },
  });
  win.loadFile(path.join(__dirname, 'renderer', 'index.html'));
  const sendMax = () => win && win.webContents.send('win:maximized', win.isMaximized());
  win.on('maximize', sendMax);
  win.on('unmaximize', sendMax);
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
// account lookup hints: Steam username -> userdata id remembered after each login (steamAccounts), plus the last one seen
function wcsOpts(username) {
  const map = settings.data.steamAccounts || {};
  // hiddenApps: games the user removed with ✕ -> the watcher neither syncs nor backs them up
  return { username, remembered: (username && map[username]) || settings.data.lastSteamAccount, hidden: () => settings.data.hiddenApps || [] };
}
async function rememberAccount(username) {
  const au = await wcs.activeAccount();
  if (!au) return null;
  settings.set('lastSteamAccount', au);
  if (username) settings.set('steamAccounts', { ...(settings.data.steamAccounts || {}), [username]: au });
  return au;
}
const sendWcs = (ev) => { console.log('[wcs]', JSON.stringify(ev).slice(0, 300)); if (win) win.webContents.send('wcs:event', ev); };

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
  ipcMain.handle('wcs:backup', wcsCall(({ token, appId, username }) => wcs.backup(token, appId, wcsOpts(username))));
  ipcMain.handle('wcs:restore', wcsCall(async ({ token, appId, versionId, username, keepIndex }) => {
    // the launcher owns Steam's lifecycle (it already kills Steam to log in), so close it here too
    await rememberAccount(username);
    await new Promise((r) => execFile('taskkill', ['/IM', 'steam.exe', '/T', '/F'], () => r()));
    await new Promise((r) => setTimeout(r, 2000));
    return wcs.restore(token, appId, versionId, { ...wcsOpts(username), keepIndex: !!keepIndex });
  }));
  ipcMain.handle('wcs:shaderInfo', wcsCall(async ({ appId }) => ({ gpu: await wcs.gpuKey(), versions: await wcs.shaderVersions(appId) })));
  ipcMain.handle('wcs:deleteVersion', wcsCall(({ appId, versionId }) => wcs.deleteVersion(appId, versionId)));
  ipcMain.handle('wcs:deleteApp', wcsCall(({ appId }) => wcs.deleteApp(appId)));
  const shaderProgress =(appId) => (p) => sendWcs({ type: 'shader-progress', appId, ...p });
  ipcMain.handle('wcs:shaderBackup', wcsCall(({ appId }) => wcs.shaderBackup(appId, { force: true, onProgress: shaderProgress(appId) }))); // manual = opt-in / overwrite
  ipcMain.handle('wcs:shaderRestore', wcsCall(({ appId }) => wcs.shaderRestore(appId, { onProgress: shaderProgress(appId) })));

  ipcMain.handle('steam:launchLogin', async (_e, { username, password, app_id, token }) => {
    console.log('[steam] IPC:', username, 'pass:', !!password, 'app_id:', app_id);
    const steamExe = await findSteamExe();
    console.log('[steam] exe:', steamExe);
    if (!steamExe) return { ok: false, error: 'no_steam' };
    const kill = () => new Promise((r) => execFile('taskkill', ['/IM', 'steam.exe', '/T', '/F'], () => r()));
    const regAdd = (name, type, val) => new Promise((r) => execFile('reg', ['add', 'HKCU\\Software\\Valve\\Steam', '/v', name, '/t', type, '/d', val, '/f'], () => r()));
    const launch = (args) => { const p = spawn(steamExe, args, { detached: true, stdio: 'ignore' }); p.unref(); };
    await rememberAccount(username);
    await kill();
    await new Promise((r) => setTimeout(r, 1500));
    await regAdd('AutoLoginUser', 'REG_SZ', String(username || ''));
    await regAdd('RememberPassword', 'REG_DWORD', '1');
    const login = password ? ['-login', String(username), String(password)] : [];

    // WCS rule #1: restore BEFORE the game first runs, with Steam closed. If the userdata account for this
    // username is unknown (fresh machine), log Steam in once just to learn it, close it, then sync.
    let sync = null;
    if (app_id && token) {
      try {
        let acc = (await wcs.resolveAccount(app_id, wcsOpts(username))).account;
        if (!acc && password) {
          launch(login);
          for (let i = 0; i < 45 && !acc; i++) { await new Promise((r) => setTimeout(r, 2000)); acc = await rememberAccount(username); }
          await kill();
          await new Promise((r) => setTimeout(r, 2000));
        }
        sync = acc ? await wcs.sync(token, app_id, wcsOpts(username)) : { action: 'skip', reason: 'no-account' };
      } catch (err) { sync = { action: 'error', error: String(err && err.message || err) }; }
      console.log('[wcs] sync before play:', JSON.stringify(sync).slice(0, 300));
    }

    // Same single command as the original SteamWorkerWindows.launchGame: -login user pass -applaunch id
    const args = [...login];
    if (app_id) args.push('-applaunch', String(app_id));
    try { launch(args); } catch (err) { return { ok: false, error: String(err && err.message || err) }; }
    if (app_id && token) wcs.startWatch(token, app_id, wcsOpts(username), sendWcs); // auto-backup when the game exits
    setTimeout(() => rememberAccount(username), 60000); // Steam is logged in by then: map username -> userdata id
    return { ok: true, exe: steamExe, autoLogin: !!password, sync };
  });

  // Owned game + the user's own Steam account: no play-request/lock_online, so no rental quota.
  // Steam only allows one session per account, so signing in here kicks whoever else is logged in.
  ipcMain.handle('steam:launchOwn', async (_e, { app_id, token } = {}) => {
    const acc = ownSteamAccount();
    if (!acc) return { ok: false, error: 'no_account' };
    const steamExe = await findSteamExe();
    if (!steamExe) return { ok: false, error: 'no_steam' };
    const kill = () => new Promise((r) => execFile('taskkill', ['/IM', 'steam.exe', '/T', '/F'], () => r()));
    const regAdd = (name, type, val) => new Promise((r) => execFile('reg', ['add', 'HKCU\\Software\\Valve\\Steam', '/v', name, '/t', type, '/d', val, '/f'], () => r()));
    const launch = (args) => { const p = spawn(steamExe, args, { detached: true, stdio: 'ignore' }); p.unref(); };
    await kill();
    await new Promise((r) => setTimeout(r, 1500));
    await regAdd('AutoLoginUser', 'REG_SZ', acc.username);
    await regAdd('RememberPassword', 'REG_DWORD', '1');

    let sync = null;
    if (app_id && token) {
      try { sync = await wcs.sync(token, app_id, wcsOpts(acc.username)); }
      catch (err) { sync = { action: 'error', error: String(err && err.message || err) }; }
      console.log('[wcs] sync before play (own account):', JSON.stringify(sync).slice(0, 300));
    }

    const args = acc.password ? ['-login', acc.username, acc.password] : [];
    if (app_id) args.push('-applaunch', String(app_id));
    try { launch(args); } catch (err) { return { ok: false, error: String(err && err.message || err) }; }
    if (app_id && token) wcs.startWatch(token, app_id, wcsOpts(acc.username), sendWcs);
    setTimeout(() => rememberAccount(acc.username), 60000);
    return { ok: true, exe: steamExe, autoLogin: !!acc.password, sync };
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
  app.on('activate', () => { if (BrowserWindow.getAllWindows().length === 0) createWindow(); });
});

app.on('window-all-closed', () => { app.quit(); });
app.on('will-quit', () => { globalShortcut.unregisterAll(); wcs.stopWatch(); });
