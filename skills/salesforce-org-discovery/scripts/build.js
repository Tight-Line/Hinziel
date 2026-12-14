#!/usr/bin/env node
// Check the functional catalogue against the inventory, then build its outputs.
//
//   node build.js [--dir <catalogue dir>] [--strict]
//
// Reads  <dir>/inventory.json  (facts, from inventory.js)
//        <dir>/functions.json  (what the org does, written from studying it)
//        <dir>/org.json        (the org profile, from discover.js; optional)
// Writes <dir>/catalogue.md    (readable copy for the repo and for Claude)
//        <dir>/site/           (page + data bundle to publish as the artifact)
// <dir> defaults to ./catalogue.
//
// Fails when functions.json cites a component that doesn't exist. With --strict it also
// fails when a component the org built isn't covered by any area.
'use strict';
const fs = require('fs');
const path = require('path');

const di = process.argv.indexOf('--dir');
const DIR = di >= 0 ? process.argv[di + 1] : 'catalogue';
const strict = process.argv.includes('--strict');
const inv = JSON.parse(fs.readFileSync(path.join(DIR, 'inventory.json'), 'utf8'));
const fx = JSON.parse(fs.readFileSync(path.join(DIR, 'functions.json'), 'utf8'));
const orgFile = path.join(DIR, 'org.json');
const org = fs.existsSync(orgFile) ? JSON.parse(fs.readFileSync(orgFile, 'utf8')) : null;

// ---------- every component a reference can point at ----------
const known = new Map(); // ref -> short description
const add = (ref, desc) => known.set(ref, desc || '');
for (const o of inv.objects) {
  add(`object:${o.name}`, o.label || o.name);
  for (const f of o.fields) add(`field:${o.name}.${f.name}`, f.label);
}
for (const f of inv.flows) add(`flow:${f.name}`, f.label);
for (const a of inv.apex) add(`apex:${a.name}`);
for (const l of inv.lwc) add(`lwc:${l.name}`, l.label);
for (const a of inv.aura) add(`aura:${a.name}`);
for (const v of inv.visualforce) add(`vf:${v.name}`, v.label);
for (const e of inv.external) add(`external:${e.name}`, e.kind);
for (const q of inv.quickActions) add(`action:${q.name}`, q.label);
for (const p of inv.flexipages) add(`page:${p.name}`, p.label);
for (const l of inv.layouts) add(`layout:${l.name}`);
for (const a of inv.apps) add(`app:${a.name}`, a.label);
for (const t of inv.tabs) add(`tab:${t.name}`, t.label);
for (const g of inv.globalValueSets) add(`gvs:${g.name}`, g.label);
for (const p of inv.profiles) add(`profile:${p.name}`);
for (const p of inv.permissionSets) add(`permset:${p.name}`, p.label);
for (const d of inv.duplicateRules) add(`duplicate-rule:${d.name}`, d.label);
for (const r of inv.reportTypes) add(`report-type:${r.name}`, r.label);
for (const f of new Set(inv.reports.map(r => r.folder.split('/')[0]))) add(`report-folder:${f}`);
for (const d of inv.dashboards) add(`dashboard:${d.path}`, d.title);
for (const p of inv.installedPackages) add(`package:${p.namespace}`, p.version);
for (const p of inv.prompts) add(`prompt:${p.name}`, p.label);
for (const s of inv.staticResources) add(`static:${s.name}`);
for (const r of inv.packageRollups || []) add(`rollups:${r.package}`, r.label);

// ---------- check references ----------
const REF = /^(object|field|flow|apex|lwc|aura|vf|external|action|page|layout|app|tab|gvs|profile|permset|duplicate-rule|report-type|report-folder|dashboard|package|prompt|static|rollups):/;
const cited = new Map(); // ref -> [where]
const scan = (node, where) => {
  if (typeof node === 'string') {
    // refs appear as whole strings, or inline as [[ref]] in prose
    const found = REF.test(node) ? [node] : [...node.matchAll(/\[\[([^\]]+)\]\]/g)].map(m => m[1]);
    for (const r of found) { if (!cited.has(r)) cited.set(r, []); cited.get(r).push(where); }
  } else if (Array.isArray(node)) node.forEach(n => scan(n, where));
  else if (node && typeof node === 'object') for (const [k, v] of Object.entries(node)) scan(v, where);
};
for (const a of fx.areas) scan(a, `area ${a.id}`);
scan(fx.observations || [], 'observations');
const unknown = [...cited.keys()].filter(r => !known.has(r));

// ---------- coverage: everything the org built belongs to some area ----------
const areaOf = new Map(); // ref -> first area that cites it
for (const [ref, wheres] of cited) { const w = wheres.find(x => x.startsWith('area ')); if (w) areaOf.set(ref, w.slice(5)); }
const mustCover = [
  ...inv.objects.filter(o => o.origin === 'org').map(o => `object:${o.name}`),
  ...inv.flows.map(f => `flow:${f.name}`),
  ...inv.apex.map(a => `apex:${a.name}`), ...inv.lwc.map(l => `lwc:${l.name}`), ...inv.aura.map(a => `aura:${a.name}`),
  ...inv.visualforce.map(v => `vf:${v.name}`), ...inv.external.map(e => `external:${e.name}`),
  ...inv.quickActions.filter(q => q.origin === 'org').map(q => `action:${q.name}`),
  ...inv.flexipages.filter(p => p.origin === 'org').map(p => `page:${p.name}`),
  ...inv.apps.filter(a => a.origin === 'org').map(a => `app:${a.name}`),
  ...inv.reportTypes.map(r => `report-type:${r.name}`),
  ...[...new Set(inv.reports.map(r => r.folder.split('/')[0]))].map(f => `report-folder:${f}`),
];
const uncovered = mustCover.filter(r => !areaOf.has(r));

console.log(`References: ${cited.size} distinct, ${unknown.length} unknown.`);
if (unknown.length) console.log('  Unknown: ' + unknown.map(r => `${r} (${cited.get(r)[0]})`).join('\n           '));
console.log(`Coverage: ${mustCover.length - uncovered.length} of ${mustCover.length} org-built components belong to an area.`);
// The whole list when checking (--strict); a sample otherwise, e.g. before any area is written.
if (uncovered.length) console.log('  Not covered: ' + (strict || uncovered.length <= 12 ? uncovered.join(', ') : `${uncovered.slice(0, 12).join(', ')} … and ${uncovered.length - 12} more (--strict lists them all)`));
if (unknown.length || (strict && uncovered.length)) process.exit(1);

// ---------- outputs ----------
// Picklists whose values are people's or businesses' names stay out of published files.
const PRIVATE_VALUE_SETS = new Set(fx.privateValueSets || []);
const data = JSON.parse(JSON.stringify(inv));
for (const g of data.globalValueSets) if (PRIVATE_VALUE_SETS.has(g.name)) { g.active = []; g.private = true; }
for (const o of data.objects) for (const f of o.fields) delete f.description;
data.functions = fx;
data.org = org;
data.areaOf = Object.fromEntries(areaOf);
const site = path.join(DIR, 'site');
fs.mkdirSync(site, { recursive: true });
fs.writeFileSync(path.join(site, 'data.json'), JSON.stringify(data));
fs.copyFileSync(path.join(__dirname, '..', 'template', 'index.html'), path.join(site, 'index.html'));

// Markdown: the same catalogue as text, for the repo and for Claude sessions.
const md = [];
const name = r => r.replace(/^[a-z-]+:/, '');
const refList = refs => (refs || []).map(r => `\`${name(r)}\``).join(', ');
const inline = s => String(s).replace(/\[\[([^\]]+)\]\]/g, (_, r) => `\`${name(r)}\``);
md.push(`# ${fx.title}`, '', `*Metadata as of ${inv.source.asOf}. Generated by the salesforce-org-discovery skill from \`org.json\`, \`inventory.json\` and \`functions.json\`; edit those, not this file.*`, '', inline(fx.summary), '');
if (org) orgSection(org);
if (fx.findings) { md.push('## In short', ''); for (const f of fx.findings) md.push(`- ${inline(f)}`); md.push(''); }
md.push('## Customization types', '', '| Group | Type | Count | Detail |', '|---|---|---:|---|');
for (const t of inv.types) md.push(`| ${t.group} | ${t.type} | ${t.count} | ${t.detail || ''} |`);
md.push('');
md.push('## Functions by area', '');
for (const a of fx.areas) {
  md.push(`### ${a.name}`, '', inline(a.summary), '');
  if (a.users) md.push(`**Who uses it:** ${inline(a.users)}`, '');
  if (a.entryPoints && a.entryPoints.length) { md.push('**Where users start:**', ''); for (const e of a.entryPoints) md.push(`- ${inline(e.label)}: ${inline(e.how)}${e.refs ? ` (${refList(e.refs)})` : ''}`); md.push(''); }
  for (const p of a.processes || []) {
    md.push(`#### ${p.name}`, '');
    if (p.summary) md.push(inline(p.summary), '');
    (p.steps || []).forEach((s, i) => md.push(`${i + 1}. ${inline(s)}`));
    if (p.refs) md.push('', `Components: ${refList(p.refs)}`);
    md.push('');
  }
  for (const [k, label] of [['objects', 'Objects'], ['automation', 'Automation'], ['code', 'Code'], ['ui', 'Screens, pages and actions'], ['reports', 'Reports'], ['valueSets', 'Picklists'], ['legacy', 'Inactive or earlier designs']]) {
    if (a[k] && a[k].length) md.push(`**${label}:** ${refList(a[k])}`, '');
  }
  if (a.issues && a.issues.length) md.push(`**Known issues:** ${a.issues.join(', ')}`, '');
  if (a.notes && a.notes.length) { md.push('**Things to know:**', ''); for (const n of a.notes) md.push(`- ${inline(n)}`); md.push(''); }
}
if (fx.observations) {
  md.push('## Things to know across the org', '');
  for (const o of fx.observations) md.push(`- **${o.title}** (${o.kind}). ${inline(o.detail)}${o.refs ? ` (${refList(o.refs)})` : ''}`);
  md.push('');
}
md.push('## Flows', '', '| Flow | Kind | Active | Started by | Writes | Area |', '|---|---|---|---|---|---|');
for (const f of inv.flows) {
  const writes = uniqJoin([...f.objects.create, ...f.objects.update, ...f.objects.delete]);
  md.push(`| \`${f.name}\` | ${f.kind} | ${f.active ? (f.repoIsRunningVersion === false ? `v${f.activeVersion} (repo has a newer draft)` : 'yes') : 'no'} | ${(f.launchedBy || []).join('; ') || '—'} | ${writes || '—'} | ${areaOf.get(`flow:${f.name}`) || ''} |`);
}
md.push('', '## Custom objects', '', '| Object | Label | Fields | Referenced nowhere | Sharing | Area |', '|---|---|---:|---:|---|---|');
for (const o of inv.objects.filter(o => o.origin === 'org')) md.push(`| \`${o.name}\` | ${o.label || ''} | ${o.fields.length} | ${o.fields.filter(f => f.unreferenced).length} | ${o.sharingModel || ''} | ${areaOf.get(`object:${o.name}`) || ''} |`);
if (fx.glossary) { md.push('', '## Glossary', ''); for (const g of fx.glossary) md.push(`- **${g.term}**: ${inline(g.meaning)}`); }
fs.writeFileSync(path.join(DIR, 'catalogue.md'), md.join('\n') + '\n');
console.log(`Wrote ${DIR}/catalogue.md and ${DIR}/site/ (index.html, data.json ${Math.round(fs.statSync(path.join(site, 'data.json')).size / 1024)} KB).`);

// The org profile as Markdown: edition, licences, storage, packages, sandboxes, counts.
function orgSection(o) {
  const n = x => (x === undefined || x === null ? '' : Number(x).toLocaleString('en-US'));
  const g = o.organization || {};
  const mbOf = s => (s ? `${n(s.used)} of ${n(s.max)} MB` : '');
  md.push('## The org', '', `*Discovered ${o.discoveredOn} as \`${o.target}\` (org ID ${o.identity.orgId}, API ${o.apiVersion}).*`, '', '| | |', '|---|---|');
  const rows = [
    ['Name', g.name], ['Edition', g.edition],
    ['Sandbox', g.isSandbox === undefined ? '' : g.isSandbox ? 'yes' : 'no (production)'],
    ['Instance', g.instance], ['Created', g.created], ['Locale, time zone', [g.locale, g.timeZone].filter(Boolean).join(', ')],
    ['Data storage', o.storage && mbOf(o.storage.dataMB)], ['File storage', o.storage && mbOf(o.storage.fileMB)],
    ['Features', o.features ? Object.keys(o.features).filter(k => o.features[k] === true).join(', ') || 'none of those checked' : ''],
  ];
  for (const [k, v] of rows) if (v) md.push(`| ${k} | ${v} |`);
  md.push('');
  if (o.licences) {
    md.push('**User licences:**', '', '| Licence | Used | Total |', '|---|---:|---:|');
    for (const l of o.licences) md.push(`| ${l.name} | ${n(l.used)} | ${n(l.total)} |`);
    md.push('');
  }
  if (o.packages) {
    md.push('**Installed packages:**', '', '| Package | Namespace | Version | Version ID (04t) |', '|---|---|---|---|');
    for (const p of o.packages) md.push(`| ${p.name} | ${p.namespace || '—'} | ${p.version} | \`${p.versionId}\` |`);
    md.push('');
  }
  if (o.sandboxes) md.push(`**Sandboxes:** ${o.sandboxes.length ? o.sandboxes.map(s => `${s.name} (${s.type})`).join(', ') : 'none'}`, '');
  if (o.recordCounts && o.estimate) {
    md.push(`**Records:** ${n(o.estimate.records)} business-data records in ${n(o.estimate.objects)} objects, about ${n(o.estimate.approxMB)} MB at 2 KB each${o.estimate.storageUsedMB !== undefined ? ` (Salesforce reports ${n(o.estimate.storageUsedMB)} MB of data storage used)` : ''}. System objects are left out. The largest:`, '', '| Object | Records |', '|---|---:|');
    for (const r of o.recordCounts.filter(r => r.kind !== 'system').slice(0, 15)) md.push(`| \`${r.object}\` | ${n(r.count)} |`);
    md.push('');
  }
  if (o.activeUsersByProfile) md.push(`**Active users by profile:** ${o.activeUsersByProfile.map(u => `${u.profile} ${u.users}`).join(', ')}`, '');
  if (o.notes && o.notes.length) {
    md.push('**Not available to this user:**', '');
    for (const x of o.notes) md.push(`- ${x}`);
    md.push('');
  }
}

function uniqJoin(a) { return [...new Set(a.filter(x => x && x !== '?'))].join(', '); }
