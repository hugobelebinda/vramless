// The setup: one screen. A GPU and a region in one click, then Start.
// The account checks run in the background and show only if one fails.
(() => {
  const D = VR.data, S = VR.state, h = VR.h;
  const LOW = 5; // cmd/vramless/tier_picker.go, availableScore
  const money = n => "$" + n.toFixed(2);
  const tierOf = id => D.tiers.find(t => t.id === id);
  // A row shows the chosen model's GPUs, or those of its tier's first model.
  const rowModel = tier => S.setup.tier === tier ? VR.model() : D.models.find(m => m.tier === tier);
  const pick = (tier, region) => VR.choose({ tier, region, model: rowModel(tier).id });
  const better = (a, b) => b.score - a.score || a.price - b.price;

  VR.bestRegion = tier => D.regions.map(r => ({ id: r.id, ...VR.place(rowModel(tier), r.id) })).sort(better)[0];
  VR.canada = on => VR.choose(on
    ? { canada: true, region: "ca-central-1", provider: "bedrock", ...(VR.frontier().where === "CA" ? {} : { help: "none" }) }
    : { canada: false, ...(S.setup.help === "none" ? { help: "fallback" } : {}) });

  function grid() {
    const move = e => {
      const d = { ArrowDown: [1, 0], ArrowUp: [-1, 0], ArrowRight: [0, 1], ArrowLeft: [0, -1] }[e.key];
      if (!d || !e.target.dataset.at) return;
      e.preventDefault();
      const [r, c] = e.target.dataset.at.split("-").map(Number);
      const next = e.currentTarget.querySelector(`[data-at="${r + d[0]}-${c + d[1]}"]:not(:disabled)`);
      if (next) { next.focus(); next.click(); }
    };
    return h("div", { class: "grid", role: "radiogroup", "aria-label": "GPU and region", onkeydown: move },
      h("div", { class: "grid-row heads" }, h("span", {}), D.regions.map(r => h("span", { class: S.setup.canada && r.id !== "ca-central-1" ? "dim" : "" }, r.city, h("small", {}, r.id)))),
      D.tiers.map((t, i) => h("div", { class: "grid-row" },
        h("div", { class: "what" }, h("b", {}, t.name), h("small", {}, `${t.gpu} ${t.vram}`)),
        D.regions.map((r, j) => {
          const m = rowModel(t.id), p = VR.place(m, r.id), on = t.id === S.setup.tier && r.id === S.setup.region;
          const each = m.types.map(x => { const s = (D.scores[x] || {})[r.id]; return s ? `${x}: ${s[0]} out of 10, up to ${money(s[1])} an hour` : `${x}: no score yet`; });
          return h("button", { class: "cell" + (on ? " on" : ""), role: "radio", "aria-checked": String(on), "data-at": `${i}-${j}`, tabindex: on || (VR.off() && !i && !j) ? 0 : -1,
            disabled: S.setup.canada && r.id !== "ca-central-1", title: each.join("\n"), "aria-label": `${t.name} in ${r.city}, score ${p.score} out of 10, up to ${money(p.price)} an hour`, onclick: () => pick(t.id, r.id) },
            h("span", { class: "score" + (p.score < LOW ? " low" : "") }, h("i", {}), p.score), h("small", {}, money(p.price)));
        }))));
  }

  // One menu for the frontier model, used here and in the settings.
  VR.frontierMenu = () => {
    const s = S.setup, list = D.frontier.filter(f => !s.canada || f.where === "CA");
    return VR.menu({ key: "frontier", label: "Frontier model", value: !VR.off() && s.help === "none" ? "none" : s.frontier,
      options: [...list.map(f => ({ id: f.id, name: f.name, sub: `${VR.usd(f.pin)} in, ${VR.usd(f.pout)} out per 1M tokens` + (f.ready ? "" : ". Needs a request to AWS") })), ...(VR.off() ? [] : [{ id: "none", name: "None", sub: "Requests wait for the GPU" }])],
      pick: v => VR.choose(v === "none" ? { help: "none" } : { frontier: v, help: s.help === "none" ? "fallback" : s.help }) });
  };
  VR.frontierNote = () => {
    const f = VR.frontier();
    if (!VR.off() && S.setup.help === "none") return S.setup.canada ? "Off, so nothing leaves Canada" : "Requests wait until the GPU is ready";
    return S.setup.provider !== "bedrock" ? D.providers.find(p => p.id === S.setup.provider).line : `Runs in ${f.where === "CA" ? "Canada" : f.where === "us-east-1" ? "Virginia" : f.where === "US" ? "the US" : "Canada or the US"}, ${VR.usd(f.pin)} in and ${VR.usd(f.pout)} out per 1M tokens`;
  };
  VR.modelMenu = () => VR.menu({ key: "model", label: "Model", value: S.setup.model, pick: v => VR.choose({ model: v }),
    options: D.models.filter(m => m.tier === S.setup.tier).map(m => ({ id: m.id, name: `${m.family}, ${m.context} context`, sub: `Scores ${m.score.toFixed(1)} on Terminal-Bench 4.1` })) });

  // A low score comes with a better choice: another region, or in Canada another GPU.
  function hint() {
    const s = S.setup, now = VR.place(VR.model(), s.region);
    if (now.score >= LOW) return h("div", { class: "faint" }, `${now.type}, up to ${money(now.price)} an hour`);
    const other = s.canada ? D.tiers.map(t => ({ tier: t.id, region: s.region, name: t.name, ...VR.place(rowModel(t.id), s.region) })).sort(better)[0]
      : (b => ({ tier: s.tier, region: b.id, name: D.regions.find(r => r.id === b.id).city, score: b.score }))(VR.bestRegion(s.tier));
    return h("div", { class: "faint" }, "AWS probably has none now. ", other.score >= LOW && h("button", { class: "link", onclick: () => pick(other.tier, other.region) }, `Use ${other.name}`));
  }

  // ---- open, cancel, finish
  VR.openSetup = () => {
    S.before = JSON.parse(JSON.stringify(S.setup));
    if (VR.off()) { const m = D.models[0]; S.setup.tier = m.tier; S.setup.model = m.id; }
    VR.go("setup");
  };
  VR.closeSetup = () => { S.setup = S.before; S.before = null; VR.go("settings"); };
  const moved = () => S.before && ["tier", "region", "model"].some(k => S.before[k] !== S.setup[k]);
  function finish(gpu) {
    const first = !S.setupDone, restart = S.gpu !== "off" && moved();
    if (!gpu) { S.setup.tier = "off"; if (S.setup.help === "none") S.setup.help = "fallback"; }
    S.before = null; S.setupDone = true;
    if (restart) VR.gpuGone();
    VR.go(first ? "new" : "settings");
    if (gpu && (first || restart)) VR.startGpu();
    if (!first) VR.toast("Saved");
  }

  VR.views.setup = () => {
    const s = S.setup, t = tierOf(s.tier), first = !S.setupDone;
    const noGpu = !s.canada || VR.frontier().where === "CA";
    const row = (name, sub, control) => h("div", { class: "kv" }, h("div", { class: "grow" }, name, h("div", { class: "sub" }, sub)), control);
    return { body: h("div", { class: "setup" },
      h("header", { class: "head" }, h("img", { src: "logo.svg", width: 18, height: 18, alt: "" }), h("b", {}, "Vramless")),
      h("div", { class: "body", "data-scroll": "setup" }, h("div", { class: "form" },
        h("h1", {}, first ? "Choose your GPU" : "Change your GPU"),
        h("p", { class: "lead" }, "The score, from 1 to 10, is how likely AWS is to have one for you now."),
        grid(),
        h("p", { class: "note" }, "Highest Spot price an hour in each region, on December 24, 2026."),
        h("div", { class: "list" },
          h("div", { class: "kv" }, h("div", { class: "grow" }, "Keep my data in Canada", h("div", { class: "sub" }, "For compliance: only Montreal, and no model outside Canada")), VR.switch("Keep my data in Canada", s.canada, () => VR.canada(!s.canada))),
          row("Model", `Scores ${VR.model().score.toFixed(1)} on Terminal-Bench 4.1, as released`, VR.modelMenu()),
          row("While the GPU starts", VR.frontierNote(), VR.frontierMenu())))),
      h("div", { class: "bottom" }, h("div", { class: "row" },
        h("div", { class: "grow sum" }, h("b", {}, `${t.name} in ${VR.region().city}`), hint()),
        first ? noGpu && h("button", { class: "btn plain", onclick: () => finish(false) }, "No GPU") : h("button", { class: "btn plain", onclick: VR.closeSetup }, "Cancel"),
        h("button", { class: "btn primary", onclick: () => finish(true) }, first ? "Start" : S.gpu !== "off" && moved() ? "Save and restart" : "Save")))) };
  };
})();
