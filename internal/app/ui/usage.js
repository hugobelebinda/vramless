// Usage: `vramless cost` as one chart and one table.
(() => {
  const S = VR.state, h = VR.h;
  const svg = (tag, a, ...kids) => { const el = document.createElementNS("http://www.w3.org/2000/svg", tag); for (const k in a) el.setAttribute(k, a[k]); el.append(...kids); return el; };
  const key = name => h("span", { class: "key", style: `background:var(--${name})` });
  const usd = n => n == null ? "—" : VR.usd(n); // null is a price that isn't known
  const hours = n => n.toFixed(1).replace(/\.0$/, "");

  // The chart is drawn after the page, when its width is known, into an element the page leaves alone.
  let drawn = "";
  VR.drawChart = host => {
    const days = shownDays(), W = host.clientWidth, H = 190, L = 34, B = 22, now = W + JSON.stringify(days);
    if (!W || (host.firstChild && now === drawn)) return;
    drawn = now;
    const max = Math.max(...days.map(d => d.gpu + d.frontier), .1), step = [.05, .1, .25, .5, 1, 2, 5, 10, 20, 50, 100, 200].find(s => max / s <= 4) || 500, top = Math.ceil(max / step - 1e-9) * step;
    const y = v => H - v / top * (H - 8), slot = (W - L) / days.length, w = Math.min(20, slot * .55), every = Math.ceil(46 / slot);
    const s = svg("svg", { width: W, height: H + B, role: "group", "aria-label": "Cost by day" });
    for (let v = 0; v <= top + 1e-9; v += step) s.append(svg("line", { x1: L, x2: W, y1: y(v), y2: y(v), stroke: "var(--line)" }), svg("text", { x: 0, y: y(v) + 4 }, "$" + (step < 1 ? v.toFixed(2) : Math.round(v))));
    const tip = h("div", { class: "tip", hidden: true });
    days.forEach((d, i) => {
      const cx = L + slot * (i + .5), x = cx - w / 2;
      const show = () => { tip.replaceChildren(h("b", {}, d.day), h("div", { class: "row" }, h("span", {}, key("chart-1"), `GPU, ${hours(d.hours)} h`), usd(d.gpuCost)), h("div", { class: "row" }, h("span", {}, key("chart-2"), "Frontier"), usd(d.frontierCost)), h("div", { class: "row" }, "Total", usd(d.total))); tip.hidden = false; tip.style.left = Math.max(88, Math.min(W - 88, cx)) + "px"; };
      const hit = svg("rect", { class: "hit", x: cx - slot / 2, y: 0, width: slot, height: H, tabindex: 0, role: "img", "aria-label": `${d.day}: ${usd(d.total)}, GPU ${usd(d.gpuCost)}, frontier ${usd(d.frontierCost)}` });
      for (const e of ["mouseenter", "focus"]) hit.addEventListener(e, show);
      for (const e of ["mouseleave", "blur"]) hit.addEventListener(e, () => { tip.hidden = true; });
      s.append(hit);
      const bar = (lo, hi, fill, round) => { const a = y(hi), b = y(lo), r = round ? Math.min(3, (b - a)) : 0; if (b - a > .5) s.append(svg("path", { d: `M${x} ${b}V${a + r}Q${x} ${a} ${x + r} ${a}H${x + w - r}Q${x + w} ${a} ${x + w} ${a + r}V${b}Z`, fill, "pointer-events": "none" })); };
      const gap = d.gpu && d.frontier ? 2 / (H - 8) * top : 0;
      bar(0, d.gpu, "var(--chart-1)", !d.frontier); bar(d.gpu + gap, d.gpu + gap + d.frontier, "var(--chart-2)", true);
      if ((days.length - 1 - i) % every === 0) s.append(svg("text", { x: cx, y: H + 17, "text-anchor": "middle" }, d.day));
    });
    host.replaceChildren(s, tip);
  };

  const label = day => new Date(day + "T00:00:00Z").toLocaleDateString("en-US", { month: "short", day: "numeric", timeZone: "UTC" });
  const shownDays = () => S.usage.days.slice(-S.range).map(d => ({ day: label(d.day), hours: d.hours, requests: d.requests, gpuCost: d.gpu, frontierCost: d.frontier, gpu: d.gpu || 0, frontier: d.frontier || 0, total: d.gpu == null || d.frontier == null ? null : d.gpu + d.frontier }));
  const table = days => h("table", {}, h("thead", {}, h("tr", {}, h("th", {}, "Day"), ["GPU hours", "GPU", "Frontier", "Total"].map(t => h("th", { class: "r" }, t)))),
    h("tbody", {}, days.map(d => h("tr", {}, h("td", {}, d.day), h("td", { class: "r" }, d.hours.toFixed(1)), [d.gpuCost, d.frontierCost, d.total].map(n => h("td", { class: "r" }, usd(n)))))));

  // What a task cost: Vramless's own count, and what opencode counted for other providers.
  // null while it isn't known.
  VR.costOf = t => {
    if (!S.usage) return null;
    const u = S.usage.tasks[t.id], other = t.cost || 0;
    if (!u) return VR.byAgy(t) ? null : other; // Antigravity doesn't say
    return u.cost == null ? null : u.cost + other;
  };

  // The person's plans (D89): what is used of each window where the service says it, else where to see it.
  const PAGES = [["openai", "ChatGPT", "https://chatgpt.com/codex/settings/usage"], ["copilot", "GitHub Copilot", "https://github.com/settings/billing"]];
  const used = l => {
    const [name] = VR.PLAN_WINDOWS[l.id] || [l.id], share = Math.max(0, Math.min(100, l.used));
    return h("div", { class: "kv" }, h("div", { class: "grow" }, "Claude: " + name[0].toLowerCase() + name.slice(1), h("div", { class: "sub" }, l.resets ? "Resets " + VR.atTime(Date.parse(l.resets)) : "Nothing used yet")),
      h("div", { class: "bar" + (share >= 90 ? " full" : ""), role: "progressbar", "aria-label": "Claude, " + name, "aria-valuemin": 0, "aria-valuemax": 100, "aria-valuenow": Math.round(share) }, h("i", { style: `width:${share}%` })),
      h("span", { class: "num share" }, `${Math.round(share)}% used`));
  };
  function plans() {
    const claude = (VR.hasClaudePlan(S) && ((S.plans || {}).claude || {}).limits) || [];
    const others = PAGES.filter(([id]) => (S.accounts || []).some(a => a.id === id && a.using.includes("plan")));
    const asking = VR.hasClaudePlan(S) && !S.plans;
    if (!claude.length && !others.length && !asking) return null;
    return h("section", { class: "plans" }, h("h2", {}, "Your plans"), h("div", { class: "list" },
      asking && h("div", { class: "kv" }, h("span", { class: "row faint" }, h("span", { class: "spin" }), "Asking Claude Code")),
      claude.map(used),
      others.map(([, name, url]) => h("div", { class: "kv" }, h("div", { class: "grow" }, name, h("div", { class: "sub" }, "It doesn't tell Vramless how much of the plan is used")), h("button", { class: "btn", onclick: () => VR.openPage(url) }, "See your usage")))));
  }

  VR.views.usage = () => {
    const actions = VR.seg("Period", [[7, "7 days"], [14, "14 days"]], S.range, v => VR.set({ range: v }));
    if (!S.usage) return { title: "Usage", actions, body: h("div", { class: "body" }, h("div", { class: "page wide" }, plans(), h("p", { class: "note" }, S.usageError || "Reading your usage…"))) };
    const days = shownDays(), sum = k => days.reduce((n, d) => n + d[k], 0), unknown = days.some(d => d.total == null);
    const tasks = Object.values(S.tasks).filter(t => S.usage.tasks[t.id] || t.cost).sort((a, b) => (VR.costOf(b) || 0) - (VR.costOf(a) || 0)).slice(0, 50);
    const fig = (name, value, sub) => h("div", {}, h("small", {}, name), h("b", { class: "num" }, value), h("small", {}, sub));
    return { title: "Usage", actions,
      body: h("div", { class: "body", "data-scroll": "usage" }, h("div", { class: "page wide" }, plans(),
        h("div", { class: "figs", style: "margin-top:0" }, fig(unknown ? "Total, at least" : "Total", VR.usd(sum("gpu") + sum("frontier")), `${sum("requests").toLocaleString("en-US")} requests`), (!S.usage.no_gpu || sum("hours") > 0) && fig([key("chart-1"), "GPU"], VR.usd(sum("gpu")), `${sum("hours").toFixed(1)} hours`), fig([key("chart-2"), "Frontier models"], VR.usd(sum("frontier")), "billed per token")),
        S.table ? table(days) : h("div", { class: "chart", "data-keep": "chart", "data-draw": true }),
        h("div", { class: "row", style: "margin-top:10px" }, h("button", { class: "link", onclick: () => VR.set({ table: !S.table }) }, S.table ? "Show the chart" : "Show as a table"), unknown && h("span", { class: "faint", style: "font-size:var(--sm)" }, "Some prices aren't known, so the totals leave them out.")),
        h("section", { class: "sect" }, h("h2", {}, "By task"), tasks.length ? h("table", { style: "margin-top:6px" }, h("thead", {}, h("tr", {}, h("th", {}, "Task"), h("th", {}, "Project"), h("th", { class: "r" }, "GPU time"), h("th", { class: "r" }, "Cost"))),
          h("tbody", {}, tasks.map(t => h("tr", { class: "go", onclick: () => VR.openTask(t.id) }, h("td", {}, h("button", {}, VR.titleOf(t))), h("td", { class: "muted" }, VR.base(VR.projectOf(S, t))), h("td", { class: "r muted" }, Math.round((S.usage.tasks[t.id] || { minutes: 0 }).minutes) + " min"), h("td", { class: "r" }, usd(VR.costOf(t))))))) : h("p", { class: "note" }, "No task has used your GPU or a paid model yet.")))) };
  };
})();
