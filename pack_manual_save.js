// node pack_manual_save.js <dl-beast-save dir> <appId> <out.zip>
// Turns a manual backup (steam/<account>/... + docs/...) into a launcher save pack: remote/ + ext/0/ + wcs.json.
// Drops dx12psocache.bin / logs / sentry / EOS cache: not saves, 200 MB of noise.
const fs = require('fs'); const path = require('path'); const os = require('os');
const { execFileSync } = require('child_process');
const [src, appId, out] = process.argv.slice(2);
const stage = fs.mkdtempSync(path.join(os.tmpdir(), 'wcs-manual-'));
const steamAcc = fs.readdirSync(path.join(src, 'steam'))[0];
fs.cpSync(path.join(src, 'steam', steamAcc), path.join(stage, 'remote'), { recursive: true });
const junk = /^(dx12psocache\.bin|pdr_.*\.txt|logs\\|\.sentry|-EpicOnlineServicesCache)/i;
const docs = path.join(src, 'docs', 'out');
const walk = (d, rel = '') => fs.readdirSync(d, { withFileTypes: true }).forEach((e) => {
  const r = rel + e.name;
  if (e.isDirectory()) return walk(path.join(d, e.name), r + '\\');
  if (junk.test(r)) return;
  fs.mkdirSync(path.dirname(path.join(stage, 'ext', '0', r)), { recursive: true });
  fs.copyFileSync(path.join(d, e.name), path.join(stage, 'ext', '0', r));
});
walk(docs);
fs.writeFileSync(path.join(stage, 'wcs.json'), JSON.stringify({ ext: [{ p: '<winDocuments>/dying light the beast/out', file: false }], appId, account: steamAcc, manual: true }));
execFileSync(path.join(process.env.WINDIR, 'System32', 'tar.exe'), ['-a', '--options', 'zip:hdrcharset=UTF-8', '-cf', out, '-C', stage, '.']);
const list = execFileSync(path.join(process.env.WINDIR, 'System32', 'tar.exe'), ['-tf', out]).toString().trim().split('\n');
console.log(list.filter((l) => !l.endsWith('/')).join('\n'));
console.log('zip bytes:', fs.statSync(out).size, 'account:', steamAcc);
fs.rmSync(stage, { recursive: true, force: true });
