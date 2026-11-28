// Run with the app started as `npx electron . --remote-debugging-port=9333`: feeds a fake backup event and checks the log panel
const assert = require('assert');
(async () => {
  const t = await (await fetch('http://127.0.0.1:9333/json')).json();
  const p = t.find((x) => x.url.includes('index.html'));
  const ws = new WebSocket(p.webSocketDebuggerUrl);
  await new Promise((r) => (ws.onopen = r));
  const v = await new Promise((res) => {
    ws.onmessage = (m) => res(JSON.parse(m.data).result.result.value);
    ws.send(JSON.stringify({ id: 1, method: 'Runtime.evaluate', params: { expression: "onWcsEvent({type:'backup',ok:true,appId:'3010850'}); document.querySelector('#cs-log').textContent", returnByValue: true } }));
  });
  console.log('log panel:', v);
  assert.ok(/Gears of War/.test(v), 'backup event appears in the log with the game name');
  console.log('WCSLOG_TEST_OK');
  ws.close();
})().catch((e) => { console.error('FAIL', e.message); process.exit(1); });
