// Run: start the app with `npx electron . --remote-debugging-port=9333`, then `node test_cred.js`
// Checks the rented-account card on "My games": masked by default, toggle shows it, stopPlay clears it.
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

  await evalJs("showScreen('mygames')");
  assert.strictEqual(await evalJs("document.querySelector('#steam-cred').classList.contains('hidden')"), true, 'hidden before play');

  await evalJs("renderSteamCred({ username: 'rent_user1', password: 'p@ss1234' })");
  assert.strictEqual(await evalJs("document.querySelector('#steam-cred').classList.contains('hidden')"), false, 'visible after play');
  assert.strictEqual(await evalJs("document.querySelector('#cred-user').textContent"), 'rent_user1');
  assert.strictEqual(await evalJs("document.querySelector('#cred-pass').textContent"), '••••••••', 'masked by default');

  await evalJs("document.querySelector('#cred-toggle').click()");
  assert.strictEqual(await evalJs("document.querySelector('#cred-pass').textContent"), 'p@ss1234', 'shown after toggle');
  await evalJs("document.querySelector('#cred-toggle').click()");
  assert.strictEqual(await evalJs("document.querySelector('#cred-pass').textContent"), '••••••••', 'masked again');

  await evalJs("renderSteamCred({ username: 'rent_user2', password: null })");
  assert.strictEqual(await evalJs("document.querySelector('#cred-pass').textContent"), t_vi('cred.noPass'));

  await evalJs("renderSteamCred(null)"); // what stopPlay does
  assert.strictEqual(await evalJs("document.querySelector('#steam-cred').classList.contains('hidden')"), true, 'hidden after stop');
  assert.strictEqual(await evalJs("document.querySelector('#cred-pass').textContent"), '', 'password cleared from DOM');
  console.log('test_cred OK');
  ws.close();
}
const t_vi = (k) => require('fs').readFileSync('renderer/i18n.js', 'utf8').match(new RegExp(`'${k.replace('.', '\\.')}': '([^']*)'`))[1];
main().catch((e) => { console.error(e); process.exit(1); });
