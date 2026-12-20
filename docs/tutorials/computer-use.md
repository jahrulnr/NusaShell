# Let a thread use this computer

Computer use lets a thread see this computer's screen and use its mouse
and keyboard. NusaShell installs Optimus — the desktop controller from
Mercury Agent — on the machine, and threads in your own rooms can ask it
to look at the screen, click, type, and open apps. Every action that
touches the mouse or keyboard asks you first, and moving your own mouse
takes the pointer back.

## What it can do

The `computer` tool set offers six tools: `look` sees the screen,
`windows` lists open windows, `open` launches an app, and `permissions`
checks what the desktop allows. The two that act are `act` — clicks,
typing, and key presses — and `act_consequential`, the same actions when
they commit something: send, buy, delete, submit, install, or change a
setting. Its approval question says so.

## Before you start

Computer use needs a desktop session — the same screen you are looking
at — and a platform Optimus ships for:

- **Linux** — full support on X11. On Wayland, looking and window listing
  work, but injected input only reaches apps running through XWayland.
- **macOS** — supported on Intel and Apple silicon. macOS asks for
  **Accessibility** and **Screen Recording** for the Optimus app, which
  Optimus creates and signs itself; the **Request permissions** button on
  the settings page raises the prompts again.
- **Windows** — supported on 64-bit Windows, except for windows running
  as administrator: Windows does not let a normal process drive them.
- Anything else shows `Not available on <platform>` — today the pinned
  builds cover Linux amd64/arm64, macOS Intel/Apple silicon, and Windows
  64-bit.

`serve` running as a service or inside a container has no screen to
drive; run it in your desktop session instead.

## Install and turn it on

Open **Settings → Computer use** and press **Install**. The download,
checksum verify, and unpack run in the background with progress on the
page; when it finishes, the tile reads `Installed — version …`. Flip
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

## Approvals and taking over

`look`, `windows`, `open`, and `permissions` run without asking. Every
`act` and `act_consequential` call asks you first — **Allow** or **Deny**,
every call, with no "always allow". The question names what is about to
happen: "Use the mouse and keyboard on this computer", or for the
consequential variant "Commit something on this computer (send, buy,
delete, submit, install, or change a setting)". Deny — or let it go
unanswered — and the tool records that nothing was done; the model reads
that and does not retry on its own.

Moving your physical mouse takes the pointer back: the machine is yours
again until the next approved action.

## What the model sees

Screenshots a tool returns are stored once with the conversation's tool
output — they go away with the room — and only the two newest tool-output
images in a request are sent to the model, for every tool, browser
screenshots included. Older ones become a note naming the saved path, so
a long session does not resend every screenshot each turn. They go to the
same model provider the room's turns already use; there is no separate
computer-use endpoint.

## Which rooms can use it

Computer use is for your own rooms with a person present — the threads
you write in the web UI. A turn from a linked WhatsApp or Telegram
contact, an automation run, or a turn with no way to reach you is refused
every computer tool, screen looks included. An ACP agent session in one
of your rooms receives the `computer` server too, and its permission
requests follow the agent's own prompts; contact and automation sessions
are never given it.

## When something does not work

- **`Could not start: …`** — the runtime tried and Optimus failed; the
  text after the colon is Optimus's own error. Usually a missing desktop
  session — see the service and container note above.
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
