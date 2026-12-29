// State, drawing, the terminal and the pretend GPU.
// A view returns { title, project, mark, actions, toggle, body, panel }; the frame here draws it.
window.VR = window.VR || {};
VR.views = {};
(() => {
  const D = VR.data, KEY = "vramless-mockup-4", BOOT = 9;
  const S = VR.state = {
    view: "setup", setupDone: false,
    setup: { canada: false, region: "ca-central-1", tier: "budget", model: "qwen4-35b-budget-1m",
             help: "fallback", provider: "bedrock", frontier: "ergo", idle: 15, profile: "default" },
    before: null, // the setup to go back to while it is being changed
    gpu: "off", boot: 0, left: 0, // seconds since the start, seconds until it turns off
    task: "t1", panel: null, closed: {}, term: false, lines: D.terminal.slice(),
    mode: "build", effort: "medium", access: "commands", allowed: [], copy: true, menu: null, drafts: {}, query: "", folded: {}, side: true, show: "all", merged: {},
    project: "storefront", tab: "issues", repo: "", pick: {}, range: 14, table: false
  };

  // ---- small helpers
  const h = VR.h = (tag, props, ...kids) => {
    const el = document.createElement(tag);
    for (const [k, v] of Object.entries(props || {})) {
      if (v == null || v === false) continue;
      if (k.startsWith("on")) el.addEventListener(k.slice(2).toLowerCase(), v);
      else if (k === "class") el.className = v;
      else if (k === "value" || k === "checked" || k === "disabled" || k === "selected") el[k] = v;
      else el.setAttribute(k, v === true ? "" : v);
    }
    el.append(...kids.flat(9).filter(k => k != null && k !== false).map(k => k.nodeType ? k : String(k)));
    return el;
  };
  const I = VR.icon;
  const by = (list, id) => list.find(x => x.id === id);
  VR.iconBtn = (icon, label, fn, on) => h("button", { class: "icon" + (on ? " on" : ""), "aria-label": label, title: label, onclick: fn }, I(icon, 16));
  VR.switch = (label, on, fn) => h("button", { class: "switch" + (on ? " on" : ""), role: "switch", "aria-checked": String(on), "aria-label": label, onclick: fn });
  VR.seg = (label, options, value, fn) => h("div", { class: "seg", role: "group", "aria-label": label },
    options.map(([v, name]) => h("button", { class: v === value ? "on" : "", "aria-pressed": String(v === value), onclick: () => fn(v) }, name)));
  VR.usd = n => "$" + n.toLocaleString("en-US", { minimumFractionDigits: 2, maximumFractionDigits: 2 });
  VR.clock = s => Math.floor(s / 60) + ":" + String(s % 60).padStart(2, "0");

  // ---- what is chosen
  VR.off = () => S.setup.tier === "off";
  VR.model = () => VR.off() ? null : by(D.models, S.setup.model);
  VR.region = () => by(D.regions, S.setup.region);
  VR.frontier = () => S.setup.provider === "api" ? { name: "Your own API", pin: null } : by(D.frontier, S.setup.frontier);
  VR.plans = () => !VR.off() && ["both", "hybrid"].includes(S.setup.help);
  VR.fallback = () => VR.off() || ["both", "fallback"].includes(S.setup.help);
  // Where a model finds a GPU in a region: its best scored type, then the cheapest.
  VR.place = (m, region) => m.types.filter(t => D.scores[t]).map(type => ({ type, score: D.scores[type][region][0], price: D.scores[type][region][1] }))
    .sort((a, b) => b.score - a.score || a.price - b.price)[0];
  VR.price = () => VR.off() ? 0 : VR.place(VR.model(), S.setup.region).price;
  VR.task = () => by(D.tasks, S.task);
  VR.cost = t => t.gpuMin / 60 * VR.price() + t.frontier;
  // Who answers a message now.
  VR.answers = () => {
    const ours = { text: VR.model()?.family, logo: VR.model()?.brand }, other = { text: VR.frontier().name };
    if (VR.off() || (S.mode === "plan" && VR.plans())) return other;
    if (S.gpu === "ready") return ours;
    return VR.fallback() ? { ...other, why: "Answers until your GPU is ready" } : { ...ours, why: "Waits for your GPU" };
  };

  // ---- saving
  const save = () => { try { localStorage.setItem(KEY, JSON.stringify({ setupDone: S.setupDone, setup: S.before || S.setup })); } catch { /* storage is blocked */ } };
  VR.startOver = () => { try { localStorage.removeItem(KEY); } catch { /* storage is blocked */ } location.reload(); };
  VR.set = patch => { Object.assign(S, patch); save(); render(); };
  VR.choose = patch => { Object.assign(S.setup, patch); VR.set({}); };
  VR.go = (view, extra) => VR.set({ ...extra, view, menu: null });
  VR.open = (id, panel) => {
    VR.go("task", { task: id, project: by(D.tasks, id).project, panel: panel || null });
  };
  const toast = h("div", { class: "toast", role: "status" });
  let toastTimer;
  VR.toast = text => { toast.textContent = text; toast.classList.add("on"); clearTimeout(toastTimer); toastTimer = setTimeout(() => toast.classList.remove("on"), 2600); };

  // ---- the pretend GPU
  let timer;
  const later = (fn, ms) => { clearTimeout(timer); timer = setTimeout(fn, ms); };
  VR.startGpu = () => {
    if (VR.off() || !["off", "reclaimed"].includes(S.gpu)) return;
    VR.set({ gpu: "starting", boot: 0 });
    later(() => VR.set({ gpu: "ready", left: S.setup.idle * 60 }), BOOT * 1000);
  };
  VR.stopGpu = () => { VR.set({ gpu: "stopping" }); later(() => VR.set({ gpu: "off" }), 1200); };
  VR.gpuGone = () => { clearTimeout(timer); S.gpu = "off"; };
  VR.reclaim = () => { VR.set({ gpu: "reclaimed" }); VR.toast("AWS took the GPU back. Finding another one."); later(VR.startGpu, 3000); };
  VR.used = () => { if (S.gpu === "ready") S.left = S.setup.idle * 60; };
  // The meter has 42 cells, 6 px each. They fill while the GPU starts and empty as it idles.
  const cells = () => 6 * Math.ceil(42 * Math.min(1, { starting: S.boot / BOOT, ready: S.left / (S.setup.idle * 60) }[S.gpu] || 0)) + "px";
  const drawCells = () => document.querySelectorAll("[data-cells]").forEach(el => { el.style.width = cells(); });
  setInterval(() => {
    if (S.gpu === "starting") { S.boot++; drawCells(); }
    if (S.gpu !== "ready") return;
    if (--S.left <= 0) return VR.stopGpu();
    document.querySelectorAll("[data-left]").forEach(el => { el.textContent = VR.clock(S.left); });
    drawCells();
  }, 1000);
  // The one place that shows the GPU: its state, Start or Stop, what today cost, and the settings.
  VR.gpuBox = () => {
    const place = `${by(D.tiers, S.setup.tier)?.name} in ${VR.region().city}`, none = VR.off();
    const word = none ? "No GPU" : { off: "GPU off", starting: "Starting", ready: "GPU ready", stopping: "Turning off", reclaimed: "Finding another GPU" }[S.gpu];
    const note = none ? null : { starting: VR.fallback() ? VR.frontier().name + " answers until then" : "Requests wait for it",
      ready: ["Off in ", h("span", { "data-left": true, class: "num" }, VR.clock(S.left)), " without a request"], reclaimed: "AWS took this one back" }[S.gpu];
    const [, hours, frontier] = D.usage[D.usage.length - 1];
    return h("section", { class: "gpu " + (none ? "none" : S.gpu), "aria-label": "GPU", title: S.gpu === "starting" ? D.bootNote : null },
      h("div", { class: "row" }, h("span", { class: "lamp" }), h("div", { class: "grow", role: "status" }, h("div", { class: "word" }, word), h("div", { class: "l2 cut" }, none ? VR.frontier().name + " answers" : place)),
        none ? h("button", { class: "btn small", onclick: VR.openSetup }, "Add")
          : S.gpu === "off" ? h("button", { class: "btn small", "aria-label": "Start the GPU", onclick: VR.startGpu }, "Start")
          : ["ready", "starting"].includes(S.gpu) && h("button", { class: "btn small", "aria-label": "Stop the GPU", onclick: VR.stopGpu }, "Stop")),
      note && [h("div", { class: "cells", "aria-hidden": "true" }, h("i", { "data-cells": true, style: "width:" + cells() })), h("div", { class: "l2 cut" }, note)],
      h("div", { class: "foot" },
        h("button", { class: S.view === "usage" ? "on" : "", "aria-label": "Usage", title: "Usage", onclick: () => VR.go("usage") }, h("b", { class: "num" }, VR.usd(hours * VR.price() + frontier)), " today"),
        VR.iconBtn("settings", "Settings", () => VR.go("settings"), S.view === "settings")));
  };

  // ---- menus. One is open at a time; it is drawn over the page, next to its button.
  let shown = null;
  VR.menu = m => {
    const now = m.options.find(o => o.id === m.value), open = S.menu === m.key;
    if (open) shown = m;
    return h("button", { class: m.iconOnly ? "icon" + (open || m.value !== m.options[0].id ? " on" : "") : "pick-menu" + (m.bare ? " bare" : ""), "data-key": "menu-" + m.key, "aria-label": m.label, title: m.label, "aria-haspopup": "menu", "aria-expanded": String(open),
      onclick: () => VR.set({ menu: open ? null : m.key }) }, m.icon && I(m.icon, m.iconOnly ? 16 : 14), !m.iconOnly && [h("span", { class: "cut" }, m.text || now?.name), I("chevron-down", 12)]);
  };
  const closeMenu = () => { const key = S.menu; VR.set({ menu: null }); app.querySelector(`[data-key="menu-${key}"]`)?.focus(); };
  function drawMenu() {
    const m = shown, at = app.querySelector(`[data-key="menu-${m.key}"]`).getBoundingClientRect();
    const el = h("div", { class: "layer", role: "menu", "aria-label": m.label, onkeydown: e => {
      const all = [...el.children], d = { ArrowDown: 1, ArrowUp: -1 }[e.key];
      if (d) { e.preventDefault(); all[(all.indexOf(e.target) + d + all.length) % all.length].focus(); }
    } }, m.options.map(o => h("button", { role: "menuitemradio", "aria-checked": String(o.id === m.value), onclick: () => { closeMenu(); m.pick(o.id); } },
      I("check", 14), h("span", { class: "grow" }, o.name, o.sub && h("small", {}, o.sub)))));
    [...el.children].forEach((b, i) => { if (m.options[i].id !== m.value) b.firstChild.classList.add("no"); });
    app.append(el);
    const box = el.getBoundingClientRect(), under = at.bottom + 4 + box.height < innerHeight - 8;
    el.style.top = (under ? at.bottom + 4 : at.top - 4 - box.height) + "px";
    el.style.left = Math.max(8, Math.min(m.bare || m.iconOnly ? at.left : at.right - box.width, innerWidth - 8 - box.width)) + "px";
    (el.querySelector("[aria-checked=true]") || el.firstChild).focus({ preventScroll: true });
  }
  document.addEventListener("mousedown", e => { if (S.menu && !e.target.closest(".layer, [aria-haspopup]")) VR.set({ menu: null }); });

  // ---- the terminal
  function terminal() {
    const project = by(D.projects, S.view === "task" ? VR.task().project : S.project);
    const run = e => {
      const cmd = e.target.value.trim();
      if (e.key !== "Enter" || !cmd) return;
      S.drafts.term = "";
      if (cmd === "clear") return VR.set({ lines: [] });
      VR.set({ lines: [...S.lines, ["cmd", cmd], ...(D.terminalReplies[cmd] || ["This is a mockup: commands don't run."]).map(t => ["out", t])] });
    };
    return h("div", { class: "term" },
      h("div", { class: "bar-top" }, I("terminal", 14), h("span", { class: "grow cut" }, project.path), VR.iconBtn("x", "Close the terminal", () => VR.set({ term: false }))),
      h("div", { class: "out", "data-scroll": "term", "data-end": S.lines.length },
        S.lines.map(([kind, text]) => h("pre", {}, kind === "cmd" && h("span", { class: "faint" }, "$ "), text)),
        h("div", { class: "in" }, h("span", { class: "faint" }, "$"), h("input", { "data-key": "term", "aria-label": "Command", spellcheck: "false", value: S.drafts.term || "", oninput: e => { S.drafts.term = e.target.value; }, onkeydown: run }))));
  }

  // ---- drawing. Everything is drawn again on a change; focus and scroll come back.
  const app = document.getElementById("app"), ends = {};
  const pathOf = el => { const p = []; for (; el !== app; el = el.parentElement) p.unshift([...el.parentElement.children].indexOf(el)); return p; };
  function render() {
    const at = document.activeElement, inside = at && at !== app && app.contains(at);
    const was = inside && { key: at.dataset.key, path: pathOf(at), tag: at.tagName, role: at.getAttribute("role"), caret: at.selectionStart != null ? [at.selectionStart, at.selectionEnd] : null };
    const scroll = {};
    app.querySelectorAll("[data-scroll]").forEach(el => { scroll[el.dataset.scroll] = el.scrollTop; });
    shown = null;
    const v = VR.views[S.view]();
    if (S.view === "setup") app.replaceChildren(v.body);
    else {
      const canTerm = ["task", "new", "github"].includes(S.view);
      app.replaceChildren(...[
        S.side && VR.sidebar(),
        h("main", { class: "main" },
          h("header", { class: "head" },
            VR.iconBtn("panel-left", S.side ? "Hide the sidebar" : "Show the sidebar", () => VR.set({ side: !S.side })),
            v.project && [h("span", { class: "crumb up" }, v.project.name), h("span", { class: "sep", "aria-hidden": "true" }, "/")],
            h("span", { class: "crumb cut" }, v.title), v.mark,
            h("span", { class: "grow" }), v.actions,
            canTerm && VR.iconBtn("panel-bottom", "Terminal (Ctrl J)", () => VR.set({ term: !S.term }), S.term),
            v.toggle),
          h("div", { class: "mid" }, v.body, v.panel),
          canTerm && S.term && terminal())].filter(Boolean));
    }
    // data-end: stay at the end when it grew or was just opened
    app.querySelectorAll("[data-scroll]").forEach(el => {
      const name = el.dataset.scroll, end = el.dataset.end;
      if (end != null && (ends[name] !== end || scroll[name] == null)) el.scrollTop = el.scrollHeight;
      else if (scroll[name] != null) el.scrollTop = scroll[name];
      if (end != null) ends[name] = end;
    });
    if (S.menu && shown) return drawMenu();
    if (was) {
      const el = was.key ? app.querySelector(`[data-key="${was.key}"]`) : was.path.reduce((n, i) => n && n.children[i], app);
      if (el && el.tagName === was.tag && el.getAttribute("role") === was.role) {
        el.focus({ preventScroll: true });
        if (was.caret && el.setSelectionRange) try { el.setSelectionRange(...was.caret); } catch { /* not a text field */ }
      }
    }
  }

  document.addEventListener("keydown", e => {
    const mod = e.ctrlKey || e.metaKey, k = e.key.toLowerCase();
    if (S.menu) { if (e.key === "Escape" || e.key === "Tab") { e.preventDefault(); closeMenu(); } return; }
    if (S.view === "setup") { if (e.key === "Escape" && S.setupDone) VR.closeSetup(); return; }
    if (mod && k === "k") { e.preventDefault(); if (!S.side) VR.set({ side: true }); app.querySelector("[data-key=search]").focus(); }
    if (mod && k === "j") { e.preventDefault(); VR.set({ term: !S.term }); if (S.term) app.querySelector("[data-key=term]")?.focus(); }
    if (e.key === "Escape") { if (S.panel && innerWidth < 1000) VR.set({ panel: null }); else if (S.term) VR.set({ term: false }); }
  });
  VR.start = () => {
    try { const o = JSON.parse(localStorage.getItem(KEY) || "{}"); if (o.setup) Object.assign(S.setup, o.setup); else S.setup.region = VR.bestRegion("budget").id; S.setupDone = !!o.setupDone; } catch { /* first visit */ }
    if (S.setupDone) S.view = "task";
    addEventListener("resize", () => { if (S.menu) VR.set({ menu: null }); });
    document.body.append(toast);
    render();
  };
})();
