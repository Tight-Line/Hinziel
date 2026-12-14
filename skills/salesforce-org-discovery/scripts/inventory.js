#!/usr/bin/env node
// Inventory of a retrieved Salesforce org: every customization, and what uses what.
// Reads metadata source only (no org connection, no records).
//
//   node inventory.js [sourceDir] [outFile]
//   defaults: force-app/main/default  catalogue/inventory.json
//
// Output is sorted and has no timestamps except source.asOf, so git diffs show
// real changes in the org.
'use strict';
const fs = require('fs');
const path = require('path');
const { execSync } = require('child_process');

const SRC = process.argv[2] || 'force-app/main/default';
const OUT = process.argv[3] || 'catalogue/inventory.json';

const { read, readXml, kids, kid, txt, bool, fval, all } = require('./lib/xml');
const { KNOWN_PACKAGES, packageOf, packageName } = require('./lib/packages');

// ---------- file helpers ----------
const P = (...p) => path.join(SRC, ...p);
const exists = p => fs.existsSync(p);
const list = (dir, suffix) => (exists(dir) ? fs.readdirSync(dir).filter(f => !suffix || f.endsWith(suffix)).sort() : []);
const walk = (dir, out = []) => {
  if (!exists(dir)) return out;
  for (const f of fs.readdirSync(dir).sort()) {
    const p = path.join(dir, f);
    if (fs.statSync(p).isDirectory()) walk(p, out); else out.push(p);
  }
  return out;
};
const strip = (s, suffix) => (s.endsWith(suffix) ? s.slice(0, -suffix.length) : s);
const clip = (s, n = 400) => (s && s.length > n ? s.slice(0, n - 1) + '…' : s);
const byName = (a, b) => String(a.name).localeCompare(String(b.name));
const uniq = a => [...new Set(a.filter(x => x !== undefined && x !== null && x !== ''))].sort();

// Namespaces: managed packages put their prefix before the first double underscore.
const nsOf = api => { const m = /^([A-Za-z][A-Za-z0-9]*)__[A-Za-z0-9_]+__(c|e|mdt|b|x|r)$/.exec(api || ''); return m ? m[1] : null; };
const isCustomSuffix = api => /__(c|e|mdt|b|x)$/.test(api || '');
const kindOf = api => (nsOf(api) ? 'managed' : isCustomSuffix(api) ? 'custom' : 'standard');
// Namespaces of Salesforce-internal components, never built by the org.
const INTERNAL_NS = /^(force|sfdcInternalInt|sf_chttr_apps|sf_com_apps|OIQ)__/;

// Where a component came from: 'org' (built for this org), 'salesforce' (shipped with
// every org), 'managed' (namespaced), or a known package's id (its unmanaged templates
// and setup, lib/packages.js). Heuristics; extend the lists when a new org, release or
// package adds names (see SKILL.md, "Origins").
const SF_PAGES = /^(desktopDefault|(AdvertisingInventoryCalendar|CommandCenterApp|ContactCenter|CrisisCenter|DataGovernanceConsole|ExpressionSetConsole|FlowsApp|IndustriesEcm|Integration|LightningSalesConsole|LightningSales|LightningService|MediaAdSalesManagement|SalesCloudMobile)_UtilityBar)$/;
const SF_ACTIONS = /^(LogACall|NewCase|NewContact|NewEvent|NewGroup|NewLead|NewNote|NewOpportunity|NewTask|SendEmail|Case\.(CloseCaseLightning|LogACall|NewChildCase|SendEmail)|Task\.(Defer|EditDescription|UpdatePriority|UpdateStatus)(_\d+)?|CollaborationGroup\.\w+|FeedItem\.\w+)$/;
const originOfPage = n => (SF_PAGES.test(n) ? 'salesforce' : packageOf('pages', n) || (/^[A-Za-z0-9]+__/.test(n) ? 'managed' : 'org'));
const originOfAction = n => {
  const last = n.split('.').pop();
  if (SF_ACTIONS.test(n)) return 'salesforce';
  return packageOf('actions', n) || (/^[A-Za-z0-9]+__\w+/.test(last) ? 'managed' : 'org');
};
const originOfApp = n => (n.startsWith('standard__') ? 'salesforce' : packageOf('apps', n) || (/^[A-Za-z0-9]+__/.test(n) ? 'managed' : 'org'));
const isPackageId = o => KNOWN_PACKAGES.some(k => k.id === o);
// "plus 3 from NPSP": components a known package installed, by package; undefined when none.
const fromPackages = (items, what = 'from') => {
  const n = {};
  for (const i of items) if (isPackageId(i.origin)) n[i.origin] = (n[i.origin] || 0) + 1;
  const parts = Object.entries(n).map(([id, c]) => `${c} ${what} ${packageName(id)}`);
  return parts.length ? `plus ${parts.join(', ')}` : undefined;
};
const joinDetail = (...parts) => parts.filter(Boolean).join('; ') || undefined;
// Layouts: on a custom object they're the org's own. On a standard object, Salesforce ships
// one default layout, named after the object ("Case Layout"); any other layout was added.
const spaced = s => s.replace(/([a-z0-9])([A-Z])/g, '$1 $2');
function originOfLayout(name, objectOrigin, siblings) {
  const obj = name.slice(0, name.indexOf('-'));
  const label = name.slice(name.indexOf('-') + 1);
  if (objectOrigin === 'org') return 'org';
  if (objectOrigin === 'package') return 'package';
  const pkg = packageOf('layouts', name);
  if (pkg) return pkg;
  if (siblings.length === 1) return 'salesforce';
  if (label === `${spaced(obj)} Layout` || label === `${spaced(obj)} Page Layout`) return 'salesforce';
  const layoutNamed = siblings.filter(s => / Layout$/.test(s) && !packageOf('layouts', `${obj}-${s}`));
  return layoutNamed.length === 1 && layoutNamed[0] === label ? 'salesforce' : 'org';
}

// ---------- objects ----------
function readObject(dir, api) {
  const base = path.join(dir, api);
  const metaFile = path.join(base, api + '.object-meta.xml');
  const o = metaFile && exists(metaFile) ? readXml(metaFile) : null;
  const fields = list(path.join(base, 'fields'), '.field-meta.xml').map(f => {
    const x = readXml(path.join(base, 'fields', f));
    const name = strip(f, '.field-meta.xml');
    const vs = kid(x, 'valueSet');
    const def = kid(vs, 'valueSetDefinition');
    const field = {
      name, label: txt(x, 'label'), type: txt(x, 'type'), kind: kindOf(name),
      formula: txt(x, 'formula') ? clip(txt(x, 'formula'), 600) : undefined,
      referenceTo: kids(x, 'referenceTo').map(r => r.text.trim()).join(',') || undefined,
      relationshipName: txt(x, 'relationshipName'),
      required: bool(x, 'required') || undefined,
      unique: bool(x, 'unique') || undefined,
      externalId: bool(x, 'externalId') || undefined,
      length: txt(x, 'length') ? Number(txt(x, 'length')) : undefined,
      globalValueSet: txt(vs, 'valueSetName'),
      controllingField: txt(vs, 'controllingField'),
      values: def ? kids(def, 'value').length : undefined,
      summary: txt(x, 'summaryOperation') ? `${txt(x, 'summaryOperation')} ${txt(x, 'summarizedField') || ''} via ${txt(x, 'summaryForeignKey') || ''}`.trim() : undefined,
      deleteConstraint: txt(x, 'deleteConstraint'),
      help: clip(txt(x, 'inlineHelpText'), 300),
      description: clip(txt(x, 'description'), 300),
      trackHistory: bool(x, 'trackHistory') || undefined,
    };
    if (field.type === 'MasterDetail') field.masterDetail = true;
    return field;
  });
  const sub = (folder, suffix, fn) => list(path.join(base, folder), suffix).map(f => fn(readXml(path.join(base, folder, f)), strip(f, suffix)));
  const recordTypes = sub('recordTypes', '.recordType-meta.xml', (x, n) => ({ name: n, label: txt(x, 'label'), active: bool(x, 'active'), businessProcess: txt(x, 'businessProcess'), description: clip(txt(x, 'description'), 300) }));
  const validationRules = sub('validationRules', '.validationRule-meta.xml', (x, n) => ({ name: n, active: bool(x, 'active'), message: clip(txt(x, 'errorMessage'), 300), formula: clip(txt(x, 'errorConditionFormula'), 600), field: txt(x, 'errorDisplayField'), description: clip(txt(x, 'description'), 300) }));
  const listViews = list(path.join(base, 'listViews'), '.listView-meta.xml').map(f => strip(f, '.listView-meta.xml'));
  // Buttons and links: a namespace prefix (npsp__Manage_Household) means a managed package added it.
  const webLinks = sub('webLinks', '.webLink-meta.xml', (x, n) => ({ name: n, label: txt(x, 'masterLabel'), linkType: txt(x, 'linkType'), displayType: txt(x, 'displayType'), openType: txt(x, 'openType'), url: clip(txt(x, 'url'), 300), kind: /^[A-Za-z0-9]+__/.test(n) ? 'managed' : 'custom' }));
  const fieldSets = list(path.join(base, 'fieldSets'), '.fieldSet-meta.xml').map(f => strip(f, '.fieldSet-meta.xml'));
  const compactLayouts = list(path.join(base, 'compactLayouts'), '.compactLayout-meta.xml').map(f => strip(f, '.compactLayout-meta.xml'));
  const businessProcesses = list(path.join(base, 'businessProcesses'), '.businessProcess-meta.xml').map(f => strip(f, '.businessProcess-meta.xml'));
  const nameField = kid(o, 'nameField');
  const overrides = kids(o, 'actionOverrides').filter(a => txt(a, 'type') && txt(a, 'type') !== 'Default').map(a => ({ action: txt(a, 'actionName'), type: txt(a, 'type'), content: txt(a, 'content'), formFactor: txt(a, 'formFactor') }));
  return {
    name: api, kind: kindOf(api), label: txt(o, 'label'), pluralLabel: txt(o, 'pluralLabel'),
    objectType: api.endsWith('__e') ? 'platformEvent' : api.endsWith('__mdt') ? 'customMetadataType' : txt(o, 'customSettingsType') ? 'customSetting' : 'object',
    description: clip(txt(o, 'description'), 400),
    sharingModel: txt(o, 'sharingModel'), externalSharingModel: txt(o, 'externalSharingModel'),
    nameField: nameField ? { label: txt(nameField, 'label'), type: txt(nameField, 'type'), format: txt(nameField, 'displayFormat') } : undefined,
    history: bool(o, 'enableHistory') || undefined, activities: bool(o, 'enableActivities') || undefined,
    reports: bool(o, 'enableReports') || undefined, deploymentStatus: txt(o, 'deploymentStatus'),
    overrides: overrides.length ? overrides : undefined,
    fields, recordTypes, validationRules, listViews, webLinks, fieldSets, compactLayouts, businessProcesses,
  };
}

// ---------- flows ----------
// A retrieve brings down each flow's LATEST version, which may be a newer draft than the
// version that runs. FlowDefinition says which version is active.
function readFlowDefinitions(dir) {
  const defs = new Map();
  for (const f of list(dir, '.flowDefinition-meta.xml')) {
    const v = txt(readXml(path.join(dir, f)), 'activeVersionNumber');
    defs.set(strip(f, '.flowDefinition-meta.xml'), v ? Number(v) : 0);
  }
  return defs;
}
function readFlow(file, name, defs) {
  const x = readXml(file);
  const start = kid(x, 'start');
  const vars = new Map();
  for (const v of kids(x, 'variables')) vars.set(txt(v, 'name'), txt(v, 'objectType'));
  const lookups = new Map(kids(x, 'recordLookups').map(r => [txt(r, 'name'), txt(r, 'object')]));
  const loops = new Map(kids(x, 'loops').map(l => [txt(l, 'name'), txt(l, 'collectionReference')]));
  const startObject = txt(start, 'object');
  const resolve = (ref, depth = 0) => {
    if (!ref || depth > 5) return undefined;
    if (ref === '$Record' || ref === '$Record__Prior') return startObject;
    if (vars.get(ref)) return vars.get(ref);
    if (lookups.get(ref)) return lookups.get(ref);
    if (loops.has(ref)) return resolve(loops.get(ref), depth + 1);
    return undefined;
  };
  const ops = { read: [], create: [], update: [], delete: [] };
  const opMap = { recordLookups: 'read', recordCreates: 'create', recordUpdates: 'update', recordDeletes: 'delete' };
  for (const [tag, op] of Object.entries(opMap)) {
    for (const r of kids(x, tag)) {
      const obj = txt(r, 'object') || resolve(txt(r, 'inputReference')) || '?';
      ops[op].push(obj);
    }
  }
  const screens = kids(x, 'screens');
  const screenComponents = uniq(all(x, 'extensionName').map(e => e.text.trim()));
  const actionCalls = kids(x, 'actionCalls').map(a => ({ type: txt(a, 'actionType'), name: txt(a, 'actionName') }));
  const filters = kids(start, 'filters').map(f => `${txt(f, 'field')} ${txt(f, 'operator')} ${fval(kid(f, 'value')) ?? ''}`.trim());
  const schedule = kid(start, 'schedule');
  const count = tag => kids(x, tag).length;
  const elements = {};
  for (const tag of ['screens', 'decisions', 'assignments', 'loops', 'recordLookups', 'recordCreates', 'recordUpdates', 'recordDeletes', 'subflows', 'actionCalls', 'apexPluginCalls', 'waits', 'collectionProcessors', 'customErrors', 'transforms', 'orchestratedStages']) {
    const n = count(tag); if (n) elements[tag] = n;
  }
  const trig = start && (txt(start, 'triggerType') || (startObject ? 'Record' : schedule ? 'Scheduled' : undefined));
  const status = txt(x, 'status');
  const activeVersion = defs.has(name) ? defs.get(name) : undefined;
  const active = activeVersion !== undefined ? activeVersion > 0 : status === 'Active';
  return {
    name, label: txt(x, 'label'), processType: txt(x, 'processType'), status,
    active, activeVersion: activeVersion || undefined,
    // false: the repo holds a newer, unactivated version than the one that runs
    repoIsRunningVersion: active ? status === 'Active' : undefined,
    apiVersion: txt(x, 'apiVersion'), runInMode: txt(x, 'runInMode'),
    trigger: startObject || schedule || (trig && trig !== 'Record') ? {
      object: startObject, type: trig, recordTriggerType: txt(start, 'recordTriggerType'),
      order: txt(x, 'triggerOrder') || txt(start, 'triggerOrder'),
      filterLogic: txt(start, 'filterLogic'), filters: filters.length ? filters : undefined,
      filterFormula: clip(txt(start, 'filterFormula'), 500),
      schedule: schedule ? `${txt(schedule, 'frequency')} from ${txt(schedule, 'startDate')} ${txt(schedule, 'startTime') || ''}`.trim() : undefined,
      scheduledPaths: kids(start, 'scheduledPaths').length || undefined,
    } : undefined,
    elements,
    objects: { read: uniq(ops.read), create: uniq(ops.create), update: uniq(ops.update), delete: uniq(ops.delete) },
    subflows: uniq(kids(x, 'subflows').map(s => txt(s, 'flowName'))),
    actions: actionCalls.length ? actionCalls.sort((a, b) => `${a.type}${a.name}`.localeCompare(`${b.type}${b.name}`)) : undefined,
    screenComponents: screenComponents.length ? screenComponents : undefined,
    screenLabels: screens.length ? screens.map(s => txt(s, 'label')).filter(Boolean) : undefined,
    faultPaths: all(x, 'faultConnector').length || undefined,
    hardcodedUrls: uniq((read(file).match(/https?:\/\/[A-Za-z0-9.-]+\.(?:force|salesforce)\.com[^\s<"&]*/g) || []).map(u => u.replace(/\/lightning\/.*$/, '/…'))),
    // Record IDs typed into the flow: they only exist in the org they came from (and its
    // full/partial sandboxes), so the flow breaks in a new developer sandbox or scratch org.
    hardcodedIds: hardcodedIds(read(file)),
  };
}
const ID_PREFIX = { '001': 'Account', '003': 'Contact', '005': 'User', '00G': 'Group or queue', '012': 'Record type', '00e': 'Profile', '0PS': 'Permission set', '00D': 'Organization', '00N': 'Custom field', '01I': 'Custom object' };
// A Salesforce ID: 15 or 18 characters, a key prefix (0xx standard, axx custom objects),
// then the instance and a run of zeros (a1KVm00000j7kLxMAI, 0125f000000e4chAAA).
const looksLikeId = v => /^(0[0-9A-Za-z]{2}|a[0-9A-Za-z]{2})[0-9A-Za-z]{12}([0-9A-Za-z]{3})?$/.test(v) && /0{3,}/.test(v.slice(3, 12));
function hardcodedIds(raw) {
  return uniq([...raw.matchAll(/<stringValue>([a-zA-Z0-9]{15,18})<\/stringValue>/g)].map(m => m[1]).filter(looksLikeId)
    .map(v => `${v} (${ID_PREFIX[v.slice(0, 3)] || (v[0] === 'a' ? 'custom object record' : 'record')})`));
}

// ---------- Apex / LWC / Aura / Visualforce ----------
function readApex(dir) {
  return list(dir, '.cls').map(f => {
    const name = strip(f, '.cls');
    const body = read(path.join(dir, f));
    const meta = exists(path.join(dir, f + '-meta.xml')) ? readXml(path.join(dir, f + '-meta.xml')) : null;
    const code = body.replace(/\/\*[\s\S]*?\*\//g, '').replace(/\/\/.*$/gm, '');
    const methods = [...code.matchAll(/@(AuraEnabled|InvocableMethod|RemoteAction|HttpGet|HttpPost|future|TestVisible)[^\n]*\n\s*(?:public|global|private|protected)?\s*(?:static\s+)?[\w<>,.\s\[\]]+?\s+(\w+)\s*\(/gi)].map(m => `${m[2]} (@${m[1]})`);
    return {
      name, apiVersion: txt(meta, 'apiVersion'), status: txt(meta, 'status'),
      isTest: /@isTest/i.test(code),
      lines: body.split('\n').filter(l => l.trim()).length,
      sharing: (/\b(with|without|inherited)\s+sharing\b/i.exec(code) || [])[0] || 'not declared',
      entryPoints: uniq(methods),
      soqlObjects: uniq([...code.matchAll(/\bFROM\s+(\w+)/gi)].map(m => m[1]).filter(o => !/^(the|a|an)$/i.test(o))),
      dml: uniq([...code.matchAll(/\b(insert|update|upsert|delete|undelete|merge)\s+(?=[\w(\[])/gi)].map(m => m[1].toLowerCase()).concat([...code.matchAll(/Database\.(insert|update|upsert|delete)/gi)].map(m => m[1].toLowerCase()))),
      callouts: /HttpRequest|Http\(\)|callout:/i.test(code) || undefined,
      body: code,
    };
  });
}
function readTriggers(dir) {
  return list(dir, '.trigger').map(f => {
    const body = read(path.join(dir, f));
    const m = /trigger\s+(\w+)\s+on\s+(\w+)\s*\(([^)]*)\)/i.exec(body) || [];
    return { name: strip(f, '.trigger'), object: m[2], events: (m[3] || '').split(',').map(s => s.trim()).filter(Boolean), lines: body.split('\n').filter(l => l.trim()).length };
  });
}
function readLwc(dir) {
  return list(dir).filter(d => fs.statSync(path.join(dir, d)).isDirectory()).map(name => {
    const base = path.join(dir, name);
    const files = list(base);
    const meta = exists(path.join(base, name + '.js-meta.xml')) ? readXml(path.join(base, name + '.js-meta.xml')) : null;
    const js = files.filter(f => f.endsWith('.js')).map(f => read(path.join(base, f))).join('\n');
    const html = files.filter(f => f.endsWith('.html')).map(f => read(path.join(base, f))).join('\n');
    const targetsNode = kid(meta, 'targets');
    return {
      name, label: txt(meta, 'masterLabel'), description: clip(txt(meta, 'description'), 300),
      apiVersion: txt(meta, 'apiVersion'), exposed: bool(meta, 'isExposed'),
      targets: kids(targetsNode, 'target').map(t => t.text.trim().replace(/^lightning__/, '')),
      apex: uniq([...js.matchAll(/@salesforce\/apex\/([\w.]+)/g)].map(m => m[1])),
      schema: uniq([...js.matchAll(/@salesforce\/schema\/([\w.]+)/g)].map(m => m[1])),
      children: uniq([...html.matchAll(/<c-([\w-]+)/g)].map(m => m[1].replace(/-(\w)/g, (_, c) => c.toUpperCase()))),
      flowOutputs: /FlowAttributeChangeEvent|FlowNavigation/.test(js) || undefined,
      files: files.length, lines: (js + html).split('\n').filter(l => l.trim()).length,
    };
  });
}
function readAura(dir) {
  return list(dir).filter(d => fs.statSync(path.join(dir, d)).isDirectory()).map(name => {
    const base = path.join(dir, name);
    const cmpFile = list(base).find(f => /\.(cmp|app|evt|intf)$/.test(f));
    const src = cmpFile ? read(path.join(base, cmpFile)) : '';
    const root = /<aura:(component|application|event|interface)([^>]*)>/.exec(src) || [];
    const attr = k => ((new RegExp(k + '\\s*=\\s*"([^"]*)"')).exec(root[2] || '') || [])[1];
    return { name, bundle: root[1], implements: attr('implements'), controller: attr('controller'), files: list(base).length };
  });
}
function readPages(dir) {
  return list(dir, '.page').map(f => {
    const src = read(path.join(dir, f));
    const meta = exists(path.join(dir, f + '-meta.xml')) ? readXml(path.join(dir, f + '-meta.xml')) : null;
    const attr = k => ((new RegExp('<apex:page[^>]*\\b' + k + '\\s*=\\s*"([^"]*)"', 'i')).exec(src) || [])[1];
    return { name: strip(f, '.page'), label: txt(meta, 'label'), apiVersion: txt(meta, 'apiVersion'), controller: attr('controller'), standardController: attr('standardController'), extensions: attr('extensions') };
  });
}

// ---------- UI ----------
function readQuickActions(dir) {
  return list(dir, '.quickAction-meta.xml').map(f => {
    const name = strip(f, '.quickAction-meta.xml');
    const x = readXml(path.join(dir, f));
    const dot = name.indexOf('.');
    return {
      name, object: dot > 0 ? name.slice(0, dot) : null, label: txt(x, 'label'), type: txt(x, 'type'),
      flow: txt(x, 'flowDefinition'), lwc: txt(x, 'lightningWebComponent'), aura: txt(x, 'lightningComponent'),
      targetObject: txt(x, 'targetObject'), targetRecordType: txt(x, 'targetRecordType'),
      fields: all(x, 'field').length || undefined,
      kind: /^([A-Za-z0-9]+\.)?[A-Za-z0-9]+__/.test(name.split('.').pop()) ? 'managed' : 'custom',
    };
  });
}
function readFlexipages(dir) {
  return list(dir, '.flexipage-meta.xml').map(f => {
    const name = strip(f, '.flexipage-meta.xml');
    const x = readXml(path.join(dir, f));
    const comps = all(x, 'componentInstance');
    const props = ci => Object.fromEntries(kids(ci, 'componentInstanceProperties').map(p => [txt(p, 'name'), kid(p, 'valueList') ? kids(kid(p, 'valueList'), 'valueListItems').map(v => txt(v, 'value')) : txt(p, 'value')]));
    const componentNames = comps.map(c => txt(c, 'componentName'));
    const flows = [], actions = [], relatedLists = [];
    for (const c of comps) {
      const p = props(c);
      if (/flowruntime:interview/.test(txt(c, 'componentName')) && p.flowName) flows.push(p.flowName);
      if (Array.isArray(p.actionNames)) actions.push(...p.actionNames);
      if (p.relatedListApiName) relatedLists.push(p.relatedListLabel ? `${p.relatedListApiName} (${p.relatedListLabel})` : p.relatedListApiName);
    }
    // Lightning record page actions can also sit in a dynamic highlights panel's visibility lists
    for (const v of all(x, 'valueListItems')) { const val = txt(v, 'value'); if (val && /\./.test(val) && !actions.includes(val) && /^(CustomButton\.|[A-Z][\w]*\.[A-Z])/.test(val) && !/^Record\./.test(val)) actions.push(val); }
    return {
      name, label: txt(x, 'masterLabel'), type: txt(x, 'type'), object: txt(x, 'sobjectType'), template: txt(kid(x, 'template'), 'name'),
      components: uniq(componentNames), customComponents: uniq(componentNames.filter(n => /^c:/.test(n) || !/:/.test(n))),
      flows: uniq(flows), actions: uniq(actions), relatedLists: uniq(relatedLists),
      fields: all(x, 'fieldInstance').length || undefined,
      kind: /^[A-Za-z0-9]+__/.test(name) ? 'managed' : 'custom',
    };
  });
}
function readLayouts(dir) {
  return list(dir, '.layout-meta.xml').map(f => {
    const name = decodeURIComponent(strip(f, '.layout-meta.xml'));
    const x = readXml(path.join(dir, f));
    return {
      name, object: name.slice(0, name.indexOf('-')),
      fields: all(x, 'layoutItems').filter(i => kid(i, 'field')).length,
      sections: kids(x, 'layoutSections').length,
      buttons: kids(x, 'customButtons').map(b => b.text.trim()),
      actions: all(x, 'platformActionListItems').map(a => txt(a, 'actionName')),
      relatedLists: kids(x, 'relatedLists').map(r => txt(r, 'relatedList')),
    };
  });
}
function readApps(dir) {
  return list(dir, '.app-meta.xml').map(f => {
    const name = strip(f, '.app-meta.xml');
    const x = readXml(path.join(dir, f));
    const ov = tag => kids(x, tag).map(a => ({ action: txt(a, 'actionName'), content: txt(a, 'content'), object: txt(a, 'pageOrSobjectType'), formFactor: txt(a, 'formFactor'), recordType: txt(a, 'recordType'), profile: txt(a, 'profile'), type: txt(a, 'type') }));
    return {
      name, label: txt(x, 'label'), navType: txt(x, 'navType'), uiType: txt(x, 'uiType'), description: clip(txt(x, 'description'), 300),
      tabs: kids(x, 'tabs').map(t => t.text.trim()), utilityBar: txt(x, 'utilityBar'),
      pageOverrides: [...ov('actionOverrides'), ...ov('profileActionOverrides')],
      kind: name.startsWith('standard__') ? 'standard' : /^[A-Za-z0-9]+__/.test(name) ? 'managed' : 'custom',
    };
  });
}
function readTabs(dir) {
  return list(dir, '.tab-meta.xml').map(f => {
    const name = strip(f, '.tab-meta.xml');
    const x = readXml(path.join(dir, f));
    return { name, label: txt(x, 'label'), type: bool(x, 'customObject') ? 'object' : txt(x, 'flexiPage') ? 'lightningPage' : txt(x, 'url') ? 'web' : txt(x, 'page') ? 'visualforce' : txt(x, 'lwcComponent') ? 'lwc' : txt(x, 'auraComponent') ? 'aura' : 'other', target: txt(x, 'flexiPage') || txt(x, 'page') || txt(x, 'lwcComponent') || txt(x, 'auraComponent') || undefined, kind: kindOf(name) === 'managed' || /^[A-Za-z0-9]+__/.test(name) && !isCustomSuffix(name) ? 'managed' : 'custom' };
  });
}

// ---------- security ----------
function readProfiles(dir, customObjects) {
  return list(dir, '.profile-meta.xml').map(f => {
    const name = decodeURIComponent(strip(f, '.profile-meta.xml'));
    const x = readXml(path.join(dir, f));
    const perm = new Set(kids(x, 'userPermissions').filter(p => bool(p, 'enabled')).map(p => txt(p, 'name')));
    const crud = {};
    for (const op of kids(x, 'objectPermissions')) {
      const o = txt(op, 'object');
      if (!customObjects.has(o) && !['Contact', 'Account', 'Case', 'Opportunity', 'Campaign', 'Lead'].includes(o)) continue;
      const s = (bool(op, 'allowRead') ? 'R' : '') + (bool(op, 'allowCreate') ? 'C' : '') + (bool(op, 'allowEdit') ? 'E' : '') + (bool(op, 'allowDelete') ? 'D' : '') + (bool(op, 'viewAllRecords') ? 'V' : '') + (bool(op, 'modifyAllRecords') ? 'M' : '');
      if (s) crud[o] = s;
    }
    const layouts = {};
    for (const la of kids(x, 'layoutAssignments')) {
      const layout = decodeURIComponent(txt(la, 'layout') || '');
      const obj = layout.slice(0, layout.indexOf('-'));
      if (!customObjects.has(obj) && !['Contact', 'Account', 'Case', 'Opportunity'].includes(obj)) continue;
      (layouts[obj] = layouts[obj] || []).push(txt(la, 'recordType') ? `${layout} [${txt(la, 'recordType').split('.').pop()}]` : layout);
    }
    const apps = kids(x, 'applicationVisibilities');
    return {
      name, custom: bool(x, 'custom'), license: txt(x, 'userLicense'),
      defaultApp: txt(apps.find(a => bool(a, 'default')), 'application'),
      apps: apps.filter(a => bool(a, 'visible')).map(a => txt(a, 'application')).filter(a => !/^standard__/.test(a)),
      viewAllData: perm.has('ViewAllData') || undefined, modifyAllData: perm.has('ModifyAllData') || undefined,
      apiEnabled: perm.has('ApiEnabled') || undefined, customizeApplication: perm.has('CustomizeApplication') || undefined,
      flowsVisible: kids(x, 'flowAccesses').filter(a => bool(a, 'enabled')).map(a => txt(a, 'flow')),
      objectAccess: crud, layouts,
    };
  });
}
function readPermsets(dir) {
  return list(dir, '.permissionset-meta.xml').map(f => {
    const name = strip(f, '.permissionset-meta.xml');
    const x = readXml(path.join(dir, f));
    return {
      name, label: txt(x, 'label'), license: txt(x, 'license'), description: clip(txt(x, 'description'), 300),
      userPermissions: kids(x, 'userPermissions').filter(p => bool(p, 'enabled')).map(p => txt(p, 'name')),
      objects: kids(x, 'objectPermissions').filter(p => bool(p, 'allowRead')).map(p => txt(p, 'object')),
      kind: INTERNAL_NS.test(name) ? 'salesforce' : /^[A-Za-z0-9]+__/.test(name) ? 'managed' : 'custom',
    };
  });
}

// ---------- analytics ----------
const STD_REPORT_BASE = { ContactList: 'Contact', AccountList: 'Account', CaseList: 'Case', Opportunity: 'Opportunity', CampaignList: 'Campaign', LeadList: 'Lead', Activity: 'Activity', Task: 'Task', File: 'ContentVersion', ContentDocument: 'ContentVersion', ContactAccount: 'Contact', AccountContactRole: 'Account', OpportunityContactRole: 'Opportunity', CaseContactRole: 'Case', ContactHistory: 'Contact', AccountHistory: 'Account', CampaignContact: 'Campaign', CampaignMember: 'Campaign', User: 'User' };
function reportBase(rt, customTypes) {
  if (!rt) return undefined;
  if (customTypes.has(rt)) return customTypes.get(rt);
  const ce = /CustomEntity\$(\w+)/.exec(rt);
  if (ce) return ce[1];
  return STD_REPORT_BASE[rt] || rt.replace(/(List|History)$/, '');
}

// ---------- main ----------
function main() {
  if (!exists(SRC)) { console.error(`No metadata at ${SRC}. Retrieve first (see SKILL.md).`); process.exit(1); }
  const project = exists('sfdx-project.json') ? JSON.parse(read('sfdx-project.json')) : {};
  let asOf = process.env.SF_AS_OF; // set by discover.js after a fresh retrieve
  if (!asOf) try { asOf = execSync(`git log -1 --format=%cs -- "${SRC}"`, { encoding: 'utf8', stdio: ['ignore', 'pipe', 'ignore'] }).trim(); } catch (e) { /* not a git checkout */ }
  if (!asOf) { const d = new Date(); asOf = `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, '0')}-${String(d.getDate()).padStart(2, '0')}`; }

  // Component counts by metadata folder (what the retrieve brought down).
  const folders = list(SRC).filter(d => fs.statSync(P(d)).isDirectory());
  const files = {};
  for (const d of folders) files[d] = walk(P(d)).filter(p => p.endsWith('-meta.xml') || /\.(cls|trigger|page|component)$/.test(p)).length;

  // Objects: custom ones in full; standard and managed ones only when the org added something.
  const objectDirs = list(P('objects')).filter(d => fs.statSync(P('objects', d)).isDirectory());
  const objects = [];
  let standardUntouched = 0;
  for (const api of objectDirs) {
    const o = readObject(P('objects'), api);
    const orgFields = o.fields.filter(f => f.kind === 'custom');
    const orgAdded = orgFields.length || o.recordTypes.length || o.validationRules.some(v => !nsOf(v.name + '__c')) || o.webLinks.some(w => w.kind === 'custom');
    if (o.kind === 'custom' || orgAdded) {
      if (o.kind !== 'custom') {
        // keep the org's own additions on standard/managed objects; drop the rest to stay readable
        o.standardFields = o.fields.filter(f => f.kind !== 'custom').length;
        o.fields = orgFields;
        o.webLinks = o.webLinks.filter(w => w.kind === 'custom');
        o.listViews = o.listViews.length;
      }
      objects.push(o);
    } else standardUntouched++;
  }
  const customObjects = new Set(objects.filter(o => o.kind === 'custom').map(o => o.name));

  const flowDefs = readFlowDefinitions(P('flowDefinitions'));
  const flows = list(P('flows'), '.flow-meta.xml').map(f => readFlow(P('flows', f), strip(f, '.flow-meta.xml'), flowDefs));
  const apexAll = readApex(P('classes'));
  const triggers = readTriggers(P('triggers'));
  const lwc = readLwc(P('lwc'));
  const aura = readAura(P('aura'));
  const vfPages = readPages(P('pages'));
  const quickActions = readQuickActions(P('quickActions'));
  const flexipages = readFlexipages(P('flexipages'));
  const layouts = readLayouts(P('layouts'));
  const apps = readApps(P('applications'));
  const tabs = readTabs(P('tabs'));
  const profiles = readProfiles(P('profiles'), customObjects);
  const permissionSets = readPermsets(P('permissionsets'));
  const permissionSetGroups = list(P('permissionsetgroups'), '.permissionsetgroup-meta.xml').map(f => { const x = readXml(P('permissionsetgroups', f)); const name = strip(f, '.permissionsetgroup-meta.xml'); return { name, label: txt(x, 'label'), permissionSets: kids(x, 'permissionSets').map(p => p.text.trim()), origin: INTERNAL_NS.test(name) ? 'salesforce' : 'org' }; });

  // Origins: what the org built versus what Salesforce or a package put there.
  const objectOrigin = api => {
    const o = objects.find(x => x.name === api);
    if (o) return o.kind === 'custom' ? 'org' : o.kind === 'managed' ? 'managed' : 'standard';
    return isCustomSuffix(api) ? 'package' : objectDirs.includes(api) ? 'standard' : 'standard';
  };
  for (const o of objects) o.origin = objectOrigin(o.name);
  for (const p of flexipages) p.origin = originOfPage(p.name);
  for (const a of apps) a.origin = originOfApp(a.name);
  for (const p of permissionSets) p.origin = p.kind === 'salesforce' ? 'salesforce' : packageOf('permsets', p.name) || (p.kind === 'managed' ? 'managed' : 'org');
  const layoutsByObject = {};
  for (const l of layouts) (layoutsByObject[l.object] = layoutsByObject[l.object] || []).push(l.name.slice(l.name.indexOf('-') + 1));
  for (const l of layouts) l.origin = originOfLayout(l.name, objectOrigin(l.object), layoutsByObject[l.object]);
  // Quick actions: where they can be clicked (layout action bars, dynamic highlights panels)
  for (const q of quickActions) {
    q.origin = originOfAction(q.name);
    q.placedOn = uniq([
      ...layouts.filter(l => l.actions.includes(q.name)).map(l => `layout ${l.name}`),
      ...flexipages.filter(p => p.actions.includes(q.name)).map(p => `page ${p.name}`),
    ]);
  }

  // Reports and dashboards
  const reportTypes = list(P('reportTypes'), '.reportType-meta.xml').map(f => { const x = readXml(P('reportTypes', f)); return { name: strip(f, '.reportType-meta.xml'), label: txt(x, 'label'), baseObject: txt(x, 'baseObject'), category: txt(x, 'category'), deployed: bool(x, 'deployed'), joins: all(x, 'relationship').map(r => r.text.trim()), description: clip(txt(x, 'description'), 300) }; });
  const rtBase = new Map(reportTypes.map(r => [r.name, r.baseObject]));
  const reports = walk(P('reports')).filter(p => p.endsWith('.report-meta.xml')).map(p => {
    const rel = path.relative(P('reports'), p).split(path.sep).join('/');
    const x = readXml(p);
    const rt = txt(x, 'reportType');
    return { path: strip(rel, '.report-meta.xml'), folder: path.dirname(rel).split(path.sep).join('/'), name: txt(x, 'name'), reportType: rt, base: reportBase(rt, rtBase), format: txt(x, 'format') };
  });
  const reportFolders = walk(P('reports')).filter(p => p.endsWith('.reportFolder-meta.xml')).map(p => { const x = readXml(p); return { path: strip(path.relative(P('reports'), p).split(path.sep).join('/'), '.reportFolder-meta.xml'), label: txt(x, 'name') }; });
  const dashboards = walk(P('dashboards')).filter(p => p.endsWith('.dashboard-meta.xml')).map(p => {
    const rel = strip(path.relative(P('dashboards'), p).split(path.sep).join('/'), '.dashboard-meta.xml');
    const x = readXml(p);
    return { path: rel, folder: path.dirname(rel), title: txt(x, 'title'), type: txt(x, 'dashboardType'), components: all(x, 'dashboardComponent').length || all(x, 'components').length, reports: uniq(all(x, 'report').map(r => r.text.trim())) };
  });

  // Picklists shared across objects
  const globalValueSets = list(P('globalValueSets'), '.globalValueSet-meta.xml').map(f => { const x = readXml(P('globalValueSets', f)); const vals = kids(x, 'customValue'); return { name: strip(f, '.globalValueSet-meta.xml'), label: txt(x, 'masterLabel'), values: vals.length, active: vals.filter(v => txt(v, 'isActive') !== 'false').map(v => txt(v, 'label') || txt(v, 'fullName')) }; });
  const standardValueSets = list(P('standardValueSets'), '.standardValueSet-meta.xml').map(f => { const x = readXml(P('standardValueSets', f)); return { name: strip(f, '.standardValueSet-meta.xml'), values: kids(x, 'standardValue').length }; });

  // Custom metadata records, with known packages' rollups spelled out
  const cmFiles = list(P('customMetadata'), '.md-meta.xml');
  const cmTypes = {};
  for (const f of cmFiles) { const t = f.split('.')[0]; cmTypes[t] = (cmTypes[t] || 0) + 1; }
  const cmVal = (x, field) => { const v = kids(x, 'values').find(v => txt(v, 'field') === field); return v ? txt(v, 'value') : undefined; };
  const packageRollups = KNOWN_PACKAGES.filter(k => k.rollups).map(k => {
    const { type, label, fields: c } = k.rollups;
    const items = cmFiles.filter(f => f.startsWith(`${type}.`)).map(f => {
      const x = readXml(P('customMetadata', f));
      return { name: strip(f, '.md-meta.xml').slice(type.length + 1), label: txt(x, 'label'), active: cmVal(x, c.active) === 'true', target: `${cmVal(x, c.summaryObject)}.${cmVal(x, c.summaryField)}`, operation: cmVal(x, c.operation), from: `${cmVal(x, c.detailObject) || ''}.${cmVal(x, c.detailField) || cmVal(x, c.amountField) || ''}`, filterGroup: cmVal(x, c.filterGroup), orgAdded: kindOf(cmVal(x, c.summaryField)) === 'custom' || kindOf(cmVal(x, c.detailObject)) === 'custom' };
    });
    return { package: k.id, label, items };
  }).filter(r => r.items.length);

  // Other automation and configuration
  const sharingRules = list(P('sharingRules'), '.sharingRules-meta.xml').map(f => { const x = readXml(P('sharingRules', f)); const rule = (r, kind) => ({ name: txt(r, 'fullName'), label: txt(r, 'label'), kind, access: txt(r, 'accessLevel'), sharedTo: kid(r, 'sharedTo') ? kid(r, 'sharedTo').children.map(c => `${c.name}:${c.text.trim()}`).join(', ') : undefined }); return { object: strip(f, '.sharingRules-meta.xml'), rules: [...kids(x, 'sharingCriteriaRules').map(r => rule(r, 'criteria')), ...kids(x, 'sharingOwnerRules').map(r => rule(r, 'owner'))] }; }).filter(s => s.rules.length);
  const groups = list(P('groups'), '.group-meta.xml').map(f => { const x = readXml(P('groups', f)); return { name: strip(f, '.group-meta.xml'), label: txt(x, 'name') }; });
  const duplicateRules = list(P('duplicateRules'), '.duplicateRule-meta.xml').map(f => { const x = readXml(P('duplicateRules', f)); const n = strip(f, '.duplicateRule-meta.xml'); return { name: n, object: n.split('.')[0], label: txt(x, 'masterLabel'), active: bool(x, 'isActive'), onCreate: `${txt(x, 'actionOnInsert')} (${kids(x, 'operationsOnInsert').map(o => o.text.trim()).join('+')})`, onEdit: `${txt(x, 'actionOnUpdate')} (${kids(x, 'operationsOnUpdate').map(o => o.text.trim()).join('+')})`, matchingRules: all(x, 'matchingRule').map(m => m.text.trim()) }; });
  const matchingRules = list(P('matchingRules'), '.matchingRule-meta.xml').map(f => { const x = readXml(P('matchingRules', f)); return { object: strip(f, '.matchingRule-meta.xml'), rules: kids(x, 'matchingRules').map(r => ({ name: txt(r, 'fullName'), label: txt(r, 'label'), status: txt(r, 'ruleStatus'), fields: kids(r, 'matchingRuleItems').map(i => `${txt(i, 'fieldName')}:${txt(i, 'matchingMethod')}`) })) }; });
  const workflows = list(P('workflows'), '.workflow-meta.xml').map(f => { const x = readXml(P('workflows', f)); return { object: strip(f, '.workflow-meta.xml'), rules: kids(x, 'rules').map(r => ({ name: txt(r, 'fullName'), active: bool(r, 'active') })), fieldUpdates: kids(x, 'fieldUpdates').length, alerts: kids(x, 'alerts').length, outboundMessages: kids(x, 'outboundMessages').length, tasks: kids(x, 'tasks').length }; });
  const simpleRules = (folder, suffix, tag) => list(P(folder), suffix).map(f => { const x = readXml(P(folder, f)); return { object: strip(f, suffix), rules: kids(x, tag).map(r => ({ name: txt(r, 'fullName'), active: bool(r, 'active') })) }; });
  const assignmentRules = simpleRules('assignmentRules', '.assignmentRules-meta.xml', 'assignmentRule');
  const autoResponseRules = simpleRules('autoResponseRules', '.autoResponseRules-meta.xml', 'autoResponseRule');
  const escalationRules = simpleRules('escalationRules', '.escalationRules-meta.xml', 'escalationRule');
  const pathAssistants = list(P('pathAssistants'), '.pathAssistant-meta.xml').map(f => { const x = readXml(P('pathAssistants', f)); return { name: strip(f, '.pathAssistant-meta.xml'), object: txt(x, 'entityName'), field: txt(x, 'fieldName'), recordType: txt(x, 'recordTypeName'), active: bool(x, 'active') }; });
  const prompts = list(P('prompts'), '.prompt-meta.xml').map(f => { const x = readXml(P('prompts', f)); const v = kids(x, 'promptVersions'); const last = v[v.length - 1]; return { name: strip(f, '.prompt-meta.xml'), label: txt(x, 'masterLabel'), title: txt(last, 'title'), page: txt(last, 'targetPageKey1') || txt(last, 'targetAppDeveloperName'), type: txt(last, 'uiFormulaRule') ? 'conditional' : txt(last, 'displayType'), startDate: txt(last, 'startDate'), endDate: txt(last, 'endDate') }; });
  const labelsX = exists(P('labels', 'CustomLabels.labels-meta.xml')) ? readXml(P('labels', 'CustomLabels.labels-meta.xml')) : null;
  const labels = kids(labelsX, 'labels').map(l => ({ name: txt(l, 'fullName'), value: clip(txt(l, 'value'), 160) }));
  const notificationTypes = all(exists(P('notificationTypeConfig')) ? readXml(walk(P('notificationTypeConfig'))[0]) : null, 'notificationTypeSettings').map(s => txt(kid(s, 'notificationType'), 'customNotifType') || txt(s, 'notificationType')).filter(Boolean);
  const staticResources = list(P('staticresources'), '.resource-meta.xml').map(f => { const x = readXml(P('staticresources', f)); return { name: strip(f, '.resource-meta.xml'), contentType: txt(x, 'contentType'), cache: txt(x, 'cacheControl') }; });
  const emailTemplates = walk(P('email')).filter(p => p.endsWith('.email-meta.xml')).map(p => { const x = readXml(p); return { path: strip(path.relative(P('email'), p).split(path.sep).join('/'), '.email-meta.xml'), name: txt(x, 'name'), type: txt(x, 'type'), available: bool(x, 'available') }; });
  const contentAssets = list(P('contentassets'), '.asset-meta.xml').map(f => strip(f, '.asset-meta.xml'));
  const communities = list(P('communities'), '.community-meta.xml').map(f => { const x = readXml(P('communities', f)); return { name: strip(f, '.community-meta.xml'), active: bool(x, 'active'), description: clip(txt(x, 'description'), 200) }; });
  const installedPackages = list(P('installedPackages'), '.installedPackage-meta.xml').map(f => { const x = readXml(P('installedPackages', f)); return { namespace: strip(f, '.installedPackage-meta.xml'), version: txt(x, 'versionNumber') }; });
  const allowedUrls = exists(P('iframeWhiteListUrlSettings')) ? walk(P('iframeWhiteListUrlSettings')).flatMap(p => all(readXml(p), 'url').map(u => u.text.trim())) : [];
  const settings = list(P('settings'), '.settings-meta.xml').map(f => strip(f, '.settings-meta.xml'));
  const translationLangs = {};
  for (const d of list(P('objectTranslations'))) { const lang = d.split('-').pop(); translationLangs[lang] = (translationLangs[lang] || 0) + 1; }

  // ---------- who uses what ----------
  const flowNames = new Set(flows.map(f => f.name));
  const launch = new Map(flows.map(f => [f.name, []]));
  const addLaunch = (flow, how) => { if (launch.has(flow)) launch.get(flow).push(how); };
  for (const f of flows) {
    if (f.trigger && f.trigger.object) addLaunch(f.name, f.trigger.object.endsWith('__e') ? `platform event ${f.trigger.object}` : `record ${(f.trigger.recordTriggerType || '').replace('CreateAndUpdate', 'create/update').toLowerCase()} on ${f.trigger.object} (${f.trigger.type === 'RecordBeforeSave' ? 'before save' : f.trigger.type === 'RecordBeforeDelete' ? 'before delete' : 'after save'})`);
    if (f.trigger && f.trigger.schedule) addLaunch(f.name, `schedule: ${f.trigger.schedule}`);
    for (const s of f.subflows) addLaunch(s, `subflow of ${f.name}`);
    for (const a of f.actions || []) if (a.type === 'flow') addLaunch(a.name, `action in ${f.name}`);
  }
  for (const q of quickActions) if (q.flow) addLaunch(q.flow, `quick action ${q.name}`);
  for (const p of flexipages) for (const fl of p.flows) addLaunch(fl, `on page ${p.name}`);
  for (const o of objects) for (const w of o.webLinks || []) { const m = /\/flow\/(\w+)/.exec(w.url || ''); if (m) addLaunch(m[1], `button ${o.name}.${w.name}`); }
  for (const f of flows) {
    f.launchedBy = uniq(launch.get(f.name));
    f.areaHint = f.trigger && f.trigger.object ? f.trigger.object : undefined;
  }
  // Platform events: who publishes them
  for (const f of flows) f.publishes = f.objects.create.filter(o => o.endsWith('__e'));

  const usedBy = new Map();
  const addUse = (key, by) => { if (!usedBy.has(key)) usedBy.set(key, []); usedBy.get(key).push(by); };
  for (const f of flows) {
    for (const c of f.screenComponents || []) addUse(`cmp:${c.replace(/^c:/, '')}`, `flow ${f.name}`);
    for (const a of f.actions || []) {
      if (a.type === 'apex') addUse(`apex:${a.name}`, `flow ${f.name}`);
      if (a.type === 'component') addUse(`cmp:${a.name.replace(/^c:/, '')}`, `flow ${f.name} (local action)`);
    }
  }
  for (const p of flexipages) for (const c of p.customComponents) addUse(`cmp:${c.replace(/^c:/, '')}`, `page ${p.name}`);
  for (const q of quickActions) { if (q.lwc) addUse(`cmp:${q.lwc.replace(/^c:/, '')}`, `quick action ${q.name}`); if (q.aura) addUse(`cmp:${q.aura.replace(/^c:/, '')}`, `quick action ${q.name}`); }
  for (const l of lwc) { for (const a of l.apex) addUse(`apex:${a.split('.')[0]}`, `lwc ${l.name}`); for (const c of l.children) addUse(`cmp:${c}`, `lwc ${l.name}`); }
  for (const a of aura) if (a.controller) addUse(`apex:${a.controller}`, `aura ${a.name}`);
  for (const v of vfPages) for (const c of [v.controller, ...(v.extensions || '').split(',')].filter(Boolean)) addUse(`apex:${c.trim()}`, `visualforce ${v.name}`);
  for (const t of tabs) if (t.target) addUse(t.type === 'lightningPage' ? `flexipage:${t.target}` : `cmp:${t.target}`, `tab ${t.name}`);
  for (const a of apps) { if (a.utilityBar) addUse(`flexipage:${a.utilityBar}`, `utility bar of app ${a.name}`); for (const ov of a.pageOverrides) if (ov.type === 'Flexipage') addUse(`flexipage:${ov.content}`, `app ${a.name}${ov.object ? ' for ' + ov.object : ''}${ov.profile ? ' (' + ov.profile + ')' : ''}`); }
  for (const o of objects) for (const ov of o.overrides || []) if (ov.type === 'Flexipage') addUse(`flexipage:${ov.content}`, `org default ${ov.action} page for ${o.name}${ov.formFactor ? ' (' + ov.formFactor + ')' : ''}`);
  const apexNames = apexAll.map(a => a.name);
  for (const a of apexAll) for (const other of apexNames) if (other !== a.name && new RegExp(`\\b${other}\\b`).test(a.body)) addUse(`apex:${other}`, a.isTest ? `test ${a.name}` : `apex ${a.name}`);
  const apex = apexAll.map(({ body, ...rest }) => ({ ...rest, usedBy: uniq(usedBy.get(`apex:${rest.name}`) || []) }));
  for (const l of lwc) l.usedBy = uniq(usedBy.get(`cmp:${l.name}`) || []);
  for (const a of aura) a.usedBy = uniq(usedBy.get(`cmp:${a.name}`) || []);
  for (const p of flexipages) p.usedBy = uniq(usedBy.get(`flexipage:${p.name}`) || []);

  // Components the org uses that aren't in the repo: they come from packages (often
  // unlocked, no-namespace packages such as the community flow components).
  const local = new Set([...lwc.map(l => l.name), ...aura.map(a => a.name), ...apex.map(a => a.name)]);
  const external = [];
  for (const [key, users] of usedBy) {
    const [kindKey, name] = [key.slice(0, key.indexOf(':')), key.slice(key.indexOf(':') + 1)];
    if (kindKey === 'flexipage' || local.has(name)) continue;
    // "c:" was stripped above; a name that still has a namespace is Salesforce's or a managed package's
    if (name.includes(':')) continue;
    external.push({ name, kind: kindKey === 'apex' ? 'Apex' : 'Lightning component', usedBy: uniq(users) });
  }
  external.sort(byName);

  // Per object: what runs on it, what writes it, where people meet it
  const reportsByBase = {};
  for (const r of reports) if (r.base) reportsByBase[r.base] = (reportsByBase[r.base] || 0) + 1;
  for (const o of objects) {
    o.automation = {
      triggeredFlows: flows.filter(f => f.trigger && f.trigger.object === o.name).map(f => `${f.name} (${f.trigger.type === 'RecordBeforeSave' ? 'before save' : f.trigger.type === 'RecordBeforeDelete' ? 'before delete' : f.trigger.type === 'PlatformEvent' ? 'event' : 'after save'}, ${f.active ? 'active' : 'inactive'})`).sort(),
      createdBy: flows.filter(f => f.objects.create.includes(o.name)).map(f => f.name),
      updatedBy: flows.filter(f => f.objects.update.includes(o.name)).map(f => f.name),
      deletedBy: flows.filter(f => f.objects.delete.includes(o.name)).map(f => f.name),
      readBy: flows.filter(f => f.objects.read.includes(o.name)).map(f => f.name),
      apex: apex.filter(a => a.soqlObjects.includes(o.name)).map(a => a.name),
      triggers: triggers.filter(t => t.object === o.name).map(t => t.name),
    };
    o.ui = {
      quickActions: quickActions.filter(q => q.object === o.name).map(q => q.name),
      pages: flexipages.filter(p => p.object === o.name).map(p => p.name),
      layouts: layouts.filter(l => l.object === o.name).map(l => l.name),
      tabs: tabs.filter(t => t.name === o.name).map(t => t.name),
      reports: reportsByBase[o.name] || 0,
    };
    o.referencedBy = objects.filter(other => other !== o && other.fields.some(fl => (fl.referenceTo || '').split(',').includes(o.name))).map(other => other.name);
  }

  // ---------- where each custom field is referenced ----------
  // Counts files that mention the field's API name, by kind of use. Name-based, so a field
  // shares counts with same-named fields on other objects; zero means "mentioned nowhere".
  const CATEGORY = { layouts: 'ui', flexipages: 'ui', quickActions: 'ui', compactLayouts: 'ui', fieldSets: 'ui', pathAssistants: 'ui',
    flows: 'logic', classes: 'logic', triggers: 'logic', lwc: 'logic', aura: 'logic', pages: 'logic', validationRules: 'logic', workflows: 'logic', fields: 'logic', customMetadata: 'logic', duplicateRules: 'logic', matchingRules: 'logic', sharingRules: 'logic', assignmentRules: 'logic', webLinks: 'logic',
    reports: 'reports', reportTypes: 'reports', listViews: 'reports', dashboards: 'reports' };
  const SKIP = new Set(['profiles', 'permissionsets', 'objectTranslations', 'globalValueSetTranslations', 'standardValueSetTranslations', 'recordTypes', 'settings', 'staticresources', 'contentassets', 'certs', 'documents']);
  const refs = new Map();
  for (const file of walk(SRC)) {
    const parts = path.relative(SRC, file).split(path.sep);
    if (SKIP.has(parts[0]) || parts.some(p => SKIP.has(p))) continue;
    if (!/\.(xml|cls|trigger|js|html|page|cmp)$/.test(file)) continue;
    const sub = parts[0] === 'objects' ? (parts.length > 3 ? parts[2] : 'object') : parts[0];
    const cat = CATEGORY[sub] || (sub === 'object' ? 'ui' : 'other');
    const self = parts[0] === 'objects' && parts[2] === 'fields' ? strip(parts[3], '.field-meta.xml') : null;
    const seen = new Set((read(file).match(/\b[A-Za-z][A-Za-z0-9_]*__c\b/g) || []));
    for (const tok of seen) {
      if (tok === self) continue;
      if (!refs.has(tok)) refs.set(tok, { ui: 0, logic: 0, reports: 0, other: 0 });
      refs.get(tok)[cat]++;
    }
  }
  for (const o of objects) for (const f of o.fields) {
    if (f.kind !== 'custom') continue;
    const r = refs.get(f.name) || { ui: 0, logic: 0, reports: 0, other: 0 };
    f.refs = r;
    if (!r.ui && !r.logic && !r.reports && !r.other) f.unreferenced = true;
  }

  // ---------- customization types: one row per kind of thing the org can be built from ----------
  const cObjs = objects.filter(o => o.kind === 'custom');
  const orgFields = objects.flatMap(o => o.fields.filter(f => f.kind === 'custom').map(f => ({ ...f, object: o.name })));
  const activeFlows = flows.filter(f => f.active);
  // [singular, plural] labels per kind of flow; f.kind holds the singular label
  const FLOW_KINDS = { screen: ['Screen flow', 'Screen flows'], record: ['Record-triggered flow', 'Record-triggered flows'], event: ['Platform event-triggered flow', 'Platform event-triggered flows'], scheduled: ['Scheduled flow', 'Scheduled flows'], auto: ['Autolaunched flow', 'Autolaunched flows'], pb: ['Process Builder process', 'Process Builder processes'], orchestration: ['Orchestration', 'Orchestrations'], other: ['Other flow', 'Other flows'] };
  const flowKind = f => f.processType === 'Workflow' ? 'pb' : f.processType === 'Orchestrator' ? 'orchestration' : f.trigger && f.trigger.type === 'PlatformEvent' ? 'event' : f.trigger && f.trigger.object ? 'record' : f.trigger && f.trigger.schedule ? 'scheduled' : f.processType === 'Flow' ? 'screen' : f.processType === 'AutoLaunchedFlow' ? 'auto' : 'other';
  const kindCode = new Map(flows.map(f => [f.name, flowKind(f)]));
  for (const f of flows) f.kind = FLOW_KINDS[kindCode.get(f.name)][0];
  const wfRules = workflows.flatMap(w => w.rules.map(r => ({ ...r, origin: /^[A-Za-z0-9]+__/.test(r.name) ? 'managed' : 'org' })));
  const orgVRs = objects.flatMap(o => o.validationRules).filter(v => !/^[A-Za-z0-9]+__/.test(v.name));
  const types = [
    { group: 'Code', type: 'Apex classes', count: apex.filter(a => !a.isTest).length, detail: `plus ${apex.filter(a => a.isTest).length} test classes` },
    { group: 'Code', type: 'Apex triggers', count: triggers.length },
    { group: 'Code', type: 'Lightning web components', count: lwc.length, detail: `${lwc.filter(l => !l.usedBy.length).length} not used anywhere` },
    { group: 'Code', type: 'Aura components', count: aura.length, detail: `${aura.filter(a => !a.usedBy.length).length} not used anywhere` },
    { group: 'Code', type: 'Visualforce pages', count: vfPages.length },
    { group: 'Code', type: 'Components from packages, not in the repo', count: external.length },
    ...Object.entries(FLOW_KINDS).filter(([k]) => flows.some(f => kindCode.get(f.name) === k)).map(([k, [, plural]]) => ({ group: 'Automation', type: plural, count: flows.filter(f => kindCode.get(f.name) === k).length, detail: `${flows.filter(f => kindCode.get(f.name) === k && f.active).length} active` })),
    { group: 'Automation', type: 'Workflow rules', count: wfRules.length, detail: `${wfRules.filter(r => r.active).length} active; ${wfRules.filter(r => r.origin === 'org').length} built by the org` },
    { group: 'Automation', type: 'Validation rules', count: orgVRs.length, detail: `${orgVRs.filter(v => v.active).length} active` },
    { group: 'Automation', type: 'Duplicate rules', count: duplicateRules.length, detail: `${duplicateRules.filter(d => d.active).length} active` },
    ...packageRollups.map(r => ({ group: 'Automation', type: r.label, count: r.items.length, detail: `${r.items.filter(i => i.active).length} active; ${r.items.filter(i => i.orgAdded).length} added by the org` })),
    { group: 'Automation', type: 'Platform events', count: objects.filter(o => o.objectType === 'platformEvent' && o.kind === 'custom').length },
    { group: 'Data model', type: 'Custom objects', count: cObjs.filter(o => o.objectType === 'object').length },
    { group: 'Data model', type: 'Custom fields', count: orgFields.length, detail: `${orgFields.filter(f => f.formula).length} formulas, ${orgFields.filter(f => f.summary).length} roll-up summaries, ${orgFields.filter(f => /Picklist/.test(f.type)).length} picklists; ${orgFields.filter(f => f.unreferenced).length} referenced nowhere` },
    { group: 'Data model', type: 'Record types', count: objects.flatMap(o => o.recordTypes).length },
    { group: 'Data model', type: 'Global value sets', count: globalValueSets.length },
    { group: 'User interface', type: 'Lightning apps', count: apps.filter(a => a.origin === 'org').length },
    { group: 'User interface', type: 'Lightning pages', count: flexipages.filter(p => p.origin === 'org').length, detail: fromPackages(flexipages) },
    { group: 'User interface', type: 'Page layouts', count: layouts.filter(l => l.origin === 'org').length, detail: `plus ${layouts.filter(l => l.origin !== 'org').length} from Salesforce or packages` },
    { group: 'User interface', type: 'Quick actions', count: quickActions.filter(q => q.origin === 'org').length, detail: joinDetail(`${quickActions.filter(q => q.flow && q.origin === 'org').length} launch flows`, `plus ${quickActions.filter(q => q.origin !== 'org').length} from Salesforce or packages`) },
    { group: 'User interface', type: 'Custom buttons and links', count: objects.flatMap(o => o.webLinks || []).filter(w => w.kind === 'custom').length },
    { group: 'User interface', type: 'Custom tabs', count: tabs.length },
    { group: 'User interface', type: 'In-app guidance prompts', count: prompts.length },
    { group: 'Security', type: 'Custom profiles', count: profiles.filter(p => p.custom).length },
    { group: 'Security', type: 'Permission sets', count: permissionSets.filter(p => p.origin === 'org').length, detail: fromPackages(permissionSets) },
    { group: 'Security', type: 'Sharing rules', count: sharingRules.flatMap(s => s.rules).length },
    { group: 'Analytics', type: 'Reports', count: reports.length },
    { group: 'Analytics', type: 'Dashboards', count: dashboards.length },
    { group: 'Analytics', type: 'Custom report types', count: reportTypes.length },
    { group: 'Packages', type: 'Installed managed packages', count: installedPackages.length },
  ];

  const out = {
    source: { dir: path.relative(process.cwd(), SRC).split(path.sep).join('/') || '.', apiVersion: project.sourceApiVersion || process.env.SF_API_VERSION, asOf, retrievedFolders: files },
    types,
    installedPackages,
    objects: objects.sort(byName),
    standardObjectsUntouched: standardUntouched,
    flows: flows.sort(byName),
    apex: apex.sort(byName), triggers, lwc, aura, visualforce: vfPages, external,
    quickActions, flexipages, layouts, apps, tabs,
    profiles, permissionSets, permissionSetGroups, sharingRules, groups,
    reportTypes, reportFolders, reports, dashboards,
    globalValueSets, standardValueSets,
    customMetadata: Object.entries(cmTypes).map(([type, count]) => ({ type, count })), packageRollups,
    duplicateRules, matchingRules, workflows: workflows.map(w => ({ ...w, rules: w.rules.map(r => ({ ...r, name: decodeURIComponent(r.name), origin: /^[A-Za-z0-9]+__/.test(r.name) ? 'managed' : 'org' })) })), assignmentRules, autoResponseRules, escalationRules, pathAssistants,
    prompts, labels, notificationTypes, staticResources, emailTemplates, contentAssets, communities, allowedUrls, settings,
    translations: translationLangs,
  };
  fs.mkdirSync(path.dirname(OUT), { recursive: true });
  const json = JSON.stringify(out, (k, v) => (v === undefined || (Array.isArray(v) && v.length === 0 && ['webLinks', 'fieldSets', 'compactLayouts', 'businessProcesses', 'recordTypes', 'validationRules', 'listViews', 'hardcodedUrls', 'publishes', 'subflows'].includes(k)) ? undefined : v), 1);
  fs.writeFileSync(OUT, json + '\n');
  const kb = Math.round(Buffer.byteLength(json) / 1024);
  console.log(`Wrote ${OUT} (${kb} KB): ${cObjs.length} custom objects, ${orgFields.length} custom fields, ${flows.length} flows (${activeFlows.length} active), ${apex.length} Apex classes, ${lwc.length} LWC, ${triggers.length} triggers.`);
}

main();
