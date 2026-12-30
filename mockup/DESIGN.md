# Vramless desktop: mockup design

A clickable mockup of a desktop app for Vramless, with opencode as the agent under it. Nothing behind it is real: no AWS, no GitHub, no agent. Open `index.html` in a browser.

The real app has gone further since (D47 in `docs/decisions.md`): a faint light behind a conversation, the main buttons in the logo's blue, a line for what the agent thinks, and a box with the task at a glance.

**The feel:** a professional tool. Everything is black, white and gray. **What makes it Vramless:** the GPU is always at the bottom left, `init` is one screen, `up` and `down` are one button, and `cost` is a chart.

**Simple comes first.** One primary button per screen. No icon without a label or tooltip. If something doesn't help the person decide or act, leave it out.

## Frame

Desktop only: made for a window of 1000 px or more. Pure black, hairlines, tight corners.

- **Sidebar.** Search (`Ctrl K`), a filter (all, needs you, working) and New task. Pull requests and Issues, with how many are open. Then a tree: each project is its name and an arrow that folds it, with its tasks on a thin line under it. A project has no logo and no color. A task takes two lines: its title and time, or "Approve" when it waits for the person; then its branch, a terminal mark while a command runs, its pull request or its changes, and the model's logo. Tasks whose pull request is merged fold into "1 merged" at the end of their project.
- **GPU card.** The bottom of the sidebar is the GPU and nothing else: its state, tier and region, Start or Stop, a meter, what today cost (opens Usage) and a gear for Settings. The meter's cells fill while the GPU starts and empty as the idle time runs out. When the GPU is off, the meter goes away.
- **Header.** The project and the task in one line, its pull request, then the buttons for the terminal (`Ctrl J`) and the changes. A pull request is created in the panel, under Pull request.
- **Tool calls and commands.** One light gray line each, with a soft glow. A light moves over the text while one runs. A click opens it: the code that was read, the search results, the change or the output of the command.
- **Message box.** Build or Plan at the left, the model and its logo at the right. Under it: effort, permissions, branch and cost.
- **Menus** are the app's own, never the system's: a check on the current choice and a line that explains each one. Arrow keys, Enter and Escape work.

**Effort** is Low, Medium or High. Vramless passes it to Kimi and GLM models on Bedrock today (`internal/backend/bedrock/convert.go`), and the other models ignore it, so the real app needs work for its own GPU models or must hide it for them.

**Permissions** are opencode's, as three choices: ask for everything, ask before commands (the default), full access. "Always allow" on an approval allows that one command, not everything.

## Type

Geist for the interface and Geist Mono for code: file names and commands in tool calls, diffs, output and the terminal. They are one family, so they sit well on the same line. Code is 12 px on a 20 px line, with no ligatures. In a diff the changed lines are bright and the others are gray.

Both are in `fonts/`, so the app looks the same on every computer and asks no server for them. They come from npm `geist` 1.10.0, under the SIL Open Font License (`fonts/LICENSE.txt`, which must stay with them).

## Color

Color is only for what carries meaning. Buttons, links, switches, task states and the usage chart are gray or white. Text keeps a contrast of at least 4.5:1.

- **Diffs and checks:** green and red.
- **Pull requests:** green when open, purple when merged.
- **GPU:** green when ready, blue while it starts, amber when it stops or AWS takes it back, gray when off. The setup's placement scores use the same green and amber.
- **A running command:** a teal terminal mark.
- **Models:** the logo beside the model's name at the bottom right of a task, and on each task in the sidebar. A frontier model has none yet.

**Add a model's logo:** add `logos/<brand>.svg`, then the brand to `brands` and to the model in `data.js`. The Qwen and Muse marks come from lobe-icons (MIT, npm `@lobehub/icons-static-svg` 1.107.0), made a little lighter to read on black, and are trademarks of their owners.

## Views

| View | Replaces | What it does |
|---|---|---|
| Setup | `vramless init`, `scores` | One screen: a grid of GPUs and regions, "Keep my data in Canada", the model, and who answers while the GPU starts. Then Start, straight to a new task. |
| Task | opencode | The conversation. Tool calls are quiet lines. An approval sits above the message box: Deny, Always allow, Allow. The box holds Build or Plan and who answers now. A message starts the GPU when it is off. |
| Changes, Pull request | | The panel: diffs by file, and a pull request made from the task. |
| New task | | The message box alone, a project, and open issues to start from. |
| GitHub | | Issues and pull requests, each one click from its task. |
| Usage | `cost` | Three figures, one chart by day (GPU and frontier), the same numbers as a table, and the cost by task. |
| Settings | | GPU, idle time, frontier model, AWS profile, permissions, effort, and two mockup buttons: show a Spot reclaim, start over. |

**What stays in the background.** The account, quota and opencode checks, the AWS setup and the start steps. The app shows one only when it fails and needs the person. That case isn't drawn in the mockup yet; the likely one is a new account with no GPU quota.

**Regions.** The grid shows AWS's Spot placement score and highest Spot price for each GPU in each region (`vramless scores`). A cell takes the best of the GPU types the model can run on, and its tooltip lists each type. The app selects the best region for Budget at first, and the person confirms it with Start; it never moves a GPU to another region by itself (D35). A score under 5 comes with a better choice.

**Canada.** One switch: only Montreal, and only frontier models with a route that stays in Canada (`routing: country`). A new account can't call one of those without asking AWS, so the switch turns the frontier model off.

## Numbers

Every number comes from `data.js` or is computed from it. Tiers, models, placement scores and prices are real and name their source file. Tasks, issues, usage and the account are made up, and Usage and Settings say so.

## Code

Plain HTML, CSS and JavaScript: no framework, build, dependency or network request. It works from `file://`.

- `app.js`: the state, drawing, the terminal and the pretend GPU. A view returns `{ title, project, mark, actions, toggle, body, panel }` and the frame draws it.
- `sidebar.js`: the sidebar and the model logos. `tokens.css`: the colors and sizes.
- `VR.set(patch)` changes the state and draws everything again; focus, caret and scroll come back.
- `views/*.js`: one file for each view. `views.css` styles them, `app.css` the frame and shared parts.
- The browser keeps the setup (`localStorage`). Settings → Start over clears them.
- `screens/`: a PNG of each step of the setup, the settings and the main screens.
