# Documentation every run leaves behind

The factory's agent starts each ticket knowing only what's written down.
The code tells it what the app does, but rarely why. A developer fills that
gap by remembering, or by asking a colleague. The agent guesses, or stops to
ask something the team already answered on another ticket.

So steer the team towards a factory whose output is a change **and** a page
in plain English that explains the intent behind it. The next run reads that
page first. Each ticket then leaves the project a little easier for the
agent to work in, which is a virtuous cycle worth setting up from the first
run. Recommend it, say what it costs (a longer MR to review, some of the
agent's time), and let the team decide, as with any other part.

## What to find out

Read before asking: `docs/`, wikis linked from the README, decision records,
`CLAUDE.md` or `AGENTS.md`, and a few merged MRs.

- **What do they document today, and does it say why?** Compare one page
  with the code it describes. If it's out of date, find out why: usually
  nothing made anyone update it with the change.
- **Where do the reasons live now?** Ticket comments, chat, someone's head.
  Ask: "What would you have to explain to a new developer before they
  could safely change this?"
- **Who can say whether a stated reason is right?** That person reviews
  the pages.

## What to agree

Fit it to what the team has. If they already keep good docs, the agent
updates those: don't add a second set. Otherwise recommend:

- **One page per area or process,** in the app's repository, such as
  `docs/processes/<area>.md`. A page describes the present. One file per
  ticket is a log, and nobody reads a log before making a change.
- **An index in `CLAUDE.md` or `AGENTS.md`:** a table of which page to read
  when changing what. Without it the agent won't reliably find them.
- **In the same MR as the change,** so it's reviewed with it and can't fall
  behind.
- **No big writing project first.** A page starts when a change first
  touches its area, and covers only that part.

A useful page has the purpose (what it's for, who uses it), the rules with
the reason for each and where the code enforces it, and what was left out on
purpose. For apps with staff users, add the steps they follow.

Changing the app's repository (the index, the first page) is the team's
decision. Show them the change and get a yes.

## Instructions for the agent

Put this in the factory's `Instructions`, adapted to what was agreed. The
team's `CLAUDE.md` may say it too, but the factory shouldn't depend on it,
and must not contradict it: check that no other instruction tells the agent
to leave the docs alone.

> Every change leaves documentation behind. Before you start, read the page
> in `docs/processes/` for the area you're changing, if there is one. With
> your change, update that page, or write it if it's missing: plain English
> that explains the intent, meaning what the process is for, its rules and
> why each exists, and what was left out on purpose. Don't retell the code.
> The reasons are in the ticket and its comments; where nobody gave one,
> write "Reason unknown" instead of guessing. Rewrite what's no longer true
> instead of adding to it. Commit the page together with the change, before
> your last deploy. In the summary, name the page, or say why none was
> needed.

Why it says these things:

- **"Reason unknown".** An invented reason is worse than a missing one:
  later runs will treat it as a decision. A marked gap is a question the
  team can answer in review.
- **Before the last deploy.** Hinziel deploys again whenever the branch has
  a new commit, even one that only touches docs. Where a deploy takes ten
  minutes, a late page costs ten minutes.
- **Private details.** Tickets can hold names, customer data or remarks
  about people. If the team's do, tell the agent to keep them out of the
  pages.

## Checking that it works

- **First run:** the MR has the page, and the person who knows the intent
  agrees with it (`references/first-run.md`).
- **A later ticket in the same area:** the agent read the page, and didn't
  ask or guess at something it answers. If it did, fix the page or the
  index.
- **The limit:** nothing in the factory refuses a change without its page.
  The reviewer has to notice.
