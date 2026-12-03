/* Weeboo Launcher rebuild — renderer logic */
/* global I18N */

window.addEventListener('error', (e) => {
  const el = document.querySelector('.splash-status');
  if (el) el.textContent = 'JS ERR: ' + e.message + ' @' + (e.filename || '').split('/').pop() + ':' + e.lineno;
  try { toast('JS ERR: ' + e.message, 'error'); } catch {}
});
window.addEventListener('unhandledrejection', (e) => {
  const el = document.querySelector('.splash-status');
  if (el) el.textContent = 'REJ: ' + (e.reason && e.reason.message || e.reason);
  try { toast('REJ: ' + (e.reason && e.reason.message || e.reason), 'error'); } catch {}
});


const API_BASE = 'https://game.weeboo.vn/wp-json/account-shop/v1';
const JWT_LOGIN = 'https://game.weeboo.vn/wp-json/jwt-auth/v1/token';
const STORE_GAMES = 'https://game.weeboo.vn/wp-json/account-shop/v1/store-games?limit=100&page=';

function unwrap(j) {
  if (j && typeof j === 'object' && 'success' in j && 'data' in j) return j.data;
  return j;
}

const $ = (s) => document.querySelector(s);
const $$ = (s) => Array.from(document.querySelectorAll(s));

const state = {
  lang: 'vi',
  settings: {},
  token: null,
  user: null,
  profile: null,
  myGames: [],
  screen: 'store',
  products: [],
  hwid: '',
  activeSession: null,
  heartbeatTimer: null,
  notifications: [],
  lastSteamUser: null,
  steamCred: null, // {username,password} of the rented account for the running session
  credShown: false,
  topupTiers: [],
  topupMethods: [],
  topupMethodId: null,
};

/* ---------- i18n ---------- */
function t(key) {
  const dict = I18N[state.lang] || I18N.vi;
  return dict[key] || I18N.vi[key] || key;
}
function fmt(key, vars) {
  let s = t(key);
  Object.keys(vars || {}).forEach((k) => { s = s.replace('{' + k + '}', vars[k]); });
  return s;
}
function applyI18n() {
  $$('[data-i18n]').forEach((el) => { el.textContent = t(el.getAttribute('data-i18n')); });
  $$('[data-i18n-placeholder]').forEach((el) => { el.placeholder = t(el.getAttribute('data-i18n-placeholder')); });
  document.documentElement.lang = state.lang;
}

/* ---------- toasts ---------- */
function toast(msg, type = '', ms = 3200) {
  const el = document.createElement('div');
  el.className = `toast ${type}`;
  el.textContent = msg;
  $('#toast-root').appendChild(el);
  setTimeout(() => { el.style.opacity = '0'; el.style.transition = 'opacity .25s'; }, ms);
  setTimeout(() => el.remove(), ms + 400);
}

/* ---------- api (via main process, no CORS) ---------- */
async function apiRequest({ method = 'GET', url, body, token }) {
  const headers = { Accept: 'application/json' };
  if (body) headers['Content-Type'] = 'application/json';
  if (token) headers.Authorization = `Bearer ${token}`;
  const res = await window.weeboo.request({
    method, url, headers,
    body: body ? JSON.stringify(body) : undefined,
    timeout: 15000,
  });
  let json = null;
  try { json = JSON.parse(res.text); } catch { json = null; }
  return { status: res.status, json, error: res.error };
}

/* ---------- my games ---------- */
async function loadProfile() {
  if (!state.token) return;
  const res = await apiRequest({ url: `${API_BASE}/profile-stats`, token: state.token });
  if (res.status === 200 && res.json) {
    state.profile = unwrap(res.json) || null;
    if (state.profile) {
      const bal = Number(state.profile.balance || 0).toLocaleString('vi-VN');
      const tok = Number(state.profile.balance_token || 0).toLocaleString('vi-VN');
      $('#user-sub').textContent = `${bal} đ · ${tok} Xu`;
      renderTopupBalance();
    }
  }
}

function renderMyGames() {
  const grid = $('#mygames-grid');
  const empty = $('#mygames-empty');
  const card = $('#profile-card');
  if (!state.token) {
    grid.innerHTML = '';
    card.classList.add('hidden');
    empty.classList.remove('hidden');
    return;
  }
  empty.classList.add('hidden');

  // profile summary
  const p = state.profile;
  if (p) {
    const lvlPct = p.next_level_exp ? Math.min(100, Math.round(100 * (p.current_exp || 0) / p.next_level_exp)) : 0;
    card.innerHTML = `
      <div class="stat-tile"><div class="stat-val">${escapeHtml(Number(p.balance || 0).toLocaleString('vi-VN'))} đ</div><div class="stat-lbl">${escapeHtml(t('profile.wallet'))}</div></div>
      <div class="stat-tile"><div class="stat-val">${escapeHtml(Number(p.balance_token || 0).toLocaleString('vi-VN'))}</div><div class="stat-lbl">${escapeHtml(t('profile.tokens'))}</div></div>
      <div class="stat-tile"><div class="stat-val">${escapeHtml(String(p.total_games ?? '–'))}</div><div class="stat-lbl">${escapeHtml(t('nav.mygames'))}</div></div>
      <div class="stat-tile"><div class="stat-val">${escapeHtml(String(p.total_hours ?? '–'))}</div><div class="stat-lbl">${escapeHtml(t('profile.hours'))}</div></div>
      <div class="stat-tile stat-rank">
        <div class="stat-val">${escapeHtml(String(p.rank || '—'))} <span class="lvl-badge">${escapeHtml(String(p.level ?? ''))}</span></div>
        <div class="xp-bar"><div class="xp-fill" style="width:${lvlPct}%"></div></div>
        ${p.is_vip ? '<div class="vip-badge">VIP</div>' : ''}
      </div>`;
    card.classList.remove('hidden');
  } else {
    card.classList.add('hidden');
  }

  // library grid (hidden games are a local list in settings — the API has no remove endpoint)
  const hidden = state.settings.hiddenGames || [];
  const list = (state.myGames || []).filter((g) => !hidden.includes(String(g.post_id))).sort((a, b) => pinRank(a.post_id) - pinRank(b.post_id));
  renderHiddenCount();
  grid.innerHTML = list.map((g, idx) => {
    const img = g.image_url || '';
    const owned = g.access_status === 'owned';
    const minutes = g.play_time_minutes || 0;
    const hours = Math.floor(minutes / 60);
    const mins = minutes % 60;
    const expire = g.expire_at ? String(g.expire_at).slice(0, 10) : '';
    const pinned = pinRank(g.post_id) < Infinity;
    return `<div class="game-card" data-i="${idx}" data-post="${escapeAttr(String(g.post_id || ''))}">
      <div class="game-thumb">
        ${img ? `<img src="${escapeAttr(img)}" loading="lazy" />` : '<div class="ph">🎮</div>'}
        <button class="pin-btn${pinned ? ' pinned' : ''}" title="${escapeAttr(t(pinned ? 'mygames.unpin' : 'mygames.pin'))}">📌</button>
        <span class="status-badge ${owned ? 'owned' : 'renting'}">${escapeHtml(owned ? t('mygames.status.owned') : t('mygames.status.renting'))}</span>
        <button class="hide-btn" title="${escapeAttr(t('mygames.hide'))}">✕</button>
      </div>
      <div class="game-info">
        <div class="game-name">${escapeHtml(g.game_name || '')}</div>
        <div class="game-meta">${escapeHtml(t('mygames.playtime'))}: ${hours}h ${mins}m${expire ? ` · ${escapeHtml(t('mygames.expires'))}: ${expire}` : ''}</div>
        <button class="btn play-btn">${escapeHtml(t('mygames.play'))}</button>
      </div>
    </div>`;
  }).join('');
  grid.querySelectorAll('.play-btn').forEach((b) => {
    b.addEventListener('click', (e) => {
      e.stopPropagation();
      const card = b.closest('.game-card');
      const g = list[Number(card.dataset.i)];
      if (!g) { toast('Lỗi: không tìm thấy game trong danh sách', 'error'); return; }
      playGame(g);
    });
  });
  grid.querySelectorAll('.hide-btn').forEach((b) => {
    b.addEventListener('click', (e) => {
      e.stopPropagation();
      const g = list[Number(b.closest('.game-card').dataset.i)];
      if (!g) return;
      setHiddenGames([...hidden, String(g.post_id)]);
      toast(fmt('mygames.hidden', { name: g.game_name || '' }));
    });
  });
  grid.querySelectorAll('.pin-btn').forEach((b) => {
    b.addEventListener('click', (e) => {
      e.stopPropagation();
      const g = list[Number(b.closest('.game-card').dataset.i)];
      if (!g) return;
      const id = String(g.post_id); const cur = state.settings.pinnedGames || [];
      setPinnedGames(cur.includes(id) ? cur.filter((x) => x !== id) : [id, ...cur]); // newest pin first
    });
  });
}

// pinned games (post_id, newest first) sit on top of the library and the cloud tab; synced via R2 like hiddenGames
const pinRank = (postId) => { const i = (state.settings.pinnedGames || []).indexOf(String(postId)); return i < 0 ? Infinity : i; };
const pinRankApp = (appId) => { const i = (state.settings.pinnedApps || []).indexOf(String(appId)); return i < 0 ? Infinity : i; };
function setPinnedGames(ids) {
  state.settings.pinnedGames = ids;
  window.weeboo.settings.set('pinnedGames', ids);
  const apps = ids.map((id) => (state.myGames || []).find((g) => String(g.post_id) === id)).filter((g) => g && g.app_id).map((g) => String(g.app_id));
  state.settings.pinnedApps = apps;
  window.weeboo.settings.set('pinnedApps', apps);
  renderMyGames();
}

function setHiddenGames(ids) {
  state.settings.hiddenGames = ids;
  window.weeboo.settings.set('hiddenGames', ids);
  // same list by Steam app id: the cloud tab and the main-process watcher key on app_id, not post_id
  const apps = (state.myGames || []).filter((g) => ids.includes(String(g.post_id)) && g.app_id).map((g) => String(g.app_id));
  state.settings.hiddenApps = apps;
  window.weeboo.settings.set('hiddenApps', apps);
  renderMyGames();
}
const isHiddenApp = (appId) => (state.settings.hiddenApps || []).includes(String(appId));

function renderHiddenCount() {
  const n = (state.settings.hiddenGames || []).length;
  $('#btn-unhide').textContent = fmt('settings.unhideBtn', { n });
  $('#btn-unhide').disabled = n === 0;
}

async function loadMyGames() {
  if (!state.token) { renderMyGames(); return; }
  const results = await Promise.allSettled([
    apiRequest({ url: `${API_BASE}/my-games`, token: state.token }),
    state.profile ? Promise.resolve(null) : apiRequest({ url: `${API_BASE}/profile-stats`, token: state.token }),
  ]);
  if (results[0].status === 'fulfilled' && results[0].value.json) {
    const d = unwrap(results[0].value.json);
    state.myGames = Array.isArray(d) ? d : [];
  }
  if (results[1].status === 'fulfilled' && results[1].value && results[1].value.json) {
    state.profile = unwrap(results[1].value.json);
    const bal = Number(state.profile.balance || 0).toLocaleString('vi-VN');
    const tok = Number(state.profile.balance_token || 0).toLocaleString('vi-VN');
    $('#user-sub').textContent = `${bal} đ · ${tok} Xu`;
  }
  renderMyGames();
}

/* ---------- play session (step 1) ---------- */
const ownSteamAccount = () => { const a = state.settings.steamAccount; return a && a.username ? a : null; };
const isOwnedGame = (g) => String((g && g.access_status) || '') === 'owned';

// rented Steam credentials card on "My games": shown while a rental session runs, cleared on stop
function renderSteamCred(cred) {
  state.steamCred = cred || null;
  const box = $('#steam-cred');
  box.classList.toggle('hidden', !cred);
  if (!cred) { $('#cred-user').textContent = ''; $('#cred-pass').textContent = ''; return; }
  $('#cred-user').textContent = cred.username || '';
  $('#cred-pass').textContent = !cred.password ? t('cred.noPass') : state.credShown ? cred.password : '•'.repeat(cred.password.length);
  $('#cred-toggle').textContent = t(state.credShown ? 'cred.hide' : 'cred.show');
}

function fmtDuration(mins) {
  const h = Math.floor(mins / 60);
  const m = mins % 60;
  return `${h}h ${m}m`;
}

// one launch at a time: it can wait for the previous game's backup or for an answer about saves
async function playGame(g) {
  if (state.launching) return;
  state.launching = true;
  try { if (await window.weeboo.steamPrepare()) await startGame(g); } finally { state.launching = false; }
}
function syncToast(sy) {
  if (sy && sy.action === 'restored') toast(fmt('cloudsave.syncRestored', { n: sy.files }), 'ok');
  else if (sy && sy.action === 'error') toast(t('save.playedUnsynced'), 'error', 12000);
}
async function startGame(g) {
  console.log('[play] clicked game:', g && g.game_name, 'post_id:', g && g.post_id);
  // no session bar/stop button anymore: starting another game ends the previous session first
  if (state.activeSession) await stopPlay();

  // A game the user owns runs on their own Steam account: no play-request/lock_online, so the
  // rental account's 10-players/24h quota does not apply. Steam kicks any other active session.
  const own = ownSteamAccount();
  if (g && g.app_id && isOwnedGame(g) && own) {
    toast(t('play.ownSteam'));
    state.lastSteamUser = own.username; // cloud save screen: the account being played, not the last rented one
    const r = await window.weeboo.steamLaunchOwn({ app_id: g.app_id, token: state.token, name: g.game_name });
    if (!r || !r.ok) {
      if (r && r.error === 'cancelled') toast(t('save.cancelled'));
      else toast(r && r.error === 'no_steam' ? t('play.noSteam') : t('play.ownSteamFail'), 'error');
      return;
    }
    syncToast(r.sync);
    toast(t('play.ownSteamOk'), 'ok');
    return;
  }

  if (!g || !g.post_id) { toast('Game không có post_id — không thể gọi play-request', 'error'); return; }

  // Original flow: init_play_flow → checking_online_status → fetching_bot_data → auth_success_opening_steam
  toast(t('play.fetchAccount'));
  const res = await apiRequest({
    method: 'POST',
    url: `${API_BASE}/play-request`,
    token: state.token,
    body: { post_id: g.post_id, hwid: state.hwid },
  });
  const d = unwrap(res.json) || {};
  const ok = (d.success !== false) && res.status === 200;
  const orderId = d.order_id || (d.data && d.data.order_id);
  if (!ok || !orderId) {
    toast(d.message || res.json && res.json.message || `Lỗi play-request (${res.status})`, 'error');
    return;
  }

  toast(t('play.checkingOnline'));
  const lock = await apiRequest({
    method: 'POST',
    url: `${API_BASE}/account-status`,
    token: state.token,
    body: { order_id: String(orderId), action: 'lock_online' },
  });
  const lockData = (lock.json && lock.json.success) ? lock.json : null;
  const steamUsername = lockData ? lockData.username : null;
  console.log('[play] lock_online:', lock.status, 'user:', steamUsername, JSON.stringify(lock.json).slice(0, 250));
  if (!steamUsername) {
    toast(lock.json && lock.json.message ? lock.json.message : 'Lock online thất bại', 'error');
    return;
  }

  // Original app: credentials come from user/get-account {order_id}; the bot session is only a fallback.
  const acc = await apiRequest({
    method: 'POST',
    url: `${API_BASE}/user/get-account`,
    token: state.token,
    body: { order_id: String(orderId) },
  });
  const accData = (acc.status === 200 && acc.json && acc.json.success && acc.json.data) || {};
  console.log('[play] get-account:', acc.status, 'user:', accData.username, 'pass:', !!accData.password);

  let botData = null;
  if (accData.password) botData = accData;
  else toast(t('play.fetchingBot'));
  const bot = botData ? { status: 0, json: null } : await apiRequest({
    method: 'POST',
    url: 'https://bot.weeboo.vn/api/get-steam-session',
    token: state.token,
    body: { order_id: String(orderId) },
  });
  if (bot.status === 200 && bot.json && bot.json.success) {
    botData = bot.json.data || bot.json;
  } else if (bot.status === 301 || bot.status === 302) {
    // server redirects https→http; try http directly once (original app fallback)
    const bot2 = await apiRequest({
      method: 'POST',
      url: 'http://bot.weeboo.vn/api/get-steam-session',
      token: state.token,
      body: { order_id: String(orderId) },
    });
    if (bot2.status === 200 && bot2.json && bot2.json.success) botData = bot2.json.data || bot2.json;
  }
  console.log('[play] bot:', bot.status, JSON.stringify(bot.json).slice(0, 150), 'hasData:', !!botData);

  const steamPassword = botData ? (botData.password || null) : null;
  const finalUser = (botData && botData.username) || steamUsername;

  toast(t('play.openingSteam'));
  console.log('[play] steamLaunchLogin user:', finalUser, 'pass:', !!steamPassword, 'app_id:', g.app_id);
  state.lastSteamUser = finalUser; // cloud save screen uses it to find the userdata account
  renderSteamCred({ username: finalUser, password: steamPassword });
  const launch =await window.weeboo.steamLaunchLogin({ username: finalUser, password: steamPassword, app_id: g.app_id || null, token: state.token, name: g.game_name });
  console.log('[play] launch:', JSON.stringify(launch));
  if (!launch || !launch.ok) {
    if (launch && launch.error === 'cancelled') toast(t('save.cancelled'));
    else toast(t('play.noSteam'), 'error');
    renderSteamCred(null);
    await apiRequest({ method: 'POST', url: `${API_BASE}/account-status`, token: state.token, body: { order_id: String(orderId), action: 'unlock_online' } }); // locked above, nothing was started
    return;
  }
  syncToast(launch.sync);

  // heartbeat (session runs silently; Esc or playing another game ends it)
  state.activeSession = {
    order_id: orderId,
    post_id: g.post_id,
    game_name: g.game_name || 'Game',
    startedAt: Date.now(),
    minutes: 0,
    locked: true,
  };
  if (steamPassword) {
    toast(t('play.autoLoginOk'), 'ok');
  } else {
    toast(t('play.manualFallback'), 'error');
  }

  state.heartbeatTimer = setInterval(async () => {
    if (!state.activeSession) return;
    state.activeSession.minutes += 1;
    await apiRequest({
      method: 'POST',
      url: `${API_BASE}/heartbeat`,
      token: state.token,
      body: { order_id: state.activeSession.order_id, ping_minutes: 1 },
    });
  }, 60000);
}

async function stopPlay() {
  const s = state.activeSession;
  if (!s) return;
  clearInterval(state.heartbeatTimer);
  state.heartbeatTimer = null;
  state.activeSession = null;
  renderSteamCred(null);
  const mins = Math.max(1, Math.floor((Date.now() - s.startedAt) / 60000));
  if (s.order_id && state.token) {
    await apiRequest({
      method: 'POST',
      url: `${API_BASE}/update-playtime`,
      token: state.token,
      body: { order_id: s.order_id, played_minutes: mins },
    });
    if (s.locked) {
      await apiRequest({
        method: 'POST',
        url: `${API_BASE}/account-status`,
        token: state.token,
        body: { order_id: String(s.order_id), action: 'unlock_online' },
      });
    }
  }
  toast(`Đã dừng · ${s.game_name} · ${fmtDuration(mins)}`);
  if (state.screen === 'mygames') loadMyGames();
}

/* ---------- notifications (step 3) ---------- */
async function loadNotifications() {
  if (!state.token) return;
  const res = await apiRequest({ url: `${API_BASE}/notifications/list`, token: state.token });
  if (res.status === 200 && res.json) {
    const d = unwrap(res.json);
    state.notifications = Array.isArray(d) ? d : [];
    renderBell();
  }
}

function renderBell() {
  const unread = state.notifications.filter((n) => !n.is_read).length;
  const badge = $('#bell-badge');
  if (unread > 0) {
    badge.textContent = unread > 99 ? '99+' : String(unread);
    badge.classList.remove('hidden');
  } else {
    badge.classList.add('hidden');
  }
}

function renderNotifPanel() {
  const list = $('#notif-list');
  if (!state.notifications.length) {
    list.innerHTML = `<div class="notif-empty">${escapeHtml(t('notif.empty'))}</div>`;
    return;
  }
  list.innerHTML = state.notifications.slice(0, 30).map((n) => `
    <div class="notif-item ${n.is_read ? '' : 'unread'}" data-id="${escapeAttr(String(n.id))}">
      <div class="notif-item-title">${n.is_read ? '' : '<span class="notif-dot"></span>'}${escapeHtml(n.title || '')}</div>
      <div class="notif-item-msg">${escapeHtml(n.message || '')}</div>
      <div class="notif-item-time">${escapeHtml(String(n.created_at || ''))}</div>
    </div>`).join('');
  list.querySelectorAll('.notif-item.unread').forEach((el) => {
    el.addEventListener('click', async () => {
      const id = el.dataset.id;
      await apiRequest({ method: 'POST', url: `${API_BASE}/notifications/mark-read`, token: state.token, body: { id: Number(id) } });
      const n = state.notifications.find((x) => String(x.id) === id);
      if (n) n.is_read = true;
      renderBell();
      renderNotifPanel();
    });
  });
}

async function markAllRead() {
  if (!state.token) return;
  await apiRequest({ method: 'POST', url: `${API_BASE}/notifications/mark-all-read`, token: state.token, body: {} });
  state.notifications.forEach((n) => { n.is_read = true; });
  renderBell();
  renderNotifPanel();
}

/* ---------- cloud save (WCS: Steam userdata/remote <-> weeboo-cloud-save) ---------- */
async function renderCloudGameOptions() {
  const sel = $('#cs-game');
  const cur = sel.value;
  const list = (state.myGames || []).filter((g) => g.app_id && !isHiddenApp(g.app_id)).map((g) => ({ id: String(g.app_id), name: g.game_name || g.app_id }));
  // plus games installed on this machine that the library does not list (other titles on the same rented account)
  const inst = await window.weeboo.wcs.installed({ username: csUsername() });
  if (inst.ok) for (const [id, name] of Object.entries(inst.result)) if (!list.some((g) => g.id === id) && !isHiddenApp(id)) list.push({ id, name: name + ' · Steam' });
  // plus games that already have saves on the cloud (played on a rented account elsewhere, e.g. Dying Light)
  const cloud = await window.weeboo.wcs.cloudApps();
  if (cloud.ok) for (const [id, name] of Object.entries(cloud.result)) if (!list.some((g) => g.id === id) && !isHiddenApp(id)) list.push({ id, name: name + ' · Cloud' });
  list.sort((a, b) => pinRankApp(a.id) - pinRankApp(b.id));
  sel.innerHTML = list.map((g) => `<option value="${escapeAttr(g.id)}">${escapeHtml(g.name)}</option>`).join('');
  if (cur && list.some((g) => g.id === cur)) sel.value = cur;
}
async function loadCloudScreen() {
  if (!state.token) { csStatus(t('cloudsave.loginFirst')); return; }
  if (!(state.myGames || []).length) await loadMyGames();
  await renderCloudGameOptions();
  refreshCloudFiles();
}

function csStatus(msg, isError) {
  $('#cs-status').textContent = msg || '';
  $('#cs-status').classList.toggle('error', !!isError);
}
const fmtTime = (ms) => new Date(ms).toLocaleString('vi-VN', { day: '2-digit', month: '2-digit', hour: '2-digit', minute: '2-digit' });
const csUsername = () => state.lastSteamUser || null;

function renderCloudVersions(versions, appId) {
  const box = $('#cs-files');
  if (!versions.length) {
    box.innerHTML = `<div class="empty-state" style="padding:30px">${escapeHtml(t('cloudsave.noFiles'))}</div>`;
    return;
  }
  // "side-"/"old-" versions are never restored automatically, so the star goes to the newest other one
  const kind = (v) => (v.versionId.startsWith('side-') ? t('save.tagSide') : v.versionId.startsWith('old-') ? t('save.tagOld') : '');
  const main = versions.find((v) => !kind(v));
  box.innerHTML = versions.map((v) => `<div class="cs-file" data-v="${escapeAttr(v.versionId)}">
      <span class="cs-file-name">${v === main ? '★ ' : ''}${escapeHtml(fmtTime(Date.parse(v.createdAtUtc)))}${kind(v) ? ' · ' + escapeHtml(kind(v)) : ''}</span>
      <span class="cs-file-meta">${(Number(v.sizeBytes) / 1024).toFixed(0)} KB · ${escapeHtml(v.versionId)}</span>
      <button class="btn ghost small cs-restore">${escapeHtml(t('cloudsave.restore'))}</button>
      ${v.versionId.startsWith('manual-') ? '' : `<button class="btn ghost small danger cs-delete">${escapeHtml(t('cloudsave.delete'))}</button>`}
    </div>`).join('');
  box.querySelectorAll('.cs-restore').forEach((b) => b.addEventListener('click', () => restoreCloudVersion(appId, b.closest('.cs-file').dataset.v)));
  box.querySelectorAll('.cs-delete').forEach((b) => b.addEventListener('click', () => deleteCloudVersion(appId, b.closest('.cs-file').dataset.v)));
}

async function deleteCloudVersion(appId, versionId) {
  if (!window.confirm(fmt('cloudsave.deleteConfirm', { v: versionId }))) return;
  csStatus(t('cloudsave.deleting'));
  const r = await window.weeboo.wcs.deleteVersion({ appId, versionId });
  if (!r.ok) { csStatus(r.error, true); return; }
  csStatus(fmt('cloudsave.deleted', { v: versionId }));
  await renderCloudGameOptions(); // the last version gone -> a "· Cloud" game leaves the list
  refreshCloudFiles();
}
async function deleteCloudApp() {
  const sel = $('#cs-game'), appId = sel.value;
  if (!appId) return;
  const name = sel.options[sel.selectedIndex].textContent;
  if (!window.confirm(fmt('cloudsave.deleteAppConfirm', { name }))) return;
  csStatus(t('cloudsave.deleting'));
  const r = await window.weeboo.wcs.deleteApp({ appId });
  if (!r.ok) { csStatus(r.error, true); return; }
  await renderCloudGameOptions();
  await refreshCloudFiles();
  csStatus(fmt('cloudsave.deletedApp', { name, n: r.result.deleted }));
}

async function refreshCloudFiles() {
  if (!state.token) { csStatus(t('cloudsave.loginFirst')); return; }
  const appId = $('#cs-game').value;
  if (!appId) { $('#cs-local').textContent = ''; $('#cs-shader').textContent = ''; $('#cs-files').innerHTML = ''; csStatus(''); return; }
  csStatus(t('common.loading'));
  refreshShaderInfo(appId);
  const [st, vs] = await Promise.all([
    window.weeboo.wcs.status({ appId, username: csUsername() }),
    window.weeboo.wcs.versions({ token: state.token, appId }),
  ]);
  const s = st.ok ? st.result : null;
  $('#cs-local').innerHTML = !s || !s.account
    ? escapeHtml(t('cloudsave.noAccount'))
    : s.files.length
      ? `${escapeHtml(t('cloudsave.account'))}: <b>${escapeHtml(s.account)}</b> · ${escapeHtml(fmt('cloudsave.local', { n: s.files.length, time: fmtTime(s.newest.mtime) }))}<br><span style="font-size:11px">${escapeHtml(s.dir || '')}</span>`
      : `${escapeHtml(t('cloudsave.account'))}: <b>${escapeHtml(s.account)}</b> · ${escapeHtml(t('cloudsave.noLocal'))}`;
  if (!vs.ok) { csStatus(vs.error, true); renderCloudVersions([], appId); return; }
  csStatus('');
  // only the 5 newest (side/old copies in between do not count); sync/restore still see all
  const fifth = vs.result.filter((v) => !/^(side|old)-/.test(v.versionId))[4];
  renderCloudVersions(fifth ? vs.result.slice(0, vs.result.indexOf(fifth) + 1) : vs.result, appId);
}

async function backupCloudSave() {
  if (!state.token) { csStatus(t('cloudsave.loginFirst')); return; }
  const appId = $('#cs-game').value;
  if (!appId) return;
  const btn = $('#btn-cloud-upload');
  btn.disabled = true;
  csStatus(t('cloudsave.uploading'));
  const r = await window.weeboo.wcs.backup({ token: state.token, appId, username: csUsername() });
  btn.disabled = false;
  if (!r.ok) { csStatus(r.error, true); return; }
  csStatus(fmt('cloudsave.uploaded', { n: r.result.files, v: r.result.versionId }));
  refreshCloudFiles();
}

async function restoreCloudVersion(appId, versionId) {
  if (!state.token || !versionId) return;
  if (!window.confirm(t('cloudsave.restoreConfirm'))) return;
  csStatus(t('cloudsave.restoring'));
  const r = await window.weeboo.wcs.restore({ token: state.token, appId, versionId, username: csUsername() });
  if (!r.ok) { csStatus(r.error, true); return; }
  csStatus(fmt('cloudsave.restored', { n: r.result.files }) + '\n' + t('cloudsave.afterRestore') + (r.result.registry ? '\n' + t('cloudsave.registryNotRestored') : ''));
  refreshCloudFiles();
}

/* shader cache: one cloud version per GPU + driver; useless on another GPU, so those are only listed */
const fmtGB = (b) => (Number(b) / 1073741824).toFixed(2) + ' GB';
async function refreshShaderInfo(appId) {
  const box = $('#cs-shader');
  const r = await window.weeboo.wcs.shaderInfo({ appId });
  if (appId !== $('#cs-game').value) return;
  if (!r.ok) { box.textContent = 'Shader: ' + r.error; return; }
  const { gpu, versions } = r.result;
  const mine = versions.find((v) => v.gpu === gpu);
  const others = [...new Set(versions.filter((v) => v.gpu !== gpu).map((v) => v.gpu))];
  box.innerHTML = `Shader · <b>${escapeHtml(gpu)}</b>: ${escapeHtml(mine ? fmt('cloudsave.shaderHas', { time: fmtTime(Date.parse(mine.createdAtUtc)), size: fmtGB(mine.size) }) : t('cloudsave.shaderNone'))}`
    + (others.length ? `<br><span style="font-size:11px">${escapeHtml(t('cloudsave.shaderOther'))}: ${escapeHtml(others.join(', '))}</span>` : '');
}
async function shaderAction(up) {
  const appId = $('#cs-game').value;
  if (!appId) return;
  if (!up && !window.confirm(t('cloudsave.shaderDownConfirm'))) return;
  const btns = [$('#btn-shader-up'), $('#btn-shader-down')];
  btns.forEach((b) => { b.disabled = true; });
  csStatus(t(up ? 'cloudsave.shaderUploading' : 'cloudsave.shaderDownloading'));
  const r = await window.weeboo.wcs[up ? 'shaderBackup' : 'shaderRestore']({ appId });
  btns.forEach((b) => { b.disabled = false; });
  if (!r.ok) { csStatus(r.error, true); return; }
  const x = r.result;
  if (!up) csStatus(fmt('cloudsave.shaderRestored', { n: x.files, size: fmtGB(x.bytes) }) + (x.warn ? '\n' + x.warn : ''));
  else csStatus(x.action === 'uploaded' ? fmt('cloudsave.shaderUploaded', { n: x.files, size: fmtGB(x.bytes) }) : t('cloudsave.shaderSkip.' + x.reason));
  refreshShaderInfo(appId);
}

// toasts last 12 s and every event is kept in a log on the cloud screen (toasts were missed on rental machines)
function onWcsEvent(ev) {
  if (ev.type === 'shader-progress') { // status line only: once a second, too chatty for toasts and the log
    if (String(ev.appId) !== $('#cs-game').value) return;
    const pct = ev.total ? Math.min(100, Math.floor(ev.done * 100 / ev.total)) : 0;
    csStatus(fmt('cloudsave.shaderProg.' + ev.phase, { done: fmtGB(ev.done), total: fmtGB(ev.total), pct, speed: (ev.speed / 1048576).toFixed(1) }));
    return;
  }
  const name = ((state.myGames || []).find((g) => String(g.app_id) === String(ev.appId)) || {}).game_name || (($('#cs-game option[value="' + ev.appId + '"]') || {}).textContent) || ev.appId;
  let msg = null, type = '';
  if (ev.type === 'game-exit') msg = fmt('cloudsave.gameExit', { name });
  if (ev.type === 'sync') { if (!ev.ok) { msg = t('cloudsave.syncError') + ': ' + ev.error; type = 'error'; } else if (ev.action === 'restored') { msg = fmt('cloudsave.syncRestored', { n: ev.files }) + (ev.registry ? ' ' + t('cloudsave.registryNotRestored') : ''); type = 'ok'; } else if (ev.action === 'newer') { msg = fmt('save.newer', { name }); type = 'error'; } }
  if (ev.type === 'backup-wait') msg = fmt('save.backupWait', { name });
  if (ev.type === 'backup-giveup') { msg = fmt('save.gaveUp', { name }); type = 'error'; }
  if (ev.type === 'backup') { msg = ev.ok ? fmt(ev.side ? 'save.backupSide' : 'cloudsave.autoBackupOk', { name }) : fmt('cloudsave.autoBackupFail', { name, err: ev.error }); type = ev.ok ? 'ok' : 'error'; }
  if (ev.type === 'shader-start') msg = fmt('cloudsave.shaderAutoStart', { name });
  if (ev.type === 'shader') {
    if (!ev.ok) { msg = fmt('cloudsave.shaderAutoFail', { name, err: ev.error }); type = 'error'; }
    else if (ev.action === 'uploaded') { msg = fmt('cloudsave.shaderAutoOk', { name, size: fmtGB(ev.bytes) }); type = 'ok'; }
    else { msg = fmt('cloudsave.shaderAutoNotRestored', { name }); type = 'error'; }
  }
  if (!msg) return;
  toast(msg, type, 12000);
  // the window is usually in the tray or behind the game: what the user has to act on also goes out as a notification
  if (ev.action === 'newer' || ev.side || ev.type === 'backup-giveup') window.weeboo.notify('Weeboo Launcher', msg);
  state.wcsLog = [`${new Date().toLocaleTimeString('vi-VN')}  ${msg}`, ...(state.wcsLog || [])].slice(0, 20);
  renderWcsLog();
  if (ev.type === 'backup' && state.screen === 'cloudsave') loadCloudScreen();
}
function renderWcsLog() { $('#cs-log').textContent = (state.wcsLog || []).join('\n'); }


function showScreen(name) {
  state.screen = name;
  $$('.nav-item').forEach((b) => b.classList.toggle('active', b.dataset.screen === name));
  $$('.screen').forEach((s) => s.classList.toggle('active', s.dataset.screenName === name));
  if (name === 'mygames') loadMyGames();
  if (name === 'cloudsave') loadCloudScreen();
  if (name === 'topup') loadTopup();
  $('#notif-panel').classList.add('hidden');
}

/* ---------- store ---------- */
function formatPrice(p) {
  const v = (p.sale_price_display ?? p.price_display);
  if (v == null) return '';
  return `${Number(v).toLocaleString('vi-VN')} ${p.currency_symbol || 'đ'}`;
}

function renderGrid() {
  const grid = $('#game-grid');
  const err = $('#store-error');
  const q = $('#store-search').value.trim().toLowerCase();
  let list = state.products;
  if (q) list = list.filter((p) => String(p.game_name || '').toLowerCase().includes(q));
  $('#store-count').textContent = state.products.length ? `${list.length}/${state.products.length}` : '';
  if (!state.products.length) {
    grid.innerHTML = '';
    err.classList.remove('hidden');
    err.innerHTML = `<div class="empty-icon">📡</div><p>${escapeHtml(t('store.errorLoad'))}</p>
      <button class="btn ghost" id="btn-retry" style="margin-top:14px">${escapeHtml(t('store.retry'))}</button>`;
    $('#btn-retry').addEventListener('click', loadStore);
    return;
  }
  err.classList.add('hidden');
  if (!list.length) {
    grid.innerHTML = `<div class="empty-state" style="grid-column:1/-1">${escapeHtml(t('store.noMatch'))}</div>`;
    return;
  }
  grid.innerHTML = list.map((p, idx) => {
    const img = p.image_url || (p.gallery && p.gallery[0] && p.gallery[0].url) || '';
    const price = formatPrice(p);
    return `<div class="game-card" data-idx="${idx}">
      <div class="game-thumb">${img ? `<img src="${escapeAttr(img)}" loading="lazy" />` : '<div class="ph">🎮</div>'}</div>
      <div class="game-info">
        <div class="game-name">${escapeHtml(p.game_name || 'Unknown')}</div>
        ${price ? `<div class="game-price">${escapeHtml(price)}</div>` : ''}
      </div>
    </div>`;
  }).join('');
  grid.querySelectorAll('.game-card').forEach((card) => {
    card.addEventListener('click', () => openGameDetail(list[Number(card.dataset.idx)]));
  });
}

/* ---------- game detail ---------- */
function closeGameDetail() {
  const root = $('#detail-root');
  if (root) root.remove();
}

function formatVarPrice(v) {
  const val = (v.sale_price_display ?? v.price_display);
  if (val == null) return '';
  return `${Number(val).toLocaleString('vi-VN')} ${v.currency_symbol || 'đ'}`;
}

function openGameDetail(p) {
  if (!p) return;
  closeGameDetail();
  const root = document.createElement('div');
  root.id = 'detail-root';
  const img = p.image_url || '';
  const gallery = (p.gallery || []).filter((g) => g.type === 'image').slice(0, 5);
  const vars = (Array.isArray(p.variations_list) ? p.variations_list : []).filter((v) => v && v.variation_id);
  const owned = vars.length
    ? vars.some((v) => v.owned_status === 'owned' || v.owned_order_id)
    : p.access_status === 'owned';
  let selVar = vars[0] || null;
  const priceOf = () => (selVar ? (formatVarPrice(selVar) || formatPrice(p)) : formatPrice(p));
  root.innerHTML = `
    <div class="modal-backdrop" id="detail-backdrop"></div>
    <div class="modal detail">
      <div class="detail-cover">${img ? `<img src="${escapeAttr(img)}" />` : ''}</div>
      <h3>${escapeHtml(p.game_name || '')}</h3>
      <div class="detail-tags">${(p.tags || []).slice(0, 6).map((tg) => `<span class="tag">${escapeHtml(tg)}</span>`).join('')}</div>
      ${vars.length ? `<div class="detail-vars">${vars.map((v, i) => `
        <button class="chip var-chip${v === selVar ? ' active' : ''}" data-vi="${i}">${escapeHtml(v.variation_label || v.variation_name || '')}${formatVarPrice(v) ? ` · ${escapeHtml(formatVarPrice(v))}` : ''}</button>`).join('')}</div>` : ''}
      ${gallery.length ? `<div class="detail-gallery">${gallery.map((g) => `<img src="${escapeAttr(g.url)}" />`).join('')}</div>` : ''}
      <div class="detail-foot">
        <span class="detail-price" id="detail-price">${escapeHtml(priceOf())}</span>
        <button class="btn primary" id="detail-buy" ${owned ? 'disabled' : ''}>${escapeHtml(owned ? t('mygames.status.owned') : (p.action_text || p.buy_action_text || 'Mua'))}</button>
      </div>
      <button class="btn link" id="detail-close">${escapeHtml(t('action.cancel'))}</button>
    </div>`;
  document.body.appendChild(root);
  $('#detail-backdrop').addEventListener('click', closeGameDetail);
  $('#detail-close').addEventListener('click', closeGameDetail);
  root.querySelectorAll('.var-chip').forEach((ch) => {
    ch.addEventListener('click', () => {
      root.querySelectorAll('.var-chip').forEach((x) => x.classList.remove('active'));
      ch.classList.add('active');
      selVar = vars[Number(ch.dataset.vi)] || null;
      $('#detail-price').textContent = priceOf();
    });
  });
  $('#detail-buy').addEventListener('click', (e) => {
    buyGame({ ...p, variation_id: selVar ? selVar.variation_id : p.variation_id }, e.currentTarget);
  });
}

/* buy flow — POST buy-game {variation_id} → {success, data:{order_id, status: completed|processing}} */
async function buyGame(game, btn) {
  if (!state.token) { toast(t('buy.needLogin'), 'error'); openLogin(); return; }
  if (!game.variation_id) { toast(t('buy.noVariation'), 'error'); return; }
  if (btn) btn.disabled = true;
  toast(t('buy.processing'));
  try {
    const res = await apiRequest({
      method: 'POST',
      url: `${API_BASE}/buy-game`,
      token: state.token,
      body: { variation_id: game.variation_id },
    });
    const j = res.json || {};
    if (res.status !== 200 || j.success === false) {
      toast(j.message || fmt('buy.failed', { code: res.status }), 'error');
      return;
    }
    const d = unwrap(j) || {};
    toast(d.status === 'completed' ? t('buy.success') : t('buy.processingDone'), 'ok');
    closeGameDetail();
    loadMyGames();
    loadProfile();
  } finally {
    if (btn) btn.disabled = false;
  }
}

async function loadStore() {
  const p = await apiRequest({ url: `${STORE_GAMES}1` });
  const d = unwrap(p.json);
  state.products = Array.isArray(d) ? d : [];
  renderGrid();
  loadMorePages(); // not awaited: splash hides after page 1, the rest streams in
}

// remaining pages: 100 per page until a short page (API has no total header). Re-render as they arrive.
async function loadMorePages() {
  let page = 2;
  let last = state.products;
  while (last.length === 100 && page <= 30) {
    const r = await apiRequest({ url: `${STORE_GAMES}${page++}` });
    const d = unwrap(r.json);
    last = Array.isArray(d) ? d : [];
    if (!last.length) break;
    state.products = state.products.concat(last);
    renderGrid();
  }
}

/* ---------- top up (payment gateway) ---------- */
const TOPUP_QUICK = [20000, 50000, 100000, 200000, 500000];

function topupStatus(msg) { $('#topup-status').textContent = msg || ''; }

function renderTopupBalance() {
  const el = $('#topup-balance');
  if (!el) return;
  if (!state.token) { el.textContent = '–'; return; }
  const v = state.profile ? Number(state.profile.balance || 0) : 0;
  el.textContent = v.toLocaleString('vi-VN') + ' đ';
}

function findTier(amount) {
  return (state.topupTiers || []).find((tr) =>
    amount >= Number(tr.min_amount || 0) &&
    (tr.max_amount == null || tr.max_amount === '' || amount <= Number(tr.max_amount)));
}

function renderTierNote() {
  const note = $('#topup-tier-note');
  const tiers = (state.topupTiers || []).filter((tr) => Number(tr.bonus_percent || 0) > 0);
  if (!tiers.length) { note.classList.add('hidden'); return; }
  note.classList.remove('hidden');
  note.innerHTML = tiers.map((tr) => {
    const hasMax = tr.max_amount != null && tr.max_amount !== '';
    const min = Number(tr.min_amount || 0).toLocaleString('vi-VN');
    const max = hasMax ? Number(tr.max_amount).toLocaleString('vi-VN') : '';
    return `<div>≥ ${min}đ${hasMax ? ` – ${max}đ` : ''}: <b style="color:#4ade80">+${Number(tr.bonus_percent)}%</b></div>`;
  }).join('');
}

function renderTopupBonus() {
  const box = $('#topup-bonus');
  const amount = Number(String($('#topup-amount').value).replace(/[^0-9]/g, ''));
  const tr = amount ? findTier(amount) : null;
  if (tr && Number(tr.bonus_percent || 0) > 0) {
    const bonus = Math.round(amount * Number(tr.bonus_percent) / 100);
    box.textContent = fmt('topup.bonusEstimate', { bonus: bonus.toLocaleString('vi-VN') });
  } else {
    box.textContent = '';
  }
}

function renderTopupQuick() {
  const wrap = $('#topup-quick');
  wrap.innerHTML = TOPUP_QUICK.map((v) =>
    `<button class="quick-amt" data-v="${v}">${v.toLocaleString('vi-VN')}</button>`).join('');
  wrap.querySelectorAll('.quick-amt').forEach((b) => b.addEventListener('click', () => {
    $('#topup-amount').value = b.dataset.v;
    renderTopupBonus();
  }));
}

function renderTopupMethods() {
  const wrap = $('#topup-methods');
  const list = state.topupMethods || [];
  if (!list.length) {
    wrap.innerHTML = `<div class="empty-state" style="padding:18px">${escapeHtml(t('topup.noGateway'))}</div>`;
    return;
  }
  const emojiFor = (id) => ({ momo: '📲', banking: '🏦', paypal: '💳' }[String(id).toLowerCase()] || '💳');
  wrap.innerHTML = list.map((m) => {
    const id = String(m.id ?? m.method ?? '');
    const icon = m.icon || '';
    const iconHtml = /^https?:/i.test(icon) ? `<img src="${escapeAttr(icon)}" />` : `<span class="m-emoji">${emojiFor(id)}</span>`;
    return `<div class="method-item${String(state.topupMethodId) === id ? ' active' : ''}" data-id="${escapeAttr(id)}">
      ${iconHtml}<span class="m-name">${escapeHtml(m.name || id)}</span>
    </div>`;
  }).join('');
  wrap.querySelectorAll('.method-item').forEach((el) => el.addEventListener('click', () => {
    state.topupMethodId = el.dataset.id;
    wrap.querySelectorAll('.method-item').forEach((x) => x.classList.remove('active'));
    el.classList.add('active');
  }));
}

async function loadTopup() {
  renderTopupBalance();
  renderTopupQuick();
  renderTopupBonus();
  if (!state.token) {
    topupStatus(t('cloudsave.loginFirst'));
    $('#topup-methods').innerHTML = '';
    $('#topup-tier-note').classList.add('hidden');
    return;
  }
  topupStatus('');
  const [ev, pm] = await Promise.allSettled([
    apiRequest({ url: `${API_BASE}/topup-events/active`, token: state.token }),
    apiRequest({ url: `${API_BASE}/payment/methods`, token: state.token }),
  ]);
  let ok = false;
  if (ev.status === 'fulfilled' && ev.value.json) {
    const d = unwrap(ev.value.json);
    state.topupTiers = d && Array.isArray(d.tiers) ? d.tiers : [];
    renderTierNote();
    ok = true;
  }
  if (pm.status === 'fulfilled' && pm.value.json) {
    const d = unwrap(pm.value.json);
    const all = Array.isArray(d) ? d : (d && d.methods) || [];
    // only bank transfer + MoMo (hide card/PayPal/Binance)
    state.topupMethods = all.filter((m) =>
      /momo|bank|chuyển khoản|transfer/i.test(`${m.id ?? ''} ${m.method ?? ''} ${m.name ?? ''}`));
    if (state.topupMethodId && !state.topupMethods.some((m) => String(m.id ?? m.method ?? '') === String(state.topupMethodId))) {
      state.topupMethodId = null;
    }
    ok = true;
  }
  renderTopupMethods();
  renderTopupBonus();
  if (!ok) topupStatus(t('topup.loadFail'));
}

async function submitTopup() {
  if (!state.token) { toast(t('buy.needLogin'), 'error'); openLogin(); return; }
  const amount = Number(String($('#topup-amount').value).replace(/[^0-9]/g, ''));
  if (!amount) { toast(t('topup.enterAmount'), 'error'); return; }
  const method = state.topupMethodId ||
    (state.topupMethods && state.topupMethods.length === 1 ? String(state.topupMethods[0].id) : null);
  if (!method) { toast(t('topup.selectMethod'), 'error'); return; }
  const btn = $('#btn-deposit');
  btn.disabled = true;
  topupStatus(t('topup.initTx'));
  try {
    const res = await apiRequest({
      method: 'POST',
      url: `${API_BASE}/payment/create-request`,
      token: state.token,
      body: { amount, method },
    });
    const j = res.json || {};
    if (res.status !== 200 || j.success === false) {
      topupStatus('');
      toast(j.message || fmt('topup.failed', { code: res.status }), 'error');
      return;
    }
    const d = unwrap(j) || {};
    topupStatus('');
    if (d.type === 'banking') { showBankingDialog(d, amount); return; }
    const url = d.checkout_url || d.url || d.link || d.payment_url;
    if (!url) { toast('create-request: ' + JSON.stringify(d).slice(0, 140), 'error'); return; }
    toast(t('topup.opening'));
    await window.weeboo.openPaymentWindow(url);
    loadProfile();
    renderTopupBalance();
    toast(t('topup.windowNote'), 'ok');
  } finally {
    btn.disabled = false;
  }
}

function showBankingDialog(d, amount) {
  const root = document.createElement('div');
  root.id = 'banking-root';
  const amt = Number(d.amount || amount).toLocaleString('vi-VN');
  const row = (lbl, val) => `<div><span>${escapeHtml(lbl)}</span><b>${escapeHtml(String(val ?? '–'))}</b></div>`;
  root.innerHTML = `
    <div class="modal-backdrop" id="banking-backdrop"></div>
    <div class="modal detail">
      <h3>${escapeHtml(t('topup.bankingTitle'))}</h3>
      ${d.qr_url ? `<div class="bank-qr"><img src="${escapeAttr(d.qr_url)}" /></div>` : ''}
      <div class="bank-rows">
        ${row(t('topup.balance'), amt + ' đ')}
        ${row(t('topup.bank'), d.bank_name)}
        ${row(t('topup.accountNo'), d.account_number)}
        ${row(t('topup.accountName'), d.account_name)}
        ${row(t('topup.content'), d.content)}
      </div>
      <p class="bank-note">${escapeHtml(t('topup.autoNotice'))}</p>
      <button class="btn primary" id="bank-done">${escapeHtml(t('topup.transferDone'))}</button>
      <button class="btn link" id="bank-close">${escapeHtml(t('action.cancel'))}</button>
    </div>`;
  document.body.appendChild(root);
  const close = () => { root.remove(); loadProfile(); renderTopupBalance(); };
  $('#banking-backdrop').addEventListener('click', close);
  $('#bank-close').addEventListener('click', close);
  $('#bank-done').addEventListener('click', close);
}

/* ---------- auth ---------- */
function updateUserCard() {
  const avatar = $('#user-avatar');
  const name = $('#user-name');
  const sub = $('#user-sub');
  const btn = $('#btn-login') || $('#btn-logout'); // the id is swapped by state, so look for either
  if (state.user) {
    const avatarUrl = state.user.avatar || state.user.avatar_url || '';
    avatar.innerHTML = avatarUrl ? `<img src="${escapeAttr(avatarUrl)}" />` : avatar.innerHTML;
    name.textContent = state.user.display_name || state.user.name || state.user.email || 'Weeboo';
    sub.textContent = state.user.email || '';
    btn.id = 'btn-logout';
    btn.textContent = t('action.logout');
  } else {
    avatar.innerHTML = '<svg viewBox="0 0 24 24"><circle cx="12" cy="9" r="3.4" fill="none" stroke="currentColor" stroke-width="1.7"/><path d="M5.5 19.5c1-3.4 3.6-5 6.5-5s5.5 1.6 6.5 5" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round"/></svg>';
    name.textContent = t('user.guest');
    sub.textContent = t('user.loginPrompt');
    btn.id = 'btn-login';
    btn.textContent = t('action.login');
  }
}

function openLogin() {
  $('#modal-root').classList.remove('hidden');
  $('#login-error').classList.add('hidden');
  setTimeout(() => $('#login-user').focus(), 40);
}
function closeLogin() { $('#modal-root').classList.add('hidden'); }

async function handleLogin(e) {
  e.preventDefault();
  const btn = $('#login-submit');
  const errBox = $('#login-error');
  btn.disabled = true;
  errBox.classList.add('hidden');
  try {
    const res = await apiRequest({
      method: 'POST',
      url: JWT_LOGIN,
      body: { username: $('#login-user').value.trim(), password: $('#login-pass').value },
    });
    if (res.status === 200 && res.json && res.json.token) {
      state.token = res.json.token;
      state.user = {
        display_name: res.json.user_display_name,
        email: res.json.user_email,
      };
      state.settings.authToken = state.token;
      state.settings.user = state.user;
      window.weeboo.settings.set('authToken', state.token);
      window.weeboo.settings.set('user', state.user);
      closeLogin();
      updateUserCard();
      loadProfile();
      toast(`${t('login.welcome')} ${state.user.display_name || ''}`, 'ok');
      // try to enrich profile
      const acc = await apiRequest({ url: `${API_BASE}/user/get-account`, token: state.token });
      if (acc.status === 200 && acc.json && acc.json.data) {
        const d = acc.json.data;
        state.user.avatar = d.avatar || d.avatar_url || state.user.avatar;
        state.settings.user = state.user;
        window.weeboo.settings.set('user', state.user);
        updateUserCard();
      }
    } else if (res.status === 0) {
      errBox.textContent = t('login.network');
      errBox.classList.remove('hidden');
    } else {
      errBox.textContent = t('login.bad');
      errBox.classList.remove('hidden');
    }
  } finally {
    btn.disabled = false;
  }
}

function handleLogout() {
  state.token = null;
  state.user = null;
  state.profile = null;
  state.myGames = [];
  window.weeboo.settings.set('authToken', null);
  window.weeboo.settings.set('user', null);
  updateUserCard();
  renderMyGames();
  toast(t('login.bye'));
}

/* ---------- settings screen ---------- */
async function saveSteamAccount() {
  const username = $('#steam-acc-user').value.trim();
  const password = $('#steam-acc-pass').value;
  if (!username) {
    state.settings.steamAccount = null;
    await window.weeboo.settings.set('steamAccount', null);
    $('#steam-acc-pass').value = '';
    toast(t('settings.steamCleared'), 'ok');
    return;
  }
  state.settings.steamAccount = { username, password };
  await window.weeboo.settings.set('steamAccount', { username, password });
  toast(t('settings.steamSaved'), 'ok');
}

async function initSettings() {
  const sa = state.settings.steamAccount || {};
  $('#steam-acc-user').value = sa.username || '';
  $('#steam-acc-pass').value = sa.password || '';
  $('#sel-lang').value = state.lang;
  $('#chk-autostart').checked = await window.weeboo.autostart.get();
  const info = await window.weeboo.info();
  $('#about-line').textContent = `Weeboo Launcher (rebuild) v${info.version} · Electron ${info.electron}`;
}

/* ---------- helpers ---------- */
function escapeHtml(s) {
  return String(s ?? '').replace(/[&<>"']/g, (c) => ({
    '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;',
  }[c]));
}
function escapeAttr(s) { return escapeHtml(s); }

/* ---------- boot ---------- */
async function boot() {
  state.settings = await window.weeboo.settings.get();
  state.lang = state.settings.lang || 'vi';
  state.token = state.settings.authToken || null;
  state.user = state.settings.user || null;
  const info = await window.weeboo.info();
  state.hwid = info.hwid;

  applyI18n();
  updateUserCard();
  initSettings();
  // Weeboo JWTs live 7 days: a stored token may be expired (403 jwt_auth_invalid_token, 19/10) -> treat as logged out
  if (state.token) {
    const chk = await apiRequest({ url: `${API_BASE}/profile-stats`, token: state.token });
    if (chk.status === 401 || chk.status === 403) {
      state.token = null; state.user = null;
      window.weeboo.settings.set('authToken', null);
      updateUserCard();
    } else if (chk.status === 200 && chk.json) {
      state.profile = unwrap(chk.json) || null;
      if (state.profile) $('#user-sub').textContent = `${Number(state.profile.balance || 0).toLocaleString('vi-VN')} đ · ${Number(state.profile.balance_token || 0).toLocaleString('vi-VN')} Xu`;
    }
  }
  loadNotifications();
  await loadStore();
  // settings.autoLogin {username,password} (written by setup.ps1 on rental machines): log in without the form
  const al = state.settings.autoLogin;
  if (!state.token && al && al.username && al.password) {
    $('#login-user').value = al.username;
    $('#login-pass').value = al.password;
    await handleLogin(new Event('submit'));
    if (state.token) { await loadMyGames(); }
  }
  showScreen(state.token ? 'mygames' : 'store');

  $('#splash').classList.add('done');
}

document.addEventListener('DOMContentLoaded', () => {
  // hide broken images globally (capture phase catches resource errors)
  document.addEventListener('error', (e) => {
    if (e.target && e.target.tagName === 'IMG') e.target.style.display = 'none';
  }, true);

  // titlebar
  $('#wc-min').addEventListener('click', () => window.weeboo.win.minimize());
  $('#wc-max').addEventListener('click', () => window.weeboo.win.toggleMaximize());
  $('#wc-close').addEventListener('click', () => window.weeboo.win.close());
  window.weeboo.win.onMaximized(() => {});

  // nav
  $$('.nav-item').forEach((b) => b.addEventListener('click', () => showScreen(b.dataset.screen)));

  // store search
  $('#store-search').addEventListener('input', renderGrid);

  // user card
  $('#btn-login').addEventListener('click', openLogin);
  $('#login-cancel').addEventListener('click', closeLogin);
  $('#modal-backdrop').addEventListener('click', closeLogin);
  $('#login-form').addEventListener('submit', handleLogin);

  // settings
  $('#sel-lang').addEventListener('change', async (e) => {
    state.lang = e.target.value;
    state.settings.lang = state.lang;
    await window.weeboo.settings.set('lang', state.lang);
    applyI18n();
    updateUserCard();
  });
  $('#chk-autostart').addEventListener('change', async (e) => {
    await window.weeboo.autostart.set(e.target.checked);
  });
  $('#btn-hotkey').addEventListener('click', async () => {
    const ok = await window.weeboo.hotkey.register('Control+Alt+W');
    toast(ok ? t('settings.hotkeyOk') : t('settings.hotkeyFail'), ok ? 'ok' : 'error');
  });
  $('#btn-steam-acc-save').addEventListener('click', saveSteamAccount);
  $('#cred-toggle').addEventListener('click', () => { state.credShown = !state.credShown; renderSteamCred(state.steamCred); });
  $$('#steam-cred [data-copy]').forEach((b) => b.addEventListener('click', async () => {
    const c = state.steamCred || {};
    const v = b.dataset.copy === 'user' ? c.username : c.password;
    if (!v) return;
    await navigator.clipboard.writeText(v);
    toast(t('cred.copied'), 'ok');
  }));
  $('#btn-tos').addEventListener('click', () => window.weeboo.openExternal('https://game.weeboo.vn/dieu-khoan-dich-vu'));
  $('#btn-unhide').addEventListener('click', () => { setHiddenGames([]); toast(t('settings.unhideDone'), 'ok'); });

  // cloud save
  $('#btn-cloud-upload').addEventListener('click', backupCloudSave);
  $('#btn-cloud-refresh').addEventListener('click', refreshCloudFiles);
  $('#btn-cloud-delete').addEventListener('click', deleteCloudApp);
  $('#btn-shader-up').addEventListener('click', () => shaderAction(true));
  $('#btn-shader-down').addEventListener('click', () => shaderAction(false));
  $('#cs-game').addEventListener('change', refreshCloudFiles);
  window.weeboo.wcs.onEvent(onWcsEvent);

  // top up
  $('#btn-deposit').addEventListener('click', submitTopup);
  $('#topup-amount').addEventListener('input', renderTopupBonus);

  // play session: Esc ends it (sends update-playtime + unlock_online)
  document.addEventListener('keydown', (e) => {
    if (e.key === 'Escape' && state.activeSession) stopPlay();
  });

  // notifications
  $('#btn-bell').addEventListener('click', (e) => {
    e.stopPropagation();
    const p = $('#notif-panel');
    p.classList.toggle('hidden');
    if (!p.classList.contains('hidden')) renderNotifPanel();
  });
  $('#notif-markall').addEventListener('click', markAllRead);
  document.addEventListener('click', (e) => {
    const p = $('#notif-panel');
    if (!p.classList.contains('hidden') && !p.contains(e.target) && e.target.id !== 'btn-bell') p.classList.add('hidden');
  });

  // logout is a dynamic id swap: delegate on user-card button
  $('#user-card').addEventListener('click', (e) => {
    if (e.target.closest('#btn-logout')) handleLogout();
    else if (e.target.closest('#btn-login')) openLogin();
  });

  boot();
});
