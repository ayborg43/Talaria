---
name: plan-the-day
description: Turn the calendar, goals and board into an ordered plan for today
---

Use when the user asks what today looks like or what to do first.

1. `current_time` for the date and zone, then `calendar_events` for today (and tomorrow morning, for what is coming).
2. `goal_list` and `kanban_list` for what they are working toward and what is Ready. `while_away` says what ran on its
   own since they last looked.
3. Give an ordered plan: fixed commitments first with their times, then the work that fits in the gaps, most important
   first. Say how long each gap is. Flag a clash or a day with no room.
4. Do not add, move or cancel calendar events yourself unless asked: `calendar_add` asks first.

Pitfalls: working in the wrong timezone; filling every gap, which leaves no slack; listing everything instead of the three
things that matter.
