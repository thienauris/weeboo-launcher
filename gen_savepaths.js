// Build-time: Ludusavi manifest (PCGamingWiki data) -> src/main/savepaths.json  { "<steamId>": ["<placeholder path>", ...] }
// Run: node gen_savepaths.js   (downloads ~17 MB, writes a few hundred KB). Re-run now and then to pick up new games.
const fs = require('fs');
const yaml = require('js-yaml');
const URL = 'https://raw.githubusercontent.com/mtkennerly/ludusavi-manifest/master/data/manifest.yaml';

(async () => {
  const text = await (await fetch(URL)).text();
  const doc = yaml.load(text);
  const out = {};
  for (const [name, g] of Object.entries(doc)) {
    const id = g.steam && g.steam.id;
    if (!id || !g.files) continue;
    const paths = [];
    for (const [p, info] of Object.entries(g.files)) {
      if (/<(base|root|xdg\w+|osUserName|game)>/.test(p)) continue; // need the install dir / linux-only: skip
      const whens = (info && info.when) || [];
      const ok = !whens.length || whens.some((w) => (!w.os || w.os === 'windows') && (!w.store || w.store === 'steam'));
      if (ok) paths.push(p);
    }
    if (paths.length) out[id] = paths;
  }
  fs.writeFileSync(__dirname + '/src/main/savepaths.json', JSON.stringify(out));
  console.log('games:', Object.keys(out).length, 'bytes:', fs.statSync(__dirname + '/src/main/savepaths.json').size);
  console.log('3010850 ->', out['3010850']);
})();
