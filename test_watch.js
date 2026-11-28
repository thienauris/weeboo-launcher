// Run (app closed): npx electron test_watch.js
// Watcher must react to ANY Steam app that starts (registry Apps\<id>\Running=1), not just the launched one:
// start -> sync event, exit -> backup event. Uses fake appId 999999 and a fake save folder.
const { app, safeStorage } = require('electron');
const fs = require('fs'); const path = require('path'); const assert = require('assert');
const { execFileSync } = require('child_process');
const wcs = require('./src/main/wcs');
app.setPath('userData', path.join(process.env.APPDATA, 'Weeboo Launcher'));
const APP = '999999';
require('./src/main/savepaths.json')[APP] = ['<winLocalAppData>/WcsTest/<storeUserId>/Saves'];
const key = 'HKCU\\Software\\Valve\\Steam\\Apps\\' + APP;
const setRunning = (v) => execFileSync('reg', ['add', key, '/v', 'Running', '/t', 'REG_DWORD', '/d', String(v), '/f'], { stdio: 'ignore' });
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

app.whenReady().then(async () => {
  const s = JSON.parse(fs.readFileSync(path.join(process.env.APPDATA, 'Weeboo Launcher', 'settings.json'), 'utf8'));
  const token = safeStorage.decryptString(Buffer.from(s.authToken.v, 'base64'));
  const roots = await wcs.steamRoots();
  // use whatever account the code itself resolves (Steam may be logged in on this dev box) so paths line up
  const account = (await wcs.resolveAccount(APP, {})).account || fs.readdirSync(path.join(roots[0], 'userdata'))[0];
  const saves = path.join(process.env.LOCALAPPDATA, 'WcsTest', account, 'Saves');
  const events = [];
  try {
    fs.mkdirSync(saves, { recursive: true });
    fs.writeFileSync(path.join(saves, 'slot.sav'), Buffer.alloc(1000, 4));
    // a hidden app must be ignored entirely
    const ignored = [];
    wcs.startWatch(token, null, { remembered: account, hidden: () => [APP] }, (ev) => ignored.push(ev.type));
    setRunning(1); await sleep(12000); setRunning(0); await sleep(12000);
    assert.strictEqual(ignored.length, 0, 'hidden app produced no events');
    wcs.stopWatch();
    wcs.startWatch(token, null, { remembered: account }, (ev) => { events.push(ev.type); console.log('  event:', ev.type, ev.ok === false ? ev.error : (ev.action || ''), ev.reason || ''); });
    setRunning(1);
    for (let i = 0; i < 20 && !events.includes('sync'); i++) await sleep(1000);
    assert.ok(events.includes('game-start') && events.includes('sync'), 'start of an unlaunched app triggers sync');
    setRunning(0);
    for (let i = 0; i < 60 && !events.includes('backup'); i++) await sleep(1000);
    assert.ok(events.includes('game-exit') && events.includes('backup'), 'exit triggers backup');
    const vs = await wcs.listVersions(token, APP);
    assert.ok(vs.length >= 1, 'a save version exists on the cloud');
    console.log('WATCH_TEST_OK');
  } finally {
    wcs.stopWatch();
    try { execFileSync('reg', ['delete', key, '/f'], { stdio: 'ignore' }); } catch {}
    fs.rmSync(path.join(process.env.LOCALAPPDATA, 'WcsTest'), { recursive: true, force: true });
  }
  app.quit();
}).catch((e) => { console.log('FAIL', e); app.exit(1); });
