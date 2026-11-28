// SteamID64 folder remap on restore (rental account rotates, so the backup's id folder must become the current one).
// Run: node test_remap.js
const assert = require('assert');
process.env.LOCALAPPDATA = process.env.LOCALAPPDATA || require('os').tmpdir();
const { steamIdRemapper } = require('./src/main/wcs');

const CUR = '76561198640473972'; // account 680208244 + 76561197960265728 (MAY#45)
const OLD = '76561198642138033'; // the account the cloud backup was made on

// PBZ layout: Saved\SaveGames\Steam\<SteamID64>\slot
let m = steamIdRemapper(['Steam\\' + OLD + '\\SaveSlot0.sav', 'Steam\\' + OLD + '\\SaveSlot1.sav'], CUR);
assert.strictEqual(m('Steam\\' + OLD + '\\SaveSlot0.sav'), 'Steam\\' + CUR + '\\SaveSlot0.sav', 'old id folder -> current account');

// HFW layout: the id folder is the first segment (Documents\Horizon Forbidden West Complete Edition\<SteamID64>\...)
m = steamIdRemapper([OLD + '\\save0.dat', OLD + '\\profile\\p.dat'], CUR);
assert.strictEqual(m(OLD + '\\profile\\p.dat'), CUR + '\\profile\\p.dat', 'leading id segment remapped');

// already the current account: no change
m = steamIdRemapper(['Steam\\' + CUR + '\\s.sav'], CUR);
assert.strictEqual(m('Steam\\' + CUR + '\\s.sav'), 'Steam\\' + CUR + '\\s.sav');

// no SteamID64 anywhere (plain Steam Cloud remote): untouched
m = steamIdRemapper(['config\\settings.ini', 'slot0'], CUR);
assert.strictEqual(m('config\\settings.ini'), 'config\\settings.ini');

// more than one id in the pack: ambiguous, leave as-is so we never merge two accounts' saves
m = steamIdRemapper(['Steam\\' + OLD + '\\a', 'Steam\\76561198000000001\\b'], CUR);
assert.strictEqual(m('Steam\\' + OLD + '\\a'), 'Steam\\' + OLD + '\\a');

// a non-Steam 17-digit folder (does not start 7656119) is not touched
m = steamIdRemapper(['data\\12345678901234567\\x'], CUR);
assert.strictEqual(m('data\\12345678901234567\\x'), 'data\\12345678901234567\\x');

console.log('test_remap OK');
