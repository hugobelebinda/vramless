# The models you already have

The [desktop app](desktop.md) doesn't need a GPU in AWS. It can use the AI accounts you pay for, and a model server on your own computer. Choose either on the welcome screen, or add them later in the settings. If you have a GPU in AWS and want to stop using it, see [Work without a GPU](desktop.md#work-without-a-gpu).

## Connect an AI account

Open **Settings**, find **AI accounts** and press **Connect**.

| Account | With your plan | With an API key |
|---|---|---|
| **Claude** | Yes, through [Claude Code](https://claude.com/product/claude-code). The app installs it if you don't have it, and you sign in on Anthropic's page | Yes |
| **OpenAI** | Yes, a ChatGPT plan | Yes |
| **Google** | Not yet | Yes |
| **GitHub Copilot** | Yes, with a code that you enter at GitHub | No |
| **xAI, Mistral, DeepSeek** | No | Yes, under **Another service** |

Each account then has a heading of its own in the model menu. It shows the newest models first, and **Show all** has the rest.

- **Where your code goes.** To the company behind the account, not to your AWS account. The menu says so. These models don't stay in Canada, whatever your GPU's setting is.
- **What it costs.** A plan's own limits apply, and an API key is billed by the company. The app's daily limit only counts AWS.
- **When it is used.** When you choose it. The app only starts with an account's model if you have no other.
- **Where the sign-in is.** opencode keeps it on this computer, and Claude Code keeps Claude's. Vramless passes a pasted key on once and doesn't write it anywhere. An account you connected in opencode before is there already.

**Disconnect** makes opencode forget the account. Claude Code itself stays signed in.

Claude works here with opencode's tools and permissions. It reads `AGENTS.md` and your skills, but not `CLAUDE.md`, or Claude Code's hooks and MCP servers.

## Use your own hardware

Start your model server first: llama.cpp, Strata, LM Studio, Ollama or vLLM. Then open **Settings**, find **Your own hardware** and press **Find it**. The app looks on ports 8080, 1234, 11434 and 8000 of this computer. For another port, or another computer in your network, enter the address.

Check the **context**: it must be the one your server was started with. The app reads it from llama.cpp and vLLM. Other servers don't say, and with a larger one here long tasks fail.

Vramless doesn't start, stop or install the server, and a server that asks for a key isn't supported yet.

## Let one model lead and another work

In **Settings**, under **Agents**, choose a model for **Helpers**. The model of your task can then hand well-defined work to it, and check what comes back. For example, Claude leads, and a model on your own graphics card does the edits.

The task's model decides when to use a helper. To be sure, ask for it: "give the edits to a helper". The box at the top right of the task shows each one.
