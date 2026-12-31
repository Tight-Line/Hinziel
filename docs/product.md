# Turning Hinziel into a product: notes

*Written 2026-12-21, last changed 2026-12-31.* **Hinziel is open source, and
we're not turning it into a product.** Tight Line sells the work of its
people, not software. Hinziel is where we work through the technical problems
of agentic development in the open, so that clients can judge how we think.

What follows is the record of the product we considered. The market already
has what we'd sell, and the niche left to us is small and easy for Salesforce
to close ([Conclusion](#conclusion-so-far)).

The [three ways to drive Hinziel](../README.md#three-ways-to-drive-it) suggest
three audiences. This document covers:

- what each audience would need;
- where a hosted agent would live;
- how a Salesforce customer could "install it and log in";
- what already exists on the market, and where they try changes;
- whether we have an edge, and the conclusion;
- whether Salesforce would allow it.

It starts from Salesforce because that's where the first hosted-agent pilot
runs: an admin who asks for changes on GitHub issues and has no development
setup. Most of it applies to other platforms too.

## Three audiences

| Who | What they use | What they need from us |
|---|---|---|
| **People who drive Claude Code** (developers, consultants) | The toolkit: the library, the skill, the MCP server (M9) | Not the `sf` tools: Salesforce's own Claude Code plugin and DX MCP server already cover those ([below](#what-already-exists)). What they might lack is [a fresh copy of the org for every change](#is-there-an-edge), and the safe loop around it. |
| **People who use a chat AI but not agents** (Claude.ai, ChatGPT) | Planned: **an agent MCP**, remote and hosted by us | A place where long work runs. A chat client has no filesystem and no git, and can't wait 10+ minutes for a deploy. |
| **People who only talk** (an admin who files tickets) | The hosted agent, on their tracker | Built: conversation on GitHub issues ([Iteration](../README.md#iteration)) |

### Two different MCP servers

The toolkit MCP planned in M9 is fine-grained (`env_up`, `deploy`,
`retrieve`) and runs on the user's machine with the user's logins. That suits
people who drive an agent themselves. It doesn't suit a chat AI.

For the middle audience we'd need a second, **remote and asynchronous** MCP
server. It would put the hosted agent behind a few coarse tools:

| Tool | What it does |
|---|---|
| `ask` | A question about the org, answered from its metadata |
| `request_change` | Starts a run, like a new ticket |
| `status` | Where a run is; its question, if it asked one |
| `reply` | Answers the agent's question, or asks for a change to the work |
| `try_it` | A link to log in to the change's environment |
| `approve` | Approves the change for production (see the package's approve button below) |

The user's chat AI holds the conversation, and our hosted agent does the
work. It's the GitHub conversation with a chat client in front of it.
For the engine, the chat is one more tracker (a "conversation" tracker
component), so it changes nothing else.

### Where the agent lives

Both the hosted agent and the agent MCP need a home: **our cloud**, made
multi-tenant. Each customer gets:

- its own workspace;
- a hidden git repo (their own GitHub only if they want it);
- credentials kept on the host;
- the right to create Developer sandboxes in their org, or, where they can't
  give that, a Dev Hub for scratch orgs (theirs or ours).

The toolkit audience doesn't need any of that. They run Hinziel themselves.

## "Install this, log in to your org, and we do the rest"

How it would go for a Salesforce customer:

1. The admin installs our package in their org (see below).
2. They add our connector to their chat AI, or open our tab in Salesforce.
3. They log in through **Salesforce's own OAuth page**. We never see a
   password.
4. Behind the scenes we:
   - create their repo;
   - retrieve their metadata;
   - set up how each change gets its copy of the org.
5. From then on they talk to it.

**Installing first isn't optional.** Since September 2025 Salesforce stops
users from authorizing a connected app that isn't installed in their org,
unless they hold the "Approve Uninstalled Connected Apps" permission. New
OAuth apps are meant to be External Client Apps. So "just add the MCP and log
in" would fail at many orgs unless their admin approves it first. The package
is what makes the login work.

### What the Salesforce package would contain

A managed package can hold more than the OAuth app:

- **The External Client App.** Our access appears in the customer's own
  Setup, where their admin can restrict or revoke it. That's a trust point
  in itself.
- **A permission set** for the users who may ask for changes.
- **A "Change Request" object with a tab or a chat in the utility bar.** This
  puts the tracker inside Salesforce, where admins already work. For
  admins who don't use GitHub, it's a better home than an issue tracker. To
  the engine it's another tracker component.
- **An "Approve and deploy" button.** It runs the change's validated deploy
  **as the admin, in their own session**. We'd then only ever hold
  read-metadata rights to production. Production changes happen by the
  admin's click, never by our agent.

**Distribution.**
- Before a listing, a package installs from a direct link. The installer is
  warned that it isn't authorized for distribution. That's good enough for
  pilots.
- A listing on AppExchange (now branded AgentExchange) requires Salesforce's
  security review. It's free for free solutions; Trailhead says $999 per
  attempt for paid ones (check the current fee).

## What already exists

From vendor pages and press releases. None of these were tried hands-on.

| Product | What it does | Who it's for |
|---|---|---|
| **Salesforce Development plugin for Claude Code** (Salesforce) | Writes metadata, Apex, flows and permission sets; deploys "with safety gates" through the `sf` CLI and the DX MCP server | Developers in Claude Code. Free |
| **Salesforce DX MCP server** (Salesforce, beta) | Retrieve, deploy, query and test tools for MCP clients | Developers |
| **Agentforce Vibes** (Salesforce) | Salesforce's AI builder: works in scratch orgs and deploys through the DX MCP server | Admins and developers; pitched on Salesforce's admin blog |
| **Clientell** | Calls itself "the first fully autonomous Salesforce admin agent". Builds flows, validation rules, fields, Apex and permission sets; deploys after a human approves. Also sold as a managed service, delivered by their team with the same AI | Admins. On AppExchange as a managed package, from about $99/month (G2) |
| **SF Agent**, **buildvia.ai** | Plain English to a deployed change | Admins and teams; marketing only seen |
| **Gearset Cam** (September 2026) | Plans and builds changes through the team's release process; claims up to 44% of pilot teams' pull requests | Teams already on Gearset |
| **Copado Agentia** (April 2026; headless version from November 2026) | Agents across the DevOps lifecycle, from assisted to autonomous | Teams already on Copado |
| **Sweep**, **Elements.cloud** | Map metadata, dependencies and impact; they don't make changes | Admins and architects |

### Where they try changes

| Tool | Where it tries a change | Creates that environment itself? |
|---|---|---|
| Salesforce Development plugin | Any org the user has logged in to | Scratch orgs when asked (its `dx-org-manage` skill), including from an Org Shape. No sandboxes |
| Agentforce Vibes | Scratch orgs and sandboxes | No: it works inside an org the user made |
| Clientell | The customer's sandbox pipeline; runs tests in a sandbox before production | No |
| Gearset Cam | A dev sandbox already in the team's Gearset pipeline, then a pull request | No |
| Copado Agentia | Promotes between the customer's sandboxes, staging and production | Nothing found |
| SF Agent | "Builds and tests in sandboxes", then a validation-only deploy to production | No: "connect a sandbox" |
| buildvia.ai | "Every change lands in a sandbox first" | Can "provision a brand-new tenant"; doesn't say what kind |

Five of the vendors work in the customer's **existing sandboxes**. That
suits teams that already run a sandbox pipeline. But:
- a long-lived sandbox shared by several changes picks up each one's
  unfinished work, and drifts from production between refreshes;
- partial and full sandboxes hold copies of real records.

Only Salesforce's own developer tools make scratch orgs, and only when the
user asks. **No one we found makes a throwaway copy of the customer's org
for each change, tries the change there and deletes it.**

**Looking at the result in a browser isn't an edge by itself** (checked
2026-12-30, vendor pages only). Cursor, Devin and GitHub Copilot do it for
web apps, with screenshots or video. For Salesforce, Romy (a Mac app a person
drives) builds a change, checks it in the org and can attach a screenshot to
a Jira or Linear ticket; Copado Robotic Testing takes screenshots in test
jobs of its own. The pages of Gearset Cam, Clientell and SF Agent don't
mention it. What we didn't find is the whole loop without anyone driving it:
a comment on an issue in, and out of it a change checked in a fresh copy of
the org, with screenshots.

**What this shows.** A generic "AI admin for Salesforce" isn't a gap:

- Salesforce gives one away (the plugin, Vibes).
- Clientell sells one cheaply, and also as a service.
- The DevOps vendors own the teams that use their release tools.

Competing on "it builds flows from plain English" would be a losing fight.

## Would Salesforce allow it?

Yes, under its conditions:

- **Listed apps and agents must pass the security review.** Third-party
  guides say the review now looks at AI risks: prompts, agent actions, and
  data sent to outside services. One review provider lists a separate review
  for externally hosted MCP servers. We found no official Salesforce policy
  that names LLMs or model vendors, so check the current official
  AgentExchange security review guide before planning a listing.
- **The OAuth app has to be installed in the org** (above).
- **Platform risk.** In May 2025 Salesforce changed Slack's API terms to
  block bulk data access for LLMs, and throttled apps distributed outside
  its marketplace. Commentators read that as protecting Agentforce.
  Salesforce could do the same to outside agents working on orgs. Being a
  listed partner is the safer place to stand.

## Is there an edge?

**Sandboxes aren't scarce.** On Salesforce's pricing page, Developer
sandboxes are "included with CRM licenses". They hold 200 MB of data and
refresh daily. Developer Pro (1 GB), Partial Copy (5 GB) and Full sandboxes
cost 5%, 20% and 30% of net spend. Our understanding, which we couldn't
confirm because Salesforce's help article didn't load, is that Enterprise
Edition includes about 25 Developer sandboxes and Unlimited about 100.
Nonprofits on Salesforce's donated licences usually have Enterprise.

A Developer sandbox copies all of production's metadata, with the same IDs,
packages and flow versions, and no records. It's the most faithful copy
there is, and the customer already pays for it. Creating one takes from
minutes to about half an hour, depending on the org's size. So the
competitors are right to use sandboxes, and "a free copy of your org" isn't
an edge by itself.

**What nobody does** is the loop around the copy. Every vendor above works
in long-lived sandboxes the customer already runs. None of them, for each
change:
1. makes a fresh, isolated copy of the org;
2. loads realistic, anonymized data into it (Datadouble; production data of
   up to 200 MB fits a Developer sandbox);
3. has the agent make the change there and check it in a real browser;
4. waits for the admin to approve it, then deploys it by the admin's own
   click;
5. deletes the copy.

All of it happens through a conversation, for admins who don't drive agents.
Hinziel already does this with scratch orgs. But none of it is hard for a
vendor that already has an agent and a sandbox pipeline to add.

### The copy: a ladder, sandbox first

| Copy for a change | Needs from the client | Faithful? | Holds real records? |
|---|---|---|---|
| **Developer sandbox, created per change** (preferred) | A user allowed to create sandboxes, and free Developer sandboxes | Exact: same IDs, packages, flow versions | No (anonymized data loaded by Datadouble) |
| Scratch org rebuilt from the org's metadata (Hinziel today) | Read access to metadata only | Close, after the rebuild below | No |
| The customer's existing, long-lived sandbox (what competitors use) | Its login | Drifts between refreshes; shared by several changes | Partial and full ones: **yes** |

This is the [ladder in 12.8](../README.md#128-an-independent-salesforce-consultant),
turned the other way up: start from a sandbox per change, and fall back to
the rebuild only where a client can't give sandboxes.

**Hinziel has no sandbox environment provider.** If a client needs one,
it's much less work than rebuilding orgs:
- `sf org create sandbox` to create one, and delete it after the change;
- Datadouble to load anonymized data into it;
- the same agent, browser check and approval as now.

Open questions for it:
- how long creating one takes on a real org;
- whether deleted sandboxes free their licence straight away;
- whether a customer's allowance is enough for changes running in parallel.

### The fallback: rebuilding the org as a scratch org

Salesforce's plugin can create a scratch org from an **Org Shape**. A shape
records the source org's edition, licences, features and settings. It
copies **no metadata, no installed packages and no data**. Filling the empty
org with the customer's work is what Hinziel's `scratchorg` deployer does.

On the first real client org that took four deploy rounds over about a day
([12.8](../README.md#128-an-independent-salesforce-consultant), "What the
first real org showed"):
- a full retrieve doesn't deploy as it is, so a preparation step
  (`scratchorg.Options.Prepare`) prunes it with about a dozen classes of
  rules;
- packages install by exact version ID, in order, some with a pre-step.

It's worth having for:
- **clients who can't or won't give sandboxes:** editions without them, a
  consultant with read access only, or a client who won't let an outside
  tool create orgs;
- **many changes in parallel,** beyond a sandbox allowance;
- **turning an org into source,** as a step towards source-driven work.

It's a fallback, not the headline. Clients who can't give sandboxes are a
niche, and each new org costs days of expert work until the rules carry
over to it.

## Where Hinziel is different

Around the per-change loop, what we didn't see anyone stress, and Hinziel
already does or is built for:

1. **Metadata only, never records.** The agent reads metadata, and each
   change's copy holds anonymized data, never the customer's. That matters
   to organisations with sensitive client data (health, social services,
   legal aid). A Developer sandbox holds no records either, so the
   guarantee holds on both rungs of the ladder.
2. **Every change tried in its own fresh copy,** including a browser check
   of the real page, before anyone approves it.
3. **Production only by the admin's own click** (the approve button above).
   This is the same rule the first pilot follows by hand, built into the
   product.
4. **It works where the admin already talks** (an issue, a chat, a tab in
   Salesforce), and it can come with people behind it. Clientell's managed
   service suggests "AI plus people" sells.

**The position we considered:** a fresh copy of your org for every change, with
realistic data and no real records in it, and an agent that makes and checks
the change there before you approve it. It's aimed at organisations with
sensitive data and no developer team, such as nonprofits,
healthcare-adjacent and public-sector organisations. It would be sold as a
service with the agent doing most of the work, not as a self-serve app
against Salesforce's free tools.

In that picture, which we're not pursuing
([Conclusion](#conclusion-so-far)):
- the **hosted agent** is the product;
- the **agent MCP** and the **Salesforce package** are the ways in;
- the **toolkit** stays free and open, as the way developers find Hinziel and
  come to trust it ([Open core](../README.md#open-core)).

## Conclusion so far

What's left to us is a small niche:
- **clients without enough sandboxes**, who need an anonymized copy of their
  org as a scratch org;
- **who also have no developers,** and want changes made through a
  conversation.

We think that niche is small, and **Salesforce could close it** simply by
giving out more sandboxes, which seems likely as AI agents spread. The rest
of the loop (a fresh copy per change, anonymized data, the admin approves)
is easy for Clientell, Gearset, Copado or Salesforce itself to add. We're
also late: they were in this market before us.

So, for now:
- **Hinziel isn't a product.** It stays an open toolkit, and the way Tight
  Line delivers its own client work, as with the first pilot.
- **No package, listing or agent MCP** until a client asks for one.
- **The sections above stay** as the record of what we found, in case the
  market changes or a client wants it.

## Risks and costs

- **Salesforce competes directly** and controls the platform (above). It
  could also make its own tools create a fresh sandbox per change. Then
  what's left is the conversation, the data and the approval.
- **Running cost per customer.** Each round costs model tokens, a sandbox or
  scratch org, and compute. That cost sets the price.
- **Liability for changes.** The approve-as-yourself design limits it, but
  the terms have to say so.
- **Creating sandboxes needs a powerful permission.** Creating and deleting
  them is a production-level right. Customers have to trust us with it, or
  the package has to do it as the admin, like the approve button.
- **Multi-tenancy.** Today's hosted agent serves one project per deployment.
  Isolating tenants, their secrets and their costs is new work.

## Next steps

1. **Finish the first pilot:** hand its hosted agent over to the client.
2. **Watch the market,** and decide again if it changes: Salesforce's
   sandbox allowances, Org Shape, and what Clientell, Gearset and Copado ship.
3. **Only when a client needs them:**
   - a sandbox environment provider;
   - rebuilding a second org as a scratch org, timed, to see whether the
     preparation rules carry over;
   - trying Clientell and Agentforce Vibes hands-on, if we're choosing a
     tool for a client.

## Sources

Salesforce:
- [Salesforce DX MCP Server and Tools](https://developer.salesforce.com/docs/platform/sfdx-dev/guide/sfdx-dev-mcp.html)
- [Salesforce AI Skills for Scratch Orgs](https://developer.salesforce.com/docs/platform/sfdx-dev/guide/sfdx-dev-scratch-orgs-ai-skills.html)
- [Overview of the Salesforce Development Plugin](https://developer.salesforce.com/docs/platform/salesforce-skills-plugins/guide/salesforce-development-overview.html)
- [Introduction to Agentforce Vibes for Admins](https://admin.salesforce.com/blog/2025/introduction-to-agentforce-vibes-for-salesforce-admins)
- [Use Agentforce Vibes in a Scratch Org](https://developer.salesforce.com/docs/platform/agentforcevibes/guide/afv-scratch-orgs.html)
- [How the AgentExchange Security Review Works](https://developer.salesforce.com/docs/platform/isvforce/guide/security-review-how-it-works.html)
- [AppExchange Security Review overview](https://developer.salesforce.com/docs/atlas.en-us.packagingGuide.meta/packageGuide/appexchange_security_review_overview.htm)
- [Trailhead: security review fee](https://trailhead.salesforce.com/en/content/learn/modules/isv_security_review/isv_security_review_fix)
- [Installing a package that isn't authorized for distribution](https://developer.salesforce.com/docs/atlas.en-us.242.0.appExchangeInstallGuide.meta/appExchangeInstallGuide/appexchange_install_notification.htm)
- [Sandbox pricing](https://www.salesforce.com/platform/sandboxes-environments/pricing/)
- [Working with Developer sandboxes and the Salesforce CLI](https://developer.salesforce.com/blogs/2020/07/how-to-work-with-developer-sandboxes-and-the-salesforce-cli-part-1-of-2.html)
- [Security updates to the "Use Any API Client" permission](https://help.salesforce.com/s/articleView?id=005228838&language=en_US&type=1)

Other products:
- [Clientell: AI Salesforce deployments](https://www.getclientell.com/ai-salesforce-deployments)
- [Working with the Gearset agent](https://docs.gearset.com/en/articles/16119008-working-with-the-gearset-agent)
- [SF Agent security](https://www.sfagent.dev/security)
- [buildvia.ai product](https://buildvia.ai/product)
- [Clientell: Salesforce AI agents](https://www.getclientell.com/salesforce-ai-agents)
- [Clientell on G2](https://ai.g2.com/marketplace/tools/clientell)
- [SF Agent](https://www.sfagent.dev/)
- [Romy](https://withromy.ai/)
- [Copado Robotic Testing CLI](https://developer.copado.com/guides/robotic-testing)
- [Cursor's agents using a computer](https://cursor.com/blog/agent-computer-use)
- [Devin: testing and recordings](https://docs.devin.ai/work-with-devin/testing-and-recordings)
- [GitHub Copilot's browser](https://blog.github.com/changelog/2025-07-02-copilot-coding-agent-now-has-its-own-web-browser/)
- [buildvia.ai](https://buildvia.ai/)
- [Gearset launches Cam](https://www.prweb.com/releases/gearset-launches-cam-the-ai-agent-that-helps-salesforce-teams-accelerate-development-without-sacrificing-control-302868670.html)
- [Copado releases Agentia](https://siliconangle.com/2026/04/14/copado-releases-agentia-context-aware-ai-agent-devops-solution-salesforce/)
- [Copado's headless Agentia](https://siliconangle.com/2026/09/14/copado-extends-agentia-agentic-ai-devops-platform-for-salesforce-with-headless-automation/)
- [Sweep's multi-org agent](https://itbrief.news/story/sweep-unveils-multi-org-agent-to-tame-salesforce-sprawl)

Reviews and platform risk:
- [A third-party AppExchange review provider (AI and MCP reviews)](https://appxsecurity.com/services/appexchange-security-review)
- [Salesforce changes Slack API terms to block bulk data access for LLMs](https://www.computerworld.com/article/4005509/salesforce-changes-slack-api-terms-to-block-bulk-data-access-for-llms.html)
