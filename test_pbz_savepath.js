// Offline self-check for the <base> save-path support (Phantom Blade Zero, appId 4115450).
// Exercises the real expandManifestPath with a fake install dir. Run: node test_pbz_savepath.js
const assert = require('assert');
const fs = require('fs');
const os = require('os');
const path = require('path');
const wcs = require('./src/main/wcs');

const base = fs.mkdtempSync(path.join(os.tmpdir(), 'pbz-'));
const saves = path.join(base, 'ProjectPBZ', 'Saved', 'SaveGames', 'Steam', '76561198642138033', '1RealTime');
fs.mkdirSync(saves, { recursive: true });
fs.writeFileSync(path.join(saves, '20261030-141433.sav'), 'save');

// <base> resolves to the game's install dir and the save folder is found
const hits = wcs.expandManifestPath('<base>/ProjectPBZ/Saved/SaveGames', '76561198642138033', base);
assert.strictEqual(hits.length, 1, 'one matching save folder');
assert.strictEqual(hits[0].abs, path.join(base, 'ProjectPBZ', 'Saved', 'SaveGames'), 'resolves under install dir');
assert.ok(hits[0].ph.startsWith('<base>/'), 'placeholder kept so a restore works on another machine');

// not installed -> base unknown -> path dropped, no crash
assert.strictEqual(wcs.expandManifestPath('<base>/ProjectPBZ', '765', null).length, 0, 'dropped when base unknown');

fs.rmSync(base, { recursive: true, force: true });
console.log('test_pbz_savepath OK');
