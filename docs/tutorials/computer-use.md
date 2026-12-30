# Let a thread use this computer

Computer use lets a thread see this computer's screen and use its mouse
and keyboard. NusaShell installs Optimus — the desktop controller from
Mercury Agent — on the machine, and threads in your own rooms can ask it
to look at the screen, click, type, and open apps. Computer tools run
without asking once computer use is installed and switched on; moving
your own mouse stops Optimus and hands control back.

## What it can do

The `computer` tool set offers six tools: `look` sees the screen,
`windows` lists open windows, `open` launches an app, and `permissions`
checks what the desktop allows. The two that act are `act` — clicks,
typing, and key presses — and `act_consequential`, the same actions when
they commit something: send, buy, delete, submit, install, or change a
setting.

Threads learn how to drive the screen from the builtin `computer-use`
skill (find it in Settings → Skills): look first, act in short batches,
check every result before claiming it worked, ask in chat before a step
that sends, buys, or deletes something you did not ask for, and never
type passwords or 2FA codes.

## Before you start

Computer use needs a desktop session — the same screen you are looking
at — and a platform Optimus ships for:

- **Linux** — requires glibc 2.39 or later. Optimus brings its own fallback
  XCB and ALSA libraries, so those do not need a separate install. On
  Wayland, injected input only reaches apps running through XWayland.
- **macOS** — requires macOS 12 or later on Intel or Apple silicon. After
  install, grant **Accessibility** and **Screen Recording** to the Optimus
  app, which Optimus creates and signs itself. **Request permissions**
  opens the system prompts again.
- **Windows** — requires the Microsoft Visual C++ Redistributable (x64).
  Windows does not let a normal process control apps running as administrator.
- Anything else shows `Not available on <platform>` — today the pinned
  builds cover Linux amd64/arm64, macOS Intel/Apple silicon, and Windows
  64-bit.

`serve` running as a service or inside a container has no screen to
drive; run it in your desktop session instead.

## Install and turn it on

Open **Settings → Computer use** and press **Install**. NusaShell checks
requirements on the machine running it. If something needs to be installed
or upgraded by an administrator, follow the dialog and select **Check again**.
NusaShell does not ask for elevation or run system installers itself. When the
check passes, it downloads and verifies Optimus and unpacks it with its bundled
libraries. The tile reads `Installed — version …` when it finishes. Flip
**Control this computer** on — that is the master switch: the `computer`
server joins the model runtime only while Optimus is installed *and* the
switch is on. The same three choices exist as config keys —
`computer.enabled`, `computer.pace`, and `computer.overlay` — for
`nusashell config set` or a hand-edited config file.

Two settings tune how it behaves:

- **Pace** — `Natural` adds human-like pacing between actions; `Fast`
  removes the pauses.
- **Pointer ring** — shows a ring around the pointer while a thread is
  driving it, so you can see when the machine is being used.

When a newer pinned Optimus release ships, the tile reads `Version …
installed — … available` with an **Update** button. **Remove** deletes
the install and turns the switch off.

## Taking over

Computer tools run without asking once computer use is installed and
switched on — installing Optimus and flipping **Control this computer**
is the consent. `look`, `windows`, `open`, `permissions`, `act`, and
`act_consequential` all run the same way; the consequential variant is
simply the tool a thread reaches for when a step commits something.

Moving your physical mouse takes the pointer back: the machine is yours
again until the next action.

## What the model sees

Screenshots a tool returns are stored once with the conversation's tool
output and go away with the room. The model sees all of them, browser
screenshots included, until the thread is compacted; the ones already sent
are read from the provider's prompt cache. When a model takes only so many
images per request, the thread is compacted at that point and goes on. They
go to the same model provider the room's turns already use; there is no
separate computer-use endpoint.

## Which rooms can use it

Computer use is for your own rooms with a person present — the threads
you write in the web UI. A turn from a linked WhatsApp or Telegram
contact, an automation run, or a turn with no way to reach you is refused
every computer tool, screen looks included. An ACP agent session in one
of your rooms receives the `computer` server too, and its permission
requests follow the agent's own prompts; contact and automation sessions
are never given it.

## When something does not work

- **`Could not start: …`** — the runtime could not start the Optimus
  server. If an earlier NusaShell version already installed Optimus on
  Windows and the connection closes during `initialize`, check the
  [Microsoft Visual C++ Redistributable (x64)](https://aka.ms/vc14/vc_redist.x64.exe)
  on that computer. After installing it, switch **Control this computer**
  off and on.
- **`Optimus did not start within 2 minutes`** — the server needs a
  desktop session. `serve` running as a service, over SSH without a
  display, or inside a container has no screen; run it where your desktop
  lives, or make sure the session variables (`DISPLAY`,
  `WAYLAND_DISPLAY`, and friends) reach the process.
- **`This computer's screen is not reachable: …`** — Optimus is running
  but has no desktop session to look at: `serve` as a service, over SSH
  without a display, or in a container. The text after the colon is the
  probe's own error; run `serve` where the desktop lives.
- **`Not available on <platform>`** — no pinned Optimus build exists for
  that platform.
- **`Install failed: …`** — the download's checksum did not match or the
  archive would not unpack; nothing partial is left behind, so **Retry**
  is safe.
- **macOS never sees the screen** — the Accessibility and Screen
  Recording grants belong to the Optimus app, not to NusaShell; run
  **Request permissions** again and approve both in System Settings.

## Licence

Optimus is by Cosmic Stack and ships under the MIT licence — the tile's
footer links the text.

## Related guides

- [Use the browser](browser.md)
- [Install a plugin](plugins.md)
- [Schedule automations](automations.md)
