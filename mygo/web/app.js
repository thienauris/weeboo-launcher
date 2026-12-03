/* global mygo */
const $ = (s) => document.querySelector(s);
const $$ = (s) => Array.from(document.querySelectorAll(s));
const launcher = (method, ...args) => mygo.call('Launcher.' + method, ...args);

let games = [];
let starting = false;
let status = {};
let showPass = false;

function toast(msg, type = '') {
  const el = document.createElement('div');
  el.className = `toast ${type}`;
  el.textContent = msg;
  $('#toast-root').appendChild(el);
  setTimeout(() => el.remove(), 12000);
}

function showScreen(name) {
  $$('.screen').forEach((s) => s.classList.toggle('active', s.dataset.screenName === name));
  $$('.nav-item').forEach((b) => b.classList.toggle('active', b.dataset.screen === name));
  if (name === 'cloudsave') loadCloud();
}

/* ---------- login ---------- */
function setUser(u) {
  $('#user-name').textContent = u.name;
  $('#login-error').textContent = u.error || '';
  $('#login').classList.toggle('hidden', !!u.name);
  if (u.name) loadGames();
  else $('#login-user').focus();
}

async function handleLogin(e) {
  e.preventDefault();
  googleTry++;
  $('#login-google span').textContent = 'Đăng nhập bằng Google';
  $('#login-submit').disabled = true;
  $('#login-error').textContent = '';
  try {
    setUser(await launcher('Login', $('#login-user').value.trim(), $('#login-pass').value));
    $('#login-pass').value = '';
  } catch (err) {
    $('#login-error').textContent = err.message;
  } finally {
    $('#login-submit').disabled = false;
  }
}

// The sign-in happens in the browser. A second click starts over, for when its page was closed.
let googleTry = 0;
async function handleGoogle() {
  const mine = ++googleTry;
  const label = $('#login-google span');
  $('#login-error').textContent = '';
  label.textContent = 'Đang chờ trình duyệt... (bấm để mở lại)';
  let error = '';
  try {
    const u = await launcher('LoginGoogle');
    if (mine === googleTry) setUser(u);
  } catch (err) {
    error = err.message;
  }
  if (mine !== googleTry) return;
  label.textContent = 'Đăng nhập bằng Google';
  if (error) $('#login-error').textContent = error;
}

/* ---------- my games ---------- */
async function loadGames() {
  const empty = $('#mygames-empty');
  $('#btn-reload').disabled = true;
  empty.classList.add('hidden');
  try {
    games = await launcher('Games');
    if (!games.length) throw new Error('Tài khoản này chưa có game nào.');
  } catch (err) {
    games = [];
    empty.textContent = err.message;
    empty.classList.remove('hidden');
    if (err.message.includes('hết hạn')) setUser({ name: '', error: err.message });
  }
  $('#btn-reload').disabled = false;
  $('#mygames-grid').replaceChildren(...games.map(gameCard));
}

function gameCard(g) {
  const card = document.createElement('div');
  card.className = 'game-card';
  card.innerHTML = `<div class="game-thumb"><div class="ph">🎮</div><img loading="lazy" /><span class="status-badge"></span></div>
    <div class="game-info"><div class="game-name"></div><div class="game-meta"></div><button class="btn play-btn">Chơi</button></div>`;
  const img = card.querySelector('img');
  img.onerror = () => img.remove();
  if (g.image) img.src = g.image; else img.remove();
  const badge = card.querySelector('.status-badge');
  badge.textContent = g.owned ? 'Sở hữu' : 'Đang thuê';
  badge.classList.add(g.owned ? 'owned' : 'renting');
  card.querySelector('.game-name').textContent = g.name;
  card.querySelector('.game-meta').textContent = `Đã chơi: ${duration(g.minutes)}${g.expires ? `\nHết hạn: ${g.expires}` : ''}`;
  card.querySelector('.play-btn').onclick = () => play(g);
  return card;
}

const duration = (mins) => `${Math.floor(mins / 60)}h ${mins % 60}m`;

/* ---------- play ---------- */
async function play(g) {
  if (starting) return;
  starting = true;
  $$('.play-btn').forEach((b) => { b.disabled = true; });
  showScreen('play');
  const timer = setInterval(refresh, 300);
  try {
    toast(await launcher('Play', g.postId), 'ok');
  } catch (err) {
    toast(err.message, 'error');
  }
  clearInterval(timer);
  starting = false;
  $$('.play-btn').forEach((b) => { b.disabled = false; });
  await refresh();
}

async function refresh() {
  status = await launcher('Status');
  $('#other').classList.toggle('hidden', !status.other);
  $('#play-idle').classList.toggle('hidden', starting || status.playing);
  $('#play-starting').classList.toggle('hidden', !starting);
  $('#play-running').classList.toggle('hidden', starting || !status.playing);
  $('#play-stage').textContent = status.stage || 'Đang chuẩn bị...';
  $('#play-game').textContent = status.game;
  $('#play-time').textContent = `Đã chơi ${duration(status.minutes)}`;
  $('#cred-user').textContent = status.user;
  $('#cred-pass').textContent = !status.pass ? '(máy chủ không trả mật khẩu)' : showPass ? status.pass : '•'.repeat(status.pass.length);
  $('#cred-toggle').textContent = showPass ? 'Ẩn' : 'Hiện';
}

async function stop() {
  $('#btn-stop').disabled = true;
  const warning = await launcher('Stop');
  $('#btn-stop').disabled = false;
  toast(warning || 'Đã dừng và trả tài khoản thuê.', warning ? 'error' : 'ok');
  await refresh();
  loadGames();
}

/* ---------- cloud saves ---------- */
const time = (ms) => new Date(ms).toLocaleString('vi-VN', { day: '2-digit', month: '2-digit', hour: '2-digit', minute: '2-digit' });

function cloudStatus(msg, isError) {
  $('#cs-status').textContent = msg;
  $('#cs-status').classList.toggle('error', !!isError);
}

async function loadCloud() {
  const sel = $('#cs-game');
  const current = sel.value;
  cloudStatus('Đang tải...');
  try {
    const list = await launcher('CloudGames');
    sel.replaceChildren(...list.map((g) => new Option(g.name, g.appId)));
    if (list.some((g) => g.appId === current)) sel.value = current;
    await refreshCloud();
  } catch (err) {
    cloudStatus(err.message, true);
  }
}

async function refreshCloud() {
  const appId = $('#cs-game').value;
  if (!appId) { cloudStatus('Chưa có game nào.'); return; }
  cloudStatus('Đang tải...');
  const s = await launcher('CloudSave', appId);
  if (appId !== $('#cs-game').value) return;
  $('#cs-local').textContent = !s.account ? 'Chưa biết tài khoản Steam của game này. Bấm Chơi một lần (Steam đăng nhập) rồi quay lại.'
    : `Tài khoản Steam: ${s.account} · ${s.files ? `Trên máy: ${s.files} file, mới nhất ${time(s.newest)}\n${s.dir}`
      : 'Trên máy CHƯA CÓ save (game chưa lưu lần nào, hoặc game chưa có trong bảng đường dẫn).'}`;
  cloudStatus(s.error, true);
  $('#cs-files').replaceChildren(...s.versions.map((v) => versionRow(appId, v)));
  if (!s.versions.length && !s.error) $('#cs-files').textContent = 'Chưa có bản sao lưu nào trên đám mây cho game này.';
}

function versionRow(appId, v) {
  const row = document.createElement('div');
  row.className = 'cs-file';
  row.innerHTML = '<span class="cs-file-name"></span><span class="cs-file-meta"></span><button class="btn ghost small cs-restore">Khôi phục</button><button class="btn ghost small danger cs-delete">Xoá</button>';
  row.querySelector('.cs-file-name').textContent = `${v.main ? '★ ' : ''}${time(v.time)}${v.tag ? ` · ${v.tag}` : ''}`;
  row.querySelector('.cs-file-meta').textContent = `${(v.size / 1024).toFixed(1)} KB · ${v.id}`;
  row.querySelector('.cs-restore').onclick = () => cloudAction('Đang tải về, kiểm tra và ghi đè (Steam sẽ bị tắt)...', refreshCloud, 'Restore', appId, v.id);
  if (v.manual) row.querySelector('.cs-delete').remove();
  else row.querySelector('.cs-delete').onclick = () => cloudAction('Đang xoá trên đám mây...', loadCloud, 'DeleteVersion', appId, v.id);
  return row;
}

async function cloudAction(doing, then, method, ...args) {
  const buttons = $$('[data-screen-name="cloudsave"] button, #cs-game');
  buttons.forEach((b) => { b.disabled = true; });
  cloudStatus(doing);
  let msg, failed = false;
  try { msg = await launcher(method, ...args); } catch (err) { msg = err.message; failed = true; }
  buttons.forEach((b) => { b.disabled = false; });
  if (!failed) await then();
  cloudStatus(msg, failed);
}

// what the save watcher did: toasts, and a log on the cloud save screen
let lastNews = 0;
async function readNews() {
  const news = await launcher('News', lastNews);
  if (!news.length) return;
  lastNews = news[news.length - 1].id;
  const log = $('#cs-log');
  for (const n of news) {
    toast(n.text, n.kind);
    log.textContent = `${n.time}  ${n.text}\n${log.textContent}`.split('\n').slice(0, 20).join('\n');
  }
}

/* ---------- boot ---------- */
$('#wc-min').onclick = () => mygo.window.minimize();
$('#wc-max').onclick = () => mygo.window.toggleMaximize();
$('#wc-close').onclick = () => mygo.window.close();
$$('.nav-item').forEach((b) => { b.onclick = () => showScreen(b.dataset.screen); });
$('#login-form').onsubmit = handleLogin;
$('#login-google').onclick = handleGoogle;
$('#btn-reload').onclick = loadGames;
$('#btn-stop').onclick = stop;
$('#cs-game').onchange = refreshCloud;
$('#btn-cloud-refresh').onclick = loadCloud;
$('#btn-cloud-upload').onclick = () => cloudAction('Đang nén và tải lên...', refreshCloud, 'Backup', $('#cs-game').value);
$('#btn-cloud-delete').onclick = () => cloudAction('Đang xoá trên đám mây...', loadCloud, 'DeleteGame', $('#cs-game').value);
$('#btn-logout').onclick = async () => {
  if (starting) return;
  const warning = await launcher('Logout');
  if (warning) toast(warning, 'error');
  await refresh();
  showScreen('mygames');
  setUser({ name: '' });
};
$('#cred-toggle').onclick = () => { showPass = !showPass; refresh(); };
$$('[data-copy]').forEach((b) => {
  b.onclick = async () => {
    const v = status[b.dataset.copy];
    if (!v) return;
    await navigator.clipboard.writeText(v);
    toast('Đã sao chép', 'ok');
  };
});
setInterval(readNews, 1000);
setInterval(() => { if (!starting) refresh(); }, 5000);

(async () => {
  const ms = await mygo.call('App.Ready');
  $('#start-time').textContent = `Mở trong ${(ms / 1000).toFixed(1)} giây`;
  setUser(await launcher('Boot'));
  $('#splash').classList.add('done');
})();
