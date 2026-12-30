// GitHub: issues and pull requests, each one step from its task.
(() => {
  const D = VR.data, S = VR.state, h = VR.h, I = VR.icon;
  VR.views.github = () => {
    const prs = S.tab === "prs", all = (prs ? D.prs : D.issues).filter(x => !S.repo || x.repo === S.repo);
    const x = all.find(i => i.n === S.pick[S.tab]) || all[0];
    const pick = n => VR.set({ pick: { ...S.pick, [S.tab]: n } });
    const list = h("div", { class: "gh-list", "data-scroll": "gh-" + S.tab },
      h("div", { class: "gh-top" }, VR.seg("Show", [["issues", "Issues"], ["prs", "Pull requests"]], S.tab, v => VR.set({ tab: v })),
        VR.menu({ key: "repo", label: "Repository", bare: true, value: S.repo, pick: v => VR.set({ repo: v }), options: [{ id: "", name: "All repositories" }, ...D.projects.filter(p => p.repo).map(p => ({ id: p.repo, name: p.name }))] })),
      all.map(i => h("button", { class: "gh" + (x === i ? " on" : ""), "aria-pressed": String(x === i), onclick: () => pick(i.n) },
        h("span", { class: prs ? "pr " + i.state : "faint" }, I(prs ? "git-pull" : "issue", 15)),
        h("span", { class: "grow" }, h("div", { class: "cut" }, i.title), h("div", { class: "sub cut" }, `${i.repo.split("/")[1]} #${i.n} · ${i.ago}`, i.labels && " · " + i.labels.join(", "))))),
      !all.length && h("p", { class: "note", style: "padding:0 10px" }, "Nothing here."));
    const one = x && h("div", { class: "body", "data-scroll": "gh-one" }, h("div", { class: "gh-one" },
      h("div", {}, prs && VR.prState(x), h("h1", {}, x.title), h("p", { class: "faint", style: "font-size:var(--sm)" }, `${x.repo} #${x.n}`, prs && ` · ${x.branch} into main`)),
      h("p", {}, x.body),
      prs && h("div", {}, x.checks.map(VR.check), h("div", { class: "row muted", style: "margin-top:6px" }, x.state === "open" && x.review, VR.delta(x.add, x.del))),
      x.task ? h("button", { class: "btn", onclick: () => VR.open(x.task, prs ? "pr" : null) }, "Open its task") : !prs && h("button", { class: "btn primary", onclick: () => VR.fromIssue(x) }, "Start a task")));
    return { title: "GitHub", body: [list, one] };
  };
})();
