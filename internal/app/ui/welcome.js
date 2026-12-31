// The first run: what should answer the tasks, then the steps that this needs, one at a time.
// AWS and the GPU are the app's own screens (connect.js, setup.js) with the steps on top.
(() => {
  const S = VR.state, h = VR.h, I = VR.icon;
  const spinner = () => h("span", { class: "spin" });

  // Ends what a step was waiting for in the browser.
  const stop = () => {
    if (["browser", "choose"].includes(S.aws.state)) VR.stopAws();
    if (["installing", "browser", "failed"].includes(S.ghLogin.state)) VR.stopGitHub();
  };
  VR.guide = step => {
    stop();
    S.guide = step;
    if (!step) return VR.openNew();
    if (step === "aws") return VR.openConnect({ then: () => { if (S.guide === "aws") VR.guide(VR.nextStep(S)); } });
    if (step === "gpu") return VR.openSetup();
    VR.go("welcome");
    if (step === "tools" || step === "models") VR.pollPrograms();
    if (step === "models") { VR.loadAccounts(); VR.watchLocal(); }
    if (step === "openrouter") { VR.pollPrograms(); VR.loadAccounts(); VR.loadOpenRouter(); }
    if (step === "github" && (!S.github || S.github.sign_in)) VR.loadGitHub(true);
  };
  VR.nextGuide = () => {
    const next = VR.nextStep(S), s = S.setup;
    VR.guide(next);
    // Someone who went through it again and chose other models has a GPU still: does it go?
    if (!next && S.way !== "aws" && s && s.configured && (s.gpu || s.team) && !S.prefs.no_gpu && VR.hasOther(S)) VR.openDialog("noGpu", { stays: true });
  };
  // The steps again, for someone who has been through them: what is there already is shown as done.
  VR.startOver = () => { S.way = null; VR.guide("hello"); };

  // What a step is about: its icon, its name, and one sentence.
  VR.hero = (mark, title, lead) => h("div", { class: "hero" }, h("span", { class: "tile" }, mark.nodeType ? mark : I(mark, 24)), h("h1", {}, title), lead && h("p", { class: "lead" }, lead));
  // The steps come up softly, each time another one is there.
  VR.rise = () => VR.stepsOf(S).findIndex(s => s.id === S.guide) % 2 ? " rise" : " rise again";

  // The top of every step: where the person is, and the way out.
  VR.guideHead = () => {
    const steps = VR.stepsOf(S), at = steps.findIndex(s => s.id === S.guide);
    return h("header", { class: "head" }, h("img", { src: "logo.svg", width: 18, height: 18, alt: "" }), h("b", {}, "Vramless"), h("span", { class: "grow" }),
      at >= 0 && h("nav", { class: "steps", "aria-label": "Setup steps" }, steps.map((s, i) => {
        const done = VR.stepDone(S, s.id);
        return h("button", { class: i === at ? "on" : done ? "done" : "", "aria-current": i === at ? "step" : null, disabled: i >= at || !!S.saving, onclick: () => VR.guide(s.id) },
          h("i", {}, done ? I("check", 11) : String(i + 1)), s.name);
      })),
      h("button", { class: "btn plain", disabled: !!S.saving, onclick: () => VR.guide(null) }, "Skip setup"));
  };
  const big = (text, fn, primary = true) => h("button", { class: "btn big " + (primary ? "primary" : "plain"), onclick: fn }, text);
  VR.guideSkip = () => h("button", { class: "btn plain big skip", onclick: VR.nextGuide }, "Skip for now");
  VR.guideDone = (mark, title, name, sub, ...more) => [VR.hero(mark, title), h("div", { class: "list" }, h("div", { class: "kv" }, h("div", { class: "grow" }, name, h("div", { class: "sub" }, sub)), h("span", { class: "ok" }, I("check", 15)))),
    big("Continue", VR.nextGuide), more];

  const WAYS = [{ id: "account", icon: "agents", name: "Your AI subscription", sub: "Claude, ChatGPT, GitHub Copilot, or Google", foot: "Uses the plan you pay for" },
    { id: "openrouter", icon: "bars", name: "OpenRouter", sub: "Cheap open models with one key. For when your plan runs out, or without one", foot: "Pay for what you use" },
    { id: "local", icon: "monitor", name: "Your own hardware", sub: "A model that runs on your computer or in your network", foot: "Your code stays with you" },
    { id: "aws", icon: "shield", name: "A private GPU in AWS", sub: "An open model in your own AWS account, for people and teams who keep their work private", foot: "AWS bills it while it's on" }];
  const hello = () => h("div", { class: "hello" }, h("img", { src: "logo.svg", width: 104, height: 104, alt: "" }),
    h("h1", {}, "Welcome to Vramless"), h("p", { class: "lead" }, "Your own AI coding agent. What should answer your tasks?"),
    h("div", { class: "ways four" }, WAYS.map(w => h("button", { class: "way", onclick: () => { S.way = w.id; VR.nextGuide(); } },
      h("span", { class: "row" }, h("span", { class: "tile small" }, I(w.icon, 17)), h("b", { class: "grow cut" }, w.name), I("chevron-right", 14)), h("span", { class: "muted" }, w.sub), h("span", { class: "faint" }, w.foot)))),
    h("p", { class: "note" }, "You can add the others later, in the settings."),
    h("p", { class: "note" }, "Vramless on your desktop already? ", h("button", { class: "link", onclick: VR.pairComputer }, "Use that computer")));

  const WHAT = { opencode: ["opencode", "The open source agent that runs your tasks"], gh: ["GitHub CLI (gh)", "For pull requests, issues and pushing branches"], git: ["git", "For branches, and a separate copy for each task"] };
  function tool(p) {
    const [name, what] = WHAT[p.name], busy = ["installing", "starting"].includes(p.state);
    const sub = p.state === "failed" ? h("div", { class: "err" }, p.error)
      : p.state === "installing" ? h("div", { class: "sub num" }, VR.soFar(p) || "Installing")
      : h("div", { class: "sub" }, p.state === "missing" && p.error && !/isn't on this computer/.test(p.error) ? p.error[0].toUpperCase() + p.error.slice(1) : what);
    return h("div", { class: "kv" }, h("div", { class: "grow" }, name, sub, p.state === "installing" && VR.progress(p)),
      p.state === "ready" ? h("span", { class: "ok" }, p.version && h("span", { class: "faint num" }, p.version), I("check", 15))
        : busy ? h("span", { class: "row faint" }, spinner(), p.state === "starting" && "Starting")
        : h("button", { class: "btn primary", "aria-label": `${p.state === "failed" ? "Try again" : "Install"}: ${p.name}`, onclick: () => VR.fixProgram(p) }, p.state === "failed" ? "Try again" : "Install"));
  }
  function toolsStep() {
    const list = VR.toolsOf(S.programs), left = list.some(p => ["missing", "failed"].includes(p.state)), busy = list.some(p => p.state === "installing");
    return [VR.hero("terminal", "Your tools", "Vramless works on top of these. It installs what is missing."),
      list.length ? h("div", { class: "list" }, list.map(tool)) : h("p", { class: "row muted wait" }, spinner(), "Looking for them"),
      list.length > 0 && big(left ? "Continue without" : "Continue", VR.nextGuide, !left),
      busy && !left && h("p", { class: "note center" }, "The install goes on in the meantime.")];
  }
  // What the person has already, the kind they chose first.
  function modelsStep() {
    const local = S.way === "local", lists = [h("div", { class: "list" }, VR.accountRows(local ? null : "openrouter")), h("div", { class: "list" }, VR.localRow())];
    return [local ? VR.hero("monitor", "Your own hardware", "Vramless finds the model server that runs on your computer. An AI account can help it, if you have one.")
      : VR.hero("agents", "Your AI accounts", "Connect the ones you have. A model on your own hardware works beside them."),
      local ? lists.reverse() : lists, VR.stepDone(S, "models") ? big("Continue", VR.nextGuide) : VR.guideSkip()];
  }
  // OpenRouter: the key, then the model. For someone with a plan it is what a task goes on with when
  // the plan runs out; for someone without one it answers the tasks.
  function openRouterStep() {
    const first = S.way === "openrouter", now = (S.accounts || []).find(a => a.id === "openrouter"), at = S.accountLogin;
    const hero = VR.hero("bars", first ? "Connect OpenRouter" : "When your plan runs out",
      first ? "One key gives your agent cheap open models. You pay OpenRouter for what you use." : "Add OpenRouter, and go on with a cheap open model when your subscription hits its limit. No graphics card needed.");
    const safe = h("p", { class: "note center" }, "Your code goes to OpenRouter and the model's provider. Vramless only uses providers that keep nothing and don't train on it.");
    if (!S.accounts) return [hero, h("div", { class: "list" }, VR.accountsWait()), VR.guideSkip(), safe];
    if (!VR.hasOpenRouter(S)) {
      const busy = at.id === "openrouter" && ["working", "installing"].includes(at.state), key = S.orKey.trim();
      const go = () => key && !busy && VR.connectKey("openrouter", key);
      return [hero, h("div", { class: "list" },
        h("div", { class: "kv" }, h("input", { class: "field grow", type: "password", autocomplete: "off", spellcheck: "false", "data-key": "or-key", "aria-label": "OpenRouter key", placeholder: "Paste your OpenRouter key (sk-or-…)", value: S.orKey, disabled: busy,
          oninput: e => VR.set({ orKey: e.target.value }), onkeydown: e => { if (e.key === "Enter") go(); } }), busy ? h("span", { class: "row faint" }, spinner(), "Connecting") : h("button", { class: "btn primary", disabled: !key, onclick: go }, "Connect")),
        h("div", { class: "kv" }, h("div", { class: "grow" }, "No key yet?", h("div", { class: "sub" }, "Make one on OpenRouter, and set a spending limit on it")), h("button", { class: "btn", onclick: () => VR.openPage("https://openrouter.ai/settings/keys") }, "Get a key"))),
        at.id === "openrouter" && at.state === "failed" && h("p", { class: "err" }, at.error),
        VR.guideSkip(), safe, h("p", { class: "note center" }, "opencode keeps the key on this computer. Vramless passes each request on to OpenRouter and never keeps the key.")];
    }
    const picks = (S.openRouter && S.openRouter.models) || [], saved = first ? S.prefs.model : S.prefs.backup;
    const chosen = picks.find(m => saved && saved.providerID === "openrouter" && saved.id === m.id) || picks[0];
    const choose = m => { const model = { providerID: "openrouter", id: m.id }; VR.setPref(first ? { model, backup: model } : { backup: model }); };
    return [hero, h("div", { class: "list" }, h("div", { class: "kv" },
      h("div", { class: "grow" }, "OpenRouter is connected", h("div", { class: "sub" }, now.using.includes("env") ? "With the key in your environment" : "opencode keeps your key on this computer")),
      now.using.some(u => u !== "env") && h("button", { class: "btn plain", onclick: () => VR.openDialog("dropAccount", { id: "openrouter" }) }, "Remove"), h("span", { class: "ok" }, I("check", 15)))),
      !S.openRouter ? h("p", { class: "row muted wait" }, spinner(), "Asking OpenRouter for its prices") : picks.length > 0 && h("div", { class: "list", role: "radiogroup", "aria-label": first ? "Model for your tasks" : "Model for when your plan runs out" },
        picks.map(m => h("button", { class: "pick", role: "radio", "aria-checked": String(m === chosen), onclick: () => choose(m) },
          VR.modelLogo(m.brand || "openrouter", 20), h("span", { class: "grow" }, m.name, h("small", {}, "By " + m.by)),
          h("span", { class: "faint num" }, VR.priceOf(S, { providerID: "openrouter", id: m.id })), h("span", { class: "ok", style: m === chosen ? "" : "visibility:hidden" }, I("check", 15))))),
      picks.length > 0 && h("p", { class: "note center" }, "You can switch model in any task."),
      big("Continue", VR.nextGuide), safe];
  }
  function githubStep() {
    const g = S.github, on = VR.gitHubLogin();
    if (on) return [VR.hero("git-pull", on.title), on.body, h("div", { class: "row acts" }, on.actions)];
    if (!g) return [VR.hero("git-pull", "Connect GitHub"), h("p", { class: "row muted wait" }, spinner(), "Checking GitHub")];
    if (!g.sign_in && !g.problem) return VR.guideDone("git-pull", "GitHub is connected", "GitHub", "For pull requests, issues and pushing branches");
    return [VR.hero("git-pull", "Connect GitHub", "Start tasks from your issues, open pull requests and merge them, all in Vramless."),
      !g.sign_in && h("p", { class: "err" }, g.problem),
      g.sign_in ? big("Connect GitHub", VR.connectGitHub) : big("Try again", () => { VR.set({ github: null }); VR.loadGitHub(true); }), VR.guideSkip()];
  }
  VR.views.welcome = () => ({ body: h("div", { class: "setup" }, VR.guideHead(),
    h("div", { class: "body", "data-scroll": "welcome-" + S.guide }, ["github", "tools", "models", "openrouter"].includes(S.guide) ? h("div", { class: "form narrow" + VR.rise() }, S.guide === "tools" ? toolsStep() : S.guide === "models" ? modelsStep() : S.guide === "openrouter" ? openRouterStep() : githubStep()) : hello())) });
})();
