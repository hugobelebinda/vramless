<p align="center">
  <img src="site/assets/logo.svg" alt="" width="88">
</p>

<h1 align="center">Vramless</h1>

<p align="center">
  <b>Big models. Your cloud. Zero idle cost.</b><br>
  Run open coding models on a GPU in your own AWS account. It wakes when you code and turns itself off when you stop.
</p>

<p align="center">
  <a href="https://github.com/momoElbn/vramless/releases"><img alt="Release" src="https://img.shields.io/github/v/release/momoElbn/vramless?color=1668ec&style=flat-square"></a>
  <a href="https://github.com/momoElbn/vramless/actions/workflows/ci.yml"><img alt="CI" src="https://img.shields.io/github/actions/workflow/status/momoElbn/vramless/ci.yml?branch=main&label=ci&style=flat-square"></a>
  <a href="LICENSE"><img alt="License: Apache-2.0" src="https://img.shields.io/badge/license-Apache--2.0-1668ec?style=flat-square"></a>
  <img alt="macOS, Linux and Windows 11" src="https://img.shields.io/badge/macOS%20%C2%B7%20Linux%20%C2%B7%20Windows%2011-supported-1a1b1f?style=flat-square">
  <img alt="No telemetry" src="https://img.shields.io/badge/telemetry-none-3ecf8e?style=flat-square">
</p>

<p align="center">
  <a href="https://vramless.com"><b>Website</b></a> ·
  <a href="#quickstart">Quickstart</a> ·
  <a href="#pick-a-gpu">GPUs and models</a> ·
  <a href="#what-it-costs">Cost</a> ·
  <a href="#privacy">Privacy</a> ·
  <a href="#documentation">Docs</a>
</p>

<p align="center">
  <img src="docs/assets/app.png" alt="The Vramless app with sample projects: a task that waits for the approval of a command, its branch, pull request and changes, and the GPU, which is ready." width="900">
</p>

Good coding models need a big GPU. You can rent one all month and pay for the hours you sleep, or send your code to someone else's API. **Vramless is the third way:** a private GPU in your AWS account, with a desktop app for coding agents on top, that costs nothing but storage when you're not using it.

- **One app for all of it.** Your projects, tasks, diffs, pull requests and your GPU, on macOS, Windows and Linux. The agent is [opencode](https://opencode.ai).
- **From an issue to a merged change.** Agents work on several tasks at once, each in its own copy of your project. You approve the commands, comment on the diff and merge.
- **Pay only while you code.** The GPU turns itself off after 15 minutes without a request, even if your laptop is asleep.
- **Keep your code in your account.** There is no Vramless server, no sign-up and no telemetry.
- **Don't wait for the GPU.** A frontier model on Amazon Bedrock answers while it starts, or if AWS takes it back.
- **Share it.** One GPU holds up to [10 people](bench/results/team-capacity-2026-12-24.json), and the app finds your team when you sign in to AWS.
- **Choose where it runs.** Canada, or one of three US regions.

## Quickstart

**1. Install the app**

| macOS | Windows 11 | Linux |
|---|---|---|
| `brew install momoelbn/tap/vramless` | [**Download for Windows**](https://github.com/momoElbn/vramless/releases/latest/download/Vramless-Windows-x64-Setup.exe) | [`.deb`](https://github.com/momoElbn/vramless/releases/latest/download/Vramless-Linux-amd64.deb) or [`.rpm`](https://github.com/momoElbn/vramless/releases/latest/download/Vramless-Linux-amd64.rpm) |
| With [Homebrew](https://brew.sh). [Without it](docs/install.md#the-app) | [For Arm](https://github.com/momoElbn/vramless/releases/latest/download/Vramless-Windows-arm64-Setup.exe) | [For Arm, and the rest](docs/install.md) |

**2. Open it.** It installs opencode if you don't have it, signs you in to AWS in your browser, and asks which GPU you want and where.

**3. Add a project and describe a change.** A frontier model answers while your GPU starts.

[The desktop app](docs/desktop.md) has the details. Windows may warn about an app it doesn't know yet: [what to press](docs/install.md#the-app).

> [!NOTE]
> A new AWS account has no GPU quota. The setup checks yours and links to the request, which takes AWS minutes to days. Meanwhile, you can work with a frontier model and no GPU.

## In your own editor

Prefer a terminal, or opencode in your own editor? The `vramless` command comes with the app and uses the same GPU.

```sh
brew install momoelbn/tap/vramless
vramless init
vramless up
```

<p align="center">
  <img src="docs/assets/hero.png" alt="The plan that vramless up --dry-run prints: the model, the plan agent and the fallback, ready to start." width="760">
</p>

On Windows, install it with the setup program above, or with [Scoop](docs/install.md#windows-11-with-scoop). The command needs AWS credentials on your computer, from the app's sign-in or `aws login`.

`init` checks your account, then asks for the region, the GPU tier and the model, once. `up` shows what AWS will bill and asks before it creates anything, then opens opencode.

## Everyday commands

| Command | What it does |
|---|---|
| `vramless app` | Opens the desktop app |
| `vramless up` | Creates what is missing, wakes the GPU and opens opencode |
| `vramless status` | Shows what is running, what today cost and what to fix |
| `vramless down` | Turns the GPU off now |
| `vramless cost` | Shows what each session, day or model cost |
| `vramless models` | Lists the models, with a coding score and today's prices |
| `vramless scores` | Compares regions: your chance of getting each GPU, its price and your quota |

`vramless up --dry-run` shows the whole plan and changes nothing. `vramless down --remove` deletes everything but the model weights.

## Pick a GPU

| Tier | GPU | Model | Context | Answers at |
|---|---|---|---|---|
| **Budget** | NVIDIA L4, 24 GB | Qwen4 35B-A3B, 4-bit | 1M | [102.6 tokens/s](bench/results/budget-strata-iq4-gemini-2026-12-17.json) |
| | | Muse Glimmer 1.5 30B, 3-bit | 512K | [59–66 tokens/s](bench/results/budget-glimmer-g6-2xlarge-512k-2026-12-25.json) writing code |
| **Premium** | RTX PRO 4500, 32 GB | Qwen4 35B-A3B, 4-bit | 1M | [242.9 tokens/s](bench/results/budget-strata-g7-4xlarge-cuda13-2026-12-20.json) |
| | | Muse Glimmer 1.5 30B, 4-bit | 1M | [229–261 tokens/s](bench/results/premium-glimmer-g7-4xlarge-2026-12-24.json) writing code |
| | | Muse Glimmer 1.5 30B, 4-bit | 512K | [221–252 tokens/s](bench/results/premium-glimmer-g7-2xlarge-512k-2026-12-25.json) writing code |
| **Team** | RTX PRO 6000, 96 GB | Qwen4 35B-A3B, FP8 | 1M or 512K each | [232–249 tokens/s](bench/results/phase9-live-2026-12-15.json) for one person, in opencode; [97 tokens/s](bench/results/team-everyday-2026-12-24.json) each for 8 people at once |
| | | Muse Glimmer 1.5 30B, 4-bit | 1M or 512K each | [124 tokens/s](bench/results/team-everyday-muse-glimmer-1.5-team-1m-2026-12-25.json) each for 8 people at once |

`vramless init` asks which one you want, or name it: `vramless up --tier premium`.

Each speed is from its own test, so compare them loosely. The Budget and Premium ones are for a short prompt, and the Team ones for 8 people are for 100,000 tokens each: answers get slower as the context fills. The linked files say how each was measured. More models are on the way: see [all models](https://vramless.com/models/).

## Ways to run it

| Mode | What runs | Command |
|---|---|---|
| **Solo** | Your GPU, with a frontier model while it wakes | `vramless up` |
| **Hybrid** | A frontier model plans, your GPU writes the code | `vramless up --hybrid ergo` |
| **Frontier only** | No GPU: you pay per token | `vramless up --gpu off` |
| **Team** | One GPU for 5 people at 1M context, or 10 at 512K | `vramless up --tier team` |
| **Scale** | A pool of GPUs for a department | *Later* |

## How it works

```mermaid
flowchart LR
    A["Vramless app, or opencode"] --> G["Vramless gateway<br/>on your laptop"]
    G -- "GPU ready" --> P["Spot GPU<br/>in your AWS account"]
    G -- "GPU off or starting" --> F["Frontier model<br/>Amazon Bedrock"]
    S[("Model weights<br/>in your S3 bucket")] --> P
```

1. **Start** in the app, or `vramless up`, builds a small private stack in your account with Terraform, and starts a gateway on your laptop.
2. Your first request wakes a **Spot GPU**: spare AWS capacity, sold at a discount.
3. Until it is ready, the frontier model answers. After that, requests go to your GPU.
4. When you stop, the GPU turns itself off.

A GPU takes about [9 minutes](bench/results/phase9-live-2026-12-15.json) to boot, plus the time AWS takes to find one. The [architecture page](docs/architecture/README.md) has the full diagrams.

## What it costs

Vramless is free. You pay AWS for the minutes the GPU runs, and a little for storage. This is a full-time month: 7 hours a day, 22 days, in Canada, in US dollars.

| Tier | A month on Spot | The same hours at the regular price |
|---|---|---|
| Budget | about $79 | $277 |
| Premium, 512K | about $217 | $451 |
| Premium, 1M | about $269 | $543 |
| Team, for everyone together | about $415 | $815 |

These are [estimates from AWS prices](bench/results/cost-month-2026-12-23.json) in the week to December 23, 2026, not a bill. They leave out tax, start-up time and what the frontier model answers, which is billed per token. Spot prices change: `vramless up` shows an estimate for your own hours before it creates anything.

## Privacy

- **Prompts to your GPU go only to your AWS account.** One port is open, to your address alone, and there is no SSH.
- **You choose the frontier model's provider.** Bedrock runs under your AWS account and doesn't train on your prompts. OpenRouter and your own API are options, and `--fallback off` uses none.
- **Keys never go in files.** They live in AWS Systems Manager.
- **You can see and delete all of it.** Every AWS resource is tagged.

By default, frontier models process requests in the US. If your data has to stay in Canada, read [Regions](docs/regions.md#when-data-has-to-stay-in-canada). Vramless holds no certification of its own; the [privacy page](https://vramless.com/privacy/) says exactly what is and isn't covered.

## FAQ

<details>
<summary><b>Is it cheaper than a hosted API?</b></summary>
<br>
Usually not. Hosted APIs for open models win on price. Vramless is for keeping your code in your own account, or for using AWS credits you already have.
</details>

<details>
<summary><b>What happens when AWS takes the Spot GPU back?</b></summary>
<br>
AWS gives about two minutes' notice. The gateway stops sending new requests to that GPU, the frontier model answers, and a replacement starts by itself. An answer cut off midway ends with an error, and you ask again.
</details>

<details>
<summary><b>What if there is no Spot GPU available?</b></summary>
<br>
<code>vramless scores</code> shows which region and GPU you are most likely to get. The frontier model keeps answering while Vramless waits for one.
</details>

<details>
<summary><b>Can I use something other than opencode?</b></summary>
<br>
Yes. The app's agent is opencode, but the gateway is an OpenAI-compatible API on <code>127.0.0.1:4141</code>, with the key in <code>VRAMLESS_API_KEY</code>. <code>vramless up --no-code</code> starts it without opening opencode.
</details>

<details>
<summary><b>Can I use it from two computers?</b></summary>
<br>
Yes, if both are signed in to the same AWS account. See <a href="docs/multiple-computers.md">More than one computer</a>.
</details>

<details>
<summary><b>Is it ready for production?</b></summary>
<br>
It is early software, tested on a real AWS account: the <a href="docs/live-checks.md">live checks</a> say what passed and what hasn't been tried. Start with <code>vramless up --dry-run</code>.
</details>

## Documentation

| Use it | Understand it |
|---|---|
| [Install, upgrade and remove](docs/install.md) | [What Vramless is, and why](VRAMLESS.md) |
| [The desktop app](docs/desktop.md) | [Architecture](docs/architecture/README.md) |
| [Frontier models](docs/frontier-models.md) | [Decisions](docs/decisions.md) |
| [The models you already have](docs/own-models.md) | [Build plan](PLAN.md) |
| [Regions](docs/regions.md) | [Live checks](docs/live-checks.md) |
| [Work on another computer](docs/other-computers.md) | [Benchmark results](bench/results/) |
| [One GPU on several computers](docs/multiple-computers.md) | |

## Roadmap

- [x] Solo, hybrid and frontier-only modes
- [x] Windows
- [x] One stack on several computers
- [x] Team mode
- [x] US regions
- [x] Muse Glimmer 1.5 on every GPU tier
- [x] Notifications on Windows
- [x] The desktop app, in its first version
- [ ] Signed installers for macOS and Windows
- [ ] [Faster cold starts](https://github.com/momoElbn/vramless/issues/64)
- [ ] [Dashboards and traces](https://github.com/momoElbn/vramless/issues/65)
- [ ] [Coding tests for each model](https://github.com/momoElbn/vramless/issues/66)
- [ ] Later: [Scale mode](https://github.com/momoElbn/vramless/issues/62), a pool of GPUs for a department

v1.0.0 is when someone new can install the app, sign in and finish a task without help. The rest of its work is in [its milestone](https://github.com/momoElbn/vramless/milestone/1).

## Contributing

Bug reports, ideas and pull requests are welcome, and most of the code can be built and tested without AWS. Start with [CONTRIBUTING.md](CONTRIBUTING.md) or a [good first issue](https://github.com/momoElbn/vramless/issues?q=is%3Aissue+is%3Aopen+label%3A%22good+first+issue%22). Found a security problem? [Report it privately](SECURITY.md).

## License

[Apache-2.0](LICENSE)
