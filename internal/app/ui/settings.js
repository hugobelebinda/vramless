// Settings.
(() => {
  const S = VR.state, h = VR.h;
  const line = (name, sub, control) => h("div", { class: "kv" }, h("div", { class: "grow" }, name, sub && h("div", { class: "sub" }, sub)), control);
  const sect = (name, ...rows) => h("section", { class: "sect" }, h("div", { class: "row" }, h("h2", {}, name)), h("div", { class: "list" }, rows));
  const HELP = [
    { id: "fallback", name: "Fallback", sub: "Answers while your GPU starts or is busy" },
    { id: "both", name: "Fallback and hybrid", sub: "Answers while your GPU starts, and plans" },
    { id: "hybrid", name: "Hybrid only", sub: "Plans. Your GPU does everything else" },
    { id: "none", name: "Neither", sub: "Every request waits for your GPU" }
  ];

  // The menus that are here and elsewhere: a task's own, or what new tasks start with.
  VR.effortMenu = (bare, model, value, pick) => {
    const efforts = VR.effortsOf(S.models, model);
    if (efforts && !efforts.length) return h("span", { class: "fixed", title: "This model has no effort setting: it always thinks as much as it does by itself" }, bare && VR.icon("gauge", 14), "Fixed effort");
    if (bare && !efforts) return null; // the models are on their way
    const options = efforts || VR.EFFORTS.filter(e => ["low", "medium", "high"].includes(e.id)), f = S.setup && VR.frontierOf(S.setup, S.setup.fallback);
    const meanwhile = bare && VR.ownModel(S.setup, model) && f && (S.gpu || {}).state !== "ready" && f.efforts && !f.efforts.length;
    return VR.menu({ key: bare ? "effort" : "effort-set", label: "Effort", icon: bare && "gauge", bare, value: options.some(e => e.id === value) ? value : "default", options, pick,
      text: bare ? VR.effortText(options, value) : null, note: meanwhile && `${f.name} answers until your GPU is ready, and its effort is fixed.` });
  };
  VR.accessMenu = (bare, value, pick) => VR.menu({ key: bare ? "access" : "access-set", label: "Permissions", icon: bare && "shield", bare, value, text: value ? null : "opencode's own rules", options: VR.ACCESS, pick });

  function gpuRows(s) {
    if (!s) return [line(S.setupError || "Reading your setup…")];
    const m = s.models.find(x => x.id === s.model), tier = m && s.tiers.find(t => t.id === m.tier), r = s.regions.find(x => x.id === s.region);
    if (s.team) return [line(`Your team's ${tier ? tier.name : "GPU"} in ${r ? r.city : s.region}`, m && `${m.family}, ${m.context} context. Changed with vramless up --team-update in a terminal`)];
    if (!s.gpu || !s.configured) return [line("No GPU", s.gpu ? "Choose one to start" : "A frontier model answers everything", h("button", { class: "btn", onclick: VR.openSetup }, "Add a GPU"))];
    const times = [5, 15, 30, 60];
    if (!times.includes(s.idle)) times.push(s.idle);
    return [line(tier && r ? `${tier.name} in ${r.city}` : s.model, m && `${m.family}, ${m.context} context`, h("button", { class: "btn", onclick: VR.openSetup }, "Change")),
      line("Turn off after", "Without a request", VR.menu({ key: "idle", label: "Turn off after", value: s.idle, options: times.sort((a, b) => a - b).map(n => ({ id: n, name: n + " minutes" })), pick: v => VR.saveSetup({ idle: v }) })),
      s.deployed && line("Delete from AWS", "Everything Vramless made in your account", h("button", { class: "btn plain", onclick: () => VR.openDialog("remove") }, "Delete"))];
  }
  function awsRows(a, p) {
    const how = { console: "Signed in with AWS", company: "Signed in through your company", other: "Credentials on this computer" };
    const names = (a && a.profiles) || [];
    return [line(!a ? "Account" : a.account ? "Account ········" + a.account : "Not connected", !a ? "Asking AWS…" : a.problem || how[a.style] || "Credentials on this computer",
      a && h("button", { class: "btn" + (a.account ? "" : " primary"), onclick: () => VR.openConnect() }, a.account ? "Change" : "Connect")),
    names.length > 1 && line("Profile", "From the AWS command line's settings", VR.menu({ key: "profile", label: "AWS profile", value: a.profile, options: names.map(n => ({ id: n, name: n })), pick: VR.setProfile }))];
  }
  // The programs the app works with, and what is missing.
  function programRows() {
    const oc = VR.program("opencode"), git = VR.program("git"), gh = S.github;
    const busy = p => h("span", { class: "row faint" }, h("span", { class: "spin" }), p.state === "installing" ? "Installing" : "Starting");
    const install = (p, name) => p.state === "installing" || p.state === "starting" ? busy(p) : h("button", { class: "btn", onclick: () => name === "opencode" ? VR.openDialog("opencode") : VR.installProgram(name) }, p.state === "failed" ? "Fix" : "Install");
    return [oc && line("opencode", oc.state === "ready" ? `Version ${oc.version}, runs your tasks` : oc.state === "failed" ? "It didn't start" : "Runs your tasks", oc.state !== "ready" && install(oc, "opencode")),
      line("GitHub", gh && !gh.sign_in ? gh.problem || "Connected" : "For pull requests and issues", gh && gh.sign_in && h("button", { class: "btn", onclick: VR.connectGitHub }, "Connect")),
      git && git.state !== "ready" && line("git", git.error || "For branches, and a separate copy for each task", install(git, "git"))];
  }
  function frontierRows(s) {
    if (!s || s.team || !s.configured) return null;
    const help = VR.helpOf(s), provider = s.providers.find(p => p.id === s.provider);
    const f = VR.frontierOf(s, s.fallback !== "off" ? s.fallback : s.hybrid), id = f ? f.id : s.default_frontier;
    return sect("Frontier model",
      line("Model", VR.frontierNote(s), VR.frontierMenu(s, VR.saveSetup)),
      s.gpu && help !== "none" && line("What it does", HELP.find(x => x.id === help).sub, VR.menu({ key: "help", label: "What it does", value: help, options: HELP,
        pick: v => VR.saveSetup({ fallback: ["both", "fallback"].includes(v) ? id : "off", hybrid: ["both", "hybrid"].includes(v) ? id : "off" }) })),
      help !== "none" && !s.canada && line("Runs on", provider && provider.line, VR.menu({ key: "provider", label: "Runs on", value: s.provider, options: s.providers.map(p => ({ id: p.id, name: p.name, sub: p.line })), pick: v => VR.saveSetup({ provider: v }) })));
  }

  VR.views.settings = () => {
    const s = S.setup, a = S.account, p = S.prefs;
    return { title: "Settings", body: h("div", { class: "body", "data-scroll": "settings" }, h("div", { class: "page" },
      sect("GPU", gpuRows(s)),
      frontierRows(s),
      sect("AWS", awsRows(a, p)),
      sect("Agents",
        line("Permissions", VR.accessById(p.access).sub, VR.accessMenu(false, p.access || "commands", v => VR.setAccess(null, v))),
        line("Effort", "How long the model thinks before it answers", VR.effortMenu(false, VR.newModel(), p.effort || "medium", v => VR.setEffort(null, v))),
        line("Work in a separate copy", "Each new task gets its own git worktree of the latest default branch", VR.switch("Work in a separate copy", !p.inplace, () => VR.setPref({ inplace: !p.inplace })))),
      S.projects.length > 0 && sect("Projects", S.projects.map(f => line(VR.base(f), VR.shortPath(f, S.info && S.info.home), h("button", { class: "btn plain", title: "The folder stays on your computer", "aria-label": "Remove " + VR.base(f) + " from the list", onclick: () => VR.removeProject(f) }, "Remove")))),
      sect("Connected", programRows()),
      sect("Your own editor", line("The vramless command", S.info && S.info.command === false ? "Use the same GPU with opencode in your editor or terminal" : "Run vramless up in a project folder: it opens opencode there, on the same GPU", S.info && S.info.command === false && h("button", { class: "btn", onclick: VR.installCommand }, "Install"))),
      h("p", { class: "note", style: "margin-top:32px" }, `Vramless ${(S.info && S.info.version) || ""}`, S.update && [". ", h("button", { class: "link", onclick: () => VR.openPage(S.update.url) }, `Get ${S.update.version.replace(/^v/, "")}`)]))) };
  };
})();
