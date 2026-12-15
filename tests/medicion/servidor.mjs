// Sirve una carpeta con la interfaz ya compilada (dist) como lo hace el borde
// de la plataforma: comprimido, con caché larga para los archivos con huella
// en el nombre, y reenviando /api al gateway. Es solo para medir y para las
// pruebas de navegador; no es el servidor de producción.
//
//   node medicion/servidor.mjs --dist ../frontend-ui/dist --puerto 4173 --gateway http://127.0.0.1:8081

import { createReadStream, existsSync, readFileSync, statSync } from 'node:fs';
import http from 'node:http';
import { extname, join, normalize, resolve } from 'node:path';
import { gzipSync } from 'node:zlib';

const arg = (name, def) => {
  const i = process.argv.indexOf(`--${name}`);
  return i > 0 ? process.argv[i + 1] : def;
};
const dist = resolve(arg('dist', '../frontend-ui/dist'));
const port = Number(arg('puerto', '4173'));
const gateway = new URL(arg('gateway', process.env.GATEWAY_URL || 'http://127.0.0.1:8081'));

const TYPES = {
  '.html': 'text/html; charset=utf-8', '.js': 'application/javascript', '.css': 'text/css',
  '.json': 'application/json', '.svg': 'image/svg+xml', '.png': 'image/png', '.ico': 'image/x-icon',
  '.woff2': 'font/woff2', '.woff': 'font/woff', '.ttf': 'font/ttf', '.eot': 'application/vnd.ms-fontobject',
  '.txt': 'text/plain; charset=utf-8',
};
const COMPRESSIBLE = new Set(['.html', '.js', '.css', '.json', '.svg', '.txt']);
const zipped = new Map();

function proxy(req, res) {
  const out = http.request(
    { host: gateway.hostname, port: gateway.port, path: req.url, method: req.method, headers: { ...req.headers, host: gateway.host } },
    (up) => {
      const type = String(up.headers['content-type'] || '');
      const accepts = /\bgzip\b/.test(String(req.headers['accept-encoding'] || ''));
      // Igual que el borde: las respuestas JSON viajan comprimidas.
      if (!accepts || !type.startsWith('application/json') || up.statusCode === 304 || up.statusCode === 204) {
        res.writeHead(up.statusCode, up.headers);
        up.pipe(res);
        return;
      }
      const chunks = [];
      up.on('data', (c) => chunks.push(c));
      up.on('end', () => {
        const raw = Buffer.concat(chunks);
        const body = raw.length > 1024 ? gzipSync(raw, { level: 6 }) : raw;
        const headers = { ...up.headers, 'content-length': body.length };
        delete headers['transfer-encoding'];
        if (body !== raw) headers['content-encoding'] = 'gzip';
        res.writeHead(up.statusCode, headers);
        res.end(body);
      });
    },
  );
  out.on('error', () => {
    res.writeHead(502, { 'content-type': 'application/json' });
    res.end('{"error":{"code":"service_unavailable","message":"El gateway no responde."}}');
  });
  req.pipe(out);
}

http
  .createServer((req, res) => {
    if (req.url.startsWith('/api/')) return proxy(req, res);
    const path = normalize(decodeURIComponent(req.url.split('?')[0]));
    let file = join(dist, path);
    if (!file.startsWith(dist) || !existsSync(file) || statSync(file).isDirectory()) file = join(dist, 'index.html');
    const ext = extname(file);
    const headers = {
      'content-type': TYPES[ext] || 'application/octet-stream',
      'cache-control': path.startsWith('/assets/') ? 'public, max-age=31536000, immutable' : 'no-cache',
      'x-content-type-options': 'nosniff',
    };
    if (COMPRESSIBLE.has(ext) && /\bgzip\b/.test(String(req.headers['accept-encoding'] || ''))) {
      // La copia comprimida se guarda por archivo y fecha: una compilación nueva no sirve la vieja.
      const key = `${file}|${statSync(file).mtimeMs}`;
      if (!zipped.has(key)) zipped.set(key, gzipSync(readFileSync(file), { level: 9 }));
      const body = zipped.get(key);
      res.writeHead(200, { ...headers, 'content-encoding': 'gzip', 'content-length': body.length, vary: 'Accept-Encoding' });
      res.end(body);
      return;
    }
    res.writeHead(200, { ...headers, 'content-length': statSync(file).size });
    createReadStream(file).pipe(res);
  })
  .listen(port, '127.0.0.1', () => console.log(`interfaz de ${dist} en http://127.0.0.1:${port} (API: ${gateway.origin})`));
