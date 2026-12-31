// The models a person has already: accounts with AI services, and a server on their own hardware.
(() => {
  const S = VR.state, h = VR.h, api = VR.api, dialogs = VR.dialogs;
  const spinner = () => h("span", { class: "spin" });
  const say = text => h("p", { class: "muted" }, text), note = text => h("p", { class: "note" }, text), wrong = text => text && h("p", { class: "err" }, text);
  const button = (text, fn, primary, off) => h("button", { class: "btn" + (primary ? " primary" : " plain"), disabled: off, onclick: fn }, text);
  const row = (logo, name, sub, control) => h("div", { class: "kv" }, h("div", { class: "grow named" }, logo, h("div", { class: "grow" }, name, h("div", { class: "sub" }, sub))), control);
  const put = more => VR.set({ dialog: S.dialog && { ...S.dialog, ...more } });

  VR.modelName = m => { const x = S.models.find(x => x.providerID === m.providerID && x.id === m.id), own = VR.ownModel(S.setup, m); return own ? own.family : (x && x.name) || m.id; };

  let asking = null;
  VR.loadAccounts = () => asking = asking || (async () => {
    let error = null;
    if (VR.ocReady()) try { S.accounts = await api.accounts(); } catch (e) { error = e.message; }
    asking = null;
    S.accountsError = error;
    if (VR.hasOpenRouter(S)) VR.loadOpenRouter();
    if (VR.hasClaudePlan(S)) VR.loadPlans();
    if (error && ["welcome", "settings"].includes(S.view)) setTimeout(VR.loadAccounts, 1500);
    VR.set({});
  })();
  const nowOf = id => (S.accounts || []).find(a => a.id === id) || null;

  // The models offered on OpenRouter, with what they cost now.
  let pricing = null;
  VR.loadOpenRouter = () => pricing = pricing || (async () => {
    try { S.openRouter = await api.openRouterModels(); S.models = VR.privateOnly(S, S.models); } catch { /* asked again */ }
    pricing = null;
    VR.set({});
  })();
  // How much of the person's Claude plan is used. Claude Code is asked, which takes a moment.
  VR.hasClaudePlan = state => (state.accounts || []).some(a => a.id === "claude" && a.using.includes("plan"));
  let planning = null;
  VR.loadPlans = fresh => planning = planning || (async () => {
    try { S.plans = await api.plans(fresh); } catch { /* what is known stays */ }
    planning = null;
    VR.set({});
  })();

  // ---- the accounts
  // The makers' own programs, which keep the sign-in of a plan.
  const PROGRAMS = { claude: { name: "Claude Code", needs: "claude", runs: "Vramless uses it through opencode" }, google: { name: "Antigravity", needs: "antigravity", runs: "It runs your tasks with Google's models" } };
  const status = (a, now) => {
    const how = now.using.map(u => ({ plan: `Your ${a.plan}`, key: "Your API key", env: "A key in your environment" })[u]);
    return how.length ? `${how.join(" and ")}. Your code goes to ${a.to || a.maker}` : a.plan ? `With your ${a.plan}` + (now.ways.includes("key") ? " or an API key" : "") : "With an API key";
  };
  function accountRow(a) {
    const now = nowOf(a.id) || { using: [], ways: [] }, on = now.using.length > 0, own = now.using.some(u => u !== "env");
    return row(VR.modelLogo(a.logo || a.id, 20), a.name, status(a, now),
      on ? own && h("button", { class: "btn plain", "aria-label": "Disconnect " + a.name, onclick: () => VR.openDialog("dropAccount", { id: a.id }) }, "Disconnect")
        : h("button", { class: "btn", "aria-label": "Connect " + a.name, onclick: () => VR.connectAccount(a.id) }, "Connect"));
  }
  // Stands for the accounts until opencode has said which there are.
  VR.accountsWait = () => {
    const p = VR.program("opencode") || {};
    return ["missing", "failed"].includes(p.state) ? h("div", { class: "kv" }, h("div", { class: "grow" }, "Accounts need opencode", h("div", { class: "sub" }, "It signs in to them, and runs your tasks")), h("button", { class: "btn", onclick: () => VR.openDialog("opencode") }, "Install"))
      : h("div", { class: "kv" }, h("span", { class: "row faint" }, spinner(), S.accountsError || "Asking opencode"));
  };
  // but: an account that has its own place on the screen.
  VR.accountRows = but => {
    if (!S.accounts) return VR.accountsWait();
    const main = a => !!a.plan || a.id === "openrouter", on = a => (nowOf(a.id) || { using: [] }).using.length > 0, all = VR.ACCOUNTS.filter(a => a.id !== but), more = all.filter(a => !main(a) && !on(a));
    return [all.filter(a => main(a) || on(a)).map(accountRow),
      more.length > 0 && h("div", { class: "kv" }, h("div", { class: "grow" }, "Another service", h("div", { class: "sub" }, "With an API key")),
        VR.menu({ key: "account-more", label: "Another service", text: "Choose", value: null, options: more.map(a => ({ id: a.id, name: a.name, logo: a.id })), pick: VR.connectAccount }))];
  };

  let timer;
  const stop = () => { clearTimeout(timer); if (["installing", "working", "browser"].includes(S.accountLogin.state)) api.accountCancel().catch(() => {}); S.accountLogin = { state: "idle" }; };
  const poll = async () => {
    clearTimeout(timer);
    try { S.accountLogin = await api.accountLogin(); } catch { /* asks again */ }
    const now = S.accountLogin, a = VR.ACCOUNTS.find(x => x.id === now.id);
    if (now.state === "done" && a) {
      S.accountLogin = { state: "idle" };
      VR.closeDialog("account");
      S.orKey = "";
      await VR.loadAccounts();
      VR.toast(`${a.name} is connected`);
      if (!(await VR.awaitModels(a.has)) && S.project) VR.toast(`${a.name}'s models aren't here yet. Open the app again if they stay away.`);
      return VR.set({});
    }
    if (now.state === "failed") VR.loadAccounts(); // its program may be installed by now
    VR.set({});
    if (["installing", "working", "browser"].includes(now.state)) timer = setTimeout(poll, 700);
  };
  const connect = async request => {
    S.accountLogin = { id: request.id, state: "working" };
    put({ error: null });
    try { S.accountLogin = await api.accountConnect(request); } catch (e) { S.accountLogin = { state: "idle" }; return put({ error: e.message }); }
    poll();
  };
  // A key pasted into a screen itself, without the pop-up.
  VR.connectKey = async (id, key) => {
    S.accountLogin = { id, state: "working" };
    VR.set({});
    try { S.accountLogin = await api.accountConnect({ id, how: "key", key }); } catch (e) { S.accountLogin = { id, state: "failed", error: e.message }; return VR.set({}); }
    poll();
  };
  VR.connectAccount = id => {
    const now = nowOf(id) || { ways: [] };
    VR.openDialog("account", { id, how: !now.ways.includes("login") ? "key" : "login", key: "", leave: stop });
  };
  dialogs.account = d => {
    const a = VR.ACCOUNTS.find(x => x.id === d.id), now = nowOf(d.id) || { ways: [], needs: "" }, at = S.accountLogin, cancel = button("Cancel", () => VR.closeDialog());
    const icon = VR.modelLogo(a.logo || a.id, 28), own = PROGRAMS[a.id];
    if (at.state === "browser") return { icon, title: at.code ? `Enter this code at ${a.maker}` : "Finish in your browser", body: [
      at.code ? h("button", { class: "code", title: "Copy the code", onclick: () => navigator.clipboard.writeText(at.code).then(() => VR.toast("Copied"), () => {}) }, at.code)
        : say(`Sign in on ${a.maker}'s page. This window goes on by itself.`),
      h("p", { class: "note row" }, spinner(), `Waiting for ${a.maker}`)], actions: [cancel, h("button", { class: "btn", onclick: () => api.accountPage().catch(e => VR.toast(e.message)) }, "Open the page again")] };
    if (at.state === "installing") return { icon, title: `Installing ${own.name}`, body: [say(`Then you sign in on ${a.maker}'s page.`), VR.progress(at), h("p", { class: "note num" }, VR.soFar(at) || " ")], actions: cancel };
    if (at.state === "working") return { icon, title: `Connecting ${a.name}`, body: h("p", { class: "note row" }, spinner(), "One moment"), actions: cancel };
    const error = d.error || (at.state === "failed" ? at.error : null), canada = S.setup && S.setup.canada && note("These models don't stay in Canada, whatever your GPU's setting is.");
    const other = d.how === "key" ? now.ways.includes("login") && [`Use your ${a.plan} instead`, "login"] : now.ways.includes("key") && ["Use an API key instead", "key"];
    const swap = other && h("p", { class: "or" }, h("button", { class: "link", onclick: () => { S.accountLogin = { state: "idle" }; put({ how: other[1], error: null }); } }, other[0]));
    if (d.how === "key") {
      const go = () => connect({ id: a.id, how: "key", key: d.key.trim() });
      return { icon, title: `Connect ${a.name} with an API key`, body: [say(`${a.maker} bills what you use. opencode keeps the key on ${(VR.hostNow(S) || { name: "this computer" }).name}, and Vramless doesn't.`),
        h("label", { class: "ask-for" }, "API key", h("input", { class: "field", type: "password", autocomplete: "off", spellcheck: "false", "data-key": "account-key", value: d.key, oninput: e => put({ key: e.target.value }), onkeydown: e => { if (e.key === "Enter" && d.key.trim()) go(); } })),
        h("p", { class: "or" }, h("button", { class: "link", onclick: () => VR.openPage(a.keys) }, `Get a key from ${a.maker}`)), a.id === "openrouter" && note("Vramless only uses providers that keep nothing and don't train on your code."), canada, wrong(error), swap],
      actions: [cancel, button("Connect", go, true, !d.key.trim())] };
    }
    const theirs = a.id === "google" && h("p", { class: "note" }, "Google may use what you send to improve its products, and people there may read it. ", h("button", { class: "link", onclick: () => VR.openPage("https://antigravity.google/terms") }, "Google's terms"));
    if (own && now.needs === own.needs) return { icon, title: `Connect ${a.name}`, body: [say(`Vramless installs ${own.name}, ${a.maker}'s own program. Then you sign in on ${a.maker}'s page, and what you do counts towards your plan.`), theirs || note(`You can use ${own.name} in a terminal too. It keeps itself up to date.`), canada, wrong(error), swap],
      actions: [cancel, button(at.state === "failed" ? "Try again" : "Install and sign in", () => connect({ id: a.id, how: "login" }), true)] };
    return { icon, title: `Connect ${a.name}`, body: [say(own ? `You sign in with ${own.name}, on ${a.maker}'s page. ${own.runs}, and what you do counts towards your plan.` : `You sign in on ${a.maker}'s page, and what you do counts towards your plan.`), theirs, canada, wrong(error), swap],
    actions: [cancel, button(at.state === "failed" ? "Try again" : "Sign in", () => connect({ id: a.id, how: "login" }), true)] };
  };
  dialogs.dropAccount = d => {
    const a = VR.ACCOUNTS.find(x => x.id === d.id), plan = (nowOf(d.id) || { using: [] }).using.includes("plan");
    return { icon: VR.modelLogo(a.logo || a.id, 28), title: `Disconnect ${a.name}?`, body: [say((a.id === "google" && plan ? "Its models leave the menu." : "Its models leave the menu, here and in opencode on this computer.") + (PROGRAMS[a.id] && plan ? ` ${PROGRAMS[a.id].name} itself stays signed in.` : "")), wrong(d.error)],
      actions: [button("Cancel", () => VR.closeDialog()), button("Disconnect", async () => {
        put({ busy: true, error: null });
        try { await api.accountDrop(a.id); } catch (e) { return put({ busy: false, error: e.message }); }
        VR.closeDialog("dropAccount");
        const left = S.models.filter(m => !a.has.includes(m.providerID)), gone = m => m && a.has.includes(m.providerID) ? null : m;
        S.models = left;
        const p = S.prefs, patch = { model: gone(p.model), plan: gone(p.plan), helper: gone(p.helper), backup: gone(p.backup) };
        if (patch.model !== p.model || patch.plan !== p.plan || patch.helper !== p.helper || patch.backup !== p.backup) await VR.setPref(patch);
        VR.loadAccounts();
      }, true, d.busy)] };
  };

  // ---- the person's own model server. Vramless finds it on any port, and takes the context it runs with.
  const size = n => n >= 1e6 ? Math.round(n / 1048576) + "M" : Math.round(n / 1024) + "K";
  const cap = text => text[0].toUpperCase() + text.slice(1) + ".";
  const SMALL = 16384; // the agent's own instructions and tools fill much of it
  const runs = l => `${size(l.models[0].context)} context, ${l.computer ? "on " + l.computer_name : "at " + l.url.replace(/^https?:\/\//, "").replace(/\/v1$/, "")}`;
  const sameServer = (a, b) => !!a && !!b && a.url === b.url && (a.computer || "") === (b.computer || "");
  // The computers this one is paired with (D84). Pairing is the window's own computer's, so not while it shows another.
  const others = () => VR.hostNow(S) ? [] : ((S.hosts || {}).hosts || []);
  const names = l => l.models[0].name + (l.models.length > 1 ? ` and ${l.models.length - 1} more` : "");
  VR.localRow = () => {
    const l = S.prefs.local, f = S.finding || {}, many = f.found && f.found.length > 1;
    const text = (name, ...sub) => h("div", { class: "grow" }, name, h("div", { class: "sub" }, sub)), open = () => VR.openDialog("local", { found: f.found, address: "" });
    if (l) return h("div", { class: "kv" }, text(names(l), l.computer ? `${runs(l)}. Your projects stay here` : `${runs(l)}. Your code stays there`, l.models[0].context < SMALL && !l.models[0].context_guess && h("div", { class: "err" }, "This context is too small for most tasks. Start your server with a larger one.")),
      h("button", { class: "btn plain", onclick: () => VR.saveLocal(null) }, "Remove"), h("button", { class: "btn", onclick: () => { VR.openDialog("local", { looking: true, address: "" }); look(); } }, "Change"));
    if (f.busy || f.watch && !many) return h("div", { class: "kv" }, text(f.busy === "saving" ? "Connecting your model" : "Looking for your model server", f.busy === "saving" ? "" : "Start it, and it shows up here. Any server with the OpenAI API works"), spinner(), f.busy !== "saving" && h("button", { class: "btn", onclick: open }, "Enter an address"));
    return h("div", { class: "kv" }, text(many ? `${f.found.length} model servers run ${f.found.some(x => x.computer) ? "on your computers" : "here"}` : "A model on your own computer", many ? "Choose the one to use" : "This one, or another that you pair. Any server with the OpenAI API"),
      h("button", { class: "btn", onclick: many ? open : () => VR.findLocal() }, many ? "Choose" : "Find it"));
  };
  // Looks on this computer and the paired ones. The only server there is used at once: nothing to fill in or confirm.
  VR.findLocal = async quiet => {
    if (S.finding && S.finding.busy) return;
    const watch = !!quiet;
    VR.set({ finding: { watch, found: (S.finding || {}).found, busy: watch ? null : "looking" } });
    let found = [];
    try { found = await api.local(); } catch (e) { if (!quiet) VR.toast(e.message); }
    if (S.prefs.local) return VR.set({ finding: null });
    if (found.length === 1 && !S.dialog) {
      VR.set({ finding: { busy: "saving" } });
      try { await VR.saveLocal(found[0]); } finally { VR.set({ finding: null }); }
      return;
    }
    VR.set({ finding: { watch, found } });
    if (!quiet) VR.openDialog("local", { found, address: "" });
  };
  // On the setup's step it goes on looking, for a server that is only started now.
  VR.watchLocal = async () => {
    if (watching) return;
    watching = true;
    while (S.guide === "models" && S.way === "local" && !S.prefs.local) {
      if (!S.dialog && !document.hidden) await VR.findLocal(true);
      await new Promise(r => setTimeout(r, 4000));
    }
    watching = false;
    if (S.finding && S.finding.watch) VR.set({ finding: null });
  };
  let watching = false, asked = 0;
  // The server may run another model or context by now: its own word counts.
  VR.localAgain = async () => {
    if (!S.prefs.local || S.finding || S.dialog || Date.now() - asked < 5000) return;
    asked = Date.now();
    const was = JSON.stringify(S.prefs.local);
    let p;
    try { p = await api.localAgain(); } catch { return; }
    if (!p.local || !S.prefs.local || JSON.stringify(S.prefs.local) !== was || JSON.stringify(p.local) === was) return;
    VR.set({ prefs: { ...S.prefs, local: p.local, model: p.model, plan: p.plan, helper: p.helper } });
    VR.awaitModels(["vramless-local"]);
  };
  const look = async address => {
    put({ looking: true, error: null, found: null });
    let found = [], error = null;
    try { found = await api.local(address); } catch (e) { error = e.message; }
    if (!S.dialog || S.dialog.kind !== "local") return;
    const was = S.prefs.local; // what the person said about a model whose server doesn't
    if (was) for (const f of found) f.models = f.models.map(m => { const w = was.models.find(w => w.id === m.id); return w ? { ...m, ...(m.context_guess ? { context: w.context } : {}), ...(m.images_guess ? { images: w.images } : {}) } : m; });
    put({ looking: false, error: error && cap(error), found });
    if (!found.length && others().length) VR.lookAtHosts(); // which of them are there
  };
  // Its computer isn't paired any more: the preferences are without it already.
  VR.localGone = () => {
    const p = S.prefs, theirs = m => m && m.providerID === "vramless-local", keep = m => theirs(m) ? null : m;
    S.models = S.models.filter(m => !theirs(m));
    VR.set({ prefs: { ...p, local: null, model: keep(p.model), plan: keep(p.plan), helper: keep(p.helper) } });
  };
  VR.saveLocal = async local => {
    const p = S.prefs, theirs = m => m && m.providerID === "vramless-local", keep = m => theirs(m) && !(local && local.models.some(x => x.id === m.id)) ? null : m;
    await VR.setPref({ local, model: keep(p.model), plan: keep(p.plan), helper: keep(p.helper) }); // opencode starts again with it
    if (!local) { S.models = S.models.filter(m => !theirs(m)); return VR.set({}); }
    if (await VR.awaitModels(["vramless-local"])) VR.toast("Your own model is in the menu");
  };
  dialogs.local = d => {
    const cancel = button("Cancel", () => VR.closeDialog()), found = d.found || [], now = S.prefs.local;
    const go = () => (d.address || "").trim() && look(d.address);
    const search = h("div", { class: "ask-for" }, h("label", { for: "local-address" }, "Another address"), h("div", { class: "row" }, h("input", { id: "local-address", class: "field grow", "data-key": "local-address", placeholder: "http://192.168.1.20:8080/v1", value: d.address || "", oninput: e => put({ address: e.target.value }), onkeydown: e => { if (e.key === "Enter") go(); } }), button("Look there", go, false, !(d.address || "").trim())));
    if (d.looking) return { title: "Your own hardware", body: h("p", { class: "note row" }, spinner(), "Looking for a model server"), actions: cancel };
    const more = !VR.hostNow(S) && h("p", { class: "or" }, h("button", { class: "link", onclick: () => VR.pairComputer("model") }, others().length ? "Connect another computer" : "It runs on another computer of mine"));
    if (!found.length) return { title: "No model server found", body: [say("Start your model server on this computer, or give the address of one in your network. Any server with the OpenAI API works."),
      others().map(c => note(c.state && c.state !== "connected" ? `${c.name} doesn't answer. It has to be on, with Vramless letting this computer in.` : `None runs on ${c.name}. Start it there, and update Vramless there if it is older than this one.`)), search, more, wrong(d.error)],
      actions: [cancel, button("Look again", () => look(), true)] };
    const change = (at, id, patch) => put({ found: found.map(f => f !== at ? f : { ...f, models: f.models.map(m => m.id === id ? { ...m, ...patch } : m) }) });
    const use = f => { VR.closeDialog("local"); VR.saveLocal(f); };
    // Only what a server doesn't say can be set: it says the rest better.
    const asks = f => f.models.flatMap(m => [["context", "The context it was started with"], ["images", "Reads pictures"]].filter(([k]) => m[k + "_guess"]).map(([k, sub]) => h("div", { class: "kv" }, h("div", { class: "grow cut" }, m.name, h("div", { class: "sub" }, sub)),
      k === "context" ? VR.menu({ key: "local-" + m.id, label: "Context of " + m.name, value: m.context, options: [...new Set([m.context, 8192, 16384, 32768, 65536, 131072, 262144, 1048576])].sort((a, b) => a - b).map(n => ({ id: n, name: size(n) })), pick: v => change(f, m.id, { context: v }) })
        : VR.switch("Reads pictures: " + m.name, m.images, () => change(f, m.id, { images: !m.images })))));
    const mine = found.length === 1 && sameServer(found[0], now) ? asks(found[0]) : [];
    return { title: found.length > 1 ? "Choose your model server" : "Your own hardware", body: [
      h("div", { class: "list models" }, found.map(f => h("div", { class: "kv" }, h("div", { class: "grow" }, names(f), h("div", { class: "sub" }, runs(f))), sameServer(f, now) && !mine.length ? h("span", { class: "ok" }, VR.icon("check", 15)) : !mine.length && h("button", { class: "btn", "aria-label": "Use " + names(f), onclick: () => use(f) }, "Use"))), mine),
      search, more, wrong(d.error)],
    actions: mine.length ? [cancel, button("Save", () => use(found[0]), true)] : cancel };
  };
})();
