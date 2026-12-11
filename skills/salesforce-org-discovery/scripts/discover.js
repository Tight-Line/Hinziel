#!/usr/bin/env node
// Discover a Salesforce org in one command: its profile (edition, licences,
// storage, packages, sandboxes, features), its metadata, the inventory of its
// customizations and a first build of the catalogue page.
//
//   node discover.js --target-org <alias> [--dir <workdir>] [--counts]
//                    [--source <dir>] [--skip-retrieve] [--api <version>]
//
//   --target-org     the org, by alias or username (required; never a default)
//   --dir            where everything goes (default: ./discovery)
//   --counts         also record counts per object and active users per profile.
//                    Aggregates only, but still facts about the client's data:
//                    use it only when the client has agreed (see SKILL.md).
//   --source         take the metadata from this source directory instead of
//                    retrieving it (e.g. an existing force-app/main/default)
//   --skip-retrieve  reuse <dir>/force-app from an earlier run
//
// Read-only by construction: GET requests, SOQL on setup objects (Organization,
// UserLicense, PermissionSetLicense, SandboxInfo, aggregate User counts) and a
// metadata retrieve. It never reads records, never deploys and never prints or
// stores an access token.
//
// Writes  <dir>/catalogue/org.json        the org profile (this script)
//         <dir>/manifest/package.xml      the manifest it retrieved with
//         <dir>/force-app/                the metadata
//         <dir>/catalogue/inventory.json  from inventory.js
//         <dir>/catalogue/functions.json  a starter, only if there is none
//         <dir>/catalogue/site/           the page, from build.js
'use strict';
const fs = require('fs');
const path = require('path');
const { spawnSync } = require('child_process');

// ---------- arguments ----------
const argv = process.argv.slice(2);
const opt = name => { const i = argv.indexOf(name); return i >= 0 ? argv[i + 1] : undefined; };
const flag = name => argv.includes(name);
const ORG = opt('--target-org') || opt('-o');
if (!ORG) { console.error('Usage: node discover.js --target-org <alias> [--dir <workdir>] [--counts] [--source <dir>] [--skip-retrieve]'); process.exit(2); }
const DIR = path.resolve(opt('--dir') || 'discovery');
const CAT = path.join(DIR, 'catalogue');
const COUNTS = flag('--counts');
const SOURCE = opt('--source');
const SKIP_RETRIEVE = flag('--skip-retrieve');
const HERE = __dirname;
fs.mkdirSync(CAT, { recursive: true });

// ---------- running sf ----------
const WIN = process.platform === 'win32';
function sf(args, { cwd = DIR, allowFail = false } = {}) {
  // On Windows sf is a .cmd, which needs a shell: pass one command line with every
  // argument quoted. Elsewhere, no shell at all.
  const o = { cwd, encoding: 'utf8', maxBuffer: 1 << 28 };
  const r = WIN
    ? spawnSync(['sf', ...args.map(a => `"${String(a).replace(/"/g, '\\"')}"`)].join(' '), { ...o, shell: true })
    : spawnSync('sf', args, o);
  if (r.status !== 0 && !allowFail) {
    const msg = (r.stdout || '').match(/"message":\s*"([^"]+)"/);
    throw new Error(`sf ${args.slice(0, 3).join(' ')} failed: ${msg ? msg[1] : (r.stderr || '').split('\n').find(l => l && !/update available/i.test(l)) || r.status}`);
  }
  return r.stdout || '';
}
const sfJson = (args, o) => { const out = sf([...args, '--json'], o); const j = JSON.parse(out.slice(out.indexOf('{'))); return j.result; };
// REST: GET only. The path starts after /services/data/vXX.X.
let API = opt('--api');
function rest(p) {
  const out = sf(['api', 'request', 'rest', `/services/data/v${API}${p}`, '--target-org', ORG]);
  return JSON.parse(out.slice(out.search(/[[{]/)));
}
const soql = (q, tooling = false) => rest(`${tooling ? '/tooling' : ''}/query?q=${encodeURIComponent(q)}`).records || [];

// Each part of the profile is tried on its own; a refusal is recorded, not fatal
// (a metadata-only user can't list packages; SandboxInfo exists only in production).
const profile = { target: ORG, discoveredOn: today(), counts: COUNTS, notes: [] };
function part(name, fn) {
  process.stdout.write(`  ${name}… `);
  try { const v = fn(); console.log('ok'); return v; } catch (e) { console.log('not available'); profile.notes.push(`${name}: ${e.message}`); return undefined; }
}

const STANDARD_DATA = new Set(['Account', 'Contact', 'Lead', 'Opportunity', 'OpportunityLineItem', 'OpportunityContactRole', 'Case', 'CaseComment', 'Campaign', 'CampaignMember', 'Task', 'Event', 'Contract', 'Order', 'OrderItem', 'Asset', 'Product2', 'Pricebook2', 'PricebookEntry', 'Quote', 'QuoteLineItem', 'Solution', 'Idea', 'Note', 'WorkOrder', 'WorkOrderLineItem', 'ServiceAppointment', 'Entitlement', 'ServiceContract', 'Individual', 'ContactPointEmail', 'ContactPointPhone', 'ContactPointAddress', 'AccountContactRelation', 'AccountContactRole', 'Partner', 'EmailMessage']);
function isBusinessData(name) {
  if (/(__History|__Share|__Feed|__ChangeEvent|__e|__mdt|__b|__x)$/.test(name)) return false;
  return /__c$/.test(name) || STANDARD_DATA.has(name);
}
function today() { const d = new Date(); return `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, '0')}-${String(d.getDate()).padStart(2, '0')}`; }
const mb = (l, k) => (l && l[k] ? { max: l[k].Max, used: l[k].Max - l[k].Remaining } : undefined);

// ---------- 1. the org profile ----------
console.log(`Discovering ${ORG} into ${DIR}`);
const orgs = sfJson(['org', 'list', '--all']);
const all = [...(orgs.nonScratchOrgs || []), ...(orgs.scratchOrgs || []), ...(orgs.sandboxes || []), ...(orgs.devHubs || []), ...(orgs.other || [])];
const me = all.find(o => o.alias === ORG || o.username === ORG);
if (!me) { console.error(`${ORG} is not logged in. Log in first: sf org login web --alias ${ORG} --instance-url https://<their-domain>.my.salesforce.com`); process.exit(1); }
// Only what identifies the org; never the access token org list also carries.
profile.identity = { orgId: me.orgId, instanceUrl: me.instanceUrl, username: me.username, alias: me.alias };

if (!API) { const versions = JSON.parse(sf(['api', 'request', 'rest', '/services/data/', '--target-org', ORG]).replace(/^[^[]*/, '')); API = versions[versions.length - 1].version; }
profile.apiVersion = API;

profile.organization = part('edition and settings', () => {
  const [o] = soql('SELECT Name, OrganizationType, IsSandbox, InstanceName, CreatedDate, TrialExpirationDate, NamespacePrefix, LanguageLocaleKey, DefaultLocaleSidKey, TimeZoneSidKey FROM Organization');
  return { name: o.Name, edition: o.OrganizationType, isSandbox: o.IsSandbox, instance: o.InstanceName, created: (o.CreatedDate || '').slice(0, 10), trialExpires: o.TrialExpirationDate, namespace: o.NamespacePrefix, language: o.LanguageLocaleKey, locale: o.DefaultLocaleSidKey, timeZone: o.TimeZoneSidKey };
});
profile.storage = part('storage and limits', () => {
  const l = rest('/limits');
  return { dataMB: mb(l, 'DataStorageMB'), fileMB: mb(l, 'FileStorageMB'), dailyApiRequests: mb(l, 'DailyApiRequests') };
});
profile.licences = part('user licences', () => soql('SELECT Name, Status, TotalLicenses, UsedLicenses FROM UserLicense ORDER BY Name')
  .filter(r => r.TotalLicenses > 0).map(r => ({ name: r.Name, status: r.Status, total: r.TotalLicenses, used: r.UsedLicenses })));
profile.permissionSetLicences = part('permission set licences', () => soql('SELECT MasterLabel, Status, TotalLicenses, UsedLicenses FROM PermissionSetLicense ORDER BY MasterLabel')
  .filter(r => r.TotalLicenses > 0).map(r => ({ name: r.MasterLabel, status: r.Status, total: r.TotalLicenses, used: r.UsedLicenses })));
profile.packages = part('installed packages', () => sfJson(['package', 'installed', 'list', '--target-org', ORG]).map(p => ({
  name: p.SubscriberPackageName, namespace: p.SubscriberPackageNamespace || null, version: p.SubscriberPackageVersionNumber,
  versionName: p.SubscriberPackageVersionName, versionId: p.SubscriberPackageVersionId, packageId: p.SubscriberPackageId,
})));
profile.sandboxes = part('sandboxes', () => soql('SELECT SandboxName, LicenseType, Description FROM SandboxInfo ORDER BY SandboxName', true)
  .map(s => ({ name: s.SandboxName, type: s.LicenseType, description: s.Description })));
profile.features = part('features', () => {
  const objects = new Set(rest('/sobjects').sobjects.map(s => s.name));
  const account = rest('/sobjects/Account/describe');
  return {
    personAccounts: account.fields.some(f => f.name === 'IsPersonAccount'),
    multiCurrency: objects.has('CurrencyType') && objects.has('DatedConversionRate'),
    experienceCloud: objects.has('Network'),
    knowledge: [...objects].some(n => /__kav$/.test(n)),
    territories: objects.has('Territory2'),
    customObjects: [...objects].filter(n => /__c$/.test(n)).length,
  };
});
if (COUNTS) {
  // Counts cover system objects too (permissions, audit trail, file bodies, history,
  // usage metrics), which hold many records but don't count toward data storage.
  // Business data is custom objects plus the standard CRM objects.
  profile.recordCounts = part('record counts', () => rest('/limits/recordCount').sObjects
    .filter(s => s.count > 0).sort((a, b) => b.count - a.count)
    .map(s => ({ object: s.name, count: s.count, kind: isBusinessData(s.name) ? 'data' : 'system' })));
  profile.activeUsersByProfile = part('active users per profile', () => soql("SELECT Profile.Name p, COUNT(Id) n FROM User WHERE IsActive = true AND UserType = 'Standard' GROUP BY Profile.Name ORDER BY COUNT(Id) DESC")
    .map(r => ({ profile: r.p, users: r.n })));
  if (profile.recordCounts) {
    const data = profile.recordCounts.filter(r => r.kind === 'data');
    const records = data.reduce((s, r) => s + r.count, 0);
    profile.estimate = {
      records, objects: data.length, approxMB: Math.round(records * 2 / 1024),
      storageUsedMB: profile.storage && profile.storage.dataMB ? profile.storage.dataMB.used : undefined,
      note: 'Business-data records at 2 KB each, Salesforce\'s usual rate; the data storage Salesforce reports is the authoritative size. Scratch orgs and Developer sandboxes hold 200 MB, Developer Pro sandboxes 1 GB.',
    };
  }
}
fs.writeFileSync(path.join(CAT, 'org.json'), JSON.stringify(profile, null, 1) + '\n');
console.log(`Wrote ${path.join(CAT, 'org.json')}`);

// ---------- 2. the metadata ----------
let src = SOURCE ? path.resolve(SOURCE) : path.join(DIR, 'force-app', 'main', 'default');
if (!SOURCE && !SKIP_RETRIEVE) {
  const proj = path.join(DIR, 'sfdx-project.json');
  if (!fs.existsSync(proj)) fs.writeFileSync(proj, JSON.stringify({ packageDirectories: [{ path: 'force-app', default: true }], name: 'discovery', namespace: '', sourceApiVersion: API }, null, 2) + '\n');
  console.log('Generating the manifest (every metadata type the org has)…');
  sf(['project', 'generate', 'manifest', '--from-org', ORG, '--output-dir', 'manifest', '--name', 'package']);
  console.log('Retrieving the metadata (minutes for a large org)…');
  // Warnings for names a retrieve can't fetch (standard list views, some
  // package components) are normal; a failure of the whole retrieve is not.
  sf(['project', 'retrieve', 'start', '--manifest', 'manifest/package.xml', '--target-org', ORG, '--wait', '60', '--ignore-conflicts'], { allowFail: true });
  if (!fs.existsSync(src)) { console.error('The retrieve produced no force-app/main/default. Check the user can retrieve metadata (Modify Metadata or Modify All Data).'); process.exit(1); }
}

// ---------- 3. inventory and a first build ----------
const node = process.execPath;
const env = { ...process.env, SF_API_VERSION: API };
if (!SOURCE && !SKIP_RETRIEVE) env.SF_AS_OF = profile.discoveredOn; // a fresh retrieve is as of today
const run = (script, args) => { const r = spawnSync(node, [path.join(HERE, script), ...args], { cwd: DIR, stdio: 'inherit', env }); if (r.status !== 0) throw new Error(`${script} failed`); };
run('inventory.js', [src, path.join(CAT, 'inventory.json')]);
const fx = path.join(CAT, 'functions.json');
if (!fs.existsSync(fx)) {
  const name = (profile.organization && profile.organization.name) || ORG;
  fs.writeFileSync(fx, JSON.stringify({
    title: `What ${name}'s Salesforce org does, and what it's built from`,
    asOf: today(),
    summary: 'Not studied yet: this page shows the org profile and the inventory only. Areas, processes and observations come from studying the org (SKILL.md, step 4).',
    findings: [], privateValueSets: [], keyObjects: ['Account', 'Contact'], areas: [], observations: [], glossary: [],
  }, null, 1) + '\n');
}
run('build.js', ['--dir', CAT]);
console.log(`\nDone. Next: study the org and write ${fx} (SKILL.md, steps 3–4), then build with --strict and publish ${path.join(CAT, 'site')}.`);
