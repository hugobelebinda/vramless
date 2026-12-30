// Settings.
(() => {
  const D = VR.data, S = VR.state, h = VR.h;
  const line = (name, sub, control) => h("div", { class: "kv" }, h("div", { class: "grow" }, name, sub && h("div", { class: "sub" }, sub)), control);
  const sect = (name, ...rows) => h("section", { class: "sect" }, h("div", { class: "row" }, h("h2", {}, name)), h("div", { class: "list" }, rows));
  const select = (key, label, options) => VR.menu({ key, label, value: S.setup[key], options, pick: v => { VR.choose({ [key]: v }); VR.used(); } });
  const field = (key, label, hint) => h("input", { class: "field", "data-key": key, "aria-label": label, placeholder: hint, value: S.drafts[key] || "", oninput: e => { S.drafts[key] = e.target.value; } });

  VR.views.settings = () => {
    const s = S.setup, off = VR.off(), used = off || s.help !== "none", tier = D.tiers.find(t => t.id === s.tier), m = VR.model();
    return { title: "Settings", body: h("div", { class: "body", "data-scroll": "settings" }, h("div", { class: "page" },
      sect("GPU",
        line(off ? "No GPU" : `${tier.name} in ${VR.region().city}`, off ? "A frontier model answers everything" : `${m.family}, ${m.context} context`, h("button", { class: "btn", onclick: VR.openSetup }, off ? "Add a GPU" : "Change")),
        !off && line("Turn off after", "Without a request", select("idle", "Turn off after", [5, 15, 30, 60].map(n => ({ id: n, name: n + " minutes" }))))),
      sect("Frontier model",
        s.provider !== "api" && line("Model", VR.frontierNote(), VR.frontierMenu()),
        used && !off && line("What it does", D.help.find(x => x.id === s.help).line, select("help", "What it does", D.help.map(x => ({ id: x.id, name: x.name, sub: x.line })))),
        used && !s.canada && line("Runs on", D.providers.find(p => p.id === s.provider).line, select("provider", "Runs on", D.providers.map(p => ({ id: p.id, name: p.name, sub: p.line })))),
        s.provider === "api" && [line("Address", "", field("api-url", "Address", "https://api.example.com/v1")), line("Model", "", field("api-model", "Model", "model-name"))]),
      sect("AWS", line("Account ········9012", "Checked in the background", select("profile", "AWS profile", [{ id: "default", name: "default" }, { id: "work-sso", name: "work-sso" }]))),
      sect("Agents", line("Permissions", D.access.find(x => x.id === S.access).sub, VR.accessMenu(false)), line("Effort", D.effort.find(x => x.id === S.effort).sub, VR.effortMenu(false)), line("Work in a separate copy", "Each new task gets its own git worktree", VR.switch("Work in a separate copy", S.copy, () => VR.set({ copy: !S.copy })))),
      sect("This mockup, with sample data", !off && line("Spot reclaim", "See what happens when AWS takes the GPU back", h("button", { class: "btn", onclick: VR.reclaim }, "Show it")), line("Start over", "Forget the setup", h("button", { class: "btn", onclick: VR.startOver }, "Reset"))))) };
  };
})();
