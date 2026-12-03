/* global mygo */
const $ = (s) => document.querySelector(s);
const $$ = (s) => Array.from(document.querySelectorAll(s));
const launcher = (method, ...args) => mygo.call('Launcher.' + method, ...args);

let games = [];
let pending = null; // the game the save warning is about
let starting = false;
let status = {};
let showPass = false;

function toast(msg, type = '') {
  const el = document.createElement('div');
  el.className = `toast ${type}`;
  el.textContent = msg;
  $('#toast-root').appendChild(el);
  setTimeout(() => el.remove(), 6000);
}

function showScreen(name) {
  $$('.screen').forEach((s) => s.classList.toggle('active', s.dataset.screenName === name));
  $$('.nav-item').forEach((b) => b.classList.toggle('active', b.dataset.screen === name));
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
  card.querySelector('.play-btn').onclick = () => { pending = g; $('#warn').classList.remove('hidden'); $('#warn-cancel').focus(); };
  return card;
}

const duration = (mins) => `${Math.floor(mins / 60)}h ${mins % 60}m`;

/* ---------- play ---------- */
function closeWarning() { $('#warn').classList.add('hidden'); }

async function play() {
  closeWarning();
  if (!pending || starting) return;
  starting = true;
  $$('.play-btn').forEach((b) => { b.disabled = true; });
  showScreen('play');
  const timer = setInterval(refresh, 300);
  try {
    toast(await launcher('Play', pending.postId, true), 'ok');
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

/* ---------- boot ---------- */
$('#wc-min').onclick = () => mygo.window.minimize();
$('#wc-max').onclick = () => mygo.window.toggleMaximize();
$('#wc-close').onclick = () => mygo.window.close();
$$('.nav-item').forEach((b) => { b.onclick = () => showScreen(b.dataset.screen); });
$('#login-form').onsubmit = handleLogin;
$('#btn-reload').onclick = loadGames;
$('#btn-stop').onclick = stop;
$('#warn-cancel').onclick = closeWarning;
$('#warn-ok').onclick = play;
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
document.addEventListener('keydown', (e) => {
  if (e.key === 'Escape') closeWarning();
});
setInterval(() => { if (status.playing && !starting) refresh(); }, 20000);

(async () => {
  const ms = await mygo.call('App.Ready');
  $('#start-time').textContent = `Mở trong ${(ms / 1000).toFixed(1)} giây`;
  setUser(await launcher('Boot'));
  $('#splash').classList.add('done');
})();
