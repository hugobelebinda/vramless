// Usage: `vramless cost` as one chart and one table.
(() => {
  const D = VR.data, S = VR.state, h = VR.h;
  const svg = (tag, a, ...kids) => { const el = document.createElementNS("http://www.w3.org/2000/svg", tag); for (const k in a) el.setAttribute(k, a[k]); el.append(...kids); return el; };
  const key = name => h("span", { class: "key", style: `background:var(--${name})` });

  function chart(days) {
    const host = h("div", { class: "chart" }), H = 190, L = 34, B = 22;
    const draw = () => {
      const W = host.clientWidth; if (!W) return;
      const max = Math.max(...days.map(d => d.gpu + d.frontier), .1), step = [.05, .1, .25, .5, 1, 2, 5, 10, 20, 50].find(s => max / s <= 4) || 100, top = Math.ceil(max / step) * step;
      const y = v => H - v / top * (H - 8), slot = (W - L) / days.length, w = Math.min(20, slot * .55), every = Math.ceil(46 / slot);
      const s = svg("svg", { width: W, height: H + B, role: "group", "aria-label": "Cost by day" });
      for (let v = 0; v <= top + 1e-9; v += step) s.append(svg("line", { x1: L, x2: W, y1: y(v), y2: y(v), stroke: "var(--line)" }), svg("text", { x: 0, y: y(v) + 4 }, "$" + (step < 1 ? v.toFixed(2) : v)));
      const tip = h("div", { class: "tip", hidden: true });
      days.forEach((d, i) => {
        const cx = L + slot * (i + .5), x = cx - w / 2;
        const show = () => { tip.replaceChildren(h("b", {}, d.day), h("div", { class: "row" }, h("span", {}, key("chart-1"), `GPU, ${d.hours} h`), VR.usd(d.gpu)), h("div", { class: "row" }, h("span", {}, key("chart-2"), "Frontier"), VR.usd(d.frontier)), h("div", { class: "row" }, "Total", VR.usd(d.gpu + d.frontier))); tip.hidden = false; tip.style.left = Math.max(88, Math.min(W - 88, cx)) + "px"; };
        const hit = svg("rect", { class: "hit", x: cx - slot / 2, y: 0, width: slot, height: H, tabindex: 0, role: "img", "aria-label": `${d.day}: ${VR.usd(d.gpu + d.frontier)}, GPU ${VR.usd(d.gpu)}, frontier ${VR.usd(d.frontier)}` });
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
    new ResizeObserver(draw).observe(host);
    return host;
  }
  const table = days => h("table", {}, h("thead", {}, h("tr", {}, h("th", {}, "Day"), ["GPU hours", "GPU", "Frontier", "Total"].map(t => h("th", { class: "r" }, t)))),
    h("tbody", {}, days.map(d => h("tr", {}, h("td", {}, d.day), h("td", { class: "r" }, d.hours.toFixed(1)), [d.gpu, d.frontier, d.gpu + d.frontier].map(n => h("td", { class: "r" }, VR.usd(n)))))));

  VR.views.usage = () => {
    const price = VR.price(), days = D.usage.slice(-S.range).map(([day, hours, frontier, requests]) => ({ day, hours: VR.off() ? 0 : hours, gpu: hours * price, frontier, requests }));
    const sum = k => days.reduce((n, d) => n + d[k], 0), tasks = [...D.tasks].sort((a, b) => VR.cost(b) - VR.cost(a));
    const fig = (name, value, sub) => h("div", {}, h("small", {}, name), h("b", { class: "num" }, value), h("small", {}, sub));
    return { title: "Usage", mark: h("span", { class: "tag" }, "Sample data"),
      actions: VR.seg("Period", [[7, "7 days"], [14, "14 days"]], S.range, v => VR.set({ range: v })),
      body: h("div", { class: "body", "data-scroll": "usage" }, h("div", { class: "page wide" },
        h("div", { class: "figs", style: "margin-top:0" }, fig("Total", VR.usd(sum("gpu") + sum("frontier")), `${sum("requests").toLocaleString("en-US")} requests`), !VR.off() && fig([key("chart-1"), "GPU"], VR.usd(sum("gpu")), `${sum("hours").toFixed(1)} hours on Spot`), fig([key("chart-2"), "Frontier models"], VR.usd(sum("frontier")), "billed per token")),
        S.table ? table(days) : chart(days),
        h("div", { class: "row", style: "margin-top:10px" }, h("button", { class: "link", onclick: () => VR.set({ table: !S.table }) }, S.table ? "Show the chart" : "Show as a table")),
        h("section", { class: "sect" }, h("h2", {}, "By task"), h("table", { style: "margin-top:6px" }, h("thead", {}, h("tr", {}, h("th", {}, "Task"), h("th", { }, "Project"), h("th", { class: "r" }, "GPU time"), h("th", { class: "r" }, "Cost"))),
          h("tbody", {}, tasks.map(t => h("tr", { class: "go", onclick: () => VR.open(t.id) }, h("td", {}, h("button", {}, t.title)), h("td", { class: "muted" }, t.project), h("td", { class: "r muted" }, t.gpuMin + " min"), h("td", { class: "r" }, VR.usd(VR.cost(t)))))))))) };
  };
})();
