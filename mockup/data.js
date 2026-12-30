// Data of the mockup. Written by hand; views read it and never invent numbers.
// REAL values (tiers, models, placement scores, prices) name their source file.
// SAMPLE values (tasks, usage, issues, the account) are made up, and every
// screen that shows them carries the "Sample data" badge.
window.VR = window.VR || {};
VR.data = {
  regions: [ // docs/regions.md
    { id: "ca-central-1", city: "Montreal" }, { id: "us-east-1", city: "Virginia" },
    { id: "us-east-2", city: "Ohio" }, { id: "us-west-2", city: "Oregon" }
  ],
  tiers: [ // cmd/vramless/tier_picker.go
    { id: "budget", name: "Budget", gpu: "NVIDIA L4", vram: "24 GB" },
    { id: "premium", name: "Premium", gpu: "RTX PRO 4500", vram: "32 GB" },
    { id: "team", name: "Team", gpu: "RTX PRO 6000", vram: "96 GB" }
  ],
  // [AWS's Spot placement score from 1 to 10, highest Spot price in US dollars an hour]
  // bench/results/spot-scores-2026-12-24.json
  scores: {
    "g6.4xlarge": { "ca-central-1": [1, 1.3223], "us-east-1": [9, 1.0402], "us-east-2": [1, 0.9691], "us-west-2": [9, 0.813] },
    "gr6.4xlarge": { "ca-central-1": [1, 0.5989], "us-east-1": [1, 1.095], "us-east-2": [7, 0.6859], "us-west-2": [2, 1.1025] },
    "g7.4xlarge": { "ca-central-1": [9, 1.8318], "us-east-1": [9, 1.0195], "us-east-2": [9, 1.391], "us-west-2": [9, 1.3162] },
    "g7.2xlarge": { "ca-central-1": [9, 1.287], "us-east-1": [9, 0.9766], "us-east-2": [9, 1.1713], "us-west-2": [9, 1.321] },
    "g7e.2xlarge": { "ca-central-1": [1, 2.8745], "us-east-1": [9, 2.812], "us-east-2": [1, 2.508], "us-west-2": [9, 2.4363] },
    "g7e.4xlarge": { "ca-central-1": [1, 1.768], "us-east-1": [9, 3.3365], "us-east-2": [2, 2.7282], "us-west-2": [4, 3.6539] }
  },
  // types: models/catalog.yaml. score: Terminal-Bench 4.1 by Artificial Analysis, of the
  // model as released (cmd/vramless/testdata/models_terminal.golden.txt).
  models: [
    { id: "qwen4-35b-budget-1m", brand: "qwen", tier: "budget", family: "Qwen4 35B-A3B", context: "1M", score: 20.0, types: ["g6.4xlarge", "gr6.4xlarge"] },
    { id: "muse-glimmer-1.5-budget-512k", brand: "muse", tier: "budget", family: "Muse Glimmer 1.5 30B", context: "512K", score: 33.3, types: ["g6.2xlarge", "g6.4xlarge", "gr6.4xlarge"] },
    { id: "qwen4-35b-premium-1m", brand: "qwen", tier: "premium", family: "Qwen4 35B-A3B", context: "1M", score: 20.0, types: ["g7.4xlarge"] },
    { id: "qwen4-35b-premium-512k", brand: "qwen", tier: "premium", family: "Qwen4 35B-A3B", context: "512K", score: 20.0, types: ["g7.2xlarge"] },
    { id: "muse-glimmer-1.5-premium-1m", brand: "muse", tier: "premium", family: "Muse Glimmer 1.5 30B", context: "1M", score: 33.3, types: ["g7.4xlarge"] },
    { id: "muse-glimmer-1.5-premium-512k", brand: "muse", tier: "premium", family: "Muse Glimmer 1.5 30B", context: "512K", score: 33.3, types: ["g7.2xlarge"] },
    { id: "qwen4-35b-team-1m", brand: "qwen", tier: "team", family: "Qwen4 35B-A3B", context: "1M", score: 20.0, types: ["g7e.2xlarge", "g7e.4xlarge"] },
    { id: "muse-glimmer-1.5-team-1m", brand: "muse", tier: "team", family: "Muse Glimmer 1.5 30B", context: "1M", score: 33.3, types: ["g7e.2xlarge", "g7e.4xlarge"] }
  ],
  brands: { qwen: "Qwen", muse: "Muse" }, // each has a logo: logos/<brand>.svg
  // Vramless passes effort to Kimi and GLM models today; its own GPU models don't take it yet.
  effort: [{ id: "low", name: "Low", sub: "Fastest answers" }, { id: "medium", name: "Medium", sub: "For everyday work" }, { id: "high", name: "High", sub: "Thinks longer on hard tasks" }],
  access: [ // opencode's permissions, as three choices
    { id: "ask", name: "Ask for everything", sub: "Before each edit and command" },
    { id: "commands", name: "Ask before commands", sub: "Edits files on its own" },
    { id: "full", name: "Full access", sub: "Never asks" }
  ],
  help: [ // cmd/vramless/init_frontier.go, workflowOptions
    { id: "fallback", name: "Fallback", line: "Answers while your GPU starts or is busy" },
    { id: "both", name: "Fallback and hybrid", line: "Answers while your GPU starts, and plans" },
    { id: "hybrid", name: "Hybrid only", line: "Plans. Your GPU does everything else" },
    { id: "none", name: "Neither", line: "Every request waits for your GPU" }
  ],
  providers: [
    { id: "bedrock", name: "Amazon Bedrock", line: "In your own AWS account, on your AWS bill" },
    { id: "openrouter", name: "OpenRouter", line: "One key for many models. Only zero-retention providers" },
    { id: "api", name: "Your own API", line: "Any OpenAI-compatible endpoint, with your key" }
  ],
  // $ per 1M tokens: cmd/vramless/testdata/models_terminal.golden.txt, prices of 2026-12-24
  frontier: [
    { id: "ergo", name: "Amazon Ergo 1.0", pin: 1.1, pout: 3.3, where: "US", ready: true },
    { id: "deepseek-v3.2", name: "DeepSeek V3.2", pin: 0.62, pout: 1.85, where: "us-east-1", ready: true },
    { id: "kimi-k3.1", name: "Kimi K3.1", pin: 4.4, pout: 22, where: "CA, US", ready: false },
    { id: "haiku", name: "Claude Haiku 5.5", pin: 0.11, pout: 0.55, where: "CA", ready: false }
  ],
  bootNote: "A real start takes about 9 minutes, plus the time AWS takes to find a GPU. The mockup is sped up.", // bench/results/phase9-live-2026-12-15.json

  // ---------- SAMPLE from here down ----------
  projects: [
    { id: "storefront", name: "storefront", path: "~/code/storefront", repo: "acme/storefront" },
    { id: "billing-api", name: "billing-api", path: "~/code/billing-api", repo: "acme/billing-api" },
    { id: "notes", name: "notes", path: "~/code/notes", repo: "" },
    { id: "mobile-app", name: "mobile-app", path: "~/code/mobile-app", repo: "acme/mobile-app" }
  ],
  // status: running | needs-you | done | idle
  tasks: [
    { id: "t1", model: "qwen", project: "storefront", title: "Fix the cart total with two discounts", status: "needs-you", ago: "now", branch: "fix/cart-discounts", issue: 42, pr: null, gpuMin: 11, frontier: 0.03,
      messages: [
        { from: "you", text: "Issue #42: when two discount codes apply, the cart total is wrong. Find out why, fix it and add a test." },
        { from: "agent", text: "I'll start with how the total is computed." },
        { from: "tool", kind: "read", title: "Read src/cart/total.ts", detail: "68 lines", more: "60 more lines", hunks: [
          [" ", "export function cartTotal(cart: Cart): number {"], [" ", "  const subtotal = sum(cart.lines);"], [" ", "  let off = 0;"], [" ", "  for (const code of cart.discounts) {"],
          [" ", "    off += subtotal * code.percent;"], [" ", "  }"], [" ", "  return subtotal - off;"], [" ", "}"] ] },
        { from: "tool", kind: "search", title: "Searched for applyDiscount", detail: "4 results in 3 files", out: [
          "src/cart/discount.ts:12  export function applyDiscount(total: number, code: Code) {", "src/cart/discount.ts:31  return codes.reduce(applyDiscount, total);",
          "src/checkout/Summary.tsx:8  import { applyDiscount } from \"../cart/discount\";", "src/admin/Preview.tsx:22  const price = applyDiscount(100, code);"] },
        { from: "agent", text: "Found it. Each percentage is taken from the original subtotal, so two codes take off too much. The second should apply to what is left after the first." },
        { from: "tool", kind: "edit", title: "Edited src/cart/total.ts", file: "src/cart/total.ts" },
        { from: "tool", kind: "edit", title: "Added src/cart/total.test.ts", file: "src/cart/total.test.ts" },
        { from: "agent", text: "The fix and a test are in. I'd like to run the cart tests to check them." },
        { from: "approval", command: "npm test -- cart", reason: "Runs the tests in src/cart" }
      ],
      afterApproval: [
        { from: "tool", kind: "run", title: "Ran npm test -- cart", detail: "14 passed", out: [
          "$ npm test -- cart", "✓ src/cart/discount.test.ts  (6 tests)", "✓ src/cart/total.test.ts  (8 tests)", "    ✓ two codes apply one after the other", "", "Test files  2 passed", "Tests       14 passed"] },
        { from: "agent", text: "All 14 cart tests pass, including the new one with two codes. The changes are ready to review." }
      ],
      files: [
        { path: "src/cart/total.ts", hunks: [
          [" ", "export function cartTotal(cart: Cart): number {"],
          [" ", "  const subtotal = sum(cart.lines);"],
          ["-", "  let off = 0;"],
          ["-", "  for (const code of cart.discounts) {"],
          ["-", "    off += subtotal * code.percent;"],
          ["-", "  }"],
          ["-", "  return subtotal - off;"],
          ["+", "  // Each code applies to what the ones before it left."],
          ["+", "  let total = subtotal;"],
          ["+", "  for (const code of cart.discounts) {"],
          ["+", "    total -= total * code.percent;"],
          ["+", "  }"],
          ["+", "  return roundToCents(total);"],
          [" ", "}"] ] },
        { path: "src/cart/total.test.ts", hunks: [
          ["+", "test(\"two codes apply one after the other\", () => {"],
          ["+", "  const cart = cartOf(100, [tenPercent, twentyPercent]);"],
          ["+", "  expect(cartTotal(cart)).toBe(72);"],
          ["+", "});"] ] }
      ] },
    { id: "t2", command: "npm run dev", model: "qwen", project: "storefront", title: "Add dark mode to checkout", status: "running", ago: "2m", branch: "feat/checkout-dark", issue: 38, pr: null, gpuMin: 24, frontier: 0,
      messages: [
        { from: "you", text: "Add dark mode to the checkout pages, using the tokens we already have." },
        { from: "agent", text: "The checkout has 6 components with fixed colors. I'm moving them to the tokens one at a time." },
        { from: "tool", kind: "edit", title: "Edited src/checkout/Summary.tsx", file: "src/checkout/Summary.tsx" },
        { from: "tool", kind: "run", running: true, title: "Running npm run dev", out: ["$ npm run dev", "Local:  http://localhost:5173/", "page reload src/checkout/Summary.tsx"] },
        { from: "tool", kind: "edit", running: true, title: "Editing src/checkout/PaymentForm.tsx", hunks: [ [" ", "<form"], ["-", "  style={{ color: \"#111\" }}"], ["+", "  className={styles.form}"] ] }
      ],
      files: [ { path: "src/checkout/Summary.tsx", hunks: [ [" ", "<section"], ["-", "  style={{ background: \"#fff\" }}"], ["+", "  className={styles.summary}"], [" ", ">"] ] } ] },
    { id: "t3", model: "muse", project: "billing-api", title: "Retry webhooks that time out", status: "done", ago: "1h", branch: "feat/webhook-retry", issue: 17, pr: 58, gpuMin: 31, frontier: 0.08,
      messages: [
        { from: "you", text: "Webhooks that time out are lost. Retry them with a growing delay, five times at most." },
        { from: "tool", kind: "edit", title: "Edited internal/webhook/send.go", file: "internal/webhook/send.go" },
        { from: "tool", kind: "run", title: "Ran go test ./internal/webhook", detail: "9 passed", out: ["$ go test -v ./internal/webhook", "--- PASS: TestSendRetriesTimeout", "--- PASS: TestSendStopsAfterFiveTries", "--- PASS: TestSendKeepsOtherErrors", "    6 more passed", "PASS"] },
        { from: "agent", text: "Timed-out webhooks are now tried up to five times, waiting longer each time. I opened pull request #58." }
      ],
      files: [ { path: "internal/webhook/send.go", hunks: [ [" ", "func (s *Sender) Send(ctx context.Context, e Event) error {"], ["-", "\treturn s.post(ctx, e)"], ["+", "\treturn retry(ctx, maxTries, func() error { return s.post(ctx, e) })"], [" ", "}"],
        ["+", ""],
        ["+", "func retry(ctx context.Context, max int, post func() error) error {"],
        ["+", "\twait := time.Second"],
        ["+", "\tfor try := 1; ; try++ {"],
        ["+", "\t\terr := post()"],
        ["+", "\t\tif !errors.Is(err, context.DeadlineExceeded) || try == max {"],
        ["+", "\t\t\treturn err"],
        ["+", "\t\t}"],
        ["+", "\t\tselect {"],
        ["+", "\t\tcase <-ctx.Done():"],
        ["+", "\t\t\treturn ctx.Err()"],
        ["+", "\t\tcase <-time.After(wait):"],
        ["+", "\t\t\twait *= 2"],
        ["+", "\t\t}"],
        ["+", "\t}"],
        ["+", "}"] ] } ] },
    { id: "t4", model: "qwen", project: "notes", title: "Explain how sync resolves conflicts", status: "idle", ago: "3d", branch: "", issue: null, pr: null, gpuMin: 4, frontier: 0,
      messages: [
        { from: "you", text: "How does sync resolve conflicts in this project?" },
        { from: "agent", text: "The last write wins, for each note. The server compares the updatedAt of both copies in sync/merge.ts and keeps the newer one, so an older edit made offline is dropped without a warning." }
      ], files: [] },
    { id: "t5", model: "muse", project: "mobile-app", title: "Cache images on the home screen", status: "done", ago: "1d", branch: "feat/image-cache", issue: null, pr: 31, gpuMin: 18, frontier: 0,
      messages: [
        { from: "you", text: "The home screen downloads every image again when it opens. Keep them on the device." },
        { from: "tool", kind: "edit", title: "Edited src/home/ImageRow.tsx", file: "src/home/ImageRow.tsx" },
        { from: "agent", text: "Images are now read from the device first. Pull request #31 is merged." }
      ],
      files: [ { path: "src/home/ImageRow.tsx", hunks: [ [" ", "export function ImageRow({ url }: Props) {"], ["-", "  return <Image source={{ uri: url }} />;"], ["+", "  const source = useCachedImage(url);"], ["+", "  return <Image source={source} />;"], [" ", "}"] ] } ] },
    { id: "t6", model: "muse", project: "billing-api", title: "Document the refund endpoint", status: "done", ago: "4h", branch: "docs/refunds", issue: null, pr: null, gpuMin: 6, frontier: 0,
      messages: [
        { from: "you", text: "The refund endpoint isn't in the API docs. Add it, with an example." },
        { from: "tool", kind: "edit", title: "Edited docs/api.md", file: "docs/api.md" },
        { from: "agent", text: "The refund endpoint is documented, with one request and its response." }
      ],
      files: [ { path: "docs/api.md", hunks: [ [" ", "## Payments"], ["+", ""], ["+", "### POST /payments/{id}/refund"], ["+", "Refunds a payment in full, or in part with `amount`."] ] } ] }
  ],
  newTaskReply: "I'll read the project first, then suggest a plan before changing anything.",
  issues: [
    { n: 42, repo: "acme/storefront", title: "Cart total is wrong with two discount codes", labels: ["bug"], ago: "2h", task: "t1", body: "Use WELCOME10 and SPRING20 on a $100 cart. The total shows $70. It should be $72." },
    { n: 38, repo: "acme/storefront", title: "Dark mode for checkout", labels: ["enhancement"], ago: "1d", task: "t2", body: "The rest of the shop has dark mode. Checkout is still white." },
    { n: 45, repo: "acme/storefront", title: "Search ignores accents", labels: ["bug", "good first issue"], ago: "2d", task: null, body: "Searching for \"creme\" doesn't find \"crème\"." },
    { n: 21, repo: "acme/billing-api", title: "Add a health check", labels: ["enhancement"], ago: "4d", task: null, body: "The load balancer needs an endpoint that says the service is up." }
  ],
  prs: [
    { n: 58, state: "open", repo: "acme/billing-api", title: "Retry webhooks that time out", branch: "feat/webhook-retry", ago: "1h", task: "t3", checks: [["Tests", "pass"], ["Lint", "pass"]], review: "Waiting for review", body: "Tries a timed-out webhook up to five times, waiting longer each time. Closes #17." },
    { n: 40, state: "open", repo: "acme/storefront", title: "Update the image library", branch: "chore/images", ago: "3d", task: null, add: 12, del: 12, checks: [["Tests", "fail"], ["Lint", "pass"]], review: "Changes requested", body: "Moves to the next major version." },
    { n: 31, state: "merged", repo: "acme/mobile-app", title: "Cache images on the home screen", branch: "feat/image-cache", ago: "1d", task: "t5", checks: [["Tests", "pass"]], review: "Merged", body: "Reads images from the device before the network." }
  ],
  // hours of GPU, $ of frontier tokens, requests. GPU $ = hours × the chosen GPU's price.
  usage: [
    ["Dec 16", 3.2, 0.21, 148], ["Dec 17", 4.1, 0.34, 190], ["Dec 18", 2.4, 0.12, 97], ["Dec 19", 5.0, 0.40, 233],
    ["Dec 20", 0, 0, 0], ["Dec 21", 1.1, 0.05, 41], ["Dec 22", 4.6, 0.28, 205], ["Dec 23", 3.9, 0.31, 176],
    ["Dec 24", 1.5, 0.09, 60], ["Dec 25", 0, 0, 0], ["Dec 26", 2.2, 0.14, 88], ["Dec 27", 3.0, 0.18, 131],
    ["Dec 28", 4.8, 0.37, 219], ["Dec 29", 1.2, 0.11, 64]
  ],
  terminal: [
    ["cmd", "git status -s"], ["out", " M src/cart/total.ts"], ["out", "?? src/cart/total.test.ts"]
  ],
  terminalReplies: { // anything else answers "This is a mockup: commands don't run."
    "vramless status": ["vramless  dev", "The GPU is at the bottom left."],
    "git branch": ["* fix/cart-discounts", "  main"], "ls": ["README.md  package.json  src  test"], "clear": []
  }
};
// Line counts come from the sample diffs, so they always match what is shown.
for (const t of VR.data.tasks) {
  const count = sign => f => f.hunks.filter(l => l[0] === sign).length, sum = (list, fn) => list.reduce((n, x) => n + fn(x), 0);
  for (const f of t.files) { f.add = count("+")(f); f.del = count("-")(f); }
  t.add = sum(t.files, f => f.add); t.del = sum(t.files, f => f.del);
  const pr = VR.data.prs.find(p => p.n === t.pr);
  if (pr) { pr.add = t.add; pr.del = t.del; }
}
