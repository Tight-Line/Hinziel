---
name: salesforce-org-discovery
description: Discover a Salesforce org a team is about to work on, from one login and one command, and build a catalogue of it that people can read. Collects the org's edition, licences, storage, installed packages with their version IDs, sandboxes, features and (when the client agrees) record counts; retrieves all its metadata; inventories every customization (objects, fields, flows, Apex, LWC, pages, actions, reports, permissions) and what uses what; then studies how the org works and publishes the result as a catalogue page. Use when starting on a new client's org, onboarding an org to a Hinziel factory or to Datadouble, sizing a scratch org or sandbox for it, or when asked to map, explain or inventory a Salesforce org, list its packages and versions, or refresh such a catalogue after the org changed. Reads metadata and aggregates only; never reads records, never deploys.
---

# Salesforce org discovery

The first day on a new Salesforce org is the expensive one (Hinziel README,
case study 12.8): which edition is it, what's installed at which version, how
big is the data, what did the last consultant build and how does it hang
together. This skill answers all of it from one login, in two passes:

1. **Mechanical, one command:** `discover.js` collects the org profile,
   retrieves the metadata, takes the inventory and builds a first page. It
   needs no judgement and takes minutes.
2. **Understanding, with you:** study the org area by area and write
   `functions.json`, which says what the org does in plain language, for
   the client's admin as much as for developers. Then build and publish.

The outputs serve three readers: the client (a catalogue of their org they
may never have had), the team (what to expect before touching anything) and
the tools (package IDs for a scratch org definition, record counts to size a
test copy for Datadouble, org context for a Hinziel factory's agent).

| File | What it is | Written by |
|---|---|---|
| `catalogue/org.json` | Org profile: identity, edition, storage, licences, packages, sandboxes, features, record counts | `discover.js` |
| `manifest/package.xml`, `force-app/` | The org's metadata | `discover.js` (`sf project retrieve`) |
| `catalogue/inventory.json` | Every customization and what uses what; sorted, so `git diff` shows what changed in the org | `inventory.js` |
| `catalogue/functions.json` | How the org works: areas, processes, entry points, observations, glossary; every claim points at components | You |
| `catalogue/catalogue.md` | All of it as Markdown, for the repo and for later sessions | `build.js` |
| `catalogue/site/` | The page (`index.html` + `data.json`) to publish | `build.js` |

## Rules

- **Metadata and aggregates, never records.** Clients' orgs hold personal
  data. The scripts read metadata, setup objects (Organization, UserLicense,
  PermissionSetLicense, SandboxInfo) and counts. Never run `sf data`, SOQL on
  business objects, or anything that reads records. If a question needs data
  ("is this field still filled in?"), write it down as a question for the
  client.
- **Record counts only with the client's agreement.** They're aggregates,
  but still facts about the client's data. Ask before passing `--counts`,
  and write the answer down where the team keeps project decisions.
- **Never deploy, never set a default org.** Pass `--target-org` on every
  command. Don't run `sf config set target-org` or `--set-default`: a
  command without a target should fail, not reach whichever org is default.
- **The person logs in themselves.** Never type, ask for or store
  passwords. `discover.js` never prints or stores the access token.
- **Mind where outputs go.** `org.json` and the catalogue name the client
  and describe their org. Keep them in the client's project repository (or a
  private one for the engagement), never in a tool's or a public repository,
  and publish the page as a private artifact.
- **Neutral about earlier work.** Describe what the org does and what it
  means for the client ("this update has no filter, so it changes nothing"),
  never who got it wrong. The client and their previous consultant may read
  it.
- **No people's details in published files.** Picklists whose values are
  names (staff, landlords, donors) go in `privateValueSets`; the build
  strips their values. Don't name staff in prose.

## Access it needs

What to ask a new client for. Tested 2026-12-11 against a production
Enterprise Edition org by validating profiles (check-only deploys, which
create nothing).

**The permissions.** The metadata retrieve needs "Modify Metadata Through
Metadata API Functions" (or "Modify All Data", which also edits every
record: never ask for it). With no object permissions, the user sees no
records:

| Permission (API name) | Why |
|---|---|
| API Enabled (`ApiEnabled`) | every call goes through the API |
| Modify Metadata Through Metadata API Functions (`ModifyMetadata`) | the retrieve. It also allows deploys; your own tooling has to refuse those |
| View Setup and Configuration (`ViewSetup`) | setup objects and the inventory's Setup references |
| View Roles and Role Hierarchy (`ViewRoles`) | Salesforce refuses View Setup without it |

**Three ways to set up the user**, cheapest first:

1. **Salesforce Integration licence (free; most orgs have a few).** The
   permissions must come through a permission set tied to the "Salesforce
   API Integration" permission set licence, not through the profile: the
   licence refuses Modify Metadata, Modify All Data and View Setup on a
   profile, and its standard profiles ("Minimum Access - API Only
   Integrations", "Salesforce API Only System Integrations") grant only API
   Enabled, API Only User and Chatter. The permission set:

   ```xml
   <PermissionSet xmlns="http://soap.sforce.com/2006/04/metadata">
       <label>Metadata Retrieve (Integration)</label>
       <description>Retrieve metadata through the API. No object permissions, so no records.</description>
       <hasActivationRequired>false</hasActivationRequired>
       <license>SalesforceAPIIntegrationPsl</license>
       <userPermissions><enabled>true</enabled><name>ModifyMetadata</name></userPermissions>
       <userPermissions><enabled>true</enabled><name>ViewRoles</name></userPermissions>
       <userPermissions><enabled>true</enabled><name>ViewSetup</name></userPermissions>
   </PermissionSet>
   ```

   No API Enabled: the licence gives it, and a permission set on it may not
   name it. `<license>` takes the licence's API name, not its label. The
   user has the integration profile, this permission set and the permission
   set licence assigned. **It can't log in through a browser**: it logs in
   by JWT (`sf org login jwt`), through an External Client App with your
   certificate, pre-authorized for its permission set. Check Setup →
   Company Information for a free "Salesforce Integration" user licence and
   "Salesforce API Integration" permission set licence.
2. **Full Salesforce licence, least access:** the "Minimum Access -
   Salesforce" profile and the same permission set without `<license>` and
   with `ApiEnabled`. Logs in through the browser. Costs a licence. (The
   Salesforce Platform licence refuses Modify Metadata.)
3. **System Administrator:** everything works, including the parts a
   metadata-only user can't see (below). It also sees every record, so the
   rules above apply with full force.

**What a metadata-only user (1 or 2) can't see:**

- **Apex source.** It lists no Apex classes without Author Apex, which
  also runs anonymous Apex and can reach records. Don't ask for it: have an
  admin retrieve the Apex once, or accept the gap.
- **Installed packages.** `sf package installed list` needs more; have an
  admin run it once (or read Setup → Installed Packages) and add the result
  to the project.
- **Not yet tested:** licences, storage, sandboxes and record counts. Run
  `discover.js` as the user; `org.json` → `notes` lists what it couldn't
  read. Update this section when you know.

*How this was found (2026-12):* check-only deploys of profiles and
permission sets against a production Enterprise Edition org (they create
nothing), plus an Integration user's retrieve in a practice org. Salesforce's
permission pages couldn't be fetched (developer.salesforce.com refused
automated requests), so this records what the orgs accepted and refused.

## Steps

Node comes with the Salesforce CLI: on Windows, use
`"C:/Program Files/sf/client/bin/node.exe"` when `node` isn't on the PATH.
`<skill>` below is this skill's directory.

### 1. Log in and agree what's allowed

Ask the person for the org's My Domain URL and an alias, then have them log
in through Salesforce's own page:

```bash
sf org login web --alias <alias> --instance-url https://<domain>.my.salesforce.com
sf org list        # check the alias is on a new org ID, not one you already had
```

`--instance-url` matters: a browser still signed in to another org approves
the login for that org instead. An Integration user logs in by JWT instead
(`sf org login jwt --username <user> --client-id <External Client App's
consumer key> --jwt-key-file <key> --instance-url <url> --alias <alias>`);
the key stays out of the chat and out of the repository. Then settle, one
question at a time:

1. **Which user?** See "Access it needs" above. In short: a metadata-only
   user (free on an Integration licence, logging in by JWT) gets the
   metadata, inventory and catalogue, and whatever it can't see shows up in
   `org.json` under `notes`; an admin gets everything.
2. **Record counts?** Only with the client's yes (Rules).
3. **Where do the outputs live?** Usually the client project's repository;
   `--dir` points there.

### 2. Run discovery

```bash
node <skill>/scripts/discover.js --target-org <alias> --dir <workdir> [--counts]
```

It reports each part of the profile as it goes, then retrieves (minutes for
a large org), takes the inventory and builds the page. Already have the
metadata? `--source <path>/force-app/main/default` skips the retrieve;
`--skip-retrieve` reuses the last run's.

Read `catalogue/org.json` and tell the person the headline: edition,
sandboxes, storage used against what a scratch org (200 MB) or Developer
sandbox (200 MB) or Developer Pro (1 GB) holds, the packages with the 04t
IDs a scratch org installs, and anything `notes` says this user couldn't
see. `org.json` lists packages in the order Salesforce returns them, not the
order they install in: Salesforce doesn't report which package needs which,
so work that out from each package's documentation and say so when you
hand over the list (case study 12.8, proposal 5).

### 3. Learn how it works

Work area by area: how users start (apps, tabs, quick actions, pages), what
runs (screen flows, record-triggered flows, platform events, Apex), what it
writes, and what it depends on.

- **Flows**: `node <skill>/scripts/flow-outline.js <FlowApiName> [--brief] [--resources]`
  (run in `<workdir>`, or set `SF_SOURCE`) prints a flow in execution order:
  decisions with conditions, reads and writes with fields, screens,
  subflows. Read every active flow; skim inactive ones enough to say what
  they were for.
- **Who starts what**: `inventory.json` → `flows[].launchedBy`,
  `quickActions[].placedOn`, `flexipages[].usedBy`, `apex[].usedBy`,
  `lwc[].usedBy`. Nothing launching a screen flow means unused or started
  by URL.
- **Objects**: `objects[]` has fields (formulas, help text, where each is
  mentioned), record types, validation rules, flows on save, flows that
  create or update it, its actions, pages and layouts. With counts,
  `org.json` says which objects actually hold data.
- **Code**: read Apex and LWC source directly.
- **Context**: whatever the client has written (briefs, user stories,
  bug lists); link areas to their issue IDs in `issues`.

Record as notes or observations: drafts behind buttons, record IDs written
into flows (`hardcodedIds`), links to other orgs (`hardcodedUrls`),
configuration that lives in records (mapping tables the automation reads;
a sandbox without them breaks), flows whose retrieved version isn't the
running one (`repoIsRunningVersion: false`), fields referenced nowhere,
privacy exposure (credentials in plain text fields, open sharing), and what
will make a scratch org or test copy hard (features, packages, data
volume).

### 4. Write `functions.json`

`discover.js` writes a starter. Fill it in:

```json
{
  "title": "...", "headline": "optional; the page's H1", "asOf": "YYYY-MM-DD",
  "summary": "...", "findings": ["..."],
  "leadFlow": "optional: the flow most daily work runs through, marked on the map",
  "keyObjects": ["Contact", "Main_Custom_Object__c"],
  "privateValueSets": ["Staff_Names"],
  "areas": [{
    "id": "services", "name": "Logging services", "summary": "...", "users": "...",
    "entryPoints": [{ "label": "...", "how": "...", "refs": ["action:Contact.Log_Service"] }],
    "processes": [{ "name": "...", "summary": "...", "steps": ["..."], "refs": ["flow:..."] }],
    "objects": [], "automation": [], "code": [], "ui": [], "reports": [], "valueSets": [], "legacy": [],
    "issues": ["BUG-12"], "notes": ["..."]
  }],
  "observations": [{ "kind": "risk|privacy|portability|cleanup|info", "title": "...", "detail": "...", "refs": [] }],
  "glossary": [{ "term": "...", "meaning": "..." }]
}
```

`keyObjects` (up to four) become the access columns of the page's
Security table. References are `type:name`, as whole strings in `refs` and
the component lists, or inline in prose as `[[type:name]]`. Types:
`object`, `field` (`field:Object.Field__c`), `flow`, `apex`, `lwc`, `aura`,
`vf`, `external` (package components), `action` (`Object.Name`), `page`,
`layout`, `app`, `tab`, `gvs`, `profile`, `permset`, `duplicate-rule`,
`report-type`, `report-folder`, `dashboard`, `package` (namespace),
`prompt`, `static`, `rollups` (a known package's rollups, by its id:
`rollups:npsp`).

The component lists decide each component's home area: the first area that
cites it owns it. Inactive flows and earlier designs go in `legacy`.

Write for the client's admin first: what users do, then what happens. API
names go in refs, not in sentences.

### 5. Build and check

```bash
node <skill>/scripts/build.js --dir <workdir>/catalogue --strict
node <skill>/scripts/serve.js <workdir>/catalogue/site      # http://localhost:8765
```

`--strict` fails on any reference that doesn't exist and on any component
the org built (custom object, flow, Apex, LWC, Aura, Visualforce, package
component, quick action, Lightning page, app, report type, report folder)
that no area covers. Fix until 0 unknown and full coverage. Look at the page
before publishing; headless Edge or Chrome can screenshot it
(`--headless=new --window-size=1280,2400 --screenshot=out.png <url>`).

### 6. Publish

Publish `catalogue/site/index.html` as `index.html` and
`catalogue/site/data.json` as `data.json` as an artifact (the artifacts
tool that publishes files). It starts private; the person shares it. Record
the artifact's link and slug next to the catalogue, so a refresh updates the
same page.

### 7. Refresh later

Run `discover.js` again with the same `--dir`: `functions.json` is kept,
`git diff catalogue/inventory.json` shows what changed in the org (new
flows, activated versions, new fields), and step 3 starts from that diff.

## Origins

The inventory tags each component with where it came from: `org` (built
for this org), `salesforce` (in every org), `managed` or `package`, or a
known package's id, such as `npsp` for NPSP's templates, which install
unmanaged and so look like the org's own. These are name-based heuristics:
Salesforce's own names at the top of `inventory.js` (`SF_PAGES`,
`SF_ACTIONS`), and what each known package installs in
`scripts/lib/packages.js`. When an org or release adds names, extend the
lists; when an org has a package whose templates count as the org's own,
add an entry for it there, not code in `inventory.js`.
After changing either, run the tests (`node --test <skill>/test/*.test.js`):
they run the inventory, build and flow outline against a small fixture org.

## Pitfalls

- **Record counts include system objects.** Permissions, the setup audit
  trail, file bodies, history and usage metrics hold many records but don't
  count toward data storage. `org.json` marks each count `data` or
  `system`, sizes the copy from business data only, and keeps the storage
  Salesforce reports as the authoritative figure.
- **A retrieve brings each flow's latest version,** not the running one.
  `repoIsRunningVersion: false` marks them; never describe a draft as what
  runs.
- **Managed apps and package components aren't in the manifest.** A profile
  whose default app is a managed one shows no default; components of
  unlocked packages without a namespace appear only as "from packages".
- **An empty value is easy to misread.** A record update filtering on `Id`
  with no value updates nothing; check the raw XML when an outline looks
  odd.
- **Counts depend on XML shapes** (classic vs Lightning dashboards), and
  field mentions are name-based, so same-named fields share counts. Zero
  still means "mentioned nowhere".
- **Abbreviations mislead.** Read what a flow creates before naming it.
- **Pages can be assigned outside the metadata.** The org default home page
  isn't in any app.
