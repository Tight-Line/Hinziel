#!/usr/bin/env node
// Print a flow as an outline in execution order, so it can be read without Flow Builder.
//
//   node flow-outline.js <FlowApiName | path/to/X.flow-meta.xml> [--brief] [--resources]
//
//   --brief      only screens, decisions (rule names), record operations, subflows, actions
//   --resources  also list formulas, constants, text templates and record variables
//
// Reads force-app/main/default/flows (from the current directory) unless SF_SOURCE
// points elsewhere.
'use strict';
const fs = require('fs');
const path = require('path');
const { readXml, kids, kid, txt, all } = require('./lib/xml');

const args = process.argv.slice(2);
const brief = args.includes('--brief');
const showResources = args.includes('--resources');
const target = args.find(a => !a.startsWith('--'));
if (!target) { console.error('Usage: node flow-outline.js <FlowApiName|file> [--brief] [--resources]'); process.exit(1); }
const SRC = process.env.SF_SOURCE || 'force-app/main/default';
const file = fs.existsSync(target) ? target : path.join(SRC, 'flows', `${target}.flow-meta.xml`);
if (!fs.existsSync(file)) { console.error(`No flow at ${file}`); process.exit(1); }
const x = readXml(file);

const TYPES = ['actionCalls', 'apexPluginCalls', 'assignments', 'collectionProcessors', 'customErrors', 'decisions', 'loops', 'recordCreates', 'recordDeletes', 'recordLookups', 'recordRollbacks', 'recordUpdates', 'screens', 'steps', 'subflows', 'transforms', 'waits', 'orchestratedStages'];
const el = new Map();
for (const t of TYPES) for (const n of kids(x, t)) el.set(txt(n, 'name'), { type: t, node: n });

const clip = (s, n = 140) => (s && s.length > n ? s.slice(0, n - 1) + '…' : s);
const plain = s => (s || '').replace(/<[^>]+>/g, ' ').replace(/&nbsp;/g, ' ').replace(/\s+/g, ' ').trim();
// <value><stringValue>x</stringValue></value> -> "x"; references stay bare
function val(n) {
  if (!n) return '';
  const c = n.children[0];
  if (!c) return plain(n.text);
  const t = c.text.trim();
  switch (c.name) {
    case 'stringValue': return JSON.stringify(t);
    case 'elementReference': return `{${t}}`;
    case 'booleanValue': case 'numberValue': return t;
    case 'dateValue': case 'dateTimeValue': return t;
    case 'formulaExpression': return `=${clip(t, 80)}`;
    default: return t || plain(c.text);
  }
}
const cond = c => `${txt(c, 'leftValueReference')} ${txt(c, 'operator')} ${val(kid(c, 'rightValue'))}`.trim();
const filters = n => kids(n, 'filters').map(f => `${txt(f, 'field')} ${txt(f, 'operator')} ${val(kid(f, 'value'))}`);
// "a and b", or numbered conditions plus the custom logic ("1 AND (2 OR 3)")
const where = (list, logic) => {
  if (!list.length) return '';
  if (!logic || /^(and|or)$/i.test(logic)) return ' where ' + list.join(` ${logic || 'and'} `);
  return ` where [${logic}] ` + list.map((c, i) => `(${i + 1}) ${c}`).join(' ');
};
const sets = n => kids(n, 'inputAssignments').map(a => `${txt(a, 'field')}=${val(kid(a, 'value'))}`);
const label = n => (txt(n, 'label') ? `"${txt(n, 'label')}"` : '');

function screenFields(n, depth = 0, out = []) {
  for (const f of kids(n, 'fields')) {
    const type = txt(f, 'fieldType');
    const name = txt(f, 'name');
    const ext = txt(f, 'extensionName');
    const text = plain(txt(f, 'fieldText'));
    const vis = kid(f, 'visibilityRule');
    const shown = vis && !brief ? ` [shown if ${kids(vis, 'conditions').map(cond).join(` ${txt(vis, 'conditionLogic') || 'and'} `)}]` : '';
    if (type === 'RegionContainer' || type === 'Region') { screenFields(f, depth, out); continue; }
    if (type === 'DisplayText') { if (!brief) out.push(`${'  '.repeat(depth)}text: ${clip(text, 110)}${shown}`); continue; }
    const what = ext ? `component ${ext}` : type === 'ObjectProvided' ? `field ${txt(f, 'objectFieldReference')}` : (type || 'field');
    const choices = kids(f, 'choiceReferences').map(c => c.text.trim());
    out.push(`${'  '.repeat(depth)}${what}: ${clip(text || name, 70)}${txt(f, 'isRequired') === 'true' ? ' (required)' : ''}${choices.length && !brief ? ` {${clip(choices.join(', '), 90)}}` : ''}${shown}`);
    if (kids(f, 'fields').length) screenFields(f, depth + 1, out);
  }
  return out;
}

function describe(name, e) {
  const n = e.node;
  switch (e.type) {
    case 'recordLookups': return [`GET ${txt(n, 'object')} ${label(n)}${where(filters(n), txt(n, 'filterLogic'))}${txt(n, 'getFirstRecordOnly') === 'true' ? ' (first)' : ' (all)'}`];
    case 'recordCreates': return [`CREATE ${txt(n, 'object') || `{${txt(n, 'inputReference')}}`} ${label(n)}${!brief && sets(n).length ? ': ' + clip(sets(n).join(', '), 600) : ''}`];
    case 'recordUpdates': return [`UPDATE ${txt(n, 'object') || `{${txt(n, 'inputReference')}}`} ${label(n)}${where(filters(n), txt(n, 'filterLogic'))}${!brief && sets(n).length ? ': ' + clip(sets(n).join(', '), 600) : ''}`];
    case 'recordDeletes': return [`DELETE ${txt(n, 'object') || `{${txt(n, 'inputReference')}}`} ${label(n)}${where(filters(n), txt(n, 'filterLogic'))}`];
    case 'assignments': return brief ? [] : [`SET ${label(n)}: ${clip(kids(n, 'assignmentItems').map(a => `${txt(a, 'assignToReference')} ${({ Assign: '=', Add: '+=', Subtract: '-=', AddItem: '+=', RemoveAll: 'remove all', RemoveFirst: 'remove first' })[txt(a, 'operator')] || txt(a, 'operator')} ${val(kid(a, 'value'))}`).join('; '), 500)}`];
    case 'screens': return [`SCREEN ${label(n)}`, ...screenFields(n).map(s => '    ' + s)];
    case 'subflows': return [`SUBFLOW ${txt(n, 'flowName')} ${label(n)}${!brief ? ' (' + kids(n, 'inputAssignments').map(a => `${txt(a, 'name')}=${val(kid(a, 'value'))}`).join(', ') + ')' : ''}`];
    case 'actionCalls': return [`ACTION ${txt(n, 'actionType')}:${txt(n, 'actionName')} ${label(n)}`];
    case 'apexPluginCalls': return [`APEX PLUGIN ${txt(n, 'apexClass')} ${label(n)}`];
    case 'customErrors': return [`ERROR ${label(n)}: ${clip(all(n, 'errorMessage').map(m => m.text.trim()).join(' / '), 200)}`];
    case 'collectionProcessors': return [`${txt(n, 'collectionProcessorType')} {${txt(n, 'collectionReference')}} ${label(n)}`];
    case 'transforms': return [`TRANSFORM ${label(n)}`];
    case 'recordRollbacks': return ['ROLLBACK'];
    default: return [`${e.type} ${label(n)}`];
  }
}

const seen = new Set();
const out = [];
function walk(name, depth) {
  while (name) {
    const pad = '  '.repeat(depth);
    if (seen.has(name)) { out.push(`${pad}→ ${name} (above)`); return; }
    const e = el.get(name);
    if (!e) { out.push(`${pad}→ ${name}`); return; }
    seen.add(name);
    const n = e.node;
    if (e.type === 'decisions') {
      out.push(`${pad}DECIDE ${label(n)} [${name}]`);
      for (const r of kids(n, 'rules')) {
        out.push(`${pad}  if ${label(r)}${brief ? '' : ':' + clip(where(kids(r, 'conditions').map(cond), txt(r, 'conditionLogic')).replace(/^ where/, ''), 400)}`);
        walk(txt(kid(r, 'connector'), 'targetReference'), depth + 2);
      }
      out.push(`${pad}  else ${txt(n, 'defaultConnectorLabel') ? `"${txt(n, 'defaultConnectorLabel')}"` : ''}`);
      walk(txt(kid(n, 'defaultConnector'), 'targetReference'), depth + 2);
      return;
    }
    if (e.type === 'loops') {
      out.push(`${pad}FOR EACH in {${txt(n, 'collectionReference')}} ${label(n)} [${name}]`);
      walk(txt(kid(n, 'nextValueConnector'), 'targetReference'), depth + 1);
      name = txt(kid(n, 'noMoreValuesConnector'), 'targetReference');
      if (name) out.push(`${pad}after loop:`);
      continue;
    }
    if (e.type === 'waits') {
      out.push(`${pad}WAIT ${label(n)}`);
      for (const w of kids(n, 'waitEvents')) { out.push(`${pad}  on ${label(w)}`); walk(txt(kid(w, 'connector'), 'targetReference'), depth + 2); }
      name = txt(kid(n, 'defaultConnector'), 'targetReference');
      continue;
    }
    const lines = describe(name, e);
    lines.forEach((l, i) => out.push(`${pad}${i === 0 ? l : l}`));
    const fault = txt(kid(n, 'faultConnector'), 'targetReference');
    if (fault) { out.push(`${pad}  on error:`); walk(fault, depth + 2); }
    name = txt(kid(n, 'connector'), 'targetReference');
  }
}

// Header
const start = kid(x, 'start');
const head = [`${txt(x, 'label')} [${path.basename(file).replace('.flow-meta.xml', '')}]`, `${txt(x, 'processType')}, ${txt(x, 'status')}, API ${txt(x, 'apiVersion')}${txt(x, 'runInMode') ? ', ' + txt(x, 'runInMode') : ''}`];
if (txt(start, 'object')) {
  head.push(`Trigger: ${txt(start, 'triggerType') || ''} ${txt(start, 'recordTriggerType') || ''} on ${txt(start, 'object')}${where(filters(start), txt(start, 'filterLogic'))}${txt(start, 'filterFormula') ? ' where ' + clip(txt(start, 'filterFormula'), 300) : ''}`.replace(/\s+/g, ' '));
}
if (kid(start, 'schedule')) head.push(`Schedule: ${txt(kid(start, 'schedule'), 'frequency')} from ${txt(kid(start, 'schedule'), 'startDate')}`);
const description = txt(x, 'description');
if (description && !brief) head.push(`Description: ${clip(plain(description), 300)}`);
console.log(head.join('\n') + '\n');

walk(txt(kid(start, 'connector'), 'targetReference') || txt(x, 'startElementReference'), 0);
for (const sp of kids(start, 'scheduledPaths')) {
  out.push(`SCHEDULED PATH ${label(sp)} (${txt(sp, 'offsetNumber') || ''} ${txt(sp, 'offsetUnit') || ''} ${txt(sp, 'timeSource') || ''})`.replace(/\s+\)/, ')'));
  walk(txt(kid(sp, 'connector'), 'targetReference'), 1);
}
console.log(out.join('\n'));
const orphans = [...el.keys()].filter(k => !seen.has(k));
if (orphans.length) console.log(`\nNot reachable from the start (${orphans.length}): ${clip(orphans.join(', '), 600)}`);

if (showResources) {
  console.log('\nResources');
  for (const f of kids(x, 'formulas')) console.log(`  formula ${txt(f, 'name')} (${txt(f, 'dataType')}) = ${clip(plain(txt(f, 'expression')), 220)}`);
  for (const c of kids(x, 'constants')) console.log(`  constant ${txt(c, 'name')} = ${val(kid(c, 'value'))}`);
  for (const t of kids(x, 'textTemplates')) console.log(`  text ${txt(t, 'name')} = ${clip(plain(txt(t, 'text')), 160)}`);
  for (const v of kids(x, 'variables')) if (txt(v, 'objectType') || txt(v, 'isInput') === 'true' || txt(v, 'isOutput') === 'true') console.log(`  variable ${txt(v, 'name')}: ${txt(v, 'objectType') || txt(v, 'dataType')}${txt(v, 'isCollection') === 'true' ? '[]' : ''}${txt(v, 'isInput') === 'true' ? ' in' : ''}${txt(v, 'isOutput') === 'true' ? ' out' : ''}`);
  for (const c of kids(x, 'dynamicChoiceSets')) console.log(`  choices ${txt(c, 'name')}: ${txt(c, 'picklistObject') ? `picklist ${txt(c, 'picklistObject')}.${txt(c, 'picklistField')}` : `records of ${txt(c, 'object')}`}`);
}
