// Runs one command of the Electron launcher's wcs.js in a sandbox, for compat_test.go:
//   node wcs.cjs <launcher folder> <machine folder> <store folder> <command> <json args>
// Steam, the registry, the network and R2 are fakes. Only tar.exe is real.
const fs = require('fs');
const os = require('os');
const path = require('path');
const cp = require('child_process');
const [, , src, box, store, command, args] = process.argv;

process.env.WCS_STEAM_ROOT = path.join(box, 'steam');
process.env.LOCALAPPDATA = path.join(box, 'lad');
process.env.APPDATA = path.join(box, 'home', 'AppData', 'Roaming');
process.env.ProgramData = path.join(box, 'programdata');
process.env.PUBLIC = path.join(box, 'public');
os.homedir = () => path.join(box, 'home');
const bases = path.join(box, 'bases.json');
if (fs.existsSync(bases)) for (const [id, dir] of Object.entries(JSON.parse(fs.readFileSync(bases, 'utf8')))) process.env['WCS_BASE_' + id] = dir;

const execFile = cp.execFile;
cp.execFile = (cmd, a, o, cb) => (/tar(\.exe)?$/i.test(cmd) ? execFile(cmd, a, o, cb) : setImmediate(() => cb(null, '', ''))); // no Steam, an empty registry
require('https').request = () => { const r = new (require('events'))(); r.end = r.write = r.destroy = () => {}; setImmediate(() => r.emit('error', new Error('offline'))); return r; };

const r2 = require(path.join(src, 'src', 'main', 'r2'));
const file = (key) => path.join(store, key);
r2.list = async (prefix) => fs.readdirSync(store, { recursive: true, withFileTypes: true }).filter((e) => e.isFile()).map((e) => path.join(e.parentPath, e.name))
  .map((f) => ({ key: path.relative(store, f).replace(/\\/g, '/'), size: fs.statSync(f).size, lastModified: fs.statSync(f).mtime.toISOString() })).filter((x) => x.key.startsWith(prefix));
r2.get = async (key, to) => { if (!fs.existsSync(file(key))) throw new Error('R2 HTTP 404 NoSuchKey'); if (to) fs.copyFileSync(file(key), to); return { text: to ? '' : fs.readFileSync(file(key), 'utf8') }; };
r2.put = async (key, f) => { fs.mkdirSync(path.dirname(file(key)), { recursive: true }); fs.copyFileSync(f, file(key)); };
r2.del = r2.req = async () => { throw new Error('not in a test'); };

const wcs = require(path.join(src, 'src', 'main', 'wcs'));
wcs[command](null, ...JSON.parse(args)).then((r) => console.log(JSON.stringify(r)), (e) => console.log(JSON.stringify({ error: e.message })));
