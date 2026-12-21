# Install and open NusaShell

This tutorial takes you from a fresh machine to the NusaShell home screen. After this, continue with [connecting a model](connect-a-model.md) or [using an ACP agent](use-an-agent.md).

## What you need

- Linux, macOS, or Windows.
- A provider account and API key if you plan to use a hosted model, or a local model endpoint such as Ollama. You can also start with an installed ACP agent instead.

## Install a release

On Linux or macOS:

```bash
curl -fsSL https://raw.githubusercontent.com/jahrulnr/NusaShell/master/scripts/install.sh | bash
```

On Windows, open PowerShell:

```powershell
irm https://raw.githubusercontent.com/jahrulnr/NusaShell/master/scripts/install.ps1 | iex
```

The installer downloads the latest release, checks its SHA-256 checksum, and installs the NusaShell service for your user. It starts the service after installation. macOS support is untested — no maintainer has run NusaShell on a Mac yet — so expect rough edges.

Open <http://127.0.0.1:10994> in a browser. The first page guides you through adding a model provider or detecting an agent CLI.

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

1. Choose **Connect a provider** or **Add an agent**.
2. Complete the provider or agent setup.
3. Start a new conversation and send a short prompt.
4. Open the thread-settings chip on the composer's control row to change the model, effort, or agent for a turn. Its **Model** tab opens first.

## If the WebUI asks for a password

When the server is reachable beyond this machine, NusaShell asks for an owner password at login. A Settings change that would require a login while no password exists is refused with a password dialog instead — set the password there (or with `nusashell password`) and the refused change is retried automatically. Changes under Settings → General → Server take effect on restart — restart the service (`nusashell serve stop` then `nusashell serve start`, or your service manager's restart).

## If the page does not open

- Check that the service is running: `nusashell serve status`.
- If another application uses port `10994`, change the port in Settings → General and restart NusaShell.
- On Linux, check service output with `journalctl --user -u nusashell.service -n 60 --no-pager`; on every platform the server's own log is in `<storage>/logs/server-YYYY-MM-DD.log` (last 7 days kept).

Next: [connect an API model](connect-a-model.md) or [use an ACP agent](use-an-agent.md).
