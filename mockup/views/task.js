// A task: the conversation, the message box, the changes and the pull request.
(() => {
  const D = VR.data, S = VR.state, h = VR.h, I = VR.icon;
  const ICON = { read: "eye", search: "search", edit: "edit", run: "terminal", no: "x" };
  const project = t => D.projects.find(p => p.id === t.project);
  const delta = VR.delta = (a, d) => h("span", { class: "delta" }, h("span", { class: "good" }, "+" + a), d > 0 && h("span", { class: "bad" }, "−" + d));

  // ---- what the agent does
  const say = (t, m, ms) => setTimeout(() => { t.messages.push(m); VR.set({}); }, ms);
  function reply(t) {
    t.status = "running";
    t.messages.push({ from: "working", text: "Working" });
    setTimeout(() => { t.messages = t.messages.filter(m => m.from !== "working" && !m.running); t.messages.push({ from: "agent", text: D.newTaskReply }); t.status = "done"; t.ago = "now"; VR.set({}); }, 1400);
  }
  function wake() {
    VR.used();
    if (!VR.off() && S.gpu === "off" && !(S.mode === "plan" && VR.plans())) { VR.toast("Starting your GPU"); VR.startGpu(); }
  }
  function send(t, text) { t.messages.push({ from: "you", text }); reply(t); wake(); VR.set({}); }
  VR.newTask = (projectId, text, issue) => {
    const t = { id: "t" + (D.tasks.length + 1), model: VR.model()?.brand, project: projectId, title: issue ? issue.title : text.length > 48 ? text.slice(0, 46).trimEnd() + "…" : text, status: "running", ago: "now",
      branch: issue ? "task/" + issue.n : S.copy ? "task/new" : "", add: 0, del: 0, issue: issue ? issue.n : null, pr: null, gpuMin: 0, frontier: 0, files: [], messages: [{ from: "you", text }] };
    if (issue) issue.task = t.id;
    D.tasks.unshift(t); reply(t); wake(); VR.open(t.id);
  };
  function decide(t, yes, always) {
    const m = t.messages.pop();
    if (always) S.allowed.push(m.command);
    if (yes) {
      const run = { from: "tool", kind: "run", running: true, title: "Running " + m.command, out: ["$ " + m.command] }, [ran, ...rest] = t.afterApproval || [];
      t.messages.push(run); t.status = "running"; t.command = m.command;
      setTimeout(() => { t.messages = t.messages.flatMap(x => x !== run ? [x] : ran ? [{ ...ran, open: run.open }] : []); t.status = "done"; t.ago = "now"; t.command = null; VR.set({}); rest.forEach((x, i) => say(t, x, 200 * (i + 1))); }, 900);
    }
    else { t.messages.push({ from: "tool", kind: "no", title: "Didn't run " + m.command, detail: "" }, { from: "agent", text: "Okay, I won't run it. What should I do instead?" }); t.status = "idle"; t.ago = "now"; }
    VR.used(); VR.set({});
  }

  // ---- the conversation
  const change = path => { const f = VR.task().files.find(x => x.path === path); return delta(f.add, f.del); };
  const lines = hunks => { let a = 0, b = 0; return h("div", { class: "diff" }, hunks.map(([k, line]) => { if (k !== "+") a++; if (k !== "-") b++; return h("div", { class: { "+": "p", "-": "m" }[k] || "" }, h("span", {}, k === "-" ? a : b), h("span", {}, k === "-" ? "−" : k), h("code", {}, line)); })); };
  // What was done in the interface's font, the file or the command in the code font.
  const named = title => { const [, verb, what] = title.match(/^(Searched for|Didn't run|\S+) (.+)$/) || [null, title, ""]; return [verb, what && " ", what && h("code", {}, what)]; };
  // Output: the command stands out, places in files line up, passed checks are green.
  function output(all) {
    const at = l => l.match(/^(\S+:\d+)  (.*)$/), wide = Math.max(0, ...all.map(l => at(l) ? at(l)[1].length : 0));
    return h("pre", {}, all.map((l, i) => [i > 0 && "\n", at(l) ? [h("span", { class: "loc" }, at(l)[1].padEnd(wide + 2)), at(l)[2]] : l.startsWith("$ ") ? [h("span", { class: "loc" }, "$ "), h("b", {}, l.slice(2))]
      : /^\s*✓/.test(l) ? [l.slice(0, l.indexOf("✓")), h("span", { class: "good" }, "✓"), l.slice(l.indexOf("✓") + 1)] : l]));
  }
  // One line for each tool call or command. It opens to show the code, the change or the output.
  function tool(t, m, i) {
    const hunks = m.hunks || (m.file && t.files.find(f => f.path === m.file).hunks);
    const inner = [I(ICON[m.kind] || "file", 14), h("span", { class: "name cut" }, named(m.title)), m.file ? change(m.file) : m.detail && h("span", { class: "faint", style: "white-space:nowrap" }, m.detail)];
    if (!hunks && !m.out) return h("div", { class: "tool" }, inner);
    return h("div", { class: "call" + (m.running ? " running" : "") },
      h("button", { class: "tool", "data-key": `tool-${t.id}-${i}`, "aria-expanded": String(!!m.open), onclick: () => { m.open = !m.open; VR.set({}); } }, inner, h("span", { class: "turn" }, I("chevron-right", 13))),
      m.open && h("div", { class: "result", tabindex: 0, role: "region", "aria-label": m.title, "data-scroll": `result-${t.id}-${i}` }, hunks ? lines(hunks) : output(m.out), m.more && h("div", { class: "more" }, m.more)));
  }
  function flow(t) {
    const out = [];
    for (const [i, m] of t.messages.entries()) {
      if (m.from === "tool") { const l = out[out.length - 1]; if (l && l.className === "tools") l.append(tool(t, m, i)); else out.push(h("div", { class: "tools" }, tool(t, m, i))); }
      else if (m.from === "you") out.push(h("div", { class: "you" }, m.text));
      else if (m.from === "agent") out.push(h("div", {}, m.text));
      else if (m.from === "working") out.push(h("div", { class: "working" }, h("span", { class: "name" }, m.text)));
    }
    if (t.files.length && t.status !== "running") out.push(h("button", { class: "changed", onclick: () => VR.set({ panel: "changes" }) }, h("span", { class: "grow" }, t.files.length === 1 ? "1 file changed" : t.files.length + " files changed"), delta(t.add, t.del), I("chevron-right", 14)));
    return h("div", { class: "flow", "data-scroll": "flow-" + t.id, "data-end": t.messages.length }, h("div", {}, out));
  }

  // ---- the message box, with the effort and the permissions under it
  VR.effortMenu = bare => VR.menu({ key: "effort", label: "Effort", icon: bare && "gauge", bare, value: S.effort, text: bare && D.effort.find(x => x.id === S.effort).name + " effort", options: D.effort, pick: v => VR.set({ effort: v }) });
  VR.accessMenu = bare => VR.menu({ key: "access", label: "Permissions", icon: bare && "shield", bare, value: S.access, options: D.access, pick: v => VR.set({ access: v }) });
  function box(key, onSend, under) {
    const who = VR.answers();
    const go = () => { const v = (S.drafts[key] || "").trim(); if (v) { S.drafts[key] = ""; onSend(v); } };
    const fit = el => { el.style.height = "auto"; el.style.height = Math.min(el.scrollHeight, 160) + "px"; };
    const button = h("button", { class: "send", "aria-label": "Send", title: "Send (Enter)", disabled: !(S.drafts[key] || "").trim(), onclick: go }, I("arrow-up", 16));
    const text = h("textarea", { rows: 1, "data-key": "box-" + key, "aria-label": "Message", placeholder: key === "new" ? "Describe a change or a bug" : "Ask for a change", value: S.drafts[key] || "",
      oninput: e => { S.drafts[key] = e.target.value; button.disabled = !e.target.value.trim(); fit(e.target); },
      onkeydown: e => { if (e.key === "Enter" && !e.shiftKey && !e.isComposing) { e.preventDefault(); go(); } } });
    if (S.drafts[key]) requestAnimationFrame(() => fit(text));
    return [h("div", { class: "box" }, text, h("div", { class: "tools-row" },
      VR.seg("Mode", [["build", "Build"], ["plan", "Plan"]], S.mode, v => VR.set({ mode: v })), h("span", { class: "grow" }),
      h("span", { class: "who", title: who.why || "Answers now" }, h("span", { class: "cut" }, who.text), VR.modelLogo(who.logo, 17)), button)),
      h("div", { class: "under" }, VR.effortMenu(true), VR.accessMenu(true), under)];
  }
  // ---- the right panel
  function changes(t) {
    if (!t.files.length) return h("p", { class: "note", style: "padding:10px 18px" }, "No changes yet.");
    return t.files.map(f => {
      const shut = S.closed[f.path];
      return [h("button", { class: "file", "aria-expanded": String(!shut), onclick: () => VR.set({ closed: { ...S.closed, [f.path]: !shut } }) }, h("span", { class: "faint" }, I(shut ? "chevron-right" : "chevron-down", 13)), h("span", { class: "grow cut", title: f.path }, f.path.split("/").pop(), h("span", { class: "faint" }, "  " + f.path.split("/").slice(0, -1).join("/"))), delta(f.add, f.del)),
        !shut && lines(f.hunks)];
    });
  }
  const check = VR.check = ([name, state]) => h("div", { class: "row" }, h("span", { class: state === "pass" ? "good" : "bad" }, I(state === "pass" ? "check" : "x", 14)), name, h("span", { class: "faint" }, state === "pass" ? "passed" : "failed"));
  VR.prState = p => h("span", { class: "pr state " + p.state }, I("git-pull", 13), p.state === "merged" ? "Merged" : "Open");
  function pull(t) {
    const pr = D.prs.find(p => p.n === t.pr);
    if (pr) return h("div", { class: "pad" }, h("div", {}, VR.prState(pr), h("h2", {}, pr.title), h("div", { class: "faint" }, `#${pr.n} · ${pr.branch} into main`)), h("p", { class: "muted" }, pr.body), h("div", {}, pr.checks.map(check)),
      pr.state === "open" && h("div", { class: "row" }, h("button", { class: "btn", disabled: true }, "Merge"), h("span", { class: "faint" }, pr.review)));
    if (!t.files.length) return h("p", { class: "note", style: "padding:10px 18px" }, "There is nothing to put in a pull request yet.");
    const k = "pr-" + t.id, bk = "prb-" + t.id;
    S.drafts[k] ??= t.title; S.drafts[bk] ??= t.issue ? `Closes #${t.issue}.` : "";
    return h("div", { class: "pad" },
      h("label", {}, "Title", h("input", { class: "field", "data-key": k, value: S.drafts[k], oninput: e => { S.drafts[k] = e.target.value; } })),
      h("label", {}, "Description", h("textarea", { class: "field", rows: 4, "data-key": bk, value: S.drafts[bk], oninput: e => { S.drafts[bk] = e.target.value; } })),
      h("div", { class: "row" }, h("button", { class: "btn primary", onclick: () => {
        const n = Math.max(...D.prs.map(p => p.n), ...D.issues.map(i => i.n)) + 1;
        D.prs.unshift({ n, state: "open", repo: project(t).repo, title: S.drafts[k] || t.title, branch: t.branch, ago: "now", task: t.id, add: t.add, del: t.del, checks: [], review: "Waiting for review", body: S.drafts[bk] });
        t.pr = n; VR.toast(`Opened pull request #${n}`); VR.set({});
      } }, "Create pull request"), h("span", { class: "faint cut" }, t.branch + " into main")));
  }

  VR.views.task = () => {
    const t = VR.task(), last = t.messages[t.messages.length - 1];
    const free = last.from === "approval" && (S.access === "full" || S.allowed.includes(last.command));
    if (free) setTimeout(() => { if (t.messages[t.messages.length - 1] === last) decide(t, true); });
    const tab = (id, name) => h("button", { class: "tab" + (S.panel === id ? " on" : ""), "aria-pressed": String(S.panel === id), onclick: () => VR.set({ panel: id }) }, name);
    return {
      title: t.title, project: project(t), mark: VR.prMark(t.pr),
      toggle: VR.iconBtn("panel-right", S.panel ? "Hide the changes" : "Show the changes", () => VR.set({ panel: S.panel ? null : "changes" }), !!S.panel),
      body: h("div", { class: "chat" }, flow(t), h("div", { class: "dock" },
        last.from === "approval" && !free && h("div", { class: "ask", role: "group", "aria-label": "Approval" }, h("div", { class: "grow" }, h("code", { class: "mono" }, last.command), h("div", { class: "muted", style: "font-size:var(--sm)" }, last.reason)),
          h("div", { class: "row" }, h("button", { class: "btn plain", onclick: () => decide(t, false) }, "Deny"), h("button", { class: "btn", onclick: () => decide(t, true, true) }, "Always allow"), h("button", { class: "btn primary", onclick: () => decide(t, true) }, "Allow"))),
        box(t.id, v => { if (last.from === "approval") t.messages.pop(); send(t, v); }, [
          t.branch && h("span", {}, I("git-branch", 13), h("span", { class: "cut" }, t.branch)), h("span", { class: "grow" }),
          h("button", { class: "num", title: `${t.gpuMin} min of GPU and ${VR.usd(t.frontier)} of frontier tokens`, onclick: () => VR.go("usage") }, VR.usd(VR.cost(t)))]))),
      panel: S.panel && h("aside", { class: "panel", "aria-label": "Changes and pull request" }, h("div", { class: "tabs" }, tab("changes", "Changes"), tab("pr", "Pull request"), h("span", { class: "grow" }),
        S.panel === "changes" && t.files.length > 0 && h("span", { style: "padding-right:8px" }, delta(t.add, t.del)), VR.iconBtn("x", "Close", () => VR.set({ panel: null }))),
        h("div", { class: "in", "data-scroll": "panel" }, S.panel === "pr" ? pull(t) : changes(t)))
    };
  };

  VR.views.new = () => {
    const p = D.projects.find(x => x.id === S.project), issues = D.issues.filter(i => !i.task).slice(0, 3);
    return { title: "New task", body: h("div", { class: "body", "data-scroll": "new" }, h("div", { class: "start" },
      h("h1", {}, "What should we work on?"),
      h("div", { class: "dock" }, box("new", v => VR.newTask(p.id, v), [
        h("span", { class: "grow" }), VR.menu({ key: "project", label: "Project", icon: "folder", bare: true, value: p.id, options: D.projects.map(x => ({ id: x.id, name: x.name, sub: x.path })), pick: v => VR.set({ project: v }) })])),
      issues.length > 0 && h("section", { class: "sect" }, h("p", { class: "faint", style: "font-size:var(--sm)" }, "Or start from an issue"), h("div", { class: "list" }, issues.map(i => h("button", { class: "pick", onclick: () => VR.fromIssue(i) }, I("issue", 14), h("span", { class: "grow cut" }, i.title), h("span", { class: "faint" }, `${i.repo.split("/")[1]} #${i.n}`))))))) };
  };
  VR.fromIssue = i => VR.newTask(D.projects.find(p => p.repo === i.repo).id, `${i.title}. ${i.body}`, i);
})();
