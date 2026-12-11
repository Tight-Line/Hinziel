#!/usr/bin/env node
// Serve a catalogue's site/ directory on http://localhost:8765 to check the page before publishing.
//   node serve.js [dir] [port]
'use strict';
const http = require('http');
const fs = require('fs');
const path = require('path');
const DIR = path.resolve(process.argv[2] || 'catalogue/site');
const PORT = Number(process.argv[3] || 8765);
const TYPES = { '.html': 'text/html; charset=utf-8', '.json': 'application/json', '.js': 'text/javascript', '.css': 'text/css', '.png': 'image/png' };
http.createServer((req, res) => {
  const rel = decodeURIComponent(req.url.split('?')[0]).replace(/^\/+/, '') || 'index.html';
  const file = path.resolve(DIR, rel);
  if (!file.startsWith(DIR) || !fs.existsSync(file)) { res.writeHead(404); res.end('not found'); return; }
  res.writeHead(200, { 'Content-Type': TYPES[path.extname(file)] || 'application/octet-stream' });
  fs.createReadStream(file).pipe(res);
}).listen(PORT, '127.0.0.1', () => console.log(`Serving ${DIR} on http://localhost:${PORT}`));
