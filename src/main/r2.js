// Minimal S3 SigV4 client for Cloudflare R2 (PUT/GET/LIST/DELETE), no SDK. Streams bodies, follows no redirects.
const https = require('https');
const crypto = require('crypto');
const fs = require('fs');

const R2 = {
  account: '36bf2606338b94295f8985b83b488dfe',
  bucket: 'weeboo-cloud-saves',
  key: '8b09d70d5b9b711936573ceec1cb7300',
  secret: '45dfb6239d6f107390b05a6b57a5a897c2467d089e93b2f90942ab93247c735e',
};
const host = () => `${R2.account}.r2.cloudflarestorage.com`;
const hmac = (k, d) => crypto.createHmac('sha256', k).update(d).digest();
const hex = (b) => crypto.createHash('sha256').update(b).digest('hex');
const enc = (s) => encodeURIComponent(s).replace(/[!'()*]/g, (c) => '%' + c.charCodeAt(0).toString(16).toUpperCase());

// query: object of raw values; keyPath: object key (not url-encoded); payloadHash: sha256 hex or UNSIGNED-PAYLOAD
function sign(method, keyPath, query, headers, payloadHash) {
  const now = new Date();
  const amzDate = now.toISOString().replace(/[-:]/g, '').replace(/\.\d{3}/, '');
  const date = amzDate.slice(0, 8);
  const h = { ...headers, host: host(), 'x-amz-date': amzDate, 'x-amz-content-sha256': payloadHash };
  const signedHeaders = Object.keys(h).map((k) => k.toLowerCase()).sort();
  const canonHeaders = signedHeaders.map((k) => `${k}:${String(h[k] ?? h[Object.keys(h).find((x) => x.toLowerCase() === k)]).trim()}\n`).join('');
  const canonQuery = Object.keys(query).sort().map((k) => `${enc(k)}=${enc(query[k])}`).join('&');
  const canonUri = '/' + R2.bucket + (keyPath ? '/' + keyPath.split('/').map(enc).join('/') : '');
  const canon = [method, canonUri, canonQuery, canonHeaders, signedHeaders.join(';'), payloadHash].join('\n');
  const scope = `${date}/auto/s3/aws4_request`;
  const sts = ['AWS4-HMAC-SHA256', amzDate, scope, hex(canon)].join('\n');
  const kSig = hmac(hmac(hmac(hmac('AWS4' + R2.secret, date), 'auto'), 's3'), 'aws4_request');
  const sig = crypto.createHmac('sha256', kSig).update(sts).digest('hex');
  h.Authorization = `AWS4-HMAC-SHA256 Credential=${R2.key}/${scope}, SignedHeaders=${signedHeaders.join(';')}, Signature=${sig}`;
  return { path: canonUri + (canonQuery ? '?' + canonQuery : ''), headers: h };
}

// start: write the body into toFile at this offset (ranged GET into a pre-sized file); resolves with bytes written
// onProgress(bytes): called per chunk of the uploaded file / downloaded body
function req(method, keyPath, { query = {}, file, body, toFile, start, onProgress, headers = {} } = {}) {
  const payloadHash = file ? 'UNSIGNED-PAYLOAD' : hex(body || '');
  const extra = { ...headers };
  if (file) extra['content-length'] = String(fs.statSync(file).size);
  else if (body) extra['content-length'] = String(Buffer.byteLength(body));
  const s = sign(method, keyPath, query, extra, payloadHash);
  return new Promise((resolve, reject) => {
    const r = https.request({ host: host(), method, path: s.path, headers: s.headers, timeout: 1800000 }, (res) => {
      if (res.statusCode >= 300) { let t = ''; res.on('data', (c) => { t += c; }); res.on('end', () => reject(new Error(`R2 HTTP ${res.statusCode} ${t.replace(/\s+/g, ' ').slice(0, 200)}`))); return; }
      if (toFile) { const ws = fs.createWriteStream(toFile, start != null ? { flags: 'r+', start } : undefined); if (onProgress) res.on('data', (c) => onProgress(c.length)); res.pipe(ws); ws.on('finish', () => resolve({ status: res.statusCode, bytes: ws.bytesWritten })); ws.on('error', reject); return; }
      const chunks = []; res.on('data', (c) => chunks.push(c)); res.on('end', () => resolve({ status: res.statusCode, text: Buffer.concat(chunks).toString('utf8'), headers: res.headers }));
    });
    r.on('timeout', () => r.destroy(new Error('timeout'))); r.on('error', reject);
    if (file) { const rs = fs.createReadStream(file); rs.on('error', reject); if (onProgress) rs.on('data', (c) => onProgress(c.length)); rs.pipe(r); return; }
    if (body) r.write(body);
    r.end();
  });
}

const put = (key, file, onProgress) => req('PUT', key, { file, onProgress, headers: { 'content-type': 'application/octet-stream' } });
const get = (key, toFile) => req('GET', key, { toFile });
async function list(prefix) { // [{ key, size, lastModified }], all pages
  const out = []; let token = '';
  do {
    const r = await req('GET', '', { query: { 'list-type': '2', prefix, 'max-keys': '1000', ...(token ? { 'continuation-token': token } : {}) } });
    for (const c of r.text.matchAll(/<Contents>([\s\S]*?)<\/Contents>/g)) {
      const f = (t) => (c[1].match(new RegExp('<' + t + '>([^<]*)</' + t + '>')) || [])[1] || '';
      out.push({ key: f('Key').replace(/&amp;/g, '&'), lastModified: f('LastModified'), size: Number(f('Size')) });
    }
    const t = r.text.match(/<NextContinuationToken>([^<]+)<\/NextContinuationToken>/);
    token = t ? t[1].replace(/&amp;/g, '&') : '';
  } while (token);
  return out;
}
const del = (key) => req('DELETE', key);

module.exports = { R2, put, get, list, del, req };
