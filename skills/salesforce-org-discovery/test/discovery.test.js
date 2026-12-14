// Runs the offline scripts (inventory, build, flow outline) against the fixture
// in test/fixture. No org, no network.
//
//   node --test skills/salesforce-org-discovery/test/*.test.js
'use strict';
const test = require('node:test');
const assert = require('node:assert');
const fs = require('fs');
const os = require('os');
const path = require('path');
const { spawnSync } = require('child_process');

const SCRIPTS = path.join(__dirname, '..', 'scripts');
const SRC = path.join(__dirname, 'fixture', 'force-app', 'main', 'default');
const run = (script, args, opts = {}) => spawnSync(process.execPath, [path.join(SCRIPTS, script), ...args], { encoding: 'utf8', env: { ...process.env, SF_AS_OF: '2026-01-01' }, ...opts });

const work = fs.mkdtempSync(path.join(os.tmpdir(), 'sf-discovery-'));
const CAT = path.join(work, 'catalogue');
test.after(() => fs.rmSync(work, { recursive: true, force: true }));

let inv;
test('inventory reads the fixture', () => {
  const r = run('inventory.js', [SRC, path.join(CAT, 'inventory.json')], { cwd: work });
  assert.strictEqual(r.status, 0, r.stderr);
  inv = JSON.parse(fs.readFileSync(path.join(CAT, 'inventory.json'), 'utf8'));
  assert.strictEqual(inv.source.asOf, '2026-01-01');
  assert.deepStrictEqual(inv.objects.filter(o => o.origin === 'org').map(o => o.name), ['Subscription__c']);
  const flow = inv.flows.find(f => f.name === 'Subscription_Kickoff_Task');
  assert.ok(flow, 'flow inventoried');
  assert.ok(flow.objects.create.includes('Task'), 'flow creates a Task');
  assert.ok(inv.apex.some(a => a.name === 'SubscriptionService'));
  assert.ok(inv.lwc.some(l => l.name === 'subscriptionAge'));
});

test('origins: Salesforce, the org and known packages', () => {
  const origin = (list, name) => (inv[list].find(x => x.name === name) || {}).origin;
  assert.strictEqual(origin('flexipages', 'Subscription_Record_Page'), 'org');
  assert.strictEqual(origin('flexipages', 'NPSP_Template_Page'), 'npsp');
  assert.strictEqual(origin('permissionSets', 'Subscription_Admin'), 'org');
  assert.strictEqual(origin('permissionSets', 'Edit_Donations'), 'npsp');
  assert.strictEqual(origin('layouts', 'Account-Account Layout'), 'salesforce');
  assert.strictEqual(origin('layouts', 'Subscription__c-Subscription Layout'), 'org');
  assert.strictEqual(origin('apps', 'Subscriptions'), 'org');
});

test('a known package\'s rollups and summary rows name the package', () => {
  assert.strictEqual(inv.packageRollups.length, 1);
  const [r] = inv.packageRollups;
  assert.strictEqual(r.package, 'npsp');
  assert.deepStrictEqual(r.items.map(i => [i.name, i.target, i.active, i.orgAdded]), [['Total_Gifts', 'Account.Total_Gifts__c', true, true]]);
  const row = type => inv.types.find(t => t.type === type);
  assert.strictEqual(row('Lightning pages').detail, 'plus 1 from NPSP');
  assert.strictEqual(row('Permission sets').detail, 'plus 1 from NPSP');
  assert.strictEqual(row('NPSP customizable rollups').count, 1);
});

const writeFunctions = fx => fs.writeFileSync(path.join(CAT, 'functions.json'), JSON.stringify(fx));
const base = { title: 'Fixture', asOf: '2026-01-01', summary: 'A fixture.', observations: [], glossary: [] };

test('build --strict passes when every org-built component has an area', () => {
  writeFunctions({ ...base, areas: [] });
  const r1 = run('build.js', ['--dir', CAT, '--strict']);
  assert.notStrictEqual(r1.status, 0, 'uncovered components fail --strict');
  const uncovered = /Not covered: (.*)/.exec(r1.stdout)[1].split(', ');
  writeFunctions({ ...base, areas: [{ id: 'subs', name: 'Subscriptions', summary: 'Selling subscriptions; see [[rollups:npsp]].', automation: uncovered }] });
  const r2 = run('build.js', ['--dir', CAT, '--strict']);
  assert.strictEqual(r2.status, 0, r2.stdout + r2.stderr);
  assert.ok(fs.existsSync(path.join(CAT, 'site', 'index.html')));
  const data = JSON.parse(fs.readFileSync(path.join(CAT, 'site', 'data.json'), 'utf8'));
  assert.strictEqual(data.areaOf['flow:Subscription_Kickoff_Task'], 'subs');
  assert.match(fs.readFileSync(path.join(CAT, 'catalogue.md'), 'utf8'), /### Subscriptions/);
});

test('build fails on a reference to a component that does not exist', () => {
  writeFunctions({ ...base, areas: [{ id: 'x', name: 'X', summary: 'Uses [[flow:No_Such_Flow]].' }] });
  const r = run('build.js', ['--dir', CAT]);
  assert.notStrictEqual(r.status, 0);
  assert.match(r.stdout, /flow:No_Such_Flow/);
});

test('flow outline prints the flow', () => {
  const r = run('flow-outline.js', ['Subscription_Kickoff_Task'], { env: { ...process.env, SF_SOURCE: SRC } });
  assert.strictEqual(r.status, 0, r.stderr);
  assert.match(r.stdout, /Task/);
});
