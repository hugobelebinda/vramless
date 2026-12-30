// GitHub: issues and pull requests, each one step from its task. Read with the person's own gh.
(() => {
  const S = VR.state, h = VR.h, I = VR.icon;
  VR.check = c => h("div", { class: "row" }, h("span", { class: { pass: "good", fail: "bad" }[c.state] || "faint" }, I({ pass: "check", fail: "x" }[c.state] || "clock", 14)), c.name, h("span", { class: "faint" }, { pass: "passed", fail: "failed" }[c.state] || "running"));
  VR.prState = p => h("span", { class: "pr state " + VR.prKind(p) }, I(VR.prIcon(p), 13), p.draft && p.state === "open" ? "Draft" : p.state[0].toUpperCase() + p.state.slice(1));
  // Merging asks once more, on the same button.
  VR.mergeButton = p => {
    const key = "merge-" + p.repo + p.n, sure = S.confirm === key, busy = S.busy === key;
    return h("button", { class: "btn primary", disabled: !p.mergeable || busy, onclick: () => sure ? VR.merge(p, key) : VR.set({ confirm: key }) }, busy ? "Merging" : sure ? `Merge into ${p.into}?` : "Merge");
  };

  // The one button that lets the app read GitHub again.
  VR.githubFix = gh => {
    const git = VR.program("git");
    const [text, fn, busy] = gh && gh.sign_in ? ["Connect GitHub", VR.connectGitHub] : gh && gh.problem && git && git.state !== "ready" ? [git.state === "installing" ? "Installing git" : "Install git", () => VR.installProgram("git"), git.state === "installing"] : [];
    return text ? h("div", { style: "padding:12px 10px" }, h("button", { class: "btn", disabled: busy, onclick: fn }, text)) : null;
  };

  VR.views.github = () => {
    const gh = S.github, prs = S.tab === "prs", all = ((gh && (prs ? gh.prs : gh.issues)) || []).filter(x => !S.repo || x.repo === S.repo), id = i => i.repo + "#" + i.n;
    const x = all.find(i => id(i) === S.pick[S.tab]) || all[0];
    const task = i => prs ? Object.values(S.tasks).find(t => VR.pullOf(S, t) === i) : VR.taskOfIssue(S, i);
    const list = h("div", { class: "gh-list", "data-scroll": "gh-" + S.tab },
      h("div", { class: "gh-top" }, VR.seg("Show", [["issues", "Issues"], ["prs", "Pull requests"]], S.tab, v => VR.set({ tab: v })),
        VR.menu({ key: "repo", label: "Repository", bare: true, value: S.repo, pick: v => VR.set({ repo: v }), options: [{ id: "", name: "All repositories" }, ...((gh && gh.repos) || []).map(r => ({ id: r.repo, name: r.repo.split("/")[1] }))] })),
      all.map(i => h("button", { class: "gh" + (x === i ? " on" : ""), "aria-pressed": String(x === i), onclick: () => VR.set({ pick: { ...S.pick, [S.tab]: id(i) }, confirm: null }) },
        h("span", { class: prs ? "pr " + VR.prKind(i) : "faint" }, I(prs ? VR.prIcon(i) : "issue", 15)),
        h("span", { class: "grow" }, h("div", { class: "cut" }, i.title), h("div", { class: "sub cut" }, `${i.repo.split("/")[1]} #${i.n} · ${VR.ago(Date.parse(i.updated))}`, i.labels && i.labels.length > 0 && " · " + i.labels.join(", "))))),
      !all.length && h("p", { class: "note", style: "padding:0 10px" }, !gh ? "Asking GitHub…" : gh.problem || "Nothing here."), !all.length && VR.githubFix(gh));
    const own = x && task(x);
    const fact = (name, ...is) => h("div", { class: "fact" }, h("span", { class: "faint" }, name), h("span", { class: "grow" }, ...is));
    const go = x && (own ? h("button", { class: "btn", onclick: () => VR.openTask(own.id, prs ? "pr" : null) }, "Open its task") : !prs && h("button", { class: "btn primary", disabled: S.busy === "issue", onclick: () => VR.fromIssue(x) }, "Start a task"));
    // The text in the middle, and what there is to know and to do next to it.
    const one = h("div", { class: "body", "data-scroll": "gh-one-" + (x ? id(x) : "") }, x && h("div", { class: "gh-one" },
      h("div", { class: "gh-head" }, prs && VR.prState(x), h("h1", {}, x.title)),
      h("div", { class: "gh-side" }, go,
        fact("Repository", h("button", { class: "quiet", title: "Open on GitHub", onclick: () => VR.openPage(x.url) }, `${x.repo.split("/")[1]} #${x.n}`)),
        fact("Updated", VR.ago(Date.parse(x.updated))),
        !prs && x.labels && x.labels.length > 0 && fact("Labels", x.labels.join(", ")),
        prs && [fact("Branch", x.branch), fact("Into", x.into), fact("Changes", VR.delta(x.add, x.del)), x.state === "open" && x.review && fact("Review", x.review)],
        prs && x.checks.length > 0 && h("div", { class: "checks" }, x.checks.map(VR.check))),
      h("div", { class: "msg gh-text" }, x.body ? VR.renderText(x.body) : h("p", { class: "faint" }, "No description."))));
    return { title: "GitHub", body: [list, one] };
  };
})();
