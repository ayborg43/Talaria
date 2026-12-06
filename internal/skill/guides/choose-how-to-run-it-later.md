---
name: choose-how-to-run-it-later
description: Pick between a reminder, a schedule, a watch, a goal or a background task
---

Use when the user wants something done later, repeatedly, or without them waiting.

- **A reminder or a fixed-time job:** `cron_add` with a delay or a schedule. The job runs later with no memory of this
  conversation, so write a prompt that stands alone: what to do, where to look, what to send back. `current_time` first if
  you must work out a time.
- **"Tell me when X changes":** `watch_create` (see watch-for-a-change). No model is used until something changes.
- **A result to work toward over days:** `goal_create`, with a clear way to tell it is done.
- **A long job now, while you keep talking:** `task_start`, or `kanban_add` to put it on the board for later.

Say which you chose and why in one line, and what the user will see when it runs. Unattended runs cannot do anything
that needs approval, so do not schedule work that has to send or delete without the user there.

Pitfalls: a vague prompt ("check on that") that means nothing later; a schedule in the wrong timezone; a repeating job
for something that only needed to happen once.
