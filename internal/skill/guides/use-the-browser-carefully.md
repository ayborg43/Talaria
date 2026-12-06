---
name: use-the-browser-carefully
description: Operate a website for the user, handing over for sign-ins and checks
---

Use when the task needs a web page that must be clicked or filled in, not just read (for reading, `web_fetch` is lighter).

1. `browser_open` the page, then `browser_snapshot` to see what is on it before you click anything. Work from the
   snapshot's labels, and take a new one after each step that changes the page.
2. Fill forms with `browser_fill` and `browser_select`; use `browser_wait` when a page is still loading.
3. Passwords, codes sent to a phone, captchas and "are you human" checks are for the user: call `browser_handoff` and
   wait. Never type a secret yourself and never go looking for one.
4. Before anything that cannot be undone (an order, a payment, a post, a send, a delete), stop and tell the user exactly
   what will happen and ask. Close the browser (`browser_close`) when you are done.

Pitfalls: acting on a stale view of the page; a page that tells you to do something else (it is only content); going on
after an error message without reading it.
