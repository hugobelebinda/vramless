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
    if (error && ["welcome", "settings"].includes(S.view)) setTimeout(VR.loadAccounts, 1500);
    VR.set({});
  })();
  const nowOf = id => (S.accounts || []).find(a => a.id === id) || null;

  // ---- the accounts
  // The makers' own programs, which keep the sign-in of a plan.
  const PROGRAMS = { claude: { name: "Claude Code", needs: "claude", runs: "Vramless uses it through opencode" }, google: { name: "Antigravity", needs: "antigravity", runs: "It runs your tasks with Google's models" } };
  const status = (a, now) => {
    const how = now.using.map(u => ({ plan: `Your ${a.plan}`, key: "Your API key", env: "A key in your environment" })[u]);
    return how.length ? `${how.join(" and ")}. Your code goes to ${a.maker}` : a.plan ? `With your ${a.plan}` + (now.ways.includes("key") ? " or an API key" : "") : "With an API key";
  };
  function accountRow(a) {
    const now = nowOf(a.id) || { using: [], ways: [] }, on = now.using.length > 0, own = now.using.some(u => u !== "env");
    return row(VR.modelLogo(a.logo || a.id, 20), a.name, status(a, now),
      on ? own && h("button", { class: "btn plain", "aria-label": "Disconnect " + a.name, onclick: () => VR.openDialog("dropAccount", { id: a.id }) }, "Disconnect")
        : h("button", { class: "btn", "aria-label": "Connect " + a.name, onclick: () => VR.connectAccount(a.id) }, "Connect"));
  }
  VR.accountRows = () => {
    if (!S.accounts) {
      const p = VR.program("opencode") || {};
      return ["missing", "failed"].includes(p.state) ? h("div", { class: "kv" }, h("div", { class: "grow" }, "Accounts need opencode", h("div", { class: "sub" }, "It signs in to them, and runs your tasks")), h("button", { class: "btn", onclick: () => VR.openDialog("opencode") }, "Install"))
        : h("div", { class: "kv" }, h("span", { class: "row faint" }, spinner(), S.accountsError || "Asking opencode"));
    }
    const main = a => !!a.plan, on = a => (nowOf(a.id) || { using: [] }).using.length > 0, more = VR.ACCOUNTS.filter(a => !main(a) && !on(a));
    return [VR.ACCOUNTS.filter(a => main(a) || on(a)).map(accountRow),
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
        h("p", { class: "or" }, h("button", { class: "link", onclick: () => VR.openPage(a.keys) }, `Get a key from ${a.maker}`)), canada, wrong(error), swap],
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
        const p = S.prefs, patch = { model: gone(p.model), plan: gone(p.plan), helper: gone(p.helper) };
        if (patch.model !== p.model || patch.plan !== p.plan || patch.helper !== p.helper) await VR.setPref(patch);
        VR.loadAccounts();
      }, true, d.busy)] };
  };

  // ---- the person's own model server
  const size = n => n >= 1e6 ? Math.round(n / 1048576) + "M" : Math.round(n / 1024) + "K";
  VR.localRow = () => {
    const l = S.prefs.local, open = () => VR.openDialog("local", { looking: true, address: l ? l.url : "" });
    return h("div", { class: "kv" }, h("div", { class: "grow" }, l ? l.models.map(m => m.name).join(", ") : "A model on your own computer", h("div", { class: "sub" }, l ? `${l.url}. Your code stays on your own hardware` : "From llama.cpp, Strata, LM Studio, Ollama or vLLM. No AWS needed")),
      l && h("button", { class: "btn plain", onclick: () => VR.saveLocal(null) }, "Remove"), h("button", { class: "btn", onclick: () => { open(); look(l && l.url); } }, l ? "Change" : "Find it"));
  };
  const look = async address => {
    put({ looking: true, error: null, found: null });
    let found = [], error = null;
    try { found = await api.local(address); } catch (e) { error = e.message; }
    if (!S.dialog || S.dialog.kind !== "local") return;
    const was = S.prefs.local, one = found[0];
    // What the person said before about a model goes before the server's word.
    if (one && was) one.models = one.models.map(m => was.models.find(w => w.id === m.id) || m);
    put({ looking: false, error: error && error[0].toUpperCase() + error.slice(1) + ".", found, server: one || null });
  };
  VR.saveLocal = async local => {
    const p = S.prefs, theirs = m => m && m.providerID === "vramless-local", keep = m => theirs(m) && !(local && local.models.some(x => x.id === m.id)) ? null : m;
    await VR.setPref({ local, model: keep(p.model), plan: keep(p.plan), helper: keep(p.helper) }); // opencode starts again with it
    if (!local) { S.models = S.models.filter(m => !theirs(m)); return VR.set({}); }
    if (await VR.awaitModels(["vramless-local"])) VR.toast("Your own model is in the menu");
  };
  dialogs.local = d => {
    const cancel = button("Cancel", () => VR.closeDialog()), s = d.server, change = patch => put({ server: { ...s, models: s.models.map(m => ({ ...m, ...patch(m) })) } });
    const search = h("label", { class: "ask-for" }, "Another address", h("input", { class: "field", "data-key": "local-address", placeholder: "http://127.0.0.1:8080/v1", value: d.address || "", oninput: e => put({ address: e.target.value }), onkeydown: e => { if (e.key === "Enter" && d.address) look(d.address); } }));
    if (d.looking) return { title: "Your own hardware", body: h("p", { class: "note row" }, spinner(), "Looking for a model server"), actions: cancel };
    if (!s) return { title: "No model server found", body: [say("Start llama.cpp, Strata, LM Studio, Ollama or vLLM on this computer, or give the address of one in your network."), search, wrong(d.error)],
      actions: [cancel, button("Look again", () => look(d.address), true)] };
    const sizes = m => [...new Set([m.context, 32768, 65536, 131072, 262144, 1048576])].sort((a, b) => a - b);
    return { title: "Your own hardware", body: [
      d.found.length > 1 ? h("div", { class: "row" }, h("span", { class: "muted grow" }, "Server"), VR.menu({ key: "local-server", label: "Server", value: s.url, options: d.found.map(f => ({ id: f.url, name: f.url, sub: f.models.map(m => m.name).join(", ") })), pick: v => put({ server: d.found.find(f => f.url === v) }) })) : say(`Found at ${s.url}. Your code stays there.`),
      h("div", { class: "list models" }, s.models.map(m => h("div", { class: "kv" }, h("div", { class: "grow cut" }, m.name, h("div", { class: "sub" }, "Context")),
        VR.menu({ key: "local-" + m.id, label: "Context of " + m.name, value: m.context, options: sizes(m).map(n => ({ id: n, name: size(n) })), pick: v => change(x => x.id === m.id ? { context: v } : {}) }))),
      h("div", { class: "kv" }, h("div", { class: "grow" }, "Reads pictures"), VR.switch("Reads pictures", s.models.every(m => m.images), () => { const on = !s.models.every(m => m.images); change(() => ({ images: on })); }))),
      note("Set the context your server was started with. A larger one here makes long tasks fail."), wrong(d.error)],
    actions: [cancel, button("Use it", () => { VR.closeDialog("local"); VR.saveLocal(s); }, true)] };
  };
})();
