// Settings.
(() => {
  const S = VR.state, h = VR.h;
  const line = (name, sub, control) => h("div", { class: "kv" }, h("div", { class: "grow" }, name, sub && h("div", { class: "sub" }, sub)), control);
  const sect = (name, ...rows) => h("section", { class: "sect" }, h("div", { class: "row" }, h("h2", {}, name)), h("div", { class: "list" }, rows));

  // The menus that are here and elsewhere: a task's own, or what new tasks start with.
  VR.effortMenu = (model, value, pick) => {
    const efforts = VR.effortsOf(S.models, model);
    if (efforts && !efforts.length) return h("span", { class: "fixed", title: "This model has no effort setting: it always thinks as much as it does by itself" }, VR.icon("gauge", 14), "Fixed effort");
    if (!efforts) return null; // the models are on their way
    const f = S.setup && VR.frontierOf(S.setup, S.setup.fallback);
    const meanwhile = VR.ownModel(S.setup, model) && f && (S.gpu || {}).state !== "ready" && f.efforts && !f.efforts.length;
    return VR.menu({ key: "effort", label: "Effort", icon: "gauge", bare: true, value: efforts.some(e => e.id === value) ? value : "default", options: efforts, pick,
      text: VR.effortText(efforts, value), note: meanwhile && `${f.name} answers until your GPU is ready, and its effort is fixed.` });
  };
  VR.accessMenu = (bare, value, pick) => VR.menu({ key: bare ? "access" : "access-set", label: "Permissions", icon: bare && "shield", bare, value, text: value ? null : "opencode's own rules", options: VR.ACCESS, pick });

  function gpuRows(s) {
    if (!s) return [line(S.setupError || "Reading your setup…")];
    const m = s.models.find(x => x.id === s.model), tier = m && s.tiers.find(t => t.id === m.tier), r = s.regions.find(x => x.id === s.region);
    if (s.team) {
      const t = VR.teamNow(S), at = s.own && VR.placeName({ ...s, ...s.own });
      return [line(`Your team's GPU in ${r ? r.city : s.region}`, m && `${m.family} on ${tier.gpu}. ` + (t ? VR.whoIsOn(t) : "")),
        t && line("Your context", "What you reserve on the team's GPU", VR.menu({ key: "team-context", label: "Your context", value: t.context, options: VR.contexts(t), pick: v => VR.saveTeam({ context: v }) })),
        line("Your own GPU", at ? `${at}. Moving to it leaves your place to your teammates` : "A GPU that only you use", h("button", { class: "btn", onclick: () => VR.openSetup("own") }, at ? "Use it" : "Set up"))];
    }
    const join = VR.teamToJoin(S, s.canada), team = join && line(join.member ? "Your team" : "Your AWS account has a team", `${join.name} in ${join.city}. Its GPU is ${join.on ? "on" : "off"}. ${VR.whoIsOn(join)}`, h("button", { class: "btn primary", onclick: () => VR.openSetup("team") }, join.member ? "Use it" : "Join"));
    if (!s.gpu || !s.configured) return [team, line("No GPU", s.gpu ? "Choose one to start" : "A frontier model answers everything", h("button", { class: "btn", onclick: VR.openSetup }, "Add a GPU"))];
    const times = [5, 15, 30, 60];
    if (!times.includes(s.idle)) times.push(s.idle);
    return [team, line(tier && r ? `${tier.name} in ${r.city}` : s.model, m && `${m.family}, ${m.context} context`, h("button", { class: "btn", onclick: VR.openSetup }, "Change")),
      line("Turn off after", "Without a request", VR.menu({ key: "idle", label: "Turn off after", value: s.idle, options: times.sort((a, b) => a - b).map(n => ({ id: n, name: n + " minutes" })), pick: v => VR.saveSetup({ idle: v }) })),
      s.deployed && line("Delete from AWS", "Everything Vramless made in your account", h("button", { class: "btn plain", onclick: () => VR.openDialog("remove") }, "Delete"))];
  }
  function limitRows(p) {
    const limits = [0, 2, 5, 10, 20, 50, 100];
    if (!limits.includes(p.limit)) limits.push(p.limit);
    return [line("Daily limit", "For your GPU and frontier models, by UTC day. Watched while the app is open", VR.menu({ key: "limit", label: "Daily limit", value: p.limit, options: limits.sort((a, b) => a - b).map(n => ({ id: n, name: n ? VR.usd(n) : "No limit" })), pick: v => VR.setPref({ limit: v }) })),
      p.limit > 0 && line("At the limit", p.limit_stop ? "The GPU and the tasks on your AWS bill stop, until you choose to go on" : "You get a notification, and everything goes on", VR.menu({ key: "atlimit", label: "At the limit", value: p.limit_stop, options: [{ id: false, name: "Warn me" }, { id: true, name: "Stop" }], pick: v => VR.setPref({ limit_stop: v }) }))];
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
    if (!s || !s.configured) return null;
    const help = VR.helpOf(s), provider = s.providers.find(p => p.id === s.provider);
    const f = VR.frontierOf(s, s.fallback !== "off" ? s.fallback : s.hybrid), id = f ? f.id : s.default_frontier;
    return sect("Frontier model",
      line("Model", VR.frontierNote(s), VR.frontierMenu(s, VR.saveSetup)),
      s.gpu && help !== "none" && line("What it does", VR.HELP.find(x => x.id === help).sub, VR.helpMenu(s, id, VR.saveSetup)),
      help !== "none" && !s.canada && !s.team && line("Runs on", provider && provider.line, VR.menu({ key: "provider", label: "Runs on", value: s.provider, options: s.providers.map(p => ({ id: p.id, name: p.name, sub: p.line })), pick: v => VR.saveSetup({ provider: v }) })));
  }

  // Shown when there is something to free.
  function copiesRow() {
    const c = VR.spareCopies(S), n = c.dirs.length;
    return n > 0 && line("Copies of settled tasks", `${n === 1 ? "1 copy takes" : n + " copies take"} ${VR.size(c.bytes)}. Branches stay, and a task you take up again gets its copy back. Files git ignores in them are deleted`,
      h("button", { class: "btn", disabled: S.busy === "copies", onclick: VR.freeCopies }, S.busy === "copies" ? "Removing…" : "Remove"));
  }

  VR.views.settings = () => {
    const s = S.setup, a = S.account, p = S.prefs;
    return { title: VR.hostNow(S) ? "Settings of " + VR.hostNow(S).name : "Settings", body: h("div", { class: "body", "data-scroll": "settings" }, h("div", { class: "page" },
      sect("GPU", gpuRows(s)),
      frontierRows(s),
      s && s.configured && !s.team && sect("Spending", limitRows(p)),
      sect("AI accounts", VR.accountRows()),
      sect("Your own hardware", VR.localRow()),
      sect("AWS", awsRows(a, p)),
      sect("Agents",
        line("Helpers", p.helper ? "A task's model hands them well-defined work, and checks it" : "Name a model to let a strong one lead and another do the work", VR.menu({ key: "helper", label: "Helpers", value: p.helper ? p.helper.providerID + "/" + p.helper.id : "", text: p.helper ? VR.modelName(p.helper) : "None",
          options: [{ id: "", name: "None", sub: "The task's model does everything" }, ...VR.modelOptions(p.helper)], pick: v => v ? VR.pickModel(m => VR.setPref({ helper: m }))(v) : VR.setPref({ helper: null }) })),
        line("Permissions", VR.accessById(p.access).sub, VR.accessMenu(false, p.access || "commands", v => VR.setAccess(null, v))),
        line("Work in a separate copy", "Each new task gets its own git worktree of the latest default branch", VR.switch("Work in a separate copy", !p.inplace, () => VR.setPref({ inplace: !p.inplace }))),
        copiesRow()),
      sect("Other computers", VR.computerRows()),
      sect("This app", line("Notifications", "When a task finishes or needs you, and when your GPU is ready or about to turn off", VR.switch("Notifications", !p.quiet, () => VR.setPref({ quiet: !p.quiet })))),
      S.projects.length > 0 && sect("Projects", S.projects.map(f => line(VR.base(f), VR.shortPath(f, S.info && S.info.home), h("button", { class: "btn plain", title: "The folder stays on your computer", "aria-label": "Remove " + VR.base(f) + " from the list", onclick: () => VR.removeProject(f) }, "Remove")))),
      sect("Connected", programRows()),
      sect("Your own editor", line("The vramless command", S.info && S.info.command === false ? "Use the same GPU with opencode in your editor or terminal" : "Run vramless up in a project folder: it opens opencode there, on the same GPU", S.info && S.info.command === false && h("button", { class: "btn", onclick: VR.installCommand }, "Install"))),
      h("p", { class: "note", style: "margin-top:32px" }, `Vramless ${(S.info && S.info.version) || ""}`, S.update && [". ", (({ text, does }) => h("button", { class: "link", disabled: !does, onclick: () => VR.update(does) }, text))(VR.updateRow(S.update))]))) };
  };
})();
