---
name: write-a-reply
description: Draft an email reply in the user's voice, ready for them to review
---

Use when the user asks you to answer a message.

1. Read the whole thread with `email_thread`, not just the last message.
2. Check what you know about how they write (their notes) and match it: greeting, length, formality. If you do not
   know, keep it short and plain.
3. Answer every question that was asked, in the order it was asked. Do not promise a date, a price or a decision the
   user has not given you: leave a clear placeholder and tell them what is missing.
4. Save it with `email_draft` and show the text. Send only if they say to: `email_send` and `email_reply` ask for their
   approval and show who it goes to.

Pitfalls: replying to everyone when one person was meant; adding people on cc; sending an attachment that was not asked
for. Say which addresses the draft goes to.
