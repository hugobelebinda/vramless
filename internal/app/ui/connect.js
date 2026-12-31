// What the app connects to: the programs it runs, AWS, GitHub and OpenRouter. Each
// is a pop-up with one button, or, for AWS, a screen of its own.
(() => {
  const S = VR.state, h = VR.h, I = VR.icon, api = VR.api;
  const mb = n => Math.round(n / 1048576);
  const spinner = () => h("span", { class: "spin" });
  // How far a download is, or a moving light while its size isn't known.
  const progress = VR.progress = p => h("div", { class: "bar" + (p.total ? "" : " moving"), role: "progressbar", "aria-label": "Progress" },
    h("i", { style: p.total ? `width:${Math.min(100, 100 * p.done / p.total).toFixed(1)}%` : null }));
  const soFar = VR.soFar = p => p.total ? `${mb(p.done)} of ${mb(p.total)} MB` : "";

  // ---- the programs: opencode, gh and git
  VR.program = name => S.programs.find(p => p.name === name) || null;
  VR.ocReady = () => (VR.program("opencode") || {}).state === "ready";
  let programTimer, asked = false, last = "start"; // what was last asked of opencode
  VR.pollPrograms = async () => {
    clearTimeout(programTimer);
    const was = VR.ocReady();
    try { S.programs = await api.programs(); } catch { /* the app is closing, or asks again */ }
    const oc = VR.program("opencode"), now = VR.ocReady();
    if (S.guide) asked = true; // the first run has a step for it
    if (oc && oc.state === "missing" && !asked && S.settled) { asked = true; VR.openDialog("opencode"); }
    if (now && !was) { VR.closeDialog("opencode"); VR.ocStarted(); }
    VR.set({});
    if (!now || S.programs.some(p => p.state === "installing") || (S.guide === "tools" && !VR.stepDone(S, "tools"))) programTimer = setTimeout(VR.pollPrograms, 700);
  };
  const program = async (name, what) => {
    if (name === "opencode") last = what;
    try { await api.program(name, what); } catch (e) { VR.toast(e.message); }
    return VR.pollPrograms();
  };
  VR.installProgram = name => program(name, "install");
  VR.startOpencode = () => program("opencode", "start");
  VR.fixProgram = p => p.name === "opencode" && p.state === "failed" && last === "start" ? VR.startOpencode() : VR.installProgram(p.name);

  // ---- pop-ups. One is open at a time, over everything else.
  const dialogs = VR.dialogs = {};
  let before = null; // what had the focus
  const shade = h("div", { id: "shade" });
  // One that stays comes back after the one that was opened from it.
  VR.openDialog = (kind, extra) => { if (!S.dialog) before = document.activeElement; const under = S.dialog && (S.dialog.stays ? S.dialog : S.dialog.under); VR.set({ menu: null, dialog: { kind, under, ...extra } }); };
  VR.closeDialog = kind => {
    if (!S.dialog || (kind && S.dialog.kind !== kind)) return;
    if (S.dialog.leave) S.dialog.leave();
    if (S.dialog.under) return VR.set({ dialog: S.dialog.under });
    VR.set({ dialog: null });
    if (before && before.isConnected) before.focus();
    before = null;
  };
  VR.drawDialog = morph => {
    if (!shade.isConnected) document.body.append(shade);
    const d = S.dialog && dialogs[S.dialog.kind](S.dialog), opening = d && !shade.firstChild;
    morph(shade, h("div", { id: "shade", class: d ? "on" : "" }, d && h("div", { class: "dialog", role: "dialog", "aria-modal": "true", "aria-label": d.title, tabindex: -1 },
      h("div", { class: "in" }, d.icon && h("div", { class: "marks" }, d.icon), h("h1", {}, d.title), d.body),
      h("div", { class: "row end" }, d.actions))));
    document.getElementById("app").inert = !!d; // the keyboard stays in the pop-up
    if (opening) (shade.querySelector(".btn.primary") || shade.firstChild).focus();
  };
  const button = (text, fn, primary, off) => h("button", { class: "btn" + (primary ? " primary" : " plain"), disabled: off, onclick: fn }, text);
  const say = text => h("p", { class: "muted" }, text);
  const wrong = text => text && h("p", { class: "err" }, text);

  // A settled task goes for good (D86). What is only in its copy is said first.
  dialogs.deleteTask = d => {
    const t = S.tasks[d.task], put = more => VR.set({ dialog: S.dialog && { ...S.dialog, ...more } });
    const go = async () => {
      put({ busy: true, error: null });
      try { const why = await VR.deleteTask(t, !!d.why); if (why) return put({ busy: false, why }); } catch (e) { return put({ busy: false, error: e.message }); }
      VR.closeDialog();
    };
    const copy = t && VR.within(VR.dirOf(t), S.info && S.info.copies);
    return { title: d.why ? "Delete its unsaved work too?" : "Delete this task?", body: [h("p", {}, t ? VR.titleOf(t) : ""),
      h("p", { class: "muted", style: "margin-top:10px" }, d.why ? `This task's copy of the project has ${d.why}. They are nowhere else.` : copy ? "This deletes the conversation and the task's copy of the project. Its branch and its pull request stay." : "This deletes the conversation. The files in your project stay as they are."),
      h("p", { class: "note" }, "This can't be undone."), wrong(d.error)],
    actions: [button("No", () => VR.closeDialog(), false, d.busy), h("button", { class: "btn danger", disabled: d.busy || !t, onclick: go }, d.busy && h("span", { class: "spin" }), d.busy ? "Deleting" : "Yes, delete it")] };
  };

  // "/delegate" with no model for the helpers. The message waits in its box.
  dialogs.helper = d => {
    const back = () => { VR.closeDialog("helper"); VR.set({ newError: null }); VR.focusBox(d.box); };
    const pick = VR.pickModel(async m => { await VR.setPref({ helper: m }); if (S.prefs.helper) back(); });
    return { title: "Choose a model for your helpers", body: [say("Your task's model plans the work and reviews it. Helpers write the code, on the model you choose here. It can be one on your own hardware."),
      h("div", { class: "list models grouped", "data-scroll": "helper" }, VR.modelOptions(null, false).map((o, i, all) => [VR.groupHead(o, all[i - 1]), h("button", { class: "pick", onclick: () => pick(o.id) }, h("span", { class: "grow" }, o.name, o.sub && h("small", {}, o.sub)), VR.modelLogo(o.logo || "", 16))])),
      h("p", { class: "note" }, "You can change it in Settings, under Agents.")],
    actions: button("Not now", back) };
  };

  // The day costs more than the person wanted. Nothing goes on until they say so.
  dialogs.limit = d => {
    const l = VR.limitOf(S);
    return { title: "You reached today's limit", body: [say(`Today cost ${VR.usd(l.spent)} so far, and your limit is ${VR.usd(l.limit)} a day.`), h("p", { class: "note" }, "A new day starts at midnight UTC. A model hosted by opencode still answers.")],
      actions: [button("Change the limit", () => { VR.closeDialog(); VR.openSettings(); }), button("Go on today", () => { VR.goOnToday(); VR.closeDialog(); if (d.go) d.go(); }, true)] };
  };
  dialogs.opencode = () => {
    const p = VR.program("opencode") || { state: "missing" }, close = () => VR.closeDialog();
    if (p.state === "installing" || p.state === "starting")
      return { title: p.state === "starting" ? "Starting opencode" : "Installing opencode", body: [say("You can set up the rest in the meantime."), progress(p), h("p", { class: "note num" }, soFar(p) || " ")], actions: button("Hide", close) };
    if (p.state === "failed" && last === "install") return { title: "opencode wasn't installed", body: wrong(p.error), actions: [button("Not now", close), button("Try again", () => VR.installProgram("opencode"), true)] };
    if (p.state === "failed") return { title: "opencode didn't start", body: wrong(p.error), actions: [button("Not now", close), button("Install it again", () => VR.installProgram("opencode")), button("Try again", VR.startOpencode, true)] };
    return { title: "Install opencode", body: [say("It is the open source agent that reads your code, edits it and runs commands. Vramless works on top of it."),
      p.error && !/isn't on this computer/.test(p.error) && h("p", { class: "note" }, p.error[0].toUpperCase() + p.error.slice(1) + ".")],
    actions: [button("Not now", close), button("Install", () => VR.installProgram("opencode"), true)] };
  };
  // Where a task would start while opencode isn't there.
  VR.needsOpencode = () => {
    const p = VR.program("opencode");
    if (!p || ["ready", "starting"].includes(p.state)) return null;
    return h("div", { class: "ask" }, h("div", { class: "grow" }, p.state === "installing" ? "Installing opencode" : p.state === "failed" ? (last === "install" ? "opencode wasn't installed" : "opencode didn't start") : "Tasks need opencode",
      h("div", { class: "muted cut", style: "font-size:var(--sm)" }, p.state === "installing" ? soFar(p) || "One moment" : p.state === "failed" ? p.error : "The open source agent that Vramless runs")),
    p.state === "installing" ? spinner() : h("button", { class: "btn primary", onclick: () => p.state === "failed" ? VR.openDialog("opencode") : VR.installProgram("opencode") }, p.state === "failed" ? "Fix it" : "Install"));
  };

  // ---- GitHub, through its own command line tool and a one-time code
  let ghTimer;
  const pollGitHub = async () => {
    clearTimeout(ghTimer);
    try { S.ghLogin = await api.ghLogin(); } catch { /* asks again */ }
    if (S.ghLogin.state === "done") { VR.closeDialog("github"); VR.set({ github: null }); VR.loadGitHub(true); if (S.guide === "github") VR.nextGuide(); else VR.toast("GitHub is connected"); return; }
    VR.set({});
    if (["installing", "browser"].includes(S.ghLogin.state)) ghTimer = setTimeout(pollGitHub, 1000);
  };
  VR.stopGitHub = () => { clearTimeout(ghTimer); if (S.ghLogin.state !== "done") { api.ghCancel().catch(() => {}); VR.set({ ghLogin: { state: "idle" } }); } };
  // In a pop-up, or in the first run's own step.
  VR.connectGitHub = async () => {
    S.ghLogin = { state: "installing" };
    if (S.guide === "github") VR.set({}); else VR.openDialog("github", { leave: VR.stopGitHub });
    try { S.ghLogin = await api.ghConnect(); } catch (e) { return VR.set({ ghLogin: { state: "failed", error: e.message } }); }
    pollGitHub();
  };
  VR.gitHubLogin = () => ["installing", "browser", "failed"].includes(S.ghLogin.state) ? dialogs.github() : null;
  dialogs.github = () => {
    const g = S.ghLogin, cancel = button("Cancel", () => S.dialog ? VR.closeDialog() : VR.stopGitHub());
    if (g.state === "failed") return { title: "GitHub isn't connected", body: wrong(g.error), actions: [cancel, button("Try again", VR.connectGitHub, true)] };
    if (g.state === "browser" && g.code) return { title: "Enter this code on GitHub", body: [
      h("button", { class: "code", title: "Copy the code", onclick: () => navigator.clipboard.writeText(g.code).then(() => VR.toast("Copied"), () => {}) }, g.code),
      h("p", { class: "note row" }, spinner(), "Waiting for GitHub in your browser")], actions: [cancel, h("button", { class: "btn", onclick: () => VR.openPage("https://github.com/login/device") }, "Open the page again")] };
    return { title: "Connecting GitHub", body: [say("For pull requests, issues and pushing branches."), progress(g), h("p", { class: "note num" }, soFar(g) || " ")], actions: cancel };
  };

  // ---- OpenRouter: the person authorizes Vramless there, and the key goes to their AWS account
  dialogs.openrouter = d => ({ title: "Connect OpenRouter", body: [say("Authorize Vramless in your browser. The key is stored in your own AWS account, and only requests with zero data retention are sent."),
    d.busy && h("p", { class: "note row" }, spinner(), "Waiting for OpenRouter in your browser"), wrong(d.error)],
  actions: [button("Cancel", () => VR.closeDialog()), button("Connect", async () => {
    VR.set({ dialog: { ...S.dialog, busy: true, error: null } });
    try { await api.openRouter(); } catch (e) { if (!VR.connects(e, d.then) && S.dialog && S.dialog.kind === "openrouter") VR.set({ dialog: { ...S.dialog, busy: false, error: e.message } }); return; }
    if (!S.dialog || S.dialog.kind !== "openrouter") return; // the person left it
    VR.closeDialog("openrouter");
    if (d.then) d.then();
  }, true, d.busy)] });

  // ---- deleting the GPU from AWS
  dialogs.remove = d => {
    const put = more => VR.set({ dialog: S.dialog && { ...S.dialog, ...more } });
    const go = async () => {
      put({ busy: true, error: null });
      try { await api.removeSetup(!!d.weights, !d.save); } catch (e) { if (!VR.connects(e, () => { VR.openSettings(); VR.openDialog("remove", { ...d, under: null, busy: true }); go(); })) put({ busy: false, error: e.message }); return; } // signed in, it goes on: they have said yes
      VR.closeDialog("remove");
      VR.toast("Deleting it from AWS");
      VR.refreshGpu();
    };
    return { title: "Delete your GPU from AWS?", body: [say("This removes everything Vramless made in your AWS account. Your tasks, code and usage stay on this computer."), VR.alsoDelete(d, put), wrong(d.error)],
      actions: [button("Cancel", () => VR.closeDialog()), h("button", { class: "btn danger", disabled: d.busy, onclick: go }, d.busy ? "Deleting" : "Delete")] };
  };

  // ---- the account has a GPU for one person already: theirs, or a colleague's
  dialogs.whose = d => ({ title: "Is this GPU yours?", body: [say(d.text + "."), h("p", { class: "note" }, "A GPU like this works for one person. If it's a colleague's, yours is set up next to it.")],
    actions: [button("Cancel", () => VR.closeDialog()), button("It's a colleague's", () => { VR.closeDialog(); d.pick("other"); }), button("It's mine", () => { VR.closeDialog(); d.pick("mine"); }, true)] });

  // ---- a new skill
  dialogs.skill = d => {
    const put = more => VR.set({ dialog: { ...S.dialog, error: null, ...more } }), name = VR.skillName(d.name || "");
    const field = (key, label, more) => h("label", { class: "ask-for" }, label, h(more.rows ? "textarea" : "input", { class: "field", "data-key": "skill-" + key, value: d[key] || "", oninput: e => put({ [key]: e.target.value }), ...more }));
    return { title: "New skill", body: [say("Instructions your agents follow when a task calls for them, in every project."),
      field("name", "Name", { placeholder: "release-notes", maxlength: 64 }), h("p", { class: "note" }, name ? "In a message: /" + name : "\u00a0"),
      field("description", "When to use it", { placeholder: "Writes release notes. Use it before a release", maxlength: 1024 }),
      field("text", "What the agent does", { rows: 7, placeholder: "Read the commits since the last tag. Group them by what changed for the user…" }), wrong(d.error)],
    actions: [button("Cancel", () => VR.closeDialog()), button(d.busy ? "Adding" : "Add the skill", async () => {
      put({ busy: true });
      try { await VR.newSkill({ name, description: d.description, text: d.text }); VR.closeDialog("skill"); } catch (e) { if (S.dialog && S.dialog.kind === "skill") put({ busy: false, error: e.message }); }
    }, true, d.busy || !name || !(d.description || "").trim() || !(d.text || "").trim())] };
  };

  // An action failed because something isn't connected: connect it, then go on with then.
  VR.connects = (e, then) => {
    if (e.needs === "aws") { VR.set({ dialog: null }); VR.openConnect({ then, again: true }); return true; }
    if (e.needs === "openrouter") { VR.openDialog("openrouter", { then }); return true; }
    if (e.needs === "quota" && S.view !== "setup") { VR.openSetup(); VR.toast(e.message); return true; }
    return false;
  };

  // ---- AWS: a screen like the setup's
  const mark = () => h("img", { src: "logos/amazon.svg", width: 26, height: 26, alt: "" });
  let awsTimer;
  const pollAws = async () => {
    clearTimeout(awsTimer);
    try { S.aws = await api.aws(); } catch { /* asks again */ }
    if (S.aws.state === "done") return connected();
    VR.set({});
    if (S.aws.state === "browser") awsTimer = setTimeout(pollAws, 1000);
  };
  async function connected() {
    S.aws = { state: "checking" };
    S.scores = null;
    VR.set({});
    await Promise.all([VR.loadPrefs(), VR.loadAccount()]);
    VR.refreshGpu();
    S.teams = null;
    VR.lookAhead(); // a team, and where the GPUs are: the setup's last step has them ready
    if (!S.account.account) return VR.set({ aws: { state: "failed", error: S.account.problem || "AWS doesn't accept this sign-in." } });
    const { then, back } = S.connect || {};
    S.aws = { state: "idle" };
    if (S.view !== "connect") return; // the person went on
    VR.go(back || "new", { connect: null });
    if (then) then(); else if (S.setup && !S.setup.configured) VR.openSetup(); else VR.toast("Connected to AWS");
  }
  const signIn = async request => {
    S.aws = { state: "browser" };
    VR.set({});
    try { await api.awsSignIn(request); } catch (e) { return VR.set({ aws: { state: "failed", error: e.message } }); }
    pollAws();
  };
  // again renews the sign-in the profile has, without asking how.
  VR.openConnect = async ({ then, again } = {}) => {
    if (S.view !== "connect") S.connect = { then, back: S.view };
    S.aws = { state: (again || S.guide) && !S.account ? "checking" : "idle" };
    VR.go("connect");
    if (!S.account) await VR.loadAccount();
    if (again && ["console", "company"].includes(S.account.style)) return signIn({ how: "again" });
    if (S.aws.state === "checking") VR.set({ aws: { state: "idle" } });
  };
  const leave = () => {
    clearTimeout(awsTimer);
    if (S.aws.state === "browser" || S.aws.state === "choose") api.awsCancel().catch(() => {});
    const back = S.connect && S.connect.back;
    VR.go(back && back !== "connect" && !(back === "setup" && !S.choice) ? back : "new", { connect: null, aws: { state: "idle" } });
  };
  const stop = VR.stopAws = () => { clearTimeout(awsTimer); api.awsCancel().catch(() => {}); VR.set({ aws: { state: "idle" } }); };

  function ways() {
    const a = S.aws, c = S.connect || {}, others = ((S.account && S.account.profiles) || []).filter(p => p !== "default" || S.account.style);
    const row = (name, sub, control) => h("div", { class: "kv" }, h("div", { class: "grow" }, name, h("div", { class: "sub" }, sub)), control);
    const company = () => signIn({ how: "company", address: c.address || "" });
    if (S.guide === "aws" && S.account && S.account.account && !c.other && a.state !== "failed") return VR.guideDone(mark(), "Your AWS account is connected", "Account ········" + S.account.account, "Your GPU will run in it",
      h("button", { class: "btn plain big skip", onclick: () => { c.other = true; VR.set({}); } }, "Use another account"));
    return [VR.hero(mark(), "Connect your AWS account", "Your GPU runs in your own AWS account. You sign in on AWS's page, and Vramless never sees your password."),
      a.state === "failed" && wrong(a.error),
      h("button", { class: "btn primary big", onclick: () => signIn({ how: "console" }) }, "Sign in with AWS"),
      h("div", { class: "list" },
        c.company ? h("div", { class: "kv" }, h("input", { class: "field grow", "data-key": "company", "aria-label": "Your company's AWS address", placeholder: "company.awsapps.com/start", value: c.address || "",
          oninput: e => { c.address = e.target.value; VR.set({}); }, onkeydown: e => { if (e.key === "Enter" && c.address) company(); } }),
          h("button", { class: "btn", disabled: !c.address, onclick: company }, "Continue"))
          : row("Through your company", "Your company's own AWS address", h("button", { class: "btn", onclick: () => { c.company = true; VR.set({}); requestAnimationFrame(() => document.querySelector("[data-key=company]")?.focus()); } }, "Sign in")),
        row("New to AWS", "It asks for an email and a card", h("button", { class: "btn", onclick: () => signIn({ how: "create" }) }, "Create an account")),
        others.length > 0 && row("Already on this computer", "A profile of the AWS command line", VR.menu({ key: "connect-profile", label: "AWS profile", text: "Choose", value: null, options: others.map(n => ({ id: n, name: n })), pick: async n => {
          VR.set({ aws: { state: "checking" } });
          try { await VR.savePrefs({ profile: n }); } catch (e) { return VR.set({ aws: { state: "failed", error: e.message } }); }
          connected();
        } }))), S.guide === "aws" && VR.guideSkip()];
  }
  function choices() {
    return [VR.hero(mark(), "Choose an account", "Your GPU will run in it. Making it needs a role that may create resources."),
      h("div", { class: "list" }, S.aws.roles.map(r => h("button", { class: "pick", onclick: async () => {
        VR.set({ aws: { state: "checking" } });
        try { await api.awsRole(r.account, r.role); } catch (e) { return VR.set({ aws: { state: "failed", error: e.message } }); }
        pollAws();
      } }, h("span", { class: "grow cut" }, r.name || r.account, r.name && h("span", { class: "faint num" }, "  " + r.account)), h("span", { class: "faint cut" }, r.role), I("chevron-right", 14)))),
      !S.aws.roles.length && h("p", { class: "err" }, "Your company gives you no AWS account yet. Ask whoever manages AWS there.")];
  }
  VR.views.connect = () => {
    const a = S.aws, waiting = a.state === "browser", main = waiting ? [VR.hero(mark(), "Finish in your browser", "Sign in on AWS's page. This window goes on by itself."),
      h("p", { class: "row muted wait" }, spinner(), "Waiting for AWS"),
      h("div", { class: "row acts" }, h("button", { class: "btn", onclick: () => api.awsPage().catch(e => VR.toast(e.message)) }, "Open the page again"), h("button", { class: "btn plain", onclick: stop }, "Cancel"))]
      : a.state === "checking" ? [VR.hero(mark(), "Connect your AWS account"), h("p", { class: "row muted wait" }, spinner(), "Checking your AWS account")]
      : a.state === "choose" ? choices() : ways();
    return { body: h("div", { class: "setup" },
      S.guide ? VR.guideHead() : h("header", { class: "head" }, h("img", { src: "logo.svg", width: 18, height: 18, alt: "" }), h("b", {}, "Vramless"), h("span", { class: "grow" }), h("button", { class: "btn plain", onclick: leave }, S.setup && S.setup.configured ? "Close" : "Not now")),
      h("div", { class: "body", "data-scroll": "connect" }, h("div", { class: "form narrow" + VR.rise() }, main))) };
  };
  VR.leaveConnect = leave;
})();
