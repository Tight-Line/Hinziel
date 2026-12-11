// Minimal XML reader for Salesforce metadata (plain, well-formed XML; no DTDs).
// Produces { name, attrs, children, text } nodes.
'use strict';
const fs = require('fs');

const ENT = { amp: '&', lt: '<', gt: '>', quot: '"', apos: "'" };
const decode = s => s.replace(/&(#x[0-9a-f]+|#\d+|\w+);/gi, (m, e) =>
  e[0] === '#' ? String.fromCodePoint(e[1] === 'x' || e[1] === 'X' ? parseInt(e.slice(2), 16) : parseInt(e.slice(1), 10)) : (ENT[e] ?? m));

function parseXml(src) {
  const root = { name: '#root', attrs: {}, children: [], text: '' };
  const stack = [root];
  const re = /<!--[\s\S]*?-->|<\?[\s\S]*?\?>|<!\[CDATA\[([\s\S]*?)\]\]>|<(\/?)([A-Za-z_][\w:.-]*)((?:\s+[^\s=>/]+\s*=\s*(?:"[^"]*"|'[^']*'))*)\s*(\/?)>/g;
  let last = 0, m;
  while ((m = re.exec(src))) {
    const between = src.slice(last, m.index);
    if (between.trim()) stack[stack.length - 1].text += decode(between);
    last = re.lastIndex;
    if (m[0].startsWith('<!--') || m[0].startsWith('<?')) continue;
    if (m[1] !== undefined) { stack[stack.length - 1].text += m[1]; continue; }
    const [, , close, name, attrStr, self] = m;
    if (close) { if (stack.length > 1) stack.pop(); continue; }
    const attrs = {};
    attrStr.replace(/([^\s=]+)\s*=\s*("([^"]*)"|'([^']*)')/g, (_, k, __, a, b) => { attrs[k] = decode(a ?? b); return ''; });
    const node = { name, attrs, children: [], text: '' };
    stack[stack.length - 1].children.push(node);
    if (!self) stack.push(node);
  }
  return root.children[0] || root;
}

const read = p => fs.readFileSync(p, 'utf8').replace(/^﻿/, '');
const readXml = p => parseXml(read(p));
const kids = (n, name) => (n ? n.children.filter(c => c.name === name) : []);
const kid = (n, name) => (n ? n.children.find(c => c.name === name) : undefined);
const txt = (n, name) => { const k = kid(n, name); return k ? k.text.trim() : undefined; };
const bool = (n, name) => txt(n, name) === 'true';
// A flow value: <value><stringValue>x</stringValue></value> -> "x" (references keep their name)
const fval = n => { if (!n) return undefined; const c = n.children[0]; return c ? c.text.trim() : n.text.trim(); };
// All descendants with a tag name
const all = (n, name, out = []) => { if (!n) return out; for (const c of n.children) { if (c.name === name) out.push(c); all(c, name, out); } return out; };

module.exports = { parseXml, read, readXml, kids, kid, txt, bool, fval, all, decode };
