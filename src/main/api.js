const https = require('https');
const http = require('http');

// Main-process HTTP client so the renderer is never blocked by CORS.
function httpRequest(opts) {
  return new Promise((resolve, reject) => {
    try {
      const url = new URL(opts.url);
      if (url.protocol !== 'https:' && url.protocol !== 'http:') {
        return reject(new Error('unsupported protocol'));
      }
      const mod = url.protocol === 'https:' ? https : http;
      const headers = { ...(opts.headers || {}) };
      if (opts.body && !headers['Content-Type'] && !headers['content-type']) {
        headers['Content-Type'] = 'application/json';
      }
      const req = mod.request(url, {
        method: opts.method || 'GET',
        headers,
        timeout: opts.timeout || 15000,
      }, (res) => {
        const chunks = [];
        res.on('data', (c) => chunks.push(c));
        res.on('end', () => {
          const text = Buffer.concat(chunks).toString('utf8');
          resolve({ status: res.statusCode, headers: res.headers, text });
        });
      });
      req.on('timeout', () => req.destroy(new Error('timeout')));
      req.on('error', reject);
      if (opts.body) req.write(typeof opts.body === 'string' ? opts.body : JSON.stringify(opts.body));
      req.end();
    } catch (e) { reject(e); }
  });
}

module.exports = { httpRequest };
