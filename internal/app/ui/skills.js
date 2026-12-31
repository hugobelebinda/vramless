// Skills: instructions an agent reads when a task calls for them, or when a message asks with "/".
(() => {
  const S = VR.state, h = VR.h, I = VR.icon;
  const one = s => {
    const open = S.skillOpen === s.path;
    return h("div", { class: "skill" },
      h("div", { class: "kv" },
        h("button", { class: "grow about", "aria-expanded": String(open), onclick: () => VR.set({ skillOpen: open ? null : s.path }) }, h("span", { class: "row" }, s.id, h("span", { class: "turn" }, I("chevron-right", 13))), h("span", { class: "sub" + (open ? "" : " cut") }, s.description || "Only used when you ask for it")),
        VR.iconBtn("folder", "Show the file of " + s.id, () => VR.showSkill(s)),
        h("button", { class: "btn", "aria-label": "Use " + s.id, onclick: () => VR.useSkill(s) }, "Use")),
      open && VR.still(s.content, "div", { class: "msg text" }, () => VR.renderText(s.content || "Its text is read when it is used.")));
  };
  const sect = (name, list, more) => list.length > 0 && h("section", { class: "sect" }, h("h2", {}, name), h("div", { class: "list" }, list.map(one), more));
  VR.views.skills = () => {
    const all = S.skills[S.project], ours = (all || []).filter(s => VR.appSkill(S, s)), here = (all || []).filter(s => VR.within(s.path, S.project)), yours = (all || []).filter(s => !here.includes(s) && !ours.includes(s));
    return { title: "Skills", body: h("div", { class: "body", "data-scroll": "skills" }, h("div", { class: "page" },
      h("div", { class: "row skills-top" }, h("p", { class: "note grow" }, "Instructions your agents follow. An agent reads one when a task calls for it, or type / in a message to ask for it."),
        h("button", { class: "btn", disabled: S.picking, onclick: VR.addSkills }, "Add a folder"), h("button", { class: "btn primary", onclick: () => VR.openDialog("skill") }, "New skill")),
      !S.project ? h("p", { class: "note" }, "Add a project to see the skills your agents have.") : !all ? h("p", { class: "note row" }, h("span", { class: "spin" }), "Looking for skills") : !all.length && h("p", { class: "note" }, "No skills yet. The ones you made for Claude Code or opencode show up here too."),
      S.project && sect("From Vramless", ours, ours.some(s => s.id === "delegate") && VR.helperLine()),
      S.project && sect("In " + VR.base(S.project), here), sect("In every project", yours))) };
  };
})();
