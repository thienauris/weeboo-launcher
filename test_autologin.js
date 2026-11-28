// Run: write settings.autoLogin + remove authToken, start `npx electron . --remote-debugging-port=9333`, then `node test_autologin.js`
const assert = require('assert');
(async () => {
  const t = await (await fetch('http://127.0.0.1:9333/json')).json();
  const p = t.find((x) => x.url.includes('index.html'));
  const ws = new WebSocket(p.webSocketDebuggerUrl);
  await new Promise((r) => (ws.onopen = r));
  const v = await new Promise((res) => {
    ws.onmessage = (m) => res(JSON.parse(m.data).result.result.value);
    ws.send(JSON.stringify({ id: 1, method: 'Runtime.evaluate', params: { expression: 'JSON.stringify({token:!!state.token,user:state.user&&state.user.display_name,screen:state.screen,games:state.myGames.length,modal:document.querySelector("#modal-root").classList.contains("hidden")})', returnByValue: true } }));
  });
  console.log(v);
  const s = JSON.parse(v);
  assert.ok(s.token && s.screen === 'mygames' && s.games > 0 && s.modal, 'auto-login should land on My Games with the login modal closed');
  console.log('AUTOLOGIN_TEST_OK');
  ws.close();
})().catch((e) => { console.error('FAIL', e.message); process.exit(1); });
