<p align="center">
  <img src="web/favicon.svg" alt="NusaShell" width="112">
</p>

<h1 align="center">NusaShell</h1>

<p align="center"><strong>Your AI workspace, on your machine.</strong><br>
Bring models and coding agents into one place. Give every conversation its project, tools, and a home in the browser or the desktop app — or meet it in chat.</p>

<p align="center">
  <a href="https://jahrulnr.github.io/NusaShell/">Read the NusaShell Guide</a> ·
  <a href="https://github.com/jahrulnr/NusaShell">GitHub repository</a>
</p>

<p align="center">
  <a href="LICENSE"><img src="https://img.shields.io/badge/License-GPL--3.0-blue.svg" alt="License: GPL-3.0"></a>
  <a href="go.mod"><img src="https://img.shields.io/badge/Go-1.27+-00ADD8?logo=go&logoColor=white" alt="Go 1.27+"></a>
</p>

<p align="center">
  <img src="docs/assets/media/nusashell-hero.gif" alt="A real NusaShell run: the model is asked why scripts/check.sh fails, works through the repository step by step, shows the failing test output, fixes the ledger split, and re-runs the checks until they pass" width="100%">
</p>

<p align="center"><sub>One real run, recorded in the app: <code>gpt-6-luna</code> finds why <code>scripts/check.sh</code> fails in a Go repo, fixes it, and re-runs the checks. The working phase is sped up 5×. <a href="https://jahrulnr.github.io/NusaShell/">Watch the full tour</a>.</sub></p>

---

NusaShell is a local workspace for working with AI. Use an API model or an ACP-compatible agent in the same conversation space, keep work grouped by project, and follow each turn live in the web interface or NusaShell Desktop. Connect WhatsApp or Telegram when you want to talk from chat, or let an automation start a conversation on a schedule.

## One workspace, your choice of runtime

- **Models and agents side by side.** Connect an API provider such as OpenAI, Anthropic, Gemini, OpenRouter, or Ollama, use a coding agent that speaks the [Agent Client Protocol](https://agentclientprotocol.com/), or let NusaShell [run models on your own computer](docs/tutorials/local-models.md) with llama.cpp. Choose the runtime for each conversation.
- **An answer when a model is out.** Put models in a [combo](docs/tutorials/combos.md): when one is out of quota, rate-limited, or down, the next one goes on with the same turn.
- **A clear view of the work.** Follow responses as they stream, inspect reasoning and tool activity, and handle agent approval requests in the web interface.
- **Projects with real context.** Group conversations around your work and bind each project to the folders the model or agent should use.
- **It remembers, and it learns.** Models and agents share one memory of how you work and what your projects decided. When an agent works out a method worth keeping, it saves it as a skill that every later thread can use.
- **A team, not one chat.** Give each project a ticket board, assign tickets to agents, and let threads delegate work to each other while you review the results.
- **A studio for media.** Generate images, video, speech, and music with the models you connect.
- **Meet the conversation in chat.** Link WhatsApp or Telegram and continue the same work across the web and chat, with control over where replies go.
- **Let routine work run.** Schedule one-time or recurring prompts and revisit each run in its conversation.
- **Local by design.** NusaShell runs as a single binary on your computer, with an embedded web interface and local conversation storage. Connect the model endpoints and agent tools that fit your setup.

## See it work

Every clip is a real session in the WebUI, not a mock-up.

<table>
  <tr>
    <td width="50%"><img src="docs/assets/media/nusashell-runtimes.gif" alt="The runtime picker searching models across providers, then the ACP agents detected on the machine"><br><b>Models and agents.</b> Search every provider's models in one picker, or run a coding agent over ACP.</td>
    <td width="50%"><img src="docs/assets/media/nusashell-projects.gif" alt="Editing a project's folders, browsing its files, and running the checks in its terminal"><br><b>Projects.</b> A project binds real folders; its files and a terminal open beside the thread.</td>
  </tr>
  <tr>
    <td width="50%"><img src="docs/assets/media/nusashell-browser.gif" alt="A thread opening go.dev in its own browser tab and comparing the latest Go release with the repository's go.mod"><br><b>Browser.</b> The thread drives its own Chrome tab while you watch, and you can take over.</td>
    <td width="50%"><img src="docs/assets/media/nusashell-automations.gif" alt="Running a scheduled morning brief now, opening its history, and reading the run in its thread"><br><b>Automations.</b> Run prompts on a schedule; every run lands in its thread.</td>
  </tr>
  <tr>
    <td width="50%"><img src="docs/assets/media/nusashell-phone.gif" alt="The WebUI on a phone: opening the morning brief thread and replying to it"><br><b>From your phone.</b> Follow the same thread on the go, or link WhatsApp or Telegram.</td>
    <td width="50%" align="center"><a href="https://jahrulnr.github.io/NusaShell/"><img src="docs/assets/media/nusashell-tour-poster.jpg" alt="NusaShell tour video"></a><br><b>The full tour.</b> All of it in about a minute, in the <a href="https://jahrulnr.github.io/NusaShell/">NusaShell Guide</a>.</td>
  </tr>
</table>

## Get started

### Install a release

**Linux / macOS / Git Bash on Windows**

```bash
curl -fsSL https://raw.githubusercontent.com/jahrulnr/NusaShell/master/scripts/install.sh | bash
```

**Known limitation:** macOS support is untested. NusaShell builds and installs for macOS, including its background service (a launchd LaunchAgent), but no maintainer has run it on a Mac yet. Expect rough edges, and please report what you find.

**Windows** (PowerShell)

```powershell
irm https://raw.githubusercontent.com/jahrulnr/NusaShell/master/scripts/install.ps1 | iex
```

The installer downloads the latest release and verifies its SHA-256 checksum. It also puts `nusashell` on your `PATH`, so open a new terminal, start NusaShell with `nusashell`, and open the local address it prints (default: <http://127.0.0.1:10994>).

**NusaShell Desktop (optional).** On Linux (amd64), Windows (x64), or macOS with a graphical session, the installer then offers the desktop app: press Enter to install it, or `n` to keep Core only. Scripts can choose with `--desktop` / `--no-desktop` (`-Desktop` / `-NoDesktop` on Windows). On Linux it comes from the NusaShell APT repository where `apt` exists, and as an unpacked AppImage elsewhere. For updates, removal, and other details, see the [CLI guide](docs/cli-guide.md#install).

Coming from NusaMation? On a fresh install, `nusashell serve install` finds its data directory and offers to migrate it. If you skipped the offer, run `nusashell migrate nusamation --from ~/.nusamation --into <storage.dir>` — step by step in [the migration tutorial](docs/tutorials/migrate-from-nusamation.md), with every flag and exit code in the [CLI guide](docs/cli-guide.md#migrating-from-nusamation).

### Build from source

Requires the Go version declared in [`go.mod`](go.mod).

```bash
make build
./bin/nusashell onboard
./bin/nusashell
```

Open <http://127.0.0.1:10994> and connect a provider or agent to begin.

## Explore

- [NusaShell Guide](https://jahrulnr.github.io/NusaShell/) — tutorials for setting up models, agents, projects, chat channels, browser tools, and automations
- [Architecture](docs/architecture.md) — how conversations, models, agents, and tools work together
- [CLI guide](docs/cli-guide.md) — setup, providers, agents, and running NusaShell as a service
- [Adapters](docs/adapters.md) — provider connections and tools
- [WebUI API contract](docs/api/contract.md) — HTTP and WebSocket interface
- [All documentation](docs/README.md)

## License

NusaShell is licensed under the [GNU General Public License v3.0](LICENSE).
