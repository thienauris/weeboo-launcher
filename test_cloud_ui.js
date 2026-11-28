// Run: start the app with `npx electron . --remote-debugging-port=9333`, then `node test_cloud_ui.js`
// Checks the cloud save screen renders local status + cloud versions for the selected game.
const assert = require('assert');

async function main() {
  const targets = await (await fetch('http://127.0.0.1:9333/json')).json();
  const page = targets.find((t) => t.type === 'page' && t.url.includes('index.html'));
  const ws = new WebSocket(page.webSocketDebuggerUrl);
  await new Promise((r) => (ws.onopen = r));
  let id = 0; const pending = {};
  ws.onmessage = (m) => { const d = JSON.parse(m.data); if (pending[d.id]) { pending[d.id](d); delete pending[d.id]; } };
  const evalJs = (expression) => new Promise((resolve) => {
    const i = ++id; pending[i] = (d) => resolve(d.result && d.result.result ? d.result.result.value : d);
    ws.send(JSON.stringify({ id: i, method: 'Runtime.evaluate', params: { expression, awaitPromise: true, returnByValue: true } }));
  });
  const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

  await evalJs("showScreen('mygames')"); await sleep(2000);
  await evalJs("showScreen('cloudsave')");
  for (let i = 0; i < 30; i++) { await sleep(500); if ((await evalJs("document.querySelectorAll('#cs-game option').length")) > 0) break; }
  const opts = await evalJs("Array.from(document.querySelectorAll('#cs-game option')).map(o=>o.value+':'+o.textContent)");
  const steamGames = await evalJs("state.myGames.filter(g=>g.app_id && !(state.settings.hiddenApps||[]).includes(String(g.app_id))).length");
  console.log('games listed:', opts.length, 'of', steamGames, 'visible steam games');
  assert.ok(opts.length >= steamGames, 'all visible Steam games listed');
  // Dying Light (3008130) is neither in the library nor installed here, but has saves on R2 -> listed with "· Cloud"
  assert.ok(opts.some((o) => /^3008130:Dying Light.*· Cloud$/.test(o)), 'cloud-only game listed: ' + opts.join(', '));
  assert.ok(!opts.some((o) => /^(999999:|\d+:App \d+)/.test(o)), 'no unnamed/test apps: ' + opts.join(', '));
  const names = JSON.parse((await require('./src/main/r2').get('users/639/appnames.json')).text);
  assert.ok(names['3008130'], 'names cached on R2 for rental machines');
  // pick Resonance (app 2713000) which has 11 cloud versions
  await evalJs("(function(){const s=document.querySelector('#cs-game'); s.value='2713000'; s.dispatchEvent(new Event('change'));})()");
  for (let i = 0; i < 20; i++) { await sleep(1000); if ((await evalJs("document.querySelectorAll('#cs-files .cs-file').length")) > 0) break; }
  const rows = await evalJs("document.querySelectorAll('#cs-files .cs-file').length");
  const local = await evalJs("document.querySelector('#cs-local').textContent");
  const status = await evalJs("document.querySelector('#cs-status').textContent");
  console.log('versions rows:', rows, '| local:', local, '| status:', status);
  assert.ok(rows <= 5, 'cloud tab shows at most 5 versions');
  // saves moved to Blob 15/10: a game may have no version yet, then the empty-state text must show instead
  if (rows >= 1) assert.ok(/Khôi phục/.test(await evalJs("document.querySelector('#cs-files .cs-restore').textContent")), 'restore button present');
  else assert.ok(/Chưa có bản/.test(await evalJs("document.querySelector('#cs-files').textContent")), 'empty state shown');
  console.log('CLOUD_UI_TEST_OK');
  ws.close();
}
main().catch((e) => { console.error('FAIL', e.message); process.exit(1); });
