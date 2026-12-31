// The setup: one screen. The account's team, if it has one, or a GPU and a region in one click,
// then Start, or Save to start it later. The account checks run in the background and show only if one fails.
(() => {
  const S = VR.state, h = VR.h;
  const LOW = 5; // cmd/vramless/tier_picker.go, availableScore
  const money = n => n ? "$" + n.toFixed(2) : "";
  const modelOf = c => S.setup.models.find(m => m.id === c.model);
  const choose = patch => VR.set({ choice: { ...S.choice, decided: true, ...patch }, setupError: null });
  // The person's own GPU: the setup itself, or on a team the one that waits, if there is one.
  const mine = () => !S.setup.team ? S.setup : { ...S.setup, gpu: false, deployed: false, configured: false, ...(S.setup.own ? { configured: true, ...S.setup.own } : {}) };
  const teamOf = c => c.team ? (S.teams || []).find(t => VR.teamKey(t) === c.team) || null : null;
  // An account has one team in a region, so its GPU there is joined, not made.
  const taken = (tier, region) => tier === "team" && (S.teams || []).some(t => t.region === region);
  // A cell stands for the chosen model, or its tier's first one, that the region's quota allows.
  const fit = (tier, region) => VR.fitModel(S.setup.models, S.scores, modelOf(S.choice), tier, region);
  const short = (m, region) => VR.quotaShort(S.scores, m, region);
  const pick = (tier, region) => choose({ region, model: fit(tier, region).id });
  // In AWS a GPU stays in its region: another one means deleting it first.
  const closed = region => (S.choice.canada && region !== "ca-central-1") || (mine().deployed && region !== mine().region);
  // The cells that can start now. Without any, all can be chosen, to save one until AWS raises the quota.
  const usable = () => S.setup.tiers.flatMap(t => S.setup.regions.map(r => ({ t, r }))).filter(x => !closed(x.r.id) && !taken(x.t.id, x.r.id) && !short(fit(x.t.id, x.r.id), x.r.id));
  const city = id => (S.setup.regions.find(r => r.id === id) || { city: id }).city;

  function canada(on) {
    const f = VR.frontierOf(S.setup, S.choice.fallback);
    if (on) return choose({ canada: true, region: "ca-central-1", model: fit(modelOf(S.choice).tier, "ca-central-1").id, provider: "bedrock", ...(f && f.canada ? {} : { fallback: "off", hybrid: "off" }) });
    choose({ canada: false, ...(S.choice.fallback === "off" ? { fallback: S.setup.default_frontier } : {}) });
  }

  function grid() {
    const now = modelOf(S.choice).tier;
    const move = e => {
      const d = { ArrowDown: [1, 0], ArrowUp: [-1, 0], ArrowRight: [0, 1], ArrowLeft: [0, -1] }[e.key];
      if (!d || !e.target.dataset.at) return;
      e.preventDefault();
      let [r, c] = e.target.dataset.at.split("-").map(Number), next;
      do next = e.currentTarget.querySelector(`[data-at="${r += d[0]}-${c += d[1]}"]`); while (next && next.disabled); // over those that can't be chosen
      if (next) { next.focus(); next.click(); }
    };
    const chosen = x => x.t.id === now && x.r.id === S.choice.region, some = usable(), can = (t, r) => some.length ? some.some(x => x.t === t && x.r === r) : !closed(r.id) && !taken(t.id, r.id);
    const tab = some.find(chosen) || some[0];
    return h("div", { class: "grid", role: "radiogroup", "aria-label": "GPU and region", onkeydown: move },
      h("div", { class: "grid-row heads" }, h("span", {}), S.setup.regions.map(r => h("span", { class: closed(r.id) ? "dim" : "" }, r.city, h("small", {}, r.id)))),
      S.setup.tiers.map((t, i) => h("div", { class: "grid-row" },
        h("div", { class: "what" }, h("b", {}, t.name), h("small", {}, `${t.gpu} ${t.vram}`)),
        S.setup.regions.map((r, j) => {
          const on = chosen({ t, r }), m = on ? modelOf(S.choice) : fit(t.id, r.id), p = VR.place(S.scores, m, r.id), over = !closed(r.id) && short(fit(t.id, r.id), r.id);
          const each = m.types.map(x => { const s = S.scores && (S.scores.types[x] || {})[r.id]; return s && s.score ? `${x}: ${s.score} out of 10` + (s.price ? `, up to ${money(s.price)} an hour` : "") : `${x}: no score yet`; });
          return h("button", { class: "cell" + (on ? " on" : "") + (over ? " over" : ""), role: "radio", "aria-checked": String(on), "data-at": `${i}-${j}`, tabindex: (tab ? tab.t === t && tab.r === r : on) ? 0 : -1,
            disabled: !can(t, r), title: taken(t.id, r.id) ? "Your account has a team here: join it above" : over ? `Needs ${over.need} vCPUs. Your AWS quota in ${r.city} is ${over.have}` : each.join("\n"), "aria-label": `${t.name} in ${r.city}` + (p && p.score ? `, score ${p.score} out of 10` + (p.price ? `, up to ${money(p.price)} an hour` : "") : ", no score yet") + (over ? ", over your AWS quota" : ""), onclick: () => pick(t.id, r.id) },
            p && p.score ? h("span", { class: "score" + (p.score < LOW ? " low" : "") }, h("i", {}), p.score) : h("span", { class: "score none" }, "–"), h("small", {}, taken(t.id, r.id) ? "Your team" : over ? "Over quota" : (p && money(p.price)) || " "));
        }))));
  }

  // Why cells are grey, and what to do about it: a copy of the scores can be older than AWS's answer. The chosen region's quota is at the bottom.
  function quotaNote() {
    if (!S.scores) return null;
    const over = S.setup.regions.filter(r => !closed(r.id) && S.setup.tiers.some(t => short(fit(t.id, r.id), r.id))), r = !over.some(x => x.id === S.choice.region) && over[0], q = r && S.scores.quotas[r.id];
    return over.length > 0 && h("p", { class: "note", style: "margin-top:4px" }, "What is grey needs more than your AWS quota allows. ",
      q && [h("button", { class: "link", onclick: () => VR.openPage(q.url) }, (q.asked ? "See your request for " : "Ask AWS for more in ") + r.city), " \u00a0 "], h("button", { class: "link", onclick: () => VR.loadScores(true) }, "Check again"));
  }

  // One menu for the frontier model, used here and in the settings. s is a setup or a choice.
  VR.frontierMenu = (s, pickOne) => {
    const all = VR.frontiers(s).filter(f => !s.canada || f.canada), off = s.gpu && s.fallback === "off" && s.hybrid === "off";
    return VR.menu({ key: "frontier", label: "Frontier model", value: off ? "none" : s.fallback !== "off" ? s.fallback : s.hybrid,
      options: [...all.map(f => ({ id: f.id, name: f.name, logo: VR.frontierBrand(f), sub: (f.in ? `${VR.usd(f.in)} in, ${VR.usd(f.out)} out per 1M tokens` : f.where || "Its provider's price") + (f.ready ? "" : ". Needs a request to AWS") })), ...(s.gpu ? [{ id: "none", name: "None", sub: "Requests wait for the GPU" }] : [])],
      pick: v => pickOne(v === "none" ? { fallback: "off", hybrid: "off" } : { fallback: s.fallback === "off" && s.hybrid !== "off" ? "off" : v, hybrid: s.hybrid !== "off" ? v : "off" }) });
  };
  // The frontier models of a provider: S.setup has its own provider's, with their prices.
  VR.frontiers = s => s.provider === S.setup.provider ? S.setup.frontier : S.setup.bedrock.map(b => ({ id: b.id, name: b.name, ready: b.ready, where: "Amazon Bedrock" }));
  VR.helpMenu = (s, model, pickOne) => VR.menu({ key: "help", label: "What it does", value: VR.helpOf(s), options: VR.HELP, pick: v => pickOne(VR.helpChoice(v, model)) });
  VR.frontierNote = s => {
    const f = VR.frontierOf(S.setup, s.fallback !== "off" ? s.fallback : s.hybrid);
    if (!f) return s.canada ? "Off, so nothing leaves Canada" : "Requests wait until the GPU is ready";
    if (s.provider !== "bedrock") return (S.setup.providers.find(p => p.id === s.provider) || {}).line;
    return `Runs in ${s.canada ? "Canada" : f.where}` + (f.in ? `, ${VR.usd(f.in)} in and ${VR.usd(f.out)} out per 1M tokens` : "");
  };
  const benchOf = m => m.score == null ? "No coding score yet" : `Scores ${m.score.toFixed(1)} on ${S.setup.bench}, as released`;

  // A low score comes with a better choice: another region, or another GPU where the region is given.
  function hint() {
    const c = S.choice, m = modelOf(c), now = VR.place(S.scores, m, c.region);
    if (S.setupError) return h("div", { class: "err" }, S.setupError);
    if (S.saving) return h("div", { class: "faint" }, mine().configured ? "Saving" : "Checking your AWS account");
    if (S.scoresError) return h("div", { class: "faint" }, S.scoresError, " ", h("button", { class: "link", onclick: () => VR.loadScores(true) }, "Try again"));
    if (!S.scores) return h("div", { class: "faint" }, "Asking AWS where the GPUs are");
    const quota = S.scores.quotas[c.region], want = VR.quotaWanted(S.setup, S.scores), over = short(m, c.region);
    const more = quota && quota.vcpus != null && quota.vcpus < want && h("div", { class: "muted" }, `Your AWS quota in ${city(c.region)} is ${quota.vcpus} vCPUs. ${want} is recommended. `,
      h("button", { class: "link", onclick: () => VR.openPage(quota.url) }, quota.asked ? `See your request for ${quota.asked}` : "Ask for an increase"));
    return [over ? h("div", { class: "faint" }, "You can save it now, and start it once AWS raises your quota") : placeHint(c, m, now), more];
  }
  function placeHint(c, m, now) {
    if (!now || !now.score) return h("div", { class: "faint" }, "AWS gives no score for it yet");
    if (now.score >= LOW) return h("div", { class: "faint" }, now.type + (now.price ? `, up to ${money(now.price)} an hour` : ""));
    const fixed = c.canada || mine().deployed;
    const at = (tier, region, name) => { const x = fit(tier, region); return !short(x, region) && { tier, region, name, ...VR.place(S.scores, x, region) }; };
    const other = VR.bestPlace(fixed ? S.setup.tiers.map(t => at(t.id, c.region, t.name)) : S.setup.regions.map(r => at(m.tier, r.id, r.city)));
    return h("div", { class: "faint" }, "AWS probably has none now. ", other && other.score >= LOW && h("button", { class: "link", onclick: () => pick(other.tier, other.region) }, `Use ${other.name}`));
  }

  // ---- open, cancel, finish
  const CHANGE = ["region", "model", "gpu", "fallback", "hybrid", "provider", "canada", "idle"];
  VR.changeOf = s => Object.fromEntries(CHANGE.map(k => [k, s[k]]));
  VR.openSetup = async want => { // "own" or "team": which of the two it opens on
    if (!S.setup) await VR.loadSetup();
    const s = S.setup;
    if (!s) return VR.toast(S.setupError || "The setup can't be read");
    if (!s.configured && !(S.account && S.account.account)) return VR.openConnect(); // the first time: the scores and the checks need it
    VR.go("setup", { choice: { ...VR.changeOf(s), gpu: true }, setupError: null, saving: false, back: S.view === "setup" ? "new" : S.view, touched: s.configured && !s.team || !!s.own });
    const now = VR.teamNow(S), to = want === "team" ? now || VR.teamToJoin(S, s.canada) : want !== "own" && s.team && now;
    if (to) pickTeam(to); else pickOwn();
    // Until the person says otherwise, a team that is found later is what they are offered.
    S.choice.decided = want === "own" || want === "team" || (s.configured && !s.team) || !!to;
    VR.suggestTeam();
    VR.loadScores();
    VR.loadTeams();
  };
  const FRONTIER = ["fallback", "hybrid", "provider", "canada"];
  const frontier = s => Object.fromEntries(FRONTIER.map(k => [k, s[k]]));
  function pickTeam(t) {
    const c = S.choice, s = S.setup, f = t.current ? frontier(s) : { ...frontier(c), provider: "bedrock" };
    const known = id => id === "off" || VR.frontiers(f).some(x => x.id === id);
    for (const k of ["fallback", "hybrid"]) if (!known(f[k])) f[k] = s.default_frontier;
    choose({ team: VR.teamKey(t), context: t.context || t.fits[0], username: c.username == null ? t.username : c.username, ...f });
  }
  function pickOwn() {
    const c = S.choice, s = S.setup, own = mine(), from = s.team ? own.configured ? VR.changeOf(own) : { ...frontier(c), region: c.region, model: null } : c.team ? frontier(s) : {};
    const next = { ...c, ...from, gpu: true, team: null };
    if (!s.models.some(m => m.id === next.model)) next.model = s.models[0].id;
    choose(next);
  }
  VR.suggestTeam = () => {
    if (S.view !== "setup" || !S.choice || S.saving) return;
    const c = S.choice, now = VR.teamNow(S);
    if (c.team && S.teams && !teamOf(c)) return pickOwn(); // it is gone
    if (c.decided) return;
    const to = S.setup.team ? now : VR.teamToJoin(S, c.canada);
    if (to) { pickTeam(to); S.choice.decided = false; }
  };
  // The first time, the region is the one where AWS has the GPU now. Later, only a choice over the quota moves.
  VR.suggestRegion = () => {
    if (S.view !== "setup" || !S.scores || mine().deployed) return;
    const first = !S.touched, c = S.choice, decided = c.decided;
    S.touched = true;
    if (!first && !short(modelOf(c), c.region)) return;
    const to = VR.suggest(mine(), S.scores, c, first, taken);
    if (to) choose({ ...to, decided });
  };
  VR.closeSetup = () => { if (S.saving) return; if (S.guide) VR.guide(null); else VR.go(["task", "github", "usage", "settings"].includes(S.back) ? S.back : "new", { choice: null, setupError: null }); };
  const running = () => S.gpu && ["starting", "ready"].includes(S.gpu.state);
  const moved = () => S.setup.team || S.setup.gpu !== S.choice.gpu || S.setup.model !== S.choice.model || S.setup.region !== S.choice.region;
  // A GPU, chosen by someone who worked without one: it answers again.
  const chosen = async () => { if (S.prefs.no_gpu) try { await VR.backToGpu(); } catch (e) { VR.toast(e.message); } };
  async function finish(gpu, start, whose) {
    const first = !mine().deployed, c = { ...VR.changeOf(S.choice), gpu, start: !!start, ...(whose ? { whose } : {}) };
    if (!gpu && c.fallback === "off") c.fallback = S.setup.default_frontier;
    if (!gpu) c.hybrid = "off";
    VR.set({ saving: start ? "start" : "save", setupError: null });
    try { S.setup = await VR.api.saveSetup(c); }
    catch (e) {
      VR.set({ saving: false });
      if (VR.connects(e, () => finish(gpu, start, whose))) return;
      if (e.needs === "whose") return VR.openDialog("whose", { text: e.message, pick: w => finish(gpu, start, w) });
      if (e.needs === "quota") { await VR.loadScores(true); if (S.scores) return; } // the choice moves to what is allowed, and the hint says why
      return VR.set({ setupError: e.message });
    }
    S.saving = false;
    await chosen();
    VR.refreshGpu();
    if (first || S.guide) VR.openNew(); else VR.go("settings");
    if (!start) VR.toast(gpu && first ? "Saved. Start your GPU when you need it" : "Saved");
  }

  // ---- the team: joining it, and a member's place on it
  VR.contexts = t => [["1M", "The full context"], ["512K", "Leaves room for more teammates"]].map(([id, sub]) => {
    const fits = t.fits.includes(id) || t.context === id;
    return { id, name: id, sub: fits ? sub : "Your teammates hold that part of the GPU now", disabled: !fits };
  });
  VR.teamChange = (t, c) => ({ stack: t.stack, region: t.region, context: c.context, username: c.username || "", fallback: c.fallback, hybrid: c.hybrid, canada: !!c.canada, start: !!c.start });
  // From the settings: one thing about it, at once.
  VR.saveTeam = async patch => {
    const t = VR.teamNow(S);
    Object.assign(t, patch);
    VR.set({});
    try { S.setup = await VR.api.join(VR.teamChange(t, { ...S.setup, context: t.context })); VR.toast("Saved"); } catch (e) { VR.connects(e, () => VR.saveTeam(patch)) || VR.toast(e.message); }
    VR.refreshGpu();
    VR.loadTeams();
  };
  async function join() {
    const c = S.choice, t = teamOf(c), first = !S.setup.configured, was = S.setup.team;
    VR.set({ saving: "start", setupError: null });
    try { S.setup = await VR.api.join(VR.teamChange(t, { ...c, start: true })); }
    catch (e) {
      VR.set({ saving: false });
      if (VR.connects(e, join)) return;
      VR.loadTeams(); // what fits may have changed
      return VR.set({ setupError: e.message });
    }
    S.saving = false;
    await chosen();
    VR.refreshGpu();
    VR.loadTeams();
    if (first || S.guide) VR.openNew(); else VR.go("settings");
    VR.toast(was && t.current ? "Saved" : "Joining your team");
  }
  function cards() {
    const c = S.choice, teams = S.teams || [];
    if (!teams.length) return !S.teams && !S.teamsError && (!S.setup.configured || S.setup.team) && h("p", { class: "row muted looking" }, h("span", { class: "spin" }), "Looking for a team in your AWS account");
    const card = (on, off, fn, mark, name, state, sub, foot) => h("button", { class: "way" + (on ? " on" : ""), role: "radio", "aria-checked": String(on), disabled: !!off || !!S.saving, onclick: () => { if (!on) fn(); } },
      h("span", { class: "row" }, h("span", { class: "tile small" }, mark), h("b", { class: "grow cut" }, name), state), h("span", { class: "muted" }, sub), h("span", { class: "faint" }, foot));
    return h("div", { class: "ways", role: "radiogroup", "aria-label": "Whose GPU" },
      teams.map(t => { const why = VR.teamWhy(t, c.canada); return card(c.team === VR.teamKey(t), why, () => pickTeam(t), VR.icon("agents", 17), t.member ? "Your team" : "Join your team",
        h("span", { class: "pill" + (!why && t.on ? " live" : "") }, why || (t.on ? "On now" : "Off now")), t.problem || `${t.name} on ${t.gpu}, in ${t.city}`, t.problem ? "" : VR.whoIsOn(t)); }),
      card(!c.team, false, pickOwn, VR.icon("chip", 17), "Your own GPU", null, mine().configured && mine().gpu ? VR.placeName(mine()) : "You choose the model and the region", "Only you use it"));
  }
  const row = (name, sub, control) => h("div", { class: "kv" }, h("div", { class: "grow" }, name, h("div", { class: "sub" }, sub)), control);
  // The frontier model beside the GPU: which one, and whether it is the fallback, plans, both or neither.
  function helpers(c) {
    const help = VR.helpOf(c), id = c.fallback !== "off" ? c.fallback : c.hybrid;
    return [row("Frontier model", help === "none" ? c.canada ? "Off, so nothing leaves Canada" : "Off. Every request waits for the GPU" : VR.frontierNote(c), VR.frontierMenu(c, choose)),
      help !== "none" && row("What it does", VR.HELP.find(x => x.id === help).sub, VR.helpMenu(c, id, choose))];
  }
  const screen = (title, lead, main, sum, buttons) => {
    const first = !S.setup.configured;
    return { body: h("div", { class: "setup" },
      S.guide ? VR.guideHead() : h("header", { class: "head" }, h("img", { src: "logo-mono.svg", width: 18, height: 18, alt: "" }), h("b", {}, "Vramless"), first && [h("span", { class: "grow" }), h("button", { class: "btn plain", disabled: !!S.saving, onclick: VR.closeSetup }, "Not now")]),
      h("div", { class: "body", "data-scroll": "setup" }, h("div", { class: "form long" + VR.rise() }, VR.hero("chip", title, lead), cards(), main)),
      h("div", { class: "bottom" }, h("div", { class: "row" }, h("div", { class: "grow sum" }, sum), !first && h("button", { class: "btn plain", disabled: !!S.saving, onclick: VR.closeSetup }, "Cancel"), buttons))) };
  };
  function teamView(t) {
    const c = S.choice, name = (c.username || "").trim(), away = S.gpu && S.gpu.team === "away";
    const text = S.setupError ? h("div", { class: "err" }, S.setupError) : h("div", { class: "faint" }, S.saving ? t.current ? "Saving" : "Joining your team" : t.on ? "It's on now, so you can start right away" : t.current && !away ? VR.whoIsOn(t) : "It's off now, and starts when you join");
    return screen(t.member ? "Your team's GPU" : "Join your team", t.member ? "Your place on the GPU that your team shares." : "Your AWS account has a GPU that your team shares.",
      h("div", { class: "list" },
        row("Your context", "What you reserve on the team's GPU", VR.menu({ key: "team-context", label: "Your context", value: c.context, options: VR.contexts(t), pick: v => choose({ context: v }) })),
        !t.member && row("Your name", "What your teammates see", h("input", { class: "field", "data-key": "team-name", "aria-label": "Your name", maxlength: 40, value: c.username || "", oninput: e => choose({ username: e.target.value }) })),
        t.region === "ca-central-1" && row("Keep my data in Canada", "No model outside Canada", VR.switch("Keep my data in Canada", c.canada, () => canada(!c.canada))),
        helpers(c)),
      [h("b", {}, `${t.name} in ${t.city}`), text],
      h("button", { class: "btn primary", disabled: !!S.saving || !c.context || !t.member && !name, onclick: join }, S.saving && h("span", { class: "spin" }), t.current ? away ? "Save and connect" : "Save" : t.on ? "Join" : "Join and start"));
  }

  VR.views.setup = () => {
    const s = S.setup, c = S.choice, joining = teamOf(c);
    if (joining) return teamView(joining);
    const m = modelOf(c), t = s.tiers.find(x => x.id === m.tier), first = !mine().deployed, f = VR.frontierOf(s, c.fallback);
    const noGpu = !c.canada || (f && f.canada), at = S.scores && new Date(S.scores.at).toLocaleTimeString([], { hour: "2-digit", minute: "2-digit" });
    return screen(first ? "Choose your GPU" : "Change your GPU", "The score, from 1 to 10, is how likely AWS is to have one for you now.",
      [h("div", { class: "places" }, grid(),
        h("p", { class: "note" }, "Highest Spot price an hour in each region" + (at ? `, at ${at}.` : ".") + (first ? " It runs in your AWS account, and AWS bills it while it's on." : ` Your GPU stays in ${city(mine().region)}.`)),
        quotaNote()),
      h("div", { class: "list" },
        row("Keep my data in Canada", "For compliance: only Montreal, and no model outside Canada", VR.switch("Keep my data in Canada", c.canada, () => !(mine().deployed && mine().region !== "ca-central-1") ? canada(!c.canada) : VR.toast(`Your GPU is in ${city(mine().region)}`))),
        row("Model", benchOf(m), VR.menu({ key: "model-set", label: "Model", value: c.model, pick: v => choose({ model: v }),
          options: s.models.filter(x => x.tier === m.tier).map(x => { const over = short(x, c.region); return { id: x.id, name: `${x.family}, ${x.context} context`, logo: x.brand, disabled: !!over && short(fit(m.tier, c.region), c.region) === null,
            sub: over ? `Needs ${over.need} vCPUs. Your quota in ${city(c.region)} is ${over.have}` : x.score == null ? null : `Scores ${x.score.toFixed(1)} on ${s.bench}` }; }) })),
        helpers(c)),
      m.tier === "team" && first && h("p", { class: "note" }, "The Team GPU is made to be shared: anyone in your AWS account can join it from their own Vramless."),
      s.team && h("p", { class: "note" }, "You leave your place on the team's GPU to your teammates, and can come back any time.")],
      [h("b", {}, `${t.name} in ${city(c.region)}`), hint()],
      [first && noGpu && h("button", { class: "btn plain", disabled: !!S.saving, title: "A frontier model in AWS answers everything, billed by use", onclick: () => finish(false) }, "Frontier model only"),
        first ? [h("button", { class: "btn", disabled: !!S.saving, title: "Save without starting the GPU", onclick: () => finish(true) }, S.saving === "save" && h("span", { class: "spin" }), "Save"),
          h("button", { class: "btn primary", disabled: !!S.saving || !!short(m, c.region), onclick: () => finish(true, true) }, S.saving === "start" && h("span", { class: "spin" }), "Start")]
          : h("button", { class: "btn primary", disabled: !!S.saving || moved() && !!short(m, c.region), onclick: () => finish(true) }, S.saving && h("span", { class: "spin" }), s.team ? "Use my own GPU" : running() && moved() ? "Save and restart" : "Save")]);
  };
})();
