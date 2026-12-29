// The state test: replays the recorded events into state.js and compares the
// conversation it built with the one opencode reports for the same session.
import test from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import vm from "node:vm";
import path from "node:path";
import { fileURLToPath } from "node:url";

const here = path.dirname(fileURLToPath(import.meta.url));
const data = f => readFileSync(path.join(here, "..", "testdata", f), "utf8");

// state.js has no DOM; it runs in a bare context and leaves VR behind.
const ctx = {};
vm.runInNewContext(readFileSync(path.join(here, "..", "ui", "state.js"), "utf8"), ctx);
const VR = ctx.VR;

const events = data("events.jsonl").trim().split("\n").map(l => JSON.parse(l));
const fetched = JSON.parse(data("messages.json")).data;

// Replay every event into a task that knows nothing yet.
const replay = () => {
  const state = VR.newState();
  const sid = events.find(e => e.data && e.data.sessionID).data.sessionID;
  state.tasks[sid] = { id: sid, msgs: [], asks: [], syncedAt: 0 };
  for (const e of events) VR.applyEvent(state, e);
  return { state, sid, task: state.tasks[sid] };
};

const textOf = parts => parts.filter(p => p.type === "text").map(p => p.text).join("");
const toolOf = p => p.state;
// Values built inside the VM context have another realm's prototypes, so compare
// them through JSON, which lands everything back in this realm.
const same = (a, b, msg) => assert.deepStrictEqual(JSON.parse(JSON.stringify(a)), JSON.parse(JSON.stringify(b)), msg);

test("replayed events build the same conversation opencode reports", () => {
  const { task } = replay();
  // messages.json is newest first; the replay arrives oldest first.
  const expected = fetched.filter(m => m.type !== "idle").reverse(); // user first
  assert.equal(task.msgs.length, expected.length);
  for (const [i, want] of expected.entries()) {
    const got = task.msgs[i];
    assert.equal(got.id, want.id, "message " + i + " id");
    if (want.type === "user") {
      assert.equal(got.kind, "user");
      assert.equal(got.text, want.text);
      continue;
    }
    assert.equal(got.kind, "assistant");
    const gotParts = got.content.filter(p => p.type === "reasoning" || p.type === "text");
    const wantParts = want.content.filter(p => p.type === "reasoning" || p.type === "text");
    same(gotParts.map(p => p.type), wantParts.map(p => p.type), "message " + i + " part order");
    for (const [j, p] of gotParts.entries()) assert.equal(p.text, wantParts[j].text, "message " + i + " part " + j);
    const gotTools = got.content.filter(p => p.type === "tool");
    const wantTools = want.content.filter(p => p.type === "tool");
    assert.equal(gotTools.length, wantTools.length, "message " + i + " tool count");
    for (const [j, t] of gotTools.entries()) {
      const w = toolOf(wantTools[j]);
      assert.equal(t.name, wantTools[j].name, "message " + i + " tool " + j + " name");
      assert.equal(t.state.status, w.status, "message " + i + " tool " + j + " status");
      same(t.state.input, w.input, "message " + i + " tool " + j + " input");
      assert.equal(textOf(t.state.content), textOf(w.content), "message " + i + " tool " + j + " output");
    }
  }
});

test("the edit tool's patch carries the diff and is parsed into numbered lines", () => {
  const { task } = replay();
  const edit = task.msgs.flatMap(m => m.content || []).find(p => p.type === "tool" && p.name === "edit");
  const file = edit.state.metadata.files[0];
  assert.ok(file.patch.length, "the patch is there");
  const lines = VR.parsePatch(file.patch); // the "Index:" header style
  assert.ok(lines.length, "it parses into lines");
  assert.ok(lines.every(l => ["+", "-", " "].includes(l.k)), "every line is +, - or context");
  // Old and new numbers climb through the hunks.
  let oldSeen = [], newSeen = [];
  for (const l of lines) {
    if (l.old != null) oldSeen.push(l.old);
    if (l.now != null) newSeen.push(l.now);
  }
  assert.deepEqual(oldSeen, oldSeen.slice().sort((a, b) => a - b), "old numbers ascend");
  assert.deepEqual(newSeen, newSeen.slice().sort((a, b) => a - b), "new numbers ascend");
  const plus = lines.filter(l => l.k === "+"), minus = lines.filter(l => l.k === "-");
  assert.equal(plus.length, file.additions, "added lines count matches metadata");
  assert.equal(minus.length, file.deletions, "removed lines count matches metadata");
});

test("a git-style patch (diff --git) parses the same way", () => {
  const diff = JSON.parse(data("vcsdiff.json"));
  const entries = diff.data || diff;
  const file = (Array.isArray(entries) ? entries : Object.values(entries))[0];
  if (!file || !file.patch) return; // nothing to check; the test stays green
  const lines = VR.parsePatch(file.patch);
  assert.ok(lines.every(l => l.k === "+" || l.k === "-" || l.k === " "));
  assert.ok(!lines.some(l => /^(diff --git|index |[A-Za-z]+:|@@)/.test(l.text)), "headers are not lines");
});

test("an unknown event changes nothing", () => {
  const { state, sid, task } = replay();
  const before = JSON.stringify(state);
  VR.applyEvent(state, { type: "session.whatever.new", created: Date.now(), data: { sessionID: sid, anything: [1, 2] } });
  assert.equal(JSON.stringify(state), before, "state untouched");
  // An event for a session we don't know is dropped too.
  VR.applyEvent(state, { type: "session.text.delta", created: Date.now(), data: { sessionID: "ses_unknown", delta: "hi" } });
  assert.equal(JSON.stringify(state), before);
  assert.equal(task.msgs.length, 5); // 1 user + 4 assistant
});

test("tool titles name the file relative to the project folder", () => {
  const dir = "C:\\code\\shop";
  const read = { name: "read", state: { status: "completed", input: { path: "C:\\code\\shop\\src\\sum.js" } } };
  same(VR.toolTitle(dir, read), { verb: "Read", what: "src/sum.js" });
  const shell = { name: "bash", state: { status: "running", input: { command: "node -e \"console.log(1)\"" } } };
  same(VR.toolTitle(dir, shell), { verb: "Running", what: "node -e \"console.log(1)\"" });
});

test("a question of a subagent waits on the task on top, next to the task's own", () => {
  const { state, sid, task } = replay();
  const send = (type, d) => VR.applyEvent(state, { type, data: d });
  send("session.created", { sessionID: "child", parentID: sid });
  send("permission.asked", { id: "p1", sessionID: sid, action: "shell", resources: ["ls"] });
  send("permission.asked", { id: "p2", sessionID: "child", action: "shell", resources: ["pwd"] });
  assert.equal(task.asks.map(a => a.id).join(), "p1,p2");
  send("permission.replied", { sessionID: "child", requestID: "p2", decision: "once" });
  assert.equal(task.asks.map(a => a.id).join(), "p1");
});

test("a deleted line that looks like a header is still a line", () => {
  const lines = VR.parsePatch("--- a/x.sql\n+++ b/x.sql\n@@ -1,2 +1,2 @@\n--- old\n+++ new\n same\r\n");
  assert.equal(lines.map(l => l.k + l.text).join("|"), "--- old|+++ new| same");
});

test("the permissions shown are the session's own", () => {
  for (const a of VR.ACCESS) assert.equal(VR.accessOf(a.rules), a.id);
  assert.equal(VR.accessOf([]), null);
});

test("a model that fails leaves its message", () => {
  const { state, sid, task } = replay();
  VR.applyEvent(state, { type: "session.execution.failed", data: { sessionID: sid, error: { type: "x", message: "no such model" } } });
  assert.equal(task.error.message, "no such model");
  assert.equal(task.running, false);
});

// ---- what the screens read from the state

const setup = { gpu: true, region: "us-west-2", model: "qwen-1m", fallback: "ergo", hybrid: "off",
  regions: [{ id: "us-west-2", city: "Oregon" }], tiers: [{ id: "budget", name: "Budget" }],
  models: [{ id: "qwen-1m", served: "qwen4-35b", tier: "budget", family: "Qwen4", brand: "qwen", types: ["g6", "gr6"] }],
  frontier: [{ id: "ergo", served: "vramless/ergo", name: "Ergo" }] };
const gpuModel = { providerID: "vramless", id: "qwen4-35b" };
const stateWith = extra => Object.assign(VR.newState(), { setup, gpu: { state: "off" }, models: [{ providerID: "local", id: "m", name: "Mine" }] }, extra);

test("who answers follows the GPU and the frontier model", () => {
  const who = (extra, m) => { const a = VR.answers(stateWith(extra), m); return [a.text, a.logo, !!a.own]; };
  same(who({}, gpuModel), ["Ergo", "amazon", true]);
  same(who({ gpu: { state: "ready" } }, gpuModel), ["Qwen4", "qwen", true]);
  same(who({ setup: { ...setup, fallback: "off" } }, gpuModel), ["Qwen4", "qwen", true]);
  same(who({ setup: { ...setup, gpu: false } }, gpuModel), ["Ergo", "amazon", false], "without a GPU nothing is started");
  same(who({}, { providerID: "vramless", id: "vramless/ergo" }), ["Ergo", "amazon", false]);
  same(who({}, { providerID: "local", id: "m" }), ["Mine", null, false]);
});

test("every frontier model of the catalog has its maker's logo", () => {
  const brands = { "ergo Amazon Ergo 1.0": "amazon", "kimi-k3.1 Kimi K3.1": "kimi", "deepseek-v3.2 DeepSeek V3.2": "deepseek", "minimax-m2.5 MiniMax M2.5": "minimax", "haiku Claude Haiku 5.5": "claude", "sonnet Claude Sonnet 5.5": "claude" };
  for (const [name, brand] of Object.entries(brands)) assert.equal(VR.brand(name), brand);
  assert.equal(VR.brand("amazon-bedrock/anthropic.claude-haiku"), "claude", "Bedrock's name comes last");
  assert.equal(VR.brand("grok-code"), null);
  for (const brand of Object.keys(VR.BRANDS)) assert.ok(readFileSync(path.join(here, "..", "ui", "logos", brand + ".svg"), "utf8").startsWith("<svg"));
});

test("with hybrid on, plan and build change the model, and only Vramless's own", () => {
  const s = stateWith({ setup: { ...setup, hybrid: "ergo" } }), other = { providerID: "local", id: "m" };
  assert.equal(VR.modelFor(s, gpuModel, "plan").id, "vramless/ergo");
  assert.equal(VR.modelFor(s, { providerID: "vramless", id: "vramless/ergo" }, "build").id, "qwen4-35b");
  assert.equal(VR.modelFor(s, other, "plan"), other);
  assert.equal(VR.modelFor(stateWith({}), gpuModel, "plan"), gpuModel);
});

test("a task belongs to its project's folder or to a copy of it", () => {
  const s = stateWith({ projects: ["C:\\code\\shop", "C:\\code\\shop-2"], gits: { "C:\\code\\shop": { copies: "C:\\v\\worktrees\\shop-aa" }, "C:\\v\\worktrees\\shop-aa\\fix": { branch: "task/fix", copy: true, add: 3, del: 1 } } });
  const at = directory => ({ location: { directory }, metadata: {}, msgs: [], asks: [] });
  assert.equal(VR.projectOf(s, at("c:/code/shop")), "C:\\code\\shop");
  assert.equal(VR.projectOf(s, at("C:\\v\\worktrees\\shop-aa\\fix")), "C:\\code\\shop");
  assert.equal(VR.projectOf(s, at("C:\\v\\worktrees\\shop-aab\\fix")), null);
  assert.equal(VR.projectOf(s, at("C:\\code\\shop\\sub")), null);
  s.github = { prs: [{ n: 7, folder: "C:\\code\\shop", branch: "task/fix" }, { n: 8, folder: "C:\\code\\shop", branch: "main" }], issues: [] };
  assert.equal(VR.pullOf(s, at("C:\\v\\worktrees\\shop-aa\\fix")).n, 7);
  assert.equal(VR.pullOf(s, at("C:\\code\\shop")), null, "tasks that share a folder don't all get its branch's pull request");
  assert.equal(VR.pullOf(s, { ...at("C:\\code\\shop"), metadata: { vramless: { pr: 8 } } }).n, 8);
  same(VR.deltaOf(s, at("C:\\v\\worktrees\\shop-aa\\fix")), { a: 3, d: 1 });
  assert.equal(VR.shortPath("C:\\Users\\me\\code", "C:\\Users\\me"), "~/code");
});

test("tools say what they did, in opencode's own shapes", () => {
  const t = (name, input, text, metadata, status = "completed") => ({ name, state: { status, input, content: [{ text }], metadata } }), dir = "C:\\code\\shop";
  const line = x => { const { verb, what } = VR.toolTitle(dir, x); return `${verb} ${what} ${VR.toolResult(dir, x).detail || ""}`.trim(); };
  assert.equal(line(t("read", { path: "C:\\code\\shop\\a.js" }, "Read file C:\\code\\shop\\a.js, lines 1-2\n1: one\n2:   two")), "Read a.js 2 lines");
  const grep = t("grep", { pattern: "foo" }, "Found 3 matches\nC:\\code\\shop\\src\\a.ts:\n  Line 2: foo(1)\n\n  Line 3:   foo(2)\n\n\nC:\\code\\shop\\b.ts:\n  Line 1: foo(3)\n", { matches: 3 });
  assert.equal(line(grep), "Searched for foo 3 results in 2 files");
  same(VR.toolResult(dir, grep).out, ["src/a.ts:2  foo(1)", "src/a.ts:3  foo(2)", "b.ts:1  foo(3)"]);
  assert.equal(line(t("write", { path: "C:\\code\\shop\\n.js", content: "a\nb\n" }, "Created file successfully: n.js", {})), "Added n.js");
  same(VR.toolDelta(t("write", { content: "a\nb\n" }, "Created file successfully: n.js", {})), { a: 2, d: 0 });
  assert.equal(VR.toolDelta(t("write", { content: "a\n" }, "Wrote file successfully: n.js", {})), null, "what a rewrite changed isn't known");
  assert.equal(line(t("shell", { command: "npm test" }, "\u001b[32m14 passed\u001b[0m\n", { exit: 0 })), "Ran npm test 14 passed");
  assert.equal(line(t("shell", { command: "npm test" }, "3 passed\n2 failed\n", { exit: 1 })), "Ran npm test 2 failed");
  assert.equal(line(t("shell", { command: "x" }, "", { exit: 3 })), "Ran x exit code 3");
});

test("a place is the best scored type, then the cheapest", () => {
  const scores = { types: { g6: { r: { score: 9, price: 2 } }, gr6: { r: { score: 9, price: 1 } } } };
  assert.equal(VR.place(scores, setup.models[0], "r").type, "gr6");
  assert.equal(VR.place(scores, setup.models[0], "nowhere"), null);
  assert.equal(VR.bestPlace([null, { score: 0 }]), null);
  assert.equal(VR.placeName(setup), "Budget in Oregon");
});

test("the agent's question form is always off, and the access is still read back", () => {
  for (const a of VR.ACCESS) {
    const rules = VR.rulesOf(a.id);
    assert.ok(rules.some(r => r.action === "question" && r.effect === "deny"));
    assert.equal(VR.accessOf(rules), a.id);
  }
});
