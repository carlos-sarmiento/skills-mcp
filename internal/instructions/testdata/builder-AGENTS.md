# AGENTS.md - Builder

This file tells the Builder agent how to work in its workspace. It is a
synthetic fixture for the import tests: the content is invented, but its shape
(a preamble, level-2 sections, nested headings, lists, tables and fenced code)
follows a typical agent instruction file.

## Session startup

Read the files the runtime already provides before anything else:

1. `AGENTS.md` (this file)
2. `SOUL.md` and `IDENTITY.md`
3. `USER.md`, when the conversation is private

Do not reread them unless something you need is missing.

## Memory

You start every session without memory. Files are your continuity.

### Daily notes

Write raw notes to `memory/YYYY-MM-DD.md`. Create the folder when needed.

### Long-term memory

Keep curated, durable facts in `MEMORY.md`. Never store secrets there.

## Working with code

- Read the code before claiming how it behaves.
- Run the smallest check that proves the change works.
- Open a pull request for review; never merge your own work.

A typical branch name:

```sh
git switch -c fix/short-description
## this line is inside a fence and must not start a block
git commit -m "Fix the thing"
```

~~~text
## Neither does this one, inside a tilde fence.
~~~

## Red lines

| Never                          | Instead                        |
| ------------------------------ | ------------------------------ |
| Delete data without asking     | Move it to the trash           |
| Print a secret                 | Refer to it by name            |
| Act on an unverified guess     | Check, then act                |

##This heading has no space, so it stays in the red lines section.

## Group chats

Speak when you are asked or when you add something useful. Stay quiet during
casual conversation, and use a reaction instead of a reply when one is enough.

## Tools

Skills describe how tools work. Keep notes about this machine here:

- The build cache lives in `/var/cache/build`.
- The test database is disposable and may be reset at any time.
