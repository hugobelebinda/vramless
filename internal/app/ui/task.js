// A task: the conversation, the message box, the changes and the pull request.
// The page a new task starts from is here too.
(() => {
  const S = VR.state, h = VR.h, I = VR.icon;
  const EDITS = ["edit", "write", "patch", "multiedit"];
  const ICON = { read: "eye", edit: "edit", write: "edit", patch: "edit", multiedit: "edit", grep: "search", glob: "search", search: "search", code_search: "search", websearch: "search", webfetch: "external", shell: "terminal", bash: "terminal", subagent: "agents" };

  // ---- the agent's text: paragraphs, fenced code, inline code, bold, "- " lists.
  // DOM-built; links stay plain text. Server text only ever goes in as text nodes.
  const inline = s => {
    const out = [], re = /(\*\*[^*]+\*\*|`[^`]+`)/g;
    let last = 0, m;
    while ((m = re.exec(s))) {
      if (m.index > last) out.push(s.slice(last, m.index));
      const tok = m[0];
      out.push(tok.startsWith("**") ? h("b", {}, tok.slice(2, -2)) : h("code", {}, tok.slice(1, -1)));
      last = m.index + tok.length;
    }
    if (last < s.length) out.push(s.slice(last));
    return out;
  };
  const renderText = VR.renderText = text => {
    const lines = String(text || "").replace(/\r/g, "").split("\n"), out = [];
    let i = 0;
    while (i < lines.length) {
      const line = lines[i];
      if (line.trim() === "") { i++; continue; }
      if (line.startsWith("```")) { // a fenced code block
        const body = [];
        for (i++; i < lines.length && !lines[i].startsWith("```"); i++) body.push(lines[i]);
        i++;
        out.push(h("pre", {}, body.join("\n")));
        continue;
      }
      const mark = /^\s*(?:[-*]|(\d+)[.)]) +/, first = line.match(mark);
      if (first) { // a list
        const items = [];
        for (; i < lines.length && mark.test(lines[i]); i++) items.push(h("li", {}, inline(lines[i].replace(mark, ""))));
        out.push(h(first[1] ? "ol" : "ul", {}, items));
        continue;
      }
      const head = line.match(/^#{1,6} (.*)/);
      if (head) { out.push(h("p", {}, h("b", {}, inline(head[1])))); i++; continue; }
      const para = []; // a paragraph of plain lines
      for (; i < lines.length && lines[i].trim() !== "" && !lines[i].startsWith("```") && !/^(\s*([-*]|\d+[.)]) +|#{1,6} )/.test(lines[i]); i++) para.push(lines[i]);
      out.push(h("p", {}, inline(para.join("\n"))));
    }
    return out;
  };

  const MOST = 400; // lines of one result; the rest is counted
  // Numbered lines: of a file, or of a change.
  const lines = list => h("div", { class: "diff" }, list.slice(0, MOST).map(l =>
    h("div", { class: l.k === "+" ? "p" : l.k === "-" ? "m" : "" },
      h("span", {}, l.k === "-" ? l.old : l.now), h("span", {}, l.k === "-" ? "−" : l.k), h("code", {}, l.text))));
  const more = n => n > MOST && h("div", { class: "more" }, `${n - MOST} more lines`);
  // Output: the command stands out, places in files line up, passed checks are green.
  function output(all) {
    const at = l => l.match(/^(\S+:\d+) {2}(.*)$/), shown = all.slice(0, MOST), wide = Math.min(60, Math.max(0, ...shown.map(l => at(l) ? at(l)[1].length : 0)));
    return h("pre", {}, shown.map((l, i) => [i > 0 && "\n", at(l) ? [h("span", { class: "loc" }, at(l)[1].padEnd(wide + 2)), at(l)[2]] : i === 0 && l.startsWith("$ ") ? [h("span", { class: "loc" }, "$ "), h("b", {}, l.slice(2))]
      : /^\s*✓/.test(l) ? [l.slice(0, l.indexOf("✓")), h("span", { class: "good" }, "✓"), l.slice(l.indexOf("✓") + 1)] : l]));
  }

  // One line for each tool call or command. It opens to show the code, the change or the output.
  function toolRow(t, p) {
    const later = p.name === "subagent" && S.working[(p.state.metadata || {}).sessionID]; // it works on after its call has ended
    const dir = VR.dirOf(t), { verb, what } = VR.toolTitle(dir, later ? { ...p, state: { ...p.state, status: "running" } } : p), r = VR.toolResult(dir, p), d = VR.toolDelta(p), open = !!S.toolOpen[p.id];
    const running = later || ["streaming", "running"].includes(p.state.status);
    return h("div", { class: "call" + (running ? " running" : "") },
      h("button", { class: "tool", "data-key": "tool-" + p.id, "aria-expanded": String(open), onclick: () => VR.set({ toolOpen: { ...S.toolOpen, [p.id]: !open }, hold: true }) },
        I(r.error != null ? "x" : ICON[p.name] || "file", 14), h("span", { class: "name cut" }, verb, what && " ", what && h("code", {}, what)),
        d ? VR.delta(d.a, d.d) : r.detail && h("span", { class: "faint", style: "white-space:nowrap" }, r.detail), h("span", { class: "turn" }, I("chevron-right", 13))),
      open && h("div", { class: "result", tabindex: 0, role: "region", "aria-label": verb + " " + what, "data-scroll": "result-" + p.id },
        r.error != null ? h("pre", {}, r.error) : r.files ? r.files.map(f => { const l = VR.parsePatch(f.patch); return [r.files.length > 1 && h("pre", {}, h("b", {}, VR.relPath(f.file, dir))), lines(l), more(l.length)]; })
          : r.lines ? [lines(r.lines), more(r.lines.length)] : r.out && r.out.length ? [output(r.out), more(r.out.length)] : h("pre", {}, running ? "Working" : "Nothing to show")));
  }

  // What went wrong with the model, in opencode's own words.
  const problem = e => e.type === "aborted" ? h("p", { class: "faint", style: "font-size:var(--md)" }, "Stopped")
    : h("p", { class: "err" }, e.message || "The agent stopped with an error.");
  const total = list => [list.reduce((n, f) => n + (f.additions || 0), 0), list.reduce((n, f) => n + (f.deletions || 0), 0)];

  // One sentence of what the agent thinks, under everything else. A sentence stays long enough
  // to be read, however fast the model is.
  const STAYS = 1800;
  const seen = { task: null, text: "", at: 0, turn: false, timer: 0 };
  function thought(t) {
    const text = VR.thoughtOf(t), left = seen.at + STAYS - Date.now();
    clearTimeout(seen.timer);
    if (seen.task === t.id && seen.text && text && text !== seen.text && left > 0) seen.timer = setTimeout(() => VR.set({}), left);
    else if (seen.task !== t.id || text !== seen.text) Object.assign(seen, { task: t.id, text, at: Date.now(), turn: !seen.turn });
    return seen.text;
  }

  // The conversation, oldest first. Consecutive tool lines are one group.
  function flow(t) {
    const out = [];
    const waits = t.asks[0] && t.asks[0].source;
    let tools = null, openText = false;
    const add = el => { tools = null; out.push(el); };
    for (const m of t.msgs) {
      if (m.kind === "user") { add(h("div", { class: "you" }, m.text)); continue; }
      for (const p of m.content) {
        if (p.type === "reasoning" || (waits && p.id === waits.id)) continue; // reasoning is one line at the end; the card shows what waits
        if (p.type === "text") { openText = openText || p.open; if (p.text.trim()) add(h("div", { class: "msg" }, renderText(p.text))); continue; }
        if (!tools) out.push(tools = h("div", { class: "tools" }));
        tools.append(toolRow(t, p));
      }
      if (m.error) add(problem(m.error));
    }
    const last = t.msgs[t.msgs.length - 1];
    if (t.error && !(last && last.error)) add(problem(t.error));
    // While the agent runs: what it thinks. The light moves over it when nothing else moves.
    const movingTool = t.msgs.some(m => m.content && m.content.some(p => p.type === "tool" && ["streaming", "running"].includes(p.state.status)));
    if (t.running && !t.asks.length && !openText) {
      const thinks = t.retry ? "" : thought(t);
      if (thinks) add(h("div", { class: "thought" + (movingTool ? "" : " working") + (seen.turn ? " turned" : ""), title: thinks }, I("brain", 15), h("span", { class: "name" }, thinks)));
      else if (!movingTool) add(h("div", { class: "working" }, h("span", { class: "name" }, t.retry ? VR.retryText(t) : t.step || "Working")));
    }
    if ((!t.running || t.asks.length) && S.changes.length) add(h("button", { class: "changed", onclick: () => VR.set({ panel: "changes" }) },
      h("span", { class: "grow" }, S.changes.length === 1 ? "1 file changed" : S.changes.length + " files changed"), VR.delta(...total(S.changes)), I("chevron-right", 14)));
    return h("div", { class: "flow", "data-scroll": "flow-" + t.id }, h("div", {}, out));
  }

  // ---- the task at a glance, at the top right while the side panel is closed: its branch, changes,
  // pull request and subagents. Always there for the drawing, so that the conversation keeps its place.
  const AGENTS = 3; // the rest is counted
  function glance(t) {
    const branch = VR.branchOf(S, t), p = VR.pullOf(S, t), n = S.changes.length, agents = VR.agentsOf(S, t), busy = agents.filter(a => a.state === "running").length;
    if (S.panel || !(branch || p || n || agents.length)) return h("aside", { class: "glance none" });
    const checks = p && p.state === "open" ? p.checks : [], failed = checks.filter(c => c.state === "fail").length, wait = checks.some(c => c.state !== "fail" && c.state !== "pass");
    // A subagent's line leads to its call in the conversation, opened.
    const show = a => { VR.set({ toolOpen: { ...S.toolOpen, [a.id]: true }, hold: true }); requestAnimationFrame(() => requestAnimationFrame(() => document.querySelector(`[data-key="tool-${CSS.escape(a.id)}"]`)?.scrollIntoView({ block: "center" }))); };
    return h("aside", { class: "glance", "aria-label": "This task at a glance" },
      branch && h("div", { class: "line", title: `${branch}, ` + (VR.within(VR.dirOf(t), S.info && S.info.copies) ? "in this task's own copy of the project" : "in the project's folder") }, I("git-branch", 14), h("span", { class: "grow cut" }, branch)),
      n > 0 && h("button", { class: "line", title: "Show the changes", onclick: () => VR.set({ panel: "changes" }) }, I("file", 14), h("span", { class: "grow cut" }, n === 1 ? "1 file" : n + " files"), VR.delta(...total(S.changes))),
      p && h("button", { class: "line", title: `${p.title}: ${p.draft && p.state === "open" ? "draft" : p.state}` + (failed ? `, ${failed} failed` : checks.length && !wait ? ", all checks passed" : checks.length ? ", checks running" : ""), onclick: () => VR.set({ panel: "pr", confirm: null }) },
        h("span", { class: "pr " + p.state }, I("git-pull", 14)), h("span", { class: "grow cut" }, p.title), h("span", { class: "faint num" }, "#" + p.n),
        checks.length > 0 && h("span", { class: failed ? "bad" : wait ? "faint" : "good" }, I(failed ? "x" : wait ? "clock" : "check", 13))),
      agents.length > 0 && h("div", { class: "agents" },
        h("div", { class: "line top" }, I("agents", 14), h("span", { class: "grow" }, "Subagents"), h("span", { class: "faint num" }, busy ? `${busy} working` : agents.length)),
        agents.slice(0, AGENTS).map(a => h("button", { class: "line one", title: `${a.name}: ${{ running: "working", done: "done", failed: "didn't finish" }[a.state]}`, onclick: () => show(a) },
          a.state === "running" ? h("span", { class: "spin" }) : h("span", { class: a.state === "done" ? "good" : "bad" }, I(a.state === "done" ? "check" : "x", 13)), h("span", { class: "grow cut" }, a.name))),
        agents.length > AGENTS && h("div", { class: "line one faint" }, h("span", { style: "width:13px" }), `${agents.length - AGENTS} more`)));
  }

  // ---- the approval card, above the box, for the permission this task waits on.
  function ask(t) {
    const req = t.asks[0];
    if (!req) return null;
    const dir = VR.dirOf(t), save = (req.save || []).join(", ");
    const tool = t.msgs.flatMap(m => m.content || []).find(p => p.type === "tool" && req.source && p.id === req.source.id), input = (tool && tool.state.input) || {};
    const what = req.action === "shell" ? input.command || (req.resources || []).join(" ") : (EDITS.includes(req.action) ? "Edit " : req.action + " ") + (req.resources || []).map(r => VR.relPath(r, dir)).join(" ");
    const why = input.description || (req.action === "shell" ? (input.workdir && !VR.sameFolder(input.workdir, dir) ? "Runs in " + VR.shortPath(input.workdir, S.info && S.info.home) : (VR.within(dir, S.info && S.info.copies) ? "Runs in this task's copy of " : "Runs in ") + VR.base(VR.projectOf(S, t) || dir)) : EDITS.includes(req.action) ? "Changes this file" : { external_directory: "Outside this project's folder", webfetch: "Opens a page on the internet", websearch: "Searches the internet" }[req.action] || "Needs your permission");
    return h("div", { class: "ask", role: "group", "aria-label": "Approval" },
      h("div", { class: "grow" }, h("code", { class: "mono" }, what), h("div", { class: "muted", style: "font-size:var(--sm)" }, why)),
      h("div", { class: "row" },
        h("button", { class: "btn plain", onclick: () => VR.reply(t, req, "reject") }, "Deny"),
        save && h("button", { class: "btn", title: "Never ask again in this project for: " + save, onclick: () => VR.reply(t, req, "always", save) }, "Always allow"),
        h("button", { class: "btn primary", onclick: () => VR.reply(t, req, "once") }, "Allow")));
  }

  // ---- the message box. Enter sends, Shift+Enter is a new line. While the agent works
  // and the box is empty, the button stops it.
  const idOf = m => m ? m.providerID + "/" + m.id : null;
  function modelOptions() {
    const g = VR.modelGroups(S.setup, S.models), option = (group, name, sub, brand) => m => ({ id: idOf(m), group, name: name(m) || m.name || m.id, sub: sub(m), logo: brand(m) || VR.brand(m.id) });
    const own = m => VR.ownModel(S.setup, m), bed = m => VR.bedrockOf(S.setup, m), front = m => m.providerID === "vramless" && S.setup && S.setup.frontier.find(f => f.served === m.id || f.id === m.id);
    return [...g.vramless.map(option("Vramless", m => (own(m) || {}).family || (bed(m) || front(m) || {}).name,
      m => own(m) ? "Your GPU" : bed(m) ? "Amazon Bedrock, on your AWS bill" + (bed(m).ready ? "" : ". Needs a request to AWS") : "Frontier model", m => (own(m) || {}).brand)),
    ...g.opencode.map(option("opencode", () => null, m => m.providerID === "opencode" ? "Hosted by opencode: your code leaves this computer" : (m.providerName || m.providerID) + ", from your opencode settings", () => null))];
  }
  function box(t, key, placeholder, onSend, under) {
    const value = S.drafts[key] || "", agent = t ? t.agent || "build" : S.newAgent, model = t ? t.model || S.defaultModel : VR.newModel(), who = VR.answers(S, model);
    const go = async () => {
      const text = (S.drafts[key] || "").trim();
      if (!text || !onSend) return;
      S.drafts[key] = ""; // at once: a second Enter must not send it twice
      VR.set({});
      try { await onSend(text); }
      catch { if (!S.drafts[key]) S.drafts[key] = text; } // the caller shows the error; the text comes back
      VR.set({});
    };
    const effort = t ? (t.model && t.model.variant) || "default" : S.prefs.effort;
    const access = t ? VR.accessOf(t.permissions) : S.prefs.access;
    return [h("div", { class: "box" },
      h("textarea", { rows: 1, "data-key": "box-" + key, "aria-label": "Message", placeholder, value,
        oninput: e => { S.drafts[key] = e.target.value; VR.set({}); },
        onkeydown: e => { if (e.key === "Enter" && !e.shiftKey && !e.isComposing) { e.preventDefault(); go(); } } }),
      h("div", { class: "tools-row" },
        VR.seg("Mode", [["build", "Build"], ["plan", "Plan"]], agent, v => VR.setAgent(t, v)), h("span", { class: "grow" }),
        VR.menu({ key: "model", label: "Model", title: who.why, who: true, text: who.text, aside: who.now && who.now + " for now", logo: who.logo, value: idOf(model),
          options: modelOptions(),
          pick: v => { const m = S.models.find(x => idOf(x) === v); VR.setModel(t, { providerID: m.providerID, id: m.id }); } }),
        t && t.running && !t.asks.length && !value.trim() ? h("button", { class: "send", "aria-label": "Stop", title: "Stop the agent", onclick: () => VR.stopTask(t) }, I("stop", 16))
          : h("button", { class: "send", "aria-label": "Send", title: "Send (Enter)", disabled: !value.trim() || !onSend, onclick: go }, I("arrow-up", 16)))),
      h("div", { class: "under" }, VR.effortMenu(model, effort, v => VR.setEffort(t, v)), VR.accessMenu(true, access, v => VR.setAccess(t, v)), under)];
  }

  // ---- the right panel
  function changes() {
    if (!S.changes.length) return h("p", { class: "note", style: "padding:10px 18px" }, "No changes yet.");
    return S.changes.map(f => {
      const shut = !!S.closed[f.file], l = shut ? [] : VR.parsePatch(f.patch), at = f.file.split("/");
      return [h("button", { class: "file", "aria-expanded": String(!shut), title: f.file, onclick: () => VR.set({ closed: { ...S.closed, [f.file]: !shut } }) },
        h("span", { class: "faint" }, I(shut ? "chevron-right" : "chevron-down", 13)), h("span", { class: "grow cut" }, at.pop(), h("span", { class: "faint" }, "  " + at.join("/"))), VR.delta(f.additions || 0, f.deletions || 0)),
        !shut && (l.length ? lines(l) : h("p", { class: "note", style: "padding:0 18px 10px" }, f.additions || f.deletions ? "Too large to show." : "No lines to show.")), !shut && more(l.length)];
    });
  }
  const note = text => h("p", { class: "note", style: "padding:10px 18px" }, text);
  function pull(t) {
    const p = VR.pullOf(S, t), gh = S.github, project = VR.projectOf(S, t);
    if (p) return h("div", { class: "pad" }, h("div", {}, VR.prState(p), h("h2", {}, p.title), h("div", { class: "faint" }, h("button", { class: "quiet", title: "Open on GitHub", onclick: () => VR.openPage(p.url) }, "#" + p.n), ` · ${p.branch} into ${p.into}`)), p.body && h("div", { class: "msg muted" }, renderText(p.body)), h("div", {}, p.checks.map(VR.check)),
      p.state === "open" && h("div", { class: "row" }, VR.mergeButton(p), h("span", { class: "faint" }, p.review)));
    if (!gh) return note("Asking GitHub…");
    if (gh.problem) return [note(gh.problem), h("div", { style: "padding:0 8px" }, VR.githubFix(gh))];
    if (!gh.repos.some(r => VR.sameFolder(r.folder, project))) return note("This project isn't on GitHub.");
    if (!S.changes.length) return note("There is nothing to put in a pull request yet.");
    const k = "pr-" + t.id, bk = "prb-" + t.id, issue = t.metadata && t.metadata.vramless && t.metadata.vramless.issue, n = issue && issue.split("/").pop();
    S.drafts[k] ??= VR.titleOf(t); S.drafts[bk] ??= n ? `Closes #${n}.` : "";
    const g = S.gits[VR.dirOf(t)] || {}, busy = S.busy === "pull", own = g.branch && g.branch !== g.default;
    return h("div", { class: "pad" },
      h("label", {}, "Title", h("input", { class: "field", "data-key": k, value: S.drafts[k], oninput: e => { S.drafts[k] = e.target.value; } })),
      h("label", {}, "Description", h("textarea", { class: "field", rows: 4, "data-key": bk, value: S.drafts[bk], oninput: e => { S.drafts[bk] = e.target.value; } })),
      h("div", { class: "row" }, h("button", { class: "btn primary", disabled: busy || t.running, title: t.running ? "The agent is still working" : "Commits the changes, pushes the branch and opens the pull request", onclick: () => VR.createPull(t, S.drafts[k].trim() || VR.titleOf(t), S.drafts[bk]) }, busy ? "Creating" : "Create pull request"),
        h("span", { class: "faint cut" }, own ? `${g.branch} into ${g.default || "main"}` : "On a new branch")));
  }

  VR.views.task = () => {
    const t = S.tasks[S.open], branch = VR.branchOf(S, t), cost = VR.costOf(t), u = S.usage && S.usage.tasks[t.id];
    const tab = (id, name) => h("button", { class: "tab" + (S.panel === id ? " on" : ""), "aria-pressed": String(S.panel === id), onclick: () => VR.set({ panel: id, confirm: null }) }, name);
    return {
      project: VR.base(VR.projectOf(S, t) || VR.dirOf(t)), title: VR.titleOf(t), mark: VR.prMark(VR.pullOf(S, t)),
      toggle: [VR.statusOf(t) === "idle" && (VR.isSettled(S, t) ? VR.iconBtn("undo", "Take this task up again", () => VR.settle(t, false)) : VR.iconBtn("check", "Settle this task", () => VR.settle(t, true))),
        VR.iconBtn("panel-right", S.panel ? "Hide the changes" : "Show the changes", () => VR.set({ panel: S.panel ? null : "changes" }), !!S.panel)],
      body: h("div", { class: "chat glow" }, glance(t), flow(t), h("div", { class: "dock" }, ask(t),
        box(t, t.id, "Ask for a change", v => VR.sendPrompt(t, v), [
          S.panel && branch && h("span", {}, I("git-branch", 13), h("span", { class: "cut", title: branch }, branch)), h("span", { class: "grow" }),
          h("button", { class: "num", title: u ? `${Math.round(u.minutes)} min of GPU` + (u.frontier == null ? "" : ` and ${VR.usd(u.frontier)} of frontier tokens`) : "What this task cost", onclick: () => VR.openUsage() }, cost == null ? "Usage" : VR.usd(cost))]))),
      panel: S.panel && h("aside", { class: "panel", "aria-label": "Changes and pull request" }, h("div", { class: "tabs" }, tab("changes", "Changes"), tab("pr", "Pull request"), h("span", { class: "grow" }),
        S.panel === "changes" && S.changes.length > 0 && h("span", { style: "padding-right:8px" }, VR.delta(...total(S.changes))), VR.iconBtn("x", "Close", () => VR.set({ panel: null }))),
        h("div", { class: "in", "data-scroll": "panel-" + S.panel }, S.panel === "pr" ? pull(t) : changes()))
    };
  };

  // A new task on its way, drawn as the task it becomes: what is typed meanwhile goes along.
  const sending = t => ({ project: VR.base(t.folder), title: "New task",
    body: h("div", { class: "chat glow" }, h("aside", { class: "glance none" }), flow(t), h("div", { class: "dock" }, ask(t), box(null, "next", "Ask for a change", null, [h("span", { class: "grow" })]))) });

  VR.views.new = () => {
    if (S.sending) return sending(S.sending);
    const h1 = h("h1", {}, "What should we work on?"), page = (...kids) => ({ title: "New task", body: h("div", { class: "body glow", "data-scroll": "new" }, h("div", { class: "start" }, h1, kids)) });
    if (!S.projects.length) return page(h("div", { style: "display:flex;justify-content:center" }, S.addProject.show ? VR.projectForm() : h("button", { class: "btn primary", disabled: S.picking, onclick: () => VR.pickProject() }, S.picking && h("span", { class: "spin" }), "Add a project")));
    const folder = S.project || S.projects[0], home = S.info && S.info.home, gh = S.github;
    const issues = ((gh && !gh.problem && gh.issues) || []).filter(i => !VR.taskOfIssue(S, i)).slice(0, 3);
    return page(
      h("div", { class: "dock" }, VR.needsOpencode(), box(null, "new", "Describe a change or a bug", v => VR.sendNewTask(v, folder), [
        h("span", { class: "grow" }), VR.menu({ key: "project", label: "Project", icon: "folder", bare: true, value: folder, options: S.projects.map(x => ({ id: x, name: VR.base(x), sub: VR.shortPath(x, home) })), pick: VR.openNew })]),
        S.newError && h("p", { class: "err" }, S.newError)),
      issues.length > 0 && h("section", { class: "sect" }, h("p", { class: "faint", style: "font-size:var(--sm)" }, "Or start from an issue"), h("div", { class: "list" }, issues.map(i => h("button", { class: "pick", disabled: S.busy === "issue", onclick: () => VR.fromIssue(i) }, I("issue", 14), h("span", { class: "grow cut" }, i.title), h("span", { class: "faint" }, `${i.repo.split("/")[1]} #${i.n}`))))));
  };
})();
