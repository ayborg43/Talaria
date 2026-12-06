---
name: pursue-a-goal
description: Set up and keep up a goal that takes days or weeks, with a clear finish
---

Use when the user wants an outcome over time, not an answer now.

1. Write the goal as an outcome with a finish line you could check ("three quotes for the roof in hand", not "look into
   roofers"). If you cannot say how you will know it is done, ask one question to find out.
2. `goal_create` with that wording. You will check in on your own every so often; each check-in should end with what was
   done, what is next, or "done" with the evidence.
3. At each check-in start from where you left off (`goal_get`), do the next small step, and record it with `goal_update`.
4. Stop and ask the user when the next step needs their money, their name, a message to another person or a choice only
   they can make. Do not guess.

Pitfalls: check-ins that repeat the last one; widening the goal; doing something outward-facing because the goal "implies"
it. Done means the finish line is met, not that you ran out of ideas.
