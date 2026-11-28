// Run: start the app with `npx electron . --remote-debugging-port=9333`, then `node test_store.js`
// Checks that the store loads all pages and that the search box filters the grid.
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

  const search = (q) => evalJs(`(function(){const s=document.querySelector('#store-search'); s.value=${JSON.stringify(q)}; s.dispatchEvent(new Event('input'));})()`);
  await evalJs("showScreen('store')");
  await search('');
  let total = 0;
  for (let i = 0; i < 40; i++) { // wait until paging settles
    await sleep(1500);
    const n = await evalJs('state.products.length');
    if (n === total && n > 100) break;
    total = n;
  }
  const cards = await evalJs("document.querySelectorAll('#game-grid .game-card').length");
  console.log('products:', total, 'cards:', cards, 'count label:', await evalJs("document.querySelector('#store-count').textContent"));
  assert.ok(total > 100, 'should load more than the first page');
  assert.strictEqual(cards, total, 'all products rendered');

  await search('sims');
  const hits = await evalJs("Array.from(document.querySelectorAll('#game-grid .game-name')).map(e=>e.textContent)");
  console.log('search "sims":', hits);
  assert.ok(hits.length > 0 && hits.every((h) => h.toLowerCase().includes('sims')), 'search filters by name');

  await search('zzzz-no-such-game');
  console.log('no match text:', await evalJs("document.querySelector('#game-grid').textContent.trim()"));
  await search('');
  assert.strictEqual(await evalJs("document.querySelectorAll('#game-grid .game-card').length"), total, 'clearing search restores all');
  if (process.argv[2]) await search(process.argv[2]); // leave a term in the box for a screenshot
  console.log('STORE_TEST_OK');
  ws.close();
}
main().catch((e) => { console.error('FAIL', e.message); process.exit(1); });
