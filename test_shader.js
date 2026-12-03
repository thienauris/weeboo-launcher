// Shader cache round trip on a fake LOCALAPPDATA with R2 stubbed in memory (no network). Run: node test_shader.js
const assert = require('assert');
const fs = require('fs');
const os = require('os');
const path = require('path');

const LAD = fs.mkdtempSync(path.join(os.tmpdir(), 'lad-Nhật-'));
process.env.LOCALAPPDATA = LAD; // wcs.js reads it at load
const r2 = require('./src/main/r2');
const wcs = require('./src/main/wcs');

const store = new Map(); // key -> file copy
const bin = fs.mkdtempSync(path.join(os.tmpdir(), 'r2-'));
r2.list = async (pre) => [...store.keys()].filter((k) => k.startsWith(pre)).map((k) => ({ key: k, size: fs.statSync(store.get(k)).size, lastModified: new Date().toISOString() }));
r2.put = async (key, file, onProgress) => { const f = path.join(bin, String(store.size)); fs.copyFileSync(file, f); store.set(key, f); if (onProgress) onProgress(fs.statSync(f).size); };
r2.get = async (key, to) => fs.copyFileSync(store.get(key), to);
r2.del = async (key) => { store.delete(key); };
r2.req = async (method, key, { headers, toFile, start, onProgress }) => { // ranged GET only (getParallel)
  const [a, b] = headers.range.match(/(\d+)-(\d+)/).slice(1).map(Number);
  const buf = fs.readFileSync(store.get(key)).subarray(a, b + 1);
  const fd = fs.openSync(toFile, 'r+'); fs.writeSync(fd, buf, 0, buf.length, start); fs.closeSync(fd);
  if (onProgress) onProgress(buf.length);
  return { status: 206, bytes: buf.length };
};

const put = (rel, body, old) => { const p = path.join(LAD, rel); fs.mkdirSync(path.dirname(p), { recursive: true }); fs.writeFileSync(p, body); if (old) fs.utimesSync(p, new Date(2020, 0, 1), new Date(2020, 0, 1)); };
put('NVIDIA\\DXCache\\0002a938e20dbc89.nvph', Buffer.alloc(1 << 20, 7));
put('NVIDIA\\DXCache\\old.nvph', 'from the machine image', true);
put('D3DSCache\\8d45\\x.dxcache', 'd3d');
put('ProjectPBZ\\Saved\\ProjectPBZ_PCD3D_SM6.upipelinecache', 'pso');
put('ProjectPBZ\\Saved\\Config\\Windows\\GameUserSettings.ini', 'ini');
put('ProjectPBZ\\Saved\\SaveGames\\slot0.sav', 'SAVE');
put('ProjectPBZ\\Saved\\Logs\\ProjectPBZ.log', 'log');
put('ProjectPBZ\\Saved\\PBZCrashes\\metadata', 'crash');

(async () => {
  const since = Date.now() - 60000;
  const want = ['D3DSCache\\8d45\\x.dxcache', 'NVIDIA\\DXCache\\0002a938e20dbc89.nvph', 'ProjectPBZ\\Saved\\Config\\Windows\\GameUserSettings.ini', 'ProjectPBZ\\Saved\\ProjectPBZ_PCD3D_SM6.upipelinecache'];
  assert.deepStrictEqual(wcs.shaderFiles(since), want, 'old files, saves, logs and crashes stay out');

  put('Trò chơi/Saved/x.ini', 'tar cannot take this name from a list: left out, the rest still goes up');

  const appId = '999999';
  assert.strictEqual((await wcs.shaderBackup(appId, { since })).reason, 'not-enabled', 'auto upload waits for the manual opt-in');
  const up = await wcs.shaderBackup(appId, { since, force: true });
  assert.strictEqual(up.action, 'uploaded'); assert.strictEqual(up.files, 4);
  assert.strictEqual((await wcs.shaderBackup(appId, { since })).reason, 'same', 'unchanged cache is not re-uploaded');

  // fresh rental: wipe the caches, then restore
  for (const d of ['NVIDIA', 'D3DSCache', 'ProjectPBZ', 'WeebooLauncher']) fs.rmSync(path.join(LAD, d), { recursive: true, force: true });
  const gpu = await wcs.gpuKey();
  store.set(`users/639/games/shader-${appId}/Other-GPU_1.0/20200101T000000Z-00000000.zip`, store.values().next().value);
  assert.strictEqual((await wcs.shaderBackup(appId, { since: Date.now() })).reason, 'not-restored', 'a machine that did not restore never overwrites the cloud');
  const prog = [];
  const res = await wcs.shaderRestore(appId, { onProgress: (p) => prog.push(p) });
  assert.strictEqual(prog[0].phase, 'down'); assert.strictEqual(prog[prog.length - 1].phase, 'unzip', 'progress ends with the unzip phase');
  // the parts finish before the 1 s tick in this stub, so read the meter's final value via a direct getParallel
  const seen = []; const tmpz = path.join(bin, 'gp.zip');
  await wcs.getParallel([...store.keys()].find((k) => !k.includes('Other-GPU')), tmpz, fs.statSync([...store.values()][0]).size, 8, (p) => seen.push(p.done));
  assert(seen.length >= 1 && seen.every((d) => d >= 0), 'meter emits');
  assert.strictEqual(res.gpu, gpu, 'restores this GPU key, not the other one');
  assert.strictEqual(res.files, 4); assert.strictEqual(res.warn, '');
  assert.strictEqual(fs.statSync(path.join(LAD, 'NVIDIA\\DXCache\\0002a938e20dbc89.nvph')).size, 1 << 20);
  assert.strictEqual(fs.readFileSync(path.join(LAD, 'ProjectPBZ\\Saved\\ProjectPBZ_PCD3D_SM6.upipelinecache'), 'utf8'), 'pso');
  assert(!fs.existsSync(path.join(LAD, 'ProjectPBZ\\Saved\\SaveGames')), 'saves never shipped');

  // restored files keep their old mtime: the marker still counts them, so nothing changed = no upload
  assert.strictEqual((await wcs.shaderBackup(appId, { since: Date.now() })).reason, 'same');
  // the game compiled more: upload replaces the single version of this GPU key
  put('NVIDIA\\DXCache\\408da938e20dbc89.nvph', 'more');
  const up2 = await wcs.shaderBackup(appId, { since: Date.now() - 60000 });
  assert.strictEqual(up2.action, 'uploaded'); assert.strictEqual(up2.files, 5);
  assert.strictEqual([...store.keys()].filter((k) => k.includes(`/${gpu}/`)).length, 1, 'one version per GPU key');

  fs.rmSync(LAD, { recursive: true, force: true }); fs.rmSync(bin, { recursive: true, force: true });
  console.log('test_shader OK', gpu);
})().catch((e) => { console.error(e); process.exit(1); });
