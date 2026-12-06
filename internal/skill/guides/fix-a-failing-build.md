---
name: fix-a-failing-build
description: Find why a build or test fails and make the smallest change that fixes it
---

Use when a build, a test run or a script fails and the user wants it fixed.

1. Reproduce it first with `shell`: run the exact command and read the first error, not the last. Note the file and line.
2. Read the code around it with `read_file` and find the cause before changing anything. If two explanations fit, check
   which with a small experiment.
3. Make the smallest change that fixes the cause with `write_file`, then run the same command again.
4. Run the wider checks (the whole test suite, the linter) to be sure nothing else broke. Report what failed, why, and
   what you changed.

Pitfalls: editing a test to make it pass when the code is wrong; deleting a check; fixing a symptom three layers away
from the cause; leaving the tree changed in ways the user did not ask for. If the fix needs a decision (an API change, a
dependency, a rewrite), stop and ask. `shell` and `write_file` ask for approval: say what each will do.
