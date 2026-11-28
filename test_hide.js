// Run: start the app with `npx electron . --remote-debugging-port=9333`, then `node test_hide.js`
// Drives the renderer over CDP to check hide/restore of library games.
const assert = require('assert');

async function main() {
  const targets = await (await fetch('http://127.0.0.1:9333/json')).json();
  const page = targets.find((t) => t.type === 'page' && t.url.includes('index.html'));
  if (!page) throw new Error('renderer page not found: ' + JSON.stringify(targets.map((t) => t.url)));
  const ws = new WebSocket(page.webSocketDebuggerUrl);
  await new Promise((r) => (ws.onopen = r));
  let id = 0;
  const pending = {};
  ws.onmessage = (m) => { const d = JSON.parse(m.data); if (pending[d.id]) { pending[d.id](d); delete pending[d.id]; } };
  const evalJs = (expression) => new Promise((resolve) => {
    const i = ++id; pending[i] = (d) => resolve(d.result && d.result.result ? d.result.result.value : d);
    ws.send(JSON.stringify({ id: i, method: 'Runtime.evaluate', params: { expression, awaitPromise: true, returnByValue: true } }));
  });
  const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

  await evalJs("showScreen('mygames')");
  await sleep(1500);
  const count = (await evalJs("document.querySelectorAll('#mygames-grid .game-card').length"));
  console.log('cards:', count);
  console.log('under click point (947,390):', await evalJs("(e=>e? e.tagName+'.'+e.className : null)(document.elementFromPoint(947,390))"));
  console.log('under click point (947,390) with hover sim:', await evalJs("getComputedStyle(document.querySelector('.hide-btn')).opacity"));

  const before = JSON.parse(await evalJs("JSON.stringify(state.settings.hiddenGames||[])")); // user's real list, restored at the end
  const name = await evalJs("document.querySelector('#mygames-grid .game-card .game-name').textContent");
  await evalJs("document.querySelector('#mygames-grid .hide-btn').click()");
  await sleep(1500);
  const after = await evalJs("document.querySelectorAll('#mygames-grid .game-card').length");
  const hidden = await evalJs("JSON.stringify(state.settings.hiddenGames)");
  const btn = await evalJs("document.querySelector('#btn-unhide').textContent + '|' + document.querySelector('#btn-unhide').disabled");
  console.log('hid:', name, '-> cards:', after, 'hidden:', hidden, 'btn:', btn);
  assert.strictEqual(after, count - 1, 'one card should be hidden');
  assert.strictEqual(JSON.parse(hidden).length, before.length + 1, 'one more id stored');
  const hiddenApp = await evalJs("JSON.stringify(state.settings.hiddenApps)");
  assert.strictEqual(JSON.parse(hiddenApp).length, before.length + 1, 'matching app_id stored for cloud/watcher');
  // the list must also be on R2 so a fresh rental machine hides the same games
  const r2 = JSON.parse((await require('./src/main/r2').get('users/639/hidden.json')).text);
  assert.deepStrictEqual([r2.hiddenGames, r2.hiddenApps], [JSON.parse(hidden), JSON.parse(hiddenApp)], 'hidden.json on R2 matches');

  // pin: the last visible card moves to the top in the library and in the cloud dropdown, and the pin reaches R2
  const pinsBefore = JSON.parse(await evalJs("JSON.stringify(state.settings.pinnedGames||[])"));
  const lastName = await evalJs("(c=>c[c.length-1].querySelector('.game-name').textContent)(document.querySelectorAll('#mygames-grid .game-card'))");
  await evalJs("(c=>c[c.length-1].querySelector('.pin-btn').click())(document.querySelectorAll('#mygames-grid .game-card'))"); await sleep(1500);
  assert.strictEqual(await evalJs("document.querySelector('#mygames-grid .game-card .game-name').textContent"), lastName, 'pinned game first in library');
  assert.ok(await evalJs("document.querySelector('#mygames-grid .pin-btn').classList.contains('pinned')"), 'pin button marked');
  const pinnedApp = JSON.parse(await evalJs("JSON.stringify(state.settings.pinnedApps)"))[0];
  await evalJs("showScreen('cloudsave')"); await sleep(1500);
  if (pinnedApp) assert.strictEqual(await evalJs("document.querySelector('#cs-game option').value"), pinnedApp, 'pinned game first in cloud dropdown');
  await evalJs("showScreen('mygames')"); await sleep(500);
  assert.deepStrictEqual(JSON.parse((await require('./src/main/r2').get('users/639/hidden.json')).text).pinnedGames, JSON.parse(await evalJs("JSON.stringify(state.settings.pinnedGames)")), 'pins on R2');
  await evalJs("document.querySelector('#mygames-grid .pin-btn').click()"); await sleep(1500); // unpin again
  assert.deepStrictEqual(JSON.parse(await evalJs("JSON.stringify(state.settings.pinnedGames)")), pinsBefore, 'unpin restores the list');
  await evalJs("showScreen('cloudsave')"); await sleep(1500);
  const opts = await evalJs("Array.from(document.querySelectorAll('#cs-game option')).map(o=>o.value)");
  assert.ok(!opts.includes(JSON.parse(hiddenApp)[0]), 'hidden game absent from the cloud tab');
  await evalJs("showScreen('mygames')"); await sleep(500);

  await evalJs("document.querySelector('#btn-unhide').click()");
  await sleep(300);
  const restored = await evalJs("document.querySelectorAll('#mygames-grid .game-card').length");
  const btn2 = await evalJs("document.querySelector('#btn-unhide').textContent + '|' + document.querySelector('#btn-unhide').disabled");
  console.log('restored -> cards:', restored, 'btn:', btn2);
  assert.strictEqual(restored, count + before.length, 'all cards back');
  await evalJs(`setHiddenGames(${JSON.stringify(before)})`); await sleep(1500); // put the user's list back (local + R2)
  console.log('HIDE_TEST_OK');
  ws.close();
}
main().catch((e) => { console.error('FAIL', e.message); process.exit(1); });
