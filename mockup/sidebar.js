// The sidebar: pull requests and issues, projects with their tasks under them,
// and the GPU. Also the logos of models.
(() => {
  const D = VR.data, S = VR.state, h = VR.h, I = VR.icon;
  const project = id => D.projects.find(p => p.id === id);

  // A model's logo is logos/<brand>.svg: a new model needs one file and its line in data.js.
  VR.modelLogo = (brand, size) => brand && h("img", { class: "mlogo", src: `logos/${brand}.svg`, width: size, height: size, alt: D.brands[brand], title: D.brands[brand] });
  VR.prMark = n => { const p = D.prs.find(x => x.n === n); return p && h("span", { class: "pr " + p.state, title: `Pull request #${n}, ${p.state}` }, I("git-pull", 12), "#" + n); };

  // A task whose pull request is merged folds away at the end of its project.
  const merged = t => (D.prs.find(p => p.n === t.pr) || {}).state === "merged";
  const SHOW = [{ id: "all", name: "All tasks" }, { id: "needs-you", name: "Needs you" }, { id: "running", name: "Working" }];

  function row(t) {
    const on = S.view === "task" && S.task === t.id;
    return h("button", { class: "task" + (on ? " on" : "") + (t.status === "needs-you" ? " unread" : ""), title: t.title, onclick: () => VR.open(t.id) },
      h("span", { class: "l1" }, h("span", { class: "t cut" }, t.title),
        t.status === "needs-you" ? h("span", { class: "ask-tag" }, "Approve") : t.status === "running" ? h("span", { class: "spin", title: "Working" }) : h("span", { class: "when" }, t.ago)),
      h("span", { class: "l2" }, I(t.branch ? "git-branch" : "folder", 12), h("span", { class: "grow cut" }, t.branch || project(t.project).path),
        t.command && t.status === "running" && h("span", { class: "live", title: "Running " + t.command }, I("terminal", 13)),
        t.pr ? VR.prMark(t.pr) : t.add + t.del > 0 && VR.delta(t.add, t.del), VR.modelLogo(t.model, 14)));
  }

  VR.sidebar = () => {
    const q = S.query.trim().toLowerCase();
    const found = D.tasks.filter(t => (S.show === "all" || t.status === S.show) && (!q || t.title.toLowerCase().includes(q) || project(t.project).name.toLowerCase().includes(q)));
    const narrowed = q || S.show !== "all";
    const page = (icon, name, tab, n) => h("button", { class: "page-row" + (S.view === "github" && S.tab === tab ? " on" : ""), onclick: () => VR.go("github", { tab }) }, I(icon, 15), h("span", { class: "grow" }, name), h("span", { class: "when" }, n));
    return h("aside", { class: "side" },
      h("div", { class: "top" },
        h("label", { class: "find", title: "Ctrl K" }, I("search", 15), h("input", { "data-key": "search", placeholder: "Search", "aria-label": "Search tasks and projects", value: S.query, oninput: e => VR.set({ query: e.target.value }) })),
        VR.menu({ key: "show", label: "Filter tasks", icon: "filter", iconOnly: true, value: S.show, options: SHOW, pick: v => VR.set({ show: v }) }),
        VR.iconBtn("compose", "New task", () => VR.go("new"), S.view === "new")),
      h("nav", { class: "pages", "aria-label": "GitHub" },
        page("git-pull", "Pull requests", "prs", D.prs.filter(p => p.state === "open").length), page("issue", "Issues", "issues", D.issues.length)),
      h("div", { class: "tasks", "data-scroll": "side" },
        D.projects.map(p => {
          const mine = found.filter(t => t.project === p.id), tasks = mine.filter(t => !merged(t)), done = mine.filter(merged), showDone = S.merged[p.id] || narrowed, folded = S.folded[p.id] && !narrowed;
          return (mine.length > 0 || !narrowed) && [h("div", { class: "proj" },
            h("button", { "aria-expanded": String(!folded), title: p.path, onclick: () => VR.set({ folded: { ...S.folded, [p.id]: !folded } }) }, h("span", { class: "turn" }, I("chevron-right", 15)), h("span", { class: "cut" }, p.name), folded && h("span", { class: "when num" }, tasks.length)),
            VR.iconBtn("plus", "New task in " + p.name, () => VR.go("new", { project: p.id }))),
            !folded && mine.length > 0 && h("div", { class: "branch" }, tasks.map(row), done.length > 0 && !narrowed && h("button", { class: "merged-row", "aria-expanded": String(!!showDone), onclick: () => VR.set({ merged: { ...S.merged, [p.id]: !showDone } }) }, done.length + " merged", I("chevron-down", 12)), showDone && done.map(row))];
        }),
        !narrowed && h("button", { class: "add-row", onclick: () => VR.toast("Opens a folder or clones a repository") }, I("plus", 14), "Add a project"),
        narrowed && !found.length && h("p", { class: "none-found" }, "Nothing found.")),
      VR.gpuBox());
  };
})();
