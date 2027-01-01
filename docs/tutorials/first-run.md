# Install and open NusaShell

This tutorial takes you from a fresh machine to the NusaShell home screen. After this, continue with [connecting a model](connect-a-model.md) or [using an ACP agent](use-an-agent.md).

## What you need

- Linux, macOS, or Windows.
- On Linux, the shell installer uses Bash, curl, and `sha256sum` or `shasum`.
- Local commands, agent sessions, and the WebUI terminal on Linux run only when
  NusaShell can limit their CPU and memory use. Most distributions with systemd
  are ready. CentOS Stream 9 needs one change by an administrator:
  `nusashell serve install` and the WebUI terminal show the commands.
- Alpine and other systems with OpenRC are supported through a system service.
  Alpine needs Bash and curl first: `apk add bash curl`. Without root, the
  installer prints three commands for an administrator to run.
- In a container, install with `--no-service` and start the WebUI with
  `nusashell serve`. To run local commands there, run NusaShell as root in the
  container and create the container with `--security-opt writable-cgroups=true`
  (Docker 28 or newer) or `--security-opt unmask=/sys/fs/cgroup` (Podman).
  Without it, files, chat, and hosted models still work. See
  [workload limits](../adapters.md#exec-terminal-execution).
- A provider account and API key if you plan to use a hosted model, or a local model endpoint such as Ollama. You can also start with an installed ACP agent, or let NusaShell [run a model on this computer](local-models.md).

## Install a release

On Linux or macOS, or on Windows in Git Bash:

```bash
curl -fsSL https://raw.githubusercontent.com/jahrulnr/NusaShell/master/scripts/install.sh | bash
```

On Windows, open PowerShell:

```powershell
irm https://raw.githubusercontent.com/jahrulnr/NusaShell/master/scripts/install.ps1 | iex
```

The installer downloads the latest release, checks its SHA-256 checksum, and installs the NusaShell service for your user. It starts the service after installation; with OpenRC, that step needs root. On Linux it also lists packages that some features need and your machine lacks (`git`, `unzip`, `jq`, `ffmpeg`) and offers to install them; press Enter to accept. On Windows and macOS it offers `jq` when `winget` or Homebrew is there. macOS support is untested — no maintainer has run NusaShell on a Mac yet — so expect rough edges.

On a computer with a graphical session, the installer then offers **NusaShell Desktop**. On Linux this needs a 64-bit Intel or AMD computer and a system with glibc, so Alpine is not supported. If the installer names missing libraries, install them with your package manager and run it again with `--desktop`.

Open <http://127.0.0.1:10994> in a browser. The first page connects your first model or agent and lets it say hello.

## If you used NusaMation

On a fresh install, the installer looks for NusaMation data in `$NUSAMATION_DATA_DIR` or `~/.nusamation`. If it finds a database and the storage directory is still empty, it asks once whether to import the data before the service starts. The default answer is yes. To skip the question, pass `--no-migrate` to the installer:

```bash
curl -fsSL https://raw.githubusercontent.com/jahrulnr/NusaShell/master/scripts/install.sh | bash -s -- --no-migrate
```

A non-interactive install prints the exact import command instead. To run the import yourself, or to go through each check, follow [Move your NusaMation data to NusaShell](migrate-from-nusamation.md).

## Build from source

If you prefer to build the application yourself, install the Go version listed in `go.mod`, then run:

```bash
make build
./bin/nusashell
```

Open <http://127.0.0.1:10994>. With no runtime configured, NusaShell opens the setup flow.

## First-run checklist

1. Connect one of these: an agent found on this computer, a free agent NusaShell installs for you, an account (ChatGPT plan or OpenRouter), or an API key. NusaShell recognizes most keys and picks the provider for you.
2. With a provider, pick a model. Prices are per million tokens; a model the provider lists at $0 — or, with no listed price, one whose id ends in `:free` or `-free`, or one that runs on this machine, such as one from Ollama, unless it lists a price — shows **Free**, and the rest with no listed price show **No price listed**. An agent uses its own default model.
3. Wait for its hello. NusaShell sends one short message, and the reply on screen comes from the model itself. If it does not answer, the page shows the provider's error and lets you change the key or the model.
4. Keep **Also use it to name threads and draft commit messages** ticked unless you want a different model for background work. You can change it later in **Settings → Models → Utility**.
5. Choose **Start chatting**, or open a project, connect WhatsApp or Telegram, or fill in your profile first.
6. Open the thread-settings chip on the composer's control row to change the model, effort, or agent for a turn. Its **Model** tab opens first.

## If the WebUI asks for a password

When the server is reachable beyond this machine, NusaShell asks for an owner password at login. A Settings change that would require a login while no password exists is refused with a password dialog instead — set the password there (or with `nusashell password`) and the refused change is retried automatically. Changes under Settings → General → Server take effect on restart — restart the service (`nusashell serve stop` then `nusashell serve start`, or your service manager's restart).

## If the page does not open

- Check that the service is running: `nusashell serve status`.
- If another application uses port `10994`, change the port in Settings → General → Server and restart NusaShell.
- On Linux, check service output with `journalctl --user -u nusashell.service -n 60 --no-pager`; on every platform the server's own log is in `<storage>/logs/server-YYYY-MM-DD.log` (last 7 days kept).

Next: [connect an API model](connect-a-model.md), [use an ACP agent](use-an-agent.md), or [install a plugin](plugins.md) for skills, commands, and tools written for Claude Code, Codex, or Cursor.
