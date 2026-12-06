---
name: save-what-worked
description: Turn a multi-step task that worked into a reusable skill, with placeholders
---

Use after you finish a task of four or more steps that could come up again, or when a skill you followed was wrong.

1. Offer first, in one line: "Want me to save this as a skill called <name>?" Do nothing more until they say yes.
   `skill_save` asks for approval too, because a saved skill steers every later conversation.
2. Write it for someone who has not seen this conversation. Sections: **When to use it**, **Inputs** (what changes each
   time), **Steps** (the tools to call, in order, and what to check after each), **Pitfalls** (what went wrong here).
3. Put every part that changes in {placeholders} ({recipient}, {folder}, {date}) and list them under Inputs. Leave out
   everything specific to this one time: names, addresses, amounts, dates, file paths.
4. Never put a password, key, token or card number in a skill, even one the user gave you for this task.
5. Keep it short: a skill is read every time it is used. `skill_view` the old one first if you are fixing it, then save the
   whole revised text.

Pitfalls: saving a task that will not recur; a skill that is a transcript of what happened instead of what to do; a
skill that tells future-you to skip a confirmation the user wanted.
