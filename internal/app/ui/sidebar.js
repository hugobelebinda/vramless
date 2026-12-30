// The sidebar: pull requests and issues, projects with their tasks under them, and the GPU.
(() => {
  const S = VR.state, h = VR.h, I = VR.icon;
  const SHOW = [{ id: "all", name: "All tasks" }, { id: "needs-you", name: "Needs you" }, { id: "running", name: "Working" }];

  VR.titleOf = t => t.title || "New task";
  VR.prMark = p => p && h("span", { class: "pr " + VR.prKind(p), title: VR.prSays(p) }, I(VR.prIcon(p), 12), "#" + p.n);

  // A task is one line: its title, how it stands, its pull request and the model that answered last. The rest is
  // said by pointing at it.
  function row(t) {
    const on = S.view === "task" && S.open === t.id, status = VR.statusOf(t), branch = VR.branchOf(S, t), pr = VR.pullOf(S, t), live = VR.liveCommand(t), d = VR.deltaOf(S, t), who = VR.lastModel(S, t);
    const idle = status === "idle", about = [VR.titleOf(t), branch || VR.shortPath(VR.dirOf(t), S.info && S.info.home), d.a + d.d > 0 && `+${d.a} −${d.d}`, who && who.name, live && "Running " + live].filter(Boolean).join("\n");
    return h("div", { class: "task-row" + (idle ? " can" : "") }, h("button", { class: "task" + (on ? " on" : "") + (status === "needs-you" ? " unread" : ""), title: about, onclick: () => VR.openTask(t.id) },
      h("span", { class: "t cut" }, VR.titleOf(t)),
      status === "needs-you" ? h("span", { class: "ask-tag" }, "Approve") : status === "running" ? h("span", { class: "spin" }) : h("span", { class: "when" }, VR.ago(t.updated)),
      pr && VR.prMark(pr), h("span", { class: "mk" }, who && VR.modelLogo(who.logo, 14))),
      idle && h("button", { class: "settle", "aria-label": "Settle " + VR.titleOf(t), title: "Settle: done with it for now", onclick: () => VR.settle(t, true) }, I("check", 14)));
  }

  // A settled task is one line: its title and its project.
  function settledRow(f, t) {
    const on = S.view === "task" && S.open === t.id;
    return h("div", { class: "task-row can" }, h("button", { class: "task done" + (on ? " on" : ""), title: `${VR.titleOf(t)}, in ${VR.base(f)}`, onclick: () => VR.openTask(t.id) },
      h("span", { class: "t cut" }, VR.titleOf(t)), h("span", { class: "when cut" }, VR.base(f))),
      h("button", { class: "settle", "aria-label": "Take up again " + VR.titleOf(t), title: "Take it up again", onclick: () => VR.settle(t, false) }, I("undo", 15)));
  }

  // The folder's path by hand, where the system has no folder dialog.
  VR.projectForm = () => h("div", { class: "add-form" },
    h("input", { class: "field", "data-key": "addpath", placeholder: "Folder path", "aria-label": "Folder path",
      value: S.addProject.path, oninput: e => { S.addProject.path = e.target.value; },
      onkeydown: e => { if (e.key === "Enter") VR.addProject(e.target.value); } }),
    h("button", { class: "btn", onclick: () => VR.addProject(S.addProject.path) }, "Add"),
    S.addProject.error && h("p", { class: "err" }, S.addProject.error));

  const updateRow = u => {
    const { text, does } = VR.updateRow(u);
    return h("button", { class: "update", disabled: !does, title: u.problem || "", onclick: () => VR.update(does) }, !does && h("span", { class: "spin" }), h("span", { class: "grow" }, text), does === "open" && I("external", 13));
  };
  VR.sidebar = () => {
    const q = S.query.trim().toLowerCase(), narrowed = q || S.show !== "all", gh = S.github;
    const all = Object.values(S.tasks).map(t => [VR.projectOf(S, t), t]).filter(x => x[0]).sort((a, b) => (b[1].updated || 0) - (a[1].updated || 0));
    const found = all.filter(([f, t]) => (S.show === "all" || VR.statusOf(t) === S.show) && (!q || VR.titleOf(t).toLowerCase().includes(q) || VR.base(f).toLowerCase().includes(q)));
    const settled = found.filter(([, t]) => VR.isSettled(S, t)).sort((a, b) => (b[1].archived || b[1].updated || 0) - (a[1].archived || a[1].updated || 0)), open = S.showSettled || !!q;
    const page = (icon, name, tab, n) => h("button", { class: "page-row" + (S.view === "github" && S.tab === tab ? " on" : ""), onclick: () => VR.openGitHub(tab) }, I(icon, 15), h("span", { class: "grow" }, name), n != null && h("span", { class: "when" }, n));
    return h("aside", { class: "side" },
      h("div", { class: "top" },
        h("img", { class: "mark", src: "logo.svg", width: 19, height: 19, alt: "Vramless" }),
        h("label", { class: "find", title: VR.keyName("K") }, I("search", 15), h("input", { "data-key": "search", placeholder: "Search", "aria-label": "Search tasks and projects", value: S.query, oninput: e => VR.set({ query: e.target.value }) })),
        VR.menu({ key: "show", label: "Filter tasks", icon: "filter", iconOnly: true, value: S.show, options: SHOW, pick: v => VR.set({ show: v }) }),
        VR.iconBtn("compose", "New task", () => VR.openNew(), S.view === "new")),
      h("nav", { class: "pages", "aria-label": "Pages" },
        page("git-pull", "Pull requests", "prs", gh && !gh.problem ? gh.prs.filter(p => p.state === "open").length : null), page("issue", "Issues", "issues", gh && !gh.problem ? gh.issues.length : null),
        h("button", { class: "page-row" + (S.view === "skills" ? " on" : ""), onclick: () => VR.openSkills() }, I("skill", 15), h("span", { class: "grow" }, "Skills"))),
      h("div", { class: "tasks", "data-scroll": "side" },
        S.projects.map(p => {
          const tasks = found.filter(x => x[0] === p && !settled.includes(x)).map(x => x[1]), folded = S.folded[p] && !narrowed;
          return (tasks.length > 0 || !narrowed) && [h("div", { class: "proj" },
            h("button", { "aria-expanded": String(!folded), title: p, onclick: () => VR.set({ folded: { ...S.folded, [p]: !folded } }) }, h("span", { class: "turn" }, I("chevron-right", 15)), h("span", { class: "cut" }, VR.base(p)), folded && h("span", { class: "when num" }, tasks.length)),
            VR.iconBtn("plus", "New task in " + VR.base(p), () => VR.openNew(p))),
            !folded && tasks.length > 0 && h("div", { class: "branch" }, tasks.map(row))];
        }),
        !narrowed && (S.addProject.show ? VR.projectForm() : h("button", { class: "add-row", disabled: S.picking, onclick: () => VR.pickProject() }, S.picking ? h("span", { class: "spin" }) : I("plus", 14), "Add a project")),
        narrowed && !found.length && h("p", { class: "none-found" }, "Nothing found.")),
      settled.length > 0 && h("section", { class: "settled", "aria-label": "Settled tasks" },
        h("button", { class: "settled-row", "aria-expanded": String(open), onclick: () => VR.set({ showSettled: !S.showSettled }) }, I("check", 14), h("span", { class: "grow" }, "Settled"), h("span", { class: "when" }, settled.length), h("span", { class: "turn" }, I("chevron-right", 14))),
        open && h("div", { class: "rows", "data-scroll": "settled" }, settled.map(([f, t]) => settledRow(f, t)))),
      S.update && updateRow(S.update),
      VR.gpuBox());
  };
})();
