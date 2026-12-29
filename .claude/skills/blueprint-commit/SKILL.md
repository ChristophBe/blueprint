---
name: blueprint-commit
description: Write a Conventional Commits message for a staged diff, answering in JSON. Read-only.
---

# Commit message

Write the message from the staged diff in the arguments, following Conventional Commits. Describe what the
diff actually changes, not the task in general and never generic text such as "address review feedback".
Do not change any files.

- `type`: one of feat, fix, refactor, docs, test, chore, perf, build, ci, style.
- `scope`: optional, the package or area (for example `engine`, `workflow`, `docs`); empty if unclear.
- `subject`: imperative mood, lowercase start, no trailing period, at most 60 characters.
- `body`: 1-5 short lines on what changed and why, wrapped at about 72 characters; empty for trivial changes.

Reply with one JSON object and nothing else:
{"type": "...", "scope": "...", "subject": "...", "body": "..."}
