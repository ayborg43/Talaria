# Projects: AI staff working on a project

Status: plan, 2026-12-09. Nothing here is built yet.

## Goal

You create a project (for example one per startup) with a brief. Talaria proposes the staff it needs, and once you approve
them they work on it every day: each agent plans its day, works through that plan, and reports in the evening. You can
see each agent's plan, what it worked on and what it wants to do next, edit any of it, and give instructions to one agent
or the whole team.

## Defaults decided

- Each morning's plans wait for your approval. A project can be switched to start plans by itself.
- At most 16 agents per project (8 until 2026-12-11), and at most 10 projects.
- Every project must have a daily spending limit. The global limit still applies on top.
- Outward actions (sending, posting, deleting, spending) never run without you. Instead of being refused, they wait in
  the project's "Needs you" list (phase 5).
- Working hours are set per project, and an agent can have its own hours instead (for example a support agent
  covering evenings).
- Weekends are working days by default. A project can turn them off.
- Staffing picks a cheaper model for routine roles (research, support, admin) and a stronger one for demanding roles
  (developer, lead). You can change any of them before approving.
- Projects use your own connected accounts. Every send or post goes through "Needs you"; projects get no accounts of
  their own.

## How it fits what exists

Most of this already exists and is reused rather than rebuilt:

| Need | Already there | What changes |
|---|---|---|
| Staff | saved agents (`internal/persona`): instructions, model profile, read-only, tool scopes | an agent can belong to a project |
| Work items | board (`internal/kanban`), scoped by gateway and chat | each project gets its own board |
| Agents passing work on | card chains (`Card.After`, 9c214db) | handoff tool (phase 5) |
| Running work | background tasks (`cron.StartTask`), at most 3 per chat, risky tools off unless allowed | each project gets its own limit |
| Schedules | `cron` jobs with kinds (task, goal, watch) | new kinds: plan and report |
| What a run did | run log (`internal/runlog`), only the last 30 runs | a durable project journal |
| Cost | usage ledger, `provider.Label`, spending cap (`usage.Cap`) | costs labelled by project, a limit per project |
| Digest | "while you were away" | a line per project |

**The key idea: a project is a chat of its own.** Cards, tasks, the per-chat limit, run records and delivery are all
keyed by (gateway, chat). Giving each project its own chat ID on the web gateway (for example `1_000_000 + n`) means
the board, the task limit and the run records are scoped to the project with almost no new code. Results go into the
project's journal instead of your conversation. To check first: the web gateway uses a single `web.ChatID` and an
`allowed` map, so both must accept project chat IDs, and delivery must route them to the journal.

**Low memory use:** no process per agent. Everything is rows in `sessions.db` and scheduled
jobs. Agents only use memory while one of their sessions is running, and the per-project task limit bounds that.

---

## Phase 1: Projects

A project that holds a brief, a team, a board, a folder and a budget. There are no agents working yet.

**Data** (new `internal/project`, a `projects` table in `sessions.db`):

```go
type Project struct {
    ID, Name  string
    Brief     string   // what it is, its goals, what is off-limits: at most 4000 characters
    ChatID    int64    // its own chat on the web gateway: board, tasks, runs
    Status    string   // active, paused, archived
    SpendPerDay float64 // required; dollars
    AutoPlan  bool     // plans start without your approval
    MaxRunning int     // tasks at once, 1-3, default 2
    Hours     Hours    // working days and times, timezone; all seven days by default
    Created, Updated time.Time
}
```

**Work:**
- Store: CRUD, limits (10 projects, brief 4000), archive instead of delete while it has cards or agents.
- Chat routing: project chat IDs are allowed on the web scheduler. Delivery for them writes to the journal (phase 3; a
  plain list until then).
- Board: `/api/board?project=ID` uses the project's chat. The existing board UI is reused, with a project switcher.
- Folder: `workspace/projects/<id>/`. A project agent's file and shell tools start there and are fenced to it, so one
  startup's files never reach another's.
- Cost: `provider.Label.Project`, the usage ledger records it, and `usage.Cap` checks the project's daily limit before
  the global one. Past the limit the project pauses until the next day and you get a notice.
- Tools for the main agent: `project_list`, `project_create` (asks first). Changing or deleting a project stays yours.
- Web: a **Projects** tab with a list (status, today's spend, running count) and a project page with Brief, Board and
  Settings. Android: the same, under Tasks.

**Tests:** store limits, chat-ID scoping (a card on project A is not on B or on your own board), spend labels and the
per-project pause, fenced folder.

## Phase 2: Staffing

The project proposes a team from its brief, and you approve it.

**Data:** `persona.Agent` gains `Project string` (empty for your personal agents), `Role string` (a short title such
as "Marketer") and `Hours *Hours` (nil follows the project's hours). Project agents are listed under their project, not with your personal agents, and the main chat's
`delegate` doesn't offer them.

**Work:**
- `project_staff` tool, offered only in a project: proposes a roster of 1-8 agents, each with role, name, instructions,
  model profile, scopes and read-only. Models are chosen by role weight: routine roles get the cheapest configured
  profile that is marked as good enough for the work (from the profiles' "best for" notes and prices), demanding
  roles the strongest; with only one profile, everyone uses it. One approval prompt shows the whole roster and an estimated daily cost
  (agents × sessions × the average cost of a run on that model, from the ledger). Nothing is created unless you approve.
  You can untick agents or edit them before approving. "Hire one more" and "let go" stay your actions in the UI.
- "Employ the staff this needs": a button on a new project's page that runs the proposal with the brief.
- Agents' instructions get the project brief added when they run, so editing the brief changes every agent's next
  session.
- Web/Android: a **Team** section: each agent's role, model, scopes, and buttons to edit, pause or let go.

**Tests:** roster limits, approval required and shown in full, project agents not offered outside their project,
untick and edit before approving.

**Built (2026-12-09):** as above, with two changes. The proposal is asked from the project's page ("Employ the staff
this needs") or hired from the chat with `project_staff`; a project's own background work cannot hire. Staff can be
paused (their cards wait in Ready). Per-agent `Hours` moved to phase 3, where the workday uses it.

## Phase 3: The workday

Each agent plans, works and reports, and you can give instructions.

**Schedules:** each project agent gets two cron jobs on its working days (the project's, unless the agent has its own
hours), created and removed with the agent and rewritten when either's hours change:
- **Plan** (new `cron.KindPlan`, at the project's start time, staggered a few minutes per agent). The prompt is built
  fresh at run time from: the brief, the agent's role, its last report, its working notes, the project notes, unread
  instructions, and the board (its own cards and what teammates are on). Its one job is to call `plan_set`.
- **Report** (new `cron.KindReport`, at the end time). The prompt holds its cards and runs from today. Its job is to
  call `report_write`.

Work sessions need no new job: the plan's cards go to Ready, and the existing dispatcher runs them within the
project's task limit, in order, with card chains handing results on.

**New tools, only in a project agent's sessions:**
- `plan_set`: up to 5 cards for today (title, detail, after), plus a one-paragraph "why". With AutoPlan the cards go to
  Ready. Otherwise they wait in a "Proposed" state until you approve the plan.
- `report_write`: done, blocked, wants to do next (up to 5 items), questions for you. At most 2000 characters.
- `note_project` / `note_mine`: append to the shared project notes (16 KB, oldest trimmed) or the agent's own working
  notes (4 KB). This is how an agent remembers between sessions. Project agents never see your personal notes, and
  your notes never see theirs.

**Instructions:** a `project_messages` table: from you, to one agent or the whole team, with read/unread. Unread
messages are put at the top of the agent's next session prompt and then marked read. A question an agent asks in its
report shows on the project page with a reply box, and your reply becomes an instruction.

**Journal:** a `journal` table, one row per entry (plan, approved plan, task result, report, instruction, question),
by project, agent and day, kept 90 days. The run log keeps the detail of each run as now. The journal is the durable
day-by-day record.

**Cards:** `Card.Planned` (date) and a `proposed` column state before approval, kept off the dispatcher.

**Tests:** plan and report jobs follow agents being added and removed; plan prompt contents; proposed cards don't run;
approve moves them to Ready; instructions are read once; journal retention; nothing runs outside working hours or past
the budget.

**Built (2026-12-09):** as above, with three changes.
- No cron jobs per agent: the cron store holds at most 50 jobs, and ten projects of eight staff would need 160. One
  clock (`cmd/tal/workday.go`) runs on the web scheduler's tick, at most once a minute. A staff member plans once it is
  within its hours (staggered three minutes each, not in the last half hour), and reports on an approved plan from the
  end of its day for up to four hours. Each is started as an ordinary background task (`cron.Job.Session` "plan" or
  "report") only when the project has room, and only once a day (`project_plans`). Nothing starts while work is
  paused, the project is paused or archived, or its day's limit is used. Cards of staff outside their hours, or paused,
  wait in Ready.
- No new board column: a proposed card waits in Backlog with `Card.Proposed`, which the dispatcher never starts.
  Approving moves the plan's cards to Ready, and declining removes them and tells the agent why. Starting one by hand
  approves just that card.
- Staff sessions are private: they get neither your personal notes nor the memory or session_search tools. The
  instructions you send are trusted and come first. Their own notes, the project notes, the last report and the board's
  titles are written by agents, so they are labelled as such and mark the run as having read outside content.

The project page has Today (each plan with Approve and Decline, a box to tell one staff member or the whole team),
Questions for you (with a reply box), a Journal (kept 90 days), and hours and "start plans by themselves" in its
settings. A staff member can have its own hours. Android has Today and Journal tabs and the same settings.

## Phase 4: The project page

Everything you asked to see and edit, in one place.

- **Today:** for each agent: status (working on X, idle, waiting for you), today's plan with approve/edit, the card
  running now with "watch".
- **Agent page:** plan, journal (what it worked on, day by day), wants to work on next (from its last report, each with
  "add to tomorrow's plan"), working notes (editable), instructions sent and read.
- **Editing:** change, reorder or remove any planned card, change who does it, and write an instruction from any card or
  agent.
- **Team-wide:** one box to instruct everyone, the project notes (editable), spend today and this month, and a pause
  button.
- **Digest:** a line per project in "while you were away", and a notification when plans are waiting for approval.
- Android: the same screens, plus the existing board widget showing the chosen project.

**Tests:** web API tests per action, a browser check on desktop and phone width, the Android emulator.

**Built (2026-12-10):** as above, except the board widget opens the board rather than the project. Today shows each
staff member's state (working on a card, with Watch; plan waiting; idle; off; paused). A plan's cards can be moved up or
down, changed, given to someone else (with a word to them) or taken out before approval; approving takes any of that
person's waiting cards, an earlier day's too. Each staff member has a page (`#projects/<id>/<staff>`): its day, what
its last report wants to do next with "add to next plan", what waits for its next plan (given to its next plan session
and cleared once that plan is set), its working notes and the project notes (both editable), what you told it and
whether it has read it, and 14 days of its journal. The project head shows this month's spending. A plan that waits
sends a notification; the "while you were away" digest has a line per busy project. Android has the same, and a
project's Brief tab can put it on the board widget.

## Phase 5: Teamwork and "Needs you"

Agents work together, and outward actions wait for you instead of failing.

- **Handoff** (step 2 of the agent-to-agent plan): `card_handoff` gives a follow-up card to a teammate in the same
  project, as a card that runs after the current one. It lands in Proposed unless the project is AutoPlan. At most 3
  per card, chains at most 5 deep, never inherits risky permission.
- **Lead (optional):** one agent per project can be marked lead. Its plan runs first and can suggest cards to
  teammates, which arrive as proposals in their plans.
- **Needs you:** when a project task calls a tool that needs approval (send an email, post, push code, pay), it stops
  that step, records the exact call in a `pending_actions` table and carries on with what it can. The project page
  lists each request with its arguments. Approve runs exactly that call later, as a follow-up of the same run (the
  same "after outside content" rules apply). Refuse tells the agent at its next session. Nothing pending is run after
  7 days.
- Reports from teammates are marked as other agents' work, as card chain reports already are.

**Tests:** handoff limits and project boundary; a pending action is recorded rather than run, runs only on approval,
runs exactly as recorded, expires.

**Built (2026-12-10):** as above, with these choices.
- `card_handoff` is offered in a staff member's card sessions. It may hand to anyone on the staff, itself included.
- The lead is chosen on the Team card. The others wait for the lead's plan for half an hour at most. Approving the
  lead's plan starts only the lead's own cards; the cards it planned for others wait in their own plans.
- Needs you uses the agent's existing `Defer` hook: a project task (unless it was given leave to act freely) keeps a
  call that needs approval in `project_actions` (at most 20 waiting, the same call kept once) and carries on. What
  needs approval follows the permission setting: with "ask only before deleting or posting", writing a file in the
  project's folder runs without asking. Allowed calls are run by the workday clock as soon as the project has room, in
  a background task that asks no model and runs the call exactly as kept, once; the staff member is told the outcome
  at its next session. Refused ones are told with your reason. The page shows what the call does, never its raw
  arguments, and warns when it was asked after reading outside content. Requests wait a week; settled ones are kept a
  month.

## Phase 6: Many startups

- Templates: "SaaS startup", "content business" and so on, as a starting brief plus roster, for a quick start.
- Cross-project overview: every project's status, spend and waiting approvals on one screen.
- Export a project (brief, team, notes, journal) to move it or share it.

**Built (2026-12-11):**
- **Templates:** SaaS startup, content business, online shop and services agency (`internal/project/templates.go`), each
  a brief with blanks in [square brackets] and three or four staff weighted routine or demanding. Picking one on New
  project fills the brief, which cannot be saved while a blank is left; once the project is made, the template's staff
  wait as an ordinary proposal to change or hire (`propose_staff` with `template`, which asks no model). On Android the
  Team tab also offers each template's staff.
- **Overview:** with two or more open projects, the Projects list starts with a table: status, today's spending against
  the limit, this month, staff and what is running, and what waits for you (calls to allow, planned cards, questions,
  cards to review), with totals. Each project's row says the same.
- **Export and import:** `GET /api/projects/<id>/export` downloads its brief, settings, staff (with their weight, model
  and own notes), the project notes, the lead and the newest 1,000 journal lines, passed through the scrubber. It
  leaves out the board, the files, spending and Needs you. `POST /api/projects/import` (8 MB at most) makes a new
  project from it, **paused**, because its brief and instructions steer the staff; a repeated name gets "(2)", a model
  this machine lacks is chosen again by weight, journal lines older than 90 days are dropped, and a roster that cannot
  be hired makes nothing.
- **In the chat (2026-12-11):** `project_create` takes `template`; the model fills in the template's brief from what
  you said, and a call with no brief or a [blank] left is refused before you are asked, with the template's brief and
  what to ask you. `project_staff` takes `template` to propose that template's staff as they are. Both now ask you
  first in every permission mode (a new risk, "spends money every day"): before this, the default mode, which asks only
  before deleting and posting, let the chat make a project and hire staff without asking. Imports are page-only.

---

## Decided questions (2026-12-09)

1. **Hours:** per project, and an agent can override them.
2. **Weekends:** on by default; a project can turn them off.
3. **Models:** cheaper for routine roles, stronger for demanding ones, editable before approving.
4. **Accounts:** your own connected accounts, every outward action through "Needs you". No per-project accounts.

## Risks

- **Cost:** many agents × sessions × days adds up, and weekends on by default means seven working days a week. The per-project budget, the estimate shown at hiring, and the
  approve-the-plan default are the main controls.
- **Agents feeding each other mistakes:** one agent's wrong report becomes another's input. Reports are marked as
  information, not instructions, and the daily plan approval is your checkpoint.
- **Prompt injection:** a page an agent reads could try to steer the team. The existing "after outside content" rules
  apply to every project run, and outward actions always go through "Needs you".
- **Scale of change:** phases 1-3 touch cron, kanban, persona, web, usage and Android. Each phase ships with its own
  tests and a live run with a fake model before the next starts.
