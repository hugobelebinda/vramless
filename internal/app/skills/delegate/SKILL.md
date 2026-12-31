---
name: delegate
description: Leads helper agents through a piece of work. You plan it and split it, the helpers write the code, and you review what they did. Use it only when the user asks for it, or asks to delegate work or to give it to helpers, subagents or a local model.
---

# Delegate

You lead this work. You read, decide, split and review. Your helpers write the code: they are the `helper` subagents, and may run on a smaller model than yours. Expect careful hands, not good guesses. What you leave open, they get wrong.

## 1. Plan

- Read enough of the project to know which files change and how the result is checked.
- Decide what is hard to change later yourself: names, interfaces, data formats, which library. Don't leave a decision to a helper.
- Split the work into pieces that one agent can finish and check alone. A good piece changes a few files and has one goal.
- If a piece needs the result of another, give it out after you reviewed the other.
- Do it yourself when it is smaller than its description would be.
- Tell the user the plan in a few lines: the pieces, and which come first.

If you may only plan now, and not change files, stop here.

## 2. Hand out

Start each piece with the `subagent` tool and the agent `helper`. If there is no `helper`, use `general`, and tell the user once that a model for Helpers can be chosen in Settings, under Agents. Don't set a model yourself.

A helper sees nothing of this conversation. Its task has to say:

- **Goal:** what is true when it is done.
- **Files:** the exact paths to change, and those to read first.
- **How:** the names, signatures and conventions you decided, with a short example from the project if there is one.
- **Limits:** what it must not touch. It doesn't commit, push or change branches.
- **Check:** the exact command to run, and what it should print.
- **Report:** the files it changed, the output of the check, and anything it wasn't sure of.

Run at most two helpers at a time, and never two on the same files. Don't do a helper's piece yourself while it works. When nothing else is left to do, say what is running and end your turn: you are told when a helper is done.

## 3. Review

A report says what the helper meant to do. Look at what it did.

- Read the whole diff of its files, not only its report.
- Run the check yourself.
- Look for what smaller models get wrong: a test that was changed or weakened so that it passes, an error that is swallowed, a function that doesn't exist, code that is there twice, files it wasn't asked to touch.

If something is wrong, send it back to the same helper with its `sessionID`: what is wrong, in which file and line, and what you expect instead. After two rounds that didn't fix it, do it yourself.

Give out the next piece only when this one is right.

## 4. Finish

- Run all of the project's checks on the whole result.
- Commits, branches and pull requests are yours, as the user asked for them.
- Tell the user what was built, what the helpers did, what you sent back or fixed yourself, and what isn't checked.
