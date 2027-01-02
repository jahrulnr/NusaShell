---
name: nusashell
description: Use when configuring or operating NusaShell itself — API providers, ACP agents, projects and workspaces, WhatsApp/Telegram channels, scheduled automations, the `nusashell` CLI, config, or data directory. Also covers how it routes turns and stores history.
metadata:
  short-description: Configure and operate NusaShell
---

# NusaShell

NusaShell is a local, single-binary AI workspace. `nusashell` (or `nusashell serve`) starts a loopback WebUI, usually at `http://127.0.0.1:10994`, where threads run on either an API provider or an ACP agent. The same thread can be followed on the web, relayed to a linked WhatsApp/Telegram chat, or started by a scheduled automation. Projects group threads and bind the folders their tools work in. Conversation history is stored locally under the data directory.

Use the web UI for owner-facing changes when the owner is present; use the CLI for scripted or diagnostic work. The CLI and web UI are the same binary and share one config file and data directory.

## Inspect before changing

Run the read-only commands first and report what you found:

```sh
nusashell version
nusashell serve status
nusashell config path
nusashell provider list
nusashell agent list
nusashell combo list
nusashell fusion list
nusashell channel list
nusashell automation list
nusashell browser status
```

`channel`, `automation`, `model`, `conversations`, `describe`, `embedding`, `rerank`, and `create` talk to the running server over its loopback API; they need the server up. `provider`, `agent`, `persona`, `combo`, `fusion`, `ssh`, `config`, `browser`, `backup`, and `serve` read or write local state directly; persona/combo/fusion writes still work without a server, but setting custom agent options asks the server for a validation catalog unless `--no-options-check` is passed. `--addr HOST:PORT` selects the server, else `$NUSASHELL_ADDR`, else the configured port. Where a command accepts `--json`, prefer it when you need to parse the result.

Never print API keys, bot tokens, or other secret values. Provider and agent records store references (`env:NAME` or a vault reference), not the key itself.

## Providers and models

```sh
nusashell provider list
nusashell provider show <id>
nusashell provider add <id> --style completion --endpoint <url> --models a,b --key-stdin
nusashell provider set <id> --key-env OPENROUTER_API_KEY
nusashell provider model set <provider-id> <model-id> --usable-window 256000  # or --clear-usable-window
nusashell provider model set <provider-id> <model-id> --type embedding  # when the catalog names no type; never edit the provider's file by hand
nusashell provider delete <id>
```

Wire styles: `completion` (OpenAI-shaped `/chat/completions`; also OpenRouter, DeepSeek, Groq, xAI, Mistral, Ollama, and compatible endpoints), `responses` (OpenAI `/responses`), `messages` (Anthropic `/messages`), `generatecontent` (Gemini). Key flags: `--key-stdin` or `--key-env NAME` (preferred), `--key` only when the owner accepts shell-history exposure, `--clear-key` on `set`. A provider whose `env:` variable is unset shows as `broken` and cannot be selected.

When the endpoint is the owner's own OmniRoute or 9router, declare it with `--aggregator omniroute` or `--aggregator 9router` (`--aggregator none` clears it). NusaShell recognizes these by the declaration, never by the provider id; it changes how image, video, and web search go through them.

A thread binds a provider/model; `nusashell model <thread> <provider>/<model>` rebinds it. The split is at the first `/`.

The provider's `/models` catalog is the source of truth for what it serves: saving a provider and the hourly refresh merge it into the record (the WebUI's "Refresh from provider" runs the same merge on demand). Imported entries are `api`-provenance; entries added by hand are `owner`. A successful, non-empty catalog fetch prunes stale `api` entries and reports them; `owner` entries always stay, and a failed or empty catalog changes nothing.

On a fresh install, Settings → Models → Utility offers an OpenRouter connection preset. One key reaches many models, and the free tier is rate-limited. In the provider model list or a Settings → Models role picker, use **Free models only** to find the free entries: a model is free when the provider lists it at $0, or, when the provider lists no price, when its id ends in `:free` or `-free`; a model that runs on this machine, such as one from Ollama, is free too unless it lists a price; a model with neither shows "No price listed". Connecting the provider does not assign a model to a role. On the Providers page, OpenRouter can also be connected with **Sign in with OpenRouter**, which saves the key without copy-paste. The first-run wizard's OpenRouter step offers the same button: it saves the provider first, then resumes the wizard with the result, and a cancelled, expired, or failed sign-in leaves the provider in Settings → Providers to sign in again or delete. A ChatGPT plan provider signs in with **Sign in** on its card and needs the `codex` command on PATH. A signed-in ChatGPT plan also has web search of its own. With `websearch.backend` `auto`, or `provider` plus `websearch.model`, `web_search` runs through it and needs no search-API key. Any failure falls back to the built-in metasearch, and `backendFallback` says why. When web search is on, threads are also offered `web_search_media` for licensed media (links and metadata, never the file itself — a result has `mediaUrl` when its source gives a direct file link and `thumbnailUrl` when it has a preview; it returns 5 results per kind by default, at most 20, and `page` asks for the next ones; respect `licenseKind` and `attribution`). It always uses the built-in metasearch: Openverse, Wikimedia Commons, and Internet Archive need no key; Pixabay, Pexels, and YouTube use their `websearch.<id>.key_ref` or `PIXABAY_API_KEY`, `PEXELS_API_KEY`, and `YOUTUBE_API_KEY` — YouTube with no key of its own borrows the Google Cloud key while `websearch.google.enabled` is on, and a dedicated `websearch.youtube.key_ref` wins. An enabled Serper source with a key adds the opt-in `serpernews`/`serperscholar` web sources, the `serper` media source (no licence data — check before reuse), and the `web_search_products`/`web_search_places` tools; each opt-in runs only when a call names it, and the two tools spend Serper credits per call.

In Settings → Web search, a Google Cloud key adds the opt-in `developerknowledge`, `googlebooks`, and `factcheck` sources. Enable the APIs in the key's project first. Named text sources apply only to the built-in metasearch; choose that backend to use them. Tavily's default `auto` uses `TAVILY_API_KEY` when present; explicit `off` still wins.

## Local models

Settings → llama.cpp installs llama.cpp and GGUF models from Hugging Face and runs them with one server; the setup wizard offers the same. There is no CLI verb for it: installing is the owner's click, or `POST /api/llama/models` on request. The installed models are the provider `nusashell-llama` ("This computer (llama.cpp)"), which appears once the server is healthy and cannot be edited or deleted by hand. `nusashell config set llama.enabled false` stops the server and keeps the models; `llama.idle_minutes` and `llama.max_loaded` bound the memory. When a call says local models are off or the server is down, read the Runtime tab or `GET /api/llama/log` before changing anything. A llama-server the owner runs, usually on port 8080, is an ordinary provider and not this one.

## Direct media and utility calls

`describe`, `embedding`, `rerank`, and `create` each run one model call through the running server, for the owner at a terminal or for a script. Inside a thread, use the media tools (`media_models`, `generate_image`, and the rest), not these commands.

```sh
nusashell describe --image ./photo.png --prompt "What is shown?"
nusashell describe --audio ./voice.m4a                       # prints the transcript; --prompt does not apply
nusashell embedding "first text" "second text"               # JSON: {"model","vectors"}
nusashell rerank --query "..." --document "..." --document "..."
nusashell create --image --prompt "..." --output-dir ./out   # prints the saved path
```

Each command uses its Settings → Models role. Image and video `describe` use `models.vision`; audio uses `models.transcription`. `--model <provider>/<model>` names a model for that one call and never changes the role. An unset role or a model of the wrong type fails with a non-zero exit, never an empty result. `describe` sends a file only when `media.reading_consent` is on, and `--video` needs a model that declares video input. `rerank` ignores the `memory.rerank` switch. `create` takes exactly one of `--image`, `--video`, `--tts`, `--music`. Its references are `--reference` (image; music takes at most one), and `--first-frame`, `--last-frame`, `--audio-reference` (video); TTS takes none. It writes a new file, never overwrites, and prints only the path. Results go to stdout and diagnostics to stderr. A usage error exits 2 before any request.

## ACP agents

```sh
nusashell agent list
nusashell agent detect --add
nusashell agent add <id> --command <cli> --arg ... --policy auto_safe
nusashell agent set <id> --auto-start --default mode=plan
nusashell agent remove <id>
nusashell agent probe <id>
nusashell agent status <id>
nusashell agent restart <id>
nusashell agent authenticate <id> --method <method-id>
nusashell agent logout <id>
```

The agent CLI must be installed and signed in for the same user that runs NusaShell. The web UI installs Antigravity CLI, OpenCode, and Kiro CLI with one click and then offers their sign-in: Settings → Providers → ACP agents → **Install an agent**, or the first-run page. There is no CLI verb for it. Approval policies are `ask`, `auto_safe`, and `auto_all`. `--env NAME=VALUE` vaults a value, `env:VAR` reads the server's environment, and `--auto-start` keeps the process resident. Changes apply on the agent's next turn.

The runtime verbs `probe`, `status`, `models`, `options`, `catalog`, `restart`, `authenticate`, and `logout` call the running server. `probe <id>` proves a stored agent with its stored environment, and `probe --command <cli> --arg ...` proves a candidate before `agent add`. A probe exits 0 only when the agent is usable. `restart` stops the process, and the next turn starts it again. `authenticate` without `--method` lists the agent's sign-in methods. A method that runs in a terminal is refused there: sign in with it from Settings → Agents. While `authenticate` waits, the command polls the agent's status and, the first time the agent reports a sign-in page — a URL elicitation such as Codex's device code — prints `open: <url>` and the agent's message once, then keeps waiting.

Importing what an agent did outside NusaShell (in a terminal or an editor) is in the web UI only: Settings → Providers → ACP agents → **Import sessions**. Each session becomes a thread, as a copy; the original is never changed.

An agent thread that was cut because NusaShell died catches up by itself when the owner opens it or sends the next message: what the agent did meanwhile appears below a **Caught up** line.

Agent updates are in the web UI only: Settings → Providers → ACP agents, open the agent, **Updates**. NusaShell can install them on Linux or macOS for the Claude and Codex ACP adapters installed with `npm install -g`, and for Cursor, Devin, OpenCode, and Antigravity, which run their own updater. It waits until the agent is idle first. Every other agent is updated with its own command.

## Model combos

```sh
nusashell combo list
nusashell combo show <id|name>
nusashell combo create --name <n> --member <provider>/<model> [--effort <e>] --member agent:<id>[/<model>] [--option key=value]
nusashell combo edit <id|name> [flags]
nusashell combo delete <id|name> --yes
```

A combo is a list of models that stand in for each other: when one is out of quota, rate-limited, down, or deleted, the next one goes on with the same turn. Every turn starts again from the model the mode picks: `--mode ordered` (the default) the first, `round_robin` the next one each turn, `random` any; the last two lose the prompt cache. `--effort` and `--option` belong to the `--member` before them, and on `edit` any `--member` replaces the whole list. To run something on a combo, name the provider `combo` and the combo's id: `nusashell model <thread> combo/<id>`, or `nusashell config set models.chat.provider combo` and then `models.chat.model <id>` (also `threads` and `utility`, and takes effect on the next start). Agents run on this computer only, so an SSH or container thread passes them over. A combo holds no other combo and no fusion. Use models from different providers, because one account's limit stops all of its models.

When the thread says a turn went on with you from a combo, continue from the work already above and do not repeat a finished step.

## Fusions

Use `sidekick` with `wait: false` to hand off and end the lead turn; the room receives a completion when the sidekick finishes or needs attention. Wait only if the result is needed in the same turn. Configure a fusion's sidekick wait in Settings → Fusions. Targets under 5 minutes keep the full minute count; the 5-minute default target gives a 270-second window after the 30-second margin. A progress-capable client can bypass periodic releases when the default checkbox is enabled; turn it off to enforce the window. Without progress the window applies. The external client can end a call sooner and cache retention is not guaranteed. CLI edits preserve these settings; the CLI has no wait-setting flags.

A report or request returned by `sidekick` or `sidekick_wait` counts as read, and so does a question you answer with `sidekick_answer`. An exit that `exec_session` or `write_stdin` already returned counts as read too. If a turn fails with a public 4xx/5xx error, unread completions are held for you: other turns and automatic wakes leave them pending, and your own message, edit, resume, or mid-turn steer carries them and releases the hold.

```sh
nusashell fusion list
nusashell fusion show <id|name>
nusashell fusion create --name <n> --lead-agent <id> --lead-model <m> --sidekick-provider <id> --sidekick-model <m>
nusashell fusion edit <id|name> [flags]
nusashell fusion delete <id|name> --yes
```

A fusion pairs a lead and one sidekick in a thread. Each side takes the same flag family under its `--lead-` or `--sidekick-` prefix: an agent (`--agent`, `--model` its reported model, repeatable `--option key=value` session picks — empty `--option=` clears the side's list) or a provider model (`--provider` + `--model`, `--effort`) — never both, never neither. An optional third side, the critic, takes the same flags under `--critic-`; `--no-critic` on `edit` removes it. It is a reviewer: the lead calls the `critic` tool with `checkpoint` `plan` or `result` and `message`, `critic_wait` to wait for that review again, and `critic_answer` to answer its questions; a review that fails never stops the work. It has its own thread, like the sidekick. `--critic-room new` (the default) empties that thread before each review, `--critic-room reuse` keeps the earlier reviews in its context. Reviewing only is its instruction, not a restriction NusaShell enforces. Use a strong model from a different family than the sidekick. The lead is told whether each side reads images (and, for a provider side, its context window), from the provider or the agent and otherwise from models.dev, which the server downloads once a day; a side found in neither is reported as unknown. These commands manage the definitions only: they never create, link, or delete rooms, and pairing is one level deep — a sidekick or critic thread cannot lead a fusion. `create` and `delete` touch only the stored definition; a room on a deleted fusion runs on its lead alone from the next turn; its sidekick and critic threads leave the thread list then and stay available for that lead to read or export for 24 hours before cleanup — that context belonged to the fusion. ACP owner rooms can read their own NusaShell room store (`active.jsonl` and `tool-output/`) without it becoming part of Workspace; an ACP lead also gets its prepared sidekick's and critic's room stores from the first handoff, while contact-scoped/AlwaysAsk sessions do not.

When setting persona/fusion agent session options, use the shared check rather than guessing ids: the CLI asks the running server what the agent declares and prints one stderr line per binding. The checked picks are the repeatable `--option` flags. A bracket model id is either a split (a key the agent declares as an option is sent as that option) or a group member (an undeclared key; the advertised id is sent verbatim). Read `members` on the catalog row, not the id string. Warnings still write; an undeclared agent id is free/deferred intent, while an enum/boolean value the declaration rejects names the id, value, and offered values. Pass `--require-options` only when a non-live check or an invalid declared value must refuse the write (undeclared agent ids still pass); pass `--no-options-check` in CI or when the server is intentionally down. On `edit`, only a side whose `--option`, `--agent`, or `--model` flag is given is checked — unchanged stored options are not revalidated.

## Thread browser

`nusashell browser status` names the Chrome/Chromium it resolves or lists install options — on Linux a browser counts only when it starts, a found-but-broken one is named with the reason, a method needing an administrator prints its commands, and on the RHEL family chromium is an EPEL package whose repository is the owner's choice; `nusashell browser install download` fetches Chrome for Testing without root (glibc loader needed, so not on musl/Alpine) and installs the libraries its archive lacks via dnf/zypper capabilities or, on Debian, by handing the archive's deb.deps to `apt-get satisfy`; on Ubuntu the apt method is not offered (a snap stub there), so the download is the way. `nusashell browser login [profile]` opens a profile in a visible window, with no automation attached, so the owner can sign in by hand (sites like Google refuse automated sign-ins); it blocks the server until the window closes, and the agent never handles the password. Threads drive a local tab the owner can watch, with profile folders under `<storage>/browser` (configurable with `browser.dir`) that keep logins across restarts. Exception: in a Core the Desktop app spawned, threads admitted through the shell drive the app's own native windows instead — open, navigate, snapshot, screenshot, tab, history, reload, stop, device-preset, input (click, hover, type, keys, scroll, select, fill — secret `[[env:NAME]]` references included — wait), evaluate, console messages, annotations, network log, lock tools work the same, saved logins and the vault work too — a submitted login is offered through the status read's `loginOffer` (answer it with `POST /api/conversations/{id}/browser/login-offer`), `POST …/browser/logins/{loginId}/autofill` fills a picked login, `browser_vault_fill` fills without exposing the password (it also answers an open HTTP sign-in prompt), an untrusted certificate or a waiting sign-in is answered through `POST …/browser/certificate` and `POST …/browser/auth` — but there is no live pane, paste files, or profile import (those report not implemented), and the live view is unavailable; browser profiles are shared across threads and persist in the Desktop data directory — the list, per-thread switch, restart, and delete work, a login belongs to its tab's profile, settings apply when a tab of the profile opens, and tabs themselves are in-memory.

The owner's Browser address bar suggests visited pages by title or URL. Plain text submitted without picking a suggestion searches Google; to open a single-label Docker hostname directly, include `http://` or `https://`, as in `http://my-container:8080`. Agent browser tools still take addresses, not search text.

A turn from a channel contact below the owner policy gets the browser tools only when its policy grants both `browser` and `network_egress`. It then drives a separate browser that belongs to the chat (a group shares one): cookies and logins persist per chat, only public addresses open, downloads are off, and `browser_profile`, `browser_vault_fill`, `browser_get_annotation`, and `browser_lock` are refused. The owner's profiles and saved logins are never in it, and the owner's Browser pane does not show it.

`browser_reload` reloads the tab and returns the page once it has loaded. When a fix does not show because the site's assets are cached, pass `hard: true`: it bypasses the browser cache and keeps cookies and storage. A CDN's own cache still needs a purge.

When your turn starts a local web page — a dev server on loopback — NusaShell opens it in the thread's browser tab by itself; do not open the same address again with a browser tool. Continue in that tab like any other. A server that must outlive its command belongs in `exec_session`, not a foreground `exec`: an `exec` server ends with its call and the tab then reports the server stopped. A session has no time limit; end it with `stop_session` when it is no longer needed. The owner can turn the whole behavior off in Settings → Browser.

When a browser tool returns an image, use its `Saved image:` path to attach or share the file. The tool keeps it under the calling thread's `tool-output/` directory in both ACP and provider rooms; it does not write into the workspace. ACP tool results also show the image inline when it is at most 1 MiB.

`browser_open_file` shows a local file in the thread's tab: images, video, audio, PDF, Markdown, diagrams, CSV and TSV as a sortable table, text, and HTML as a running page. The tab refreshes when the file changes, so open it early and keep it open. The owner opens the same view with **Open in browser** in the Files pane or the file preview, and can edit text, Markdown, diagrams, and CSV there; a save is refused when the file changed since it was read. An HTML page can also read the other files in its folder, except dot files. Word, Excel, and PowerPoint files have no viewer yet. Contacts' turns and sandboxed automations do not get the tool.

## Desktop pet

Settings → Desktop pet exists only in NusaShell Desktop, on Windows, macOS, and Linux X11 (not Wayland): the owner shows or hides the pet, picks one, and imports custom pets from ChatGPT desktop. To make a new pet, read the builtin `hatch-pet` skill; its result appears in the same list. Clicking the pet opens a chat popup. It is the Desktop app's own setting — Core has no config key, CLI, or API for it. Guide: `docs/tutorials/desktop-pet.md`.

## Computer use

Settings → Computer use installs Optimus (Mercury Agent's open-source desktop controller, MIT) and its "Control this computer" switch adds the built-in MCP server `computer`: `look`, `act`, `act_consequential`, `open`, `windows`, and `permissions`. It runs only in the owner's own rooms with someone present; contact, automation, and unattended turns are refused. The tools run without asking — installing and switching it on is the owner's consent — and moving the mouse stops Optimus and hands control back. Only the two newest tool screenshots stay in the model's view. Before the first `computer` call, read the builtin `computer-use` skill: the look → act → verify loop, the action format, when to ask in chat first, and what each failure means.

## Projects and workspaces

A project groups threads and supplies their workspace: the first folder is the working directory, additional folders are reachable by absolute path. A thread outside a project can bind its own workspace from the **Workspace** tab of the composer's thread-settings chip. The workspace binds file tools, terminal execution, and the `workspace` context record. The folder picker offers **Browse** and **Recent** tabs (up to ten recent folders, also used by the studio's output-folder picker) and accepts a typed path on Enter. In the project editor, the Add-folder browser can also import a `.code-workspace` file's local folders — relative/absolute `folders[].path` entries and local `folders[].uri` file URIs — plus optional `nusashell` draft fields, while **Save workspace** writes the current draft as a VS Code/Cursor workspace file without saving the project record. Use the sidebar's project controls or the thread's project menu; project membership is metadata, not a copy of the files. When the owner asks a thread to create one, `conversation_create_project` binds existing folders (the first primary) without creating directories or moving the calling thread; shell-only agents can use `nusashell conversations create-project <folder...>`. When the owner asks to edit a project, the resident thread can call `conversation_edit_project` with the project id and only the name and/or folders to change. The first supplied folder is primary, and the tool does not change files on disk. The owner-only memory gates (**Enable global memory** and **Enable project memory**) and **Local models only** are edited in the WebUI project dialog, not through agent tools or the CLI; agent-created projects keep the defaults (memory enabled, local models off). Local models only keeps every model call carrying the project's content on this computer and refuses cloud models and agents there. The resident thread can also delete a project with `conversation_delete_project` when the owner asks: only the record goes, the folders on disk and the project's threads stay (the threads are released), and the WebUI's Undo only covers a delete made in the WebUI.

## Machines over SSH

```sh
nusashell ssh add --name "Build box" --host build.example.com --user deploy --folder /srv/app
nusashell ssh check "Build box"
nusashell ssh trust "Build box" --fingerprint SHA256:...
nusashell ssh list --json
```

A provider-model thread outside a project can work on a saved machine: file tools and `exec` run there, everything else stays here. The owner picks the machine in the composer's workspace menu. A machine signs in one way: this computer's keys (default; `ssh-agent`, `~/.ssh`, `--key PATH`), a key kept in the vault (`--store-key PATH`, `--passphrase-stdin`), or a password (`--password-stdin`). Never ask the owner to paste a key or password into the chat: they add it in Settings → SSH machines or run the command themselves. `~/.ssh/config` aliases are not read. Host, port, and user are fixed once added. A Windows machine with the built-in OpenSSH Server works too: write `--folder 'C:\Users\name'`; commands there run in `cmd.exe`. Accept a host key only after the owner confirmed the fingerprint, and never work around a `changed_host` state: it can mean another machine answers under that name. Agents, fusions with an agent on either side, project threads, studio rooms, and sandboxed automations run on this computer only. In a thread on another machine, attachments and generated media stay on the owner's computer: read them with the file tools; `exec` does not see them. Project and reference memories saved there belong to that machine and other machines' threads do not see them; save with `machine: "shared"` when a fact holds everywhere. Removing a machine forgets its memories, restorable for 30 days.

## Docker machines

A provider-model thread can work in a Docker container: file tools, `exec`, the terminal, and Git run in it, and it reaches nothing of this computer, not even a project's folders. The owner picks it in the composer's thread settings (**Workspace** → **Runs on**) and manages templates, containers, ports, and registries in **Settings → Docker machines**; there is no CLI for it. Threads of one project may run here and in containers side by side; they share the board and instructions and can message each other, and only threads in the same container share files. NusaShell uses the Docker that is installed and can install it from that page, rootless where the system allows it. Never suggest adding the owner to the `docker` group without saying that it is as good as root. Agents, fusions with an agent on either side, studio rooms, and sandboxed automations do not run in containers. Memories saved from a container are shared.

## Chat channels

```sh
nusashell channel list
nusashell channel whatsapp show
nusashell channel whatsapp set --allow-add "+62 812 3456 7890" --send-pacing 5
nusashell channel telegram set --group-add -1001234567890
printf '%s' "$TOKEN" | nusashell channel telegram set --token-stdin
nusashell channel whatsapp send --to 6281234567890 --text "Meeting at 9"
nusashell channel whatsapp search "<word>" -n 50 --chat <JID>
nusashell channel whatsapp media --chat <JID> --id <MSGID> --out <path>
nusashell channel whatsapp group <JID>
nusashell channel whatsapp picture --chat <JID> [--out PATH] [--full]
```

WhatsApp connects by pairing a device from `Settings → Channels`; Telegram needs a BotFather token. Who may write in is `nusashell contacts` (Settings → Contacts): a contact holds a person's addresses on each channel and a policy, a group record lets the assistant answer in that group, and each channel has a rule for strangers. The owner's own addresses are set in the Owner slot at the top of Settings → Contacts → People, or with `contacts add --policy owner` and `contacts set`. A contact, the owner's included, can be Off everywhere (`contacts set ID --answer off`) or on one channel (`--off-channels telegram`): their messages there get no answer, while `notify_owner` still reaches the owner. Contacts are part of the security boundary: do not add one, raise a policy, add a group, or loosen a rule unless the owner asked. A chat message becomes a turn in the linked thread; the thread's final reply returns to the chat, while the web keeps the full stream. Each channel can also send what you say while you work (Settings → Channels → What goes back to the chat): then the text you write before a tool call reaches the chat as its own message, so keep it to one short line about what you are doing. File links count only in the final reply. When a chat message needs no answer (a bare acknowledgement, an emoji, a closing thanks, another bot repeating itself), reply with exactly `NO_REPLY`: nothing is sent, and the web shows "No reply sent". Never use it for a question, a request, or unfinished or failed work. Keep replies to channels light: short paragraphs and simple bullets, not wide tables or deeply nested lists. In a WhatsApp group, a reply or manual text send that writes `@<digits>` — a participant's phone number or LID as the group's messages or `GET /api/contacts/directory` show it — becomes a real mention that notifies them; digits that name nobody in the group stay plain text. A standalone lowercase `@all` in a group text or reply becomes the native group-wide mention; other spellings stay plain text. `send` can deliver text, media, reactions, locations, contacts, events, and polls outside a turn. The owner is the contact with policy `owner`, holding the addresses the owner writes from; the paired WhatsApp account's own messages are never answered, so self-chat is not owner recognition.

Use an `id` from `search` (its one required positional query returns ids even without `--raw`) and the JID shown there as-is (`user@server`, exactly one `@`); `media` requires both `--chat` and `--id`. Without `--out`, the CLI writes into the current working directory using the `Content-Disposition` filename, refuses to overwrite an existing file, and prints one JSON line with the absolute `path`, `mediaType`, `size`, and `sha256`; `--out` selects the path directly and the CLI verifies `X-Content-Sha256`, deleting a mismatched file. Downloads require the message to remain archived with complete `raw`, use the running server's WhatsApp connection, and return only the first payload (image, document, video, video note, audio, or sticker) as bytes; the server keeps no copy, the limit is 25 MB, the download timeout is 90 seconds, and the CLI timeout is 3 minutes. The endpoint returns `400` for invalid chat parameters, `404` when a message is absent or has no media (or the channel has no media support), `410` for expired WhatsApp media, `413` over 25 MB, `503` when the channel or archive is unavailable, and `502` for other upstream failures; Telegram has no `media` command, and if the database schema is newer than the CLI, it fails with `database schema version N is newer than this binary knows (M)`—use a binary built for that data directory. An agent reads archived media with the `chat_media` tool (channel, chat, id), not this command.

`group <JID>` prints one group's live detail as JSON (name, topic, participant count, owner). `picture --chat <JID>` downloads a user, LID, or group profile photo on demand — no archived message needed — as a preview unless `--full` asks for the full image; it follows the same file rules as `media` (CWD filename, no overwrite, verified SHA-256, one JSON result line), is capped at 5 MB, and returns `400`/`404`/`403`/`413`/`503`/`502` for invalid JID, no picture, privacy-hidden, oversized, disconnected, and other upstream failures; Telegram has neither command.

## Automations

```sh
nusashell automation list
nusashell automation add --name "Morning brief" --prompt "Use the morning-brief skill." \
  --cron "0 8 * * *" --tz Asia/Jakarta --thread same \
  --provider openrouter --model openrouter/auto --notify-channel telegram --notify-target 42
nusashell automation set <id> --enabled=false
nusashell automation run <id>
nusashell automation history <id>
```

Exactly one of `--cron` (five-field) or `--at` (RFC 3339 or `YYYY-MM-DDTHH:MM` in `--tz`) is required, plus a runtime (`--agent`, `--provider` and `--model`, or `--fusion` — exclusive forms; a fusion's lead runs each turn and a deleted fusion fails the run naming it). `--thread new` opens a fresh thread per run; `same` reuses one. The server must be running when a schedule is due; an overdue run fires once after startup. Automation turns have no person present: do not ask questions in them; decide, state assumptions, and finish or report the blocker. The builtin `morning-brief` and `weekly-review` skills are written for scheduled runs; use `--thread same` for both so a run can see the previous one. For a poll that usually finds nothing, add `--check-url` or `--check-tcp` with `--check-when change|match|fail` to a `--cron` automation: the check uses no model, and a firing with nothing to do starts no run. `--sandboxed` (with `--project`, and never with `--agent` or `--fusion`) confines every run to the project's folders — file tools and `exec` reach only those folders, the network stays open, and browser, computer use, plugins, memory, and skills are unavailable; `set --no-sandboxed` turns it off, and flipping it starts a new kept thread.

Both thread modes use the project's folders when the automation has a project. Otherwise, new rooms work under `automation.workspace/<automation-id>` (default `~/nusashell/automation/<automation-id>`), and appear under **Automations** below **Channels**. A kept room with a workspace already set keeps it. The run fails if its workspace cannot be prepared.

## NusaBoss watchers

A watcher is a check NusaShell runs on a schedule without a model. V1 accepts only direct TCP and URL probes: `--tcp HOST:PORT` connects to the port (5 s timeout), and `--url URL` GETs an HTTP(S) URL without following redirects (20 s timeout; 2xx/3xx passes). There is no command check and no shell fallback.

```sh
nusashell watcher list
nusashell watcher add --name database --tcp 127.0.0.1:5432 --every 1m --wake now \
  --note "If the database port is closed, report before retrying imports."
nusashell watcher add --name site-up --url https://example.com/health --every 5m --wake now \
  --note "If it is down, check the nginx container; restart it once, then report."
nusashell watcher add --name release --url https://api.github.com/repos/o/r/releases/latest --fire-on change --every 1h
nusashell watcher set site-up --every 10m
nusashell watcher disable site-up      # enable / remove / run / get the same way
```

`add` needs `--name` and exactly one of `--tcp` or `--url`; `--command` is refused. `--fire-on fail` (default) fires while the typed check fails and clears when it passes; `match --pattern RE` while the output matches; `change` once whenever the output differs from the previous run (keep the output free of timestamps, or every run is a change). `--wake heartbeat` (default) waits for the next heartbeat; `--wake now` delivers an urgent event at once. A check that cannot determine its result is broken, never firing. Every heartbeat lists the watchers with the output and `--note` of each one firing or broken.

A pre-correction command watcher is retained as `unsupported` and disabled. Never try to run, enable, or edit it; its target is readable only so the owner can delete it and recreate the intent with `--tcp` or `--url`. Ask the owner before adding, changing, or removing a watcher they did not ask for.

## Plugins

Git-backed plugins and marketplaces use the Git executable on the NusaShell
host. If it is missing, **Settings → Plugins** and the conversation's **Git**
tab offer **Install Git** or a guide. Local plugin folders still work.

```sh
nusashell plugin marketplace list
nusashell plugin marketplace show nusashell-recommended
nusashell plugin install home-assistant@nusashell-recommended
nusashell plugin list
nusashell plugin config home-assistant@nusashell-recommended url=https://homeassistant.local:8123 token=-
```

Plugins are Claude/Codex/Cursor/Agent-Plugins packages that contribute skills, commands, and MCP servers once enabled. Their hooks need a second yes, see Hooks. `nusashell-recommended` is the catalog embedded in the binary — `marketplace list` marks it `built in`, it cannot be added or removed, and its entries are pinned. Other catalogs are added with `plugin marketplace add <dir|git-url>`, Hermes Agent's with `https://github.com/NousResearch/hermes-agent --path plugin-catalog`, OpenClaw's registry with `https://clawhub.ai`; `plugin marketplace show <name> --search TEXT` lists what installs here (`--all` adds the rest with the reason; a `limit:` line is what will not work); `plugin install <name>@<marketplace>` installs an entry, `plugin config` sets its `userConfig` values (`KEY=-` reads a sensitive value from stdin), and `plugin enable` is refused until required config is set. From ClawHub, `plugin install @publisher/name@clawhub` or `publisher/skills/name@clawhub` prints its security scan and stops when that is not clean: show the owner the scan, and add `--accept-scan` only after they said yes. A recommended plugin may pin a program it needs — `plugin install` fetches it, `plugin program <name@marketplace>` retries, `plugin config` proves new settings with the plugin's own check before storing, and `plugin show` reports the program state. A plugin server that starts with `npx` or `uvx` needs Node.js or uv: `plugin runtime node|uv` says whether it is there and what an install changes, and `--install --yes` only after the owner said yes to those steps. An enabled plugin's remote MCP servers appear in `/api/mcp-runtime` under `<plugin>_<server>` names.

The built-in Email plugin keeps named accounts in Settings → Plugins → Email. Use `nusashell plugin account add work address=you@example.com imap_server=imap.example.com` to prepare an account without a password; the owner can finish it in the WebUI. Only with the owner's permission, use `nusashell plugin account edit work --password-stdin` to enter the app password invisibly or pass it from an approved input source. Never ask the owner to paste a password into chat. `nusashell plugin account list` reports which accounts still need a password. In chat, name the account, for example “check work email”.

## Hooks

Lifecycle hooks run the owner's own commands at fixed points of a turn (ADR-0023). The file is `<storage>/hooks.json`; **Settings → Hooks** (`GET`/`PUT /api/lifecycle-hooks`) reads it, edits it, and shows each hook's last run. Events are `UserPromptSubmit`, `PreToolUse`, `PostToolUse`, and `Stop`. A hook gets the event as JSON on stdin; exit 2 blocks with stderr as the reason, and any other exit, a timeout, or broken JSON never blocks. `disableAllHooks` turns every hook off. A file that does not parse, has a bad matcher, or an empty command runs nothing and says why. A hook file in a project folder never runs. A plugin's hooks run only after the owner allowed them in Settings → Plugins or with `nusashell plugin hooks allow <name@marketplace>`, and they turn off again when any file of the plugin changes; `plugin show` lists the commands and the state. Allowing is the owner's decision: show them the commands, and never allow hooks yourself. Prefer Settings → Hooks or the API over editing the file, so invalid text is refused before it lands. `POST /api/hooks/{id}` is an automation's webhook, not this. In a room that runs an ACP agent the hooks cover messages, permission requests, NusaShell's own MCP tools (`mcp__<server>__<tool>`), and the end of the turn; a tool the agent runs without asking cannot be blocked, and its name is the agent's own, such as `Bash`. The agent's own hooks run from its own configuration, and a script set in both places runs twice.

## Config, data, and secrets

`nusashell config path` prints the config file. An installed binary defaults to `~/.config/nusashell/config.json`; a source build uses `$CONFIG_PATH` or `./data/config.json`. `nusashell config show` prints effective values, `config set <dotted.key> <value>` patches one leaf, and `config validate` checks the file. Unknown keys are refused by the server rather than silently ignored. A `server.*` write that would require the owner login while no password is stored is refused `owner_password_required` — set one first with `nusashell password`; the same refusal answers the WebUI's settings PATCH, which answers it with the password dialog.

`soul.md` (the assistant's persona) and `user.md` (who the owner is) live beside the config file and are the owner's to write — Settings → Profile or `/api/profile`. Every thread reads them; the assistant suggests changes and never edits them. Settings → Profile also lists what NusaShell learned from the owner's messages, with forget and move-to-profile actions; what holds in one project only waits in Settings → Memory → Suggested as a memory for that project instead; a persona's Use learned style toggle decides whether the style reaches it.

The data directory (`storage.dir`, default `./data`; installed default `~/.local/share/nusashell`) holds providers, agents, `conversations/`, logs, `secrets.db`, and `secrets.key`. Speech to text and text to speech each run one source: the cloud model assigned in Settings → Models → Audio, or, when none is assigned, the installed offline model the owner picked in the same picker (Whisper for speech to text, piper for speech). A failing cloud model never falls back to offline. Offline models are installed from the same Audio tab; installing one does not select it. It needs Python 3.11 to 3.13 on the host, and its voice asks the owner to accept a non-commercial licence before the install starts. `secrets.db` is useless without `secrets.key`; back them up together and never expose either. Do not edit the database or JSONL history directly when a CLI or web action exists.

Common sections: `conversation.mailbox_cap`, `conversation.max_turn_steps`, `conversation.slow_down` (pause before each model call, e.g. `5s`, for a provider answering 429; `0s` is off), `conversation.compact_budget_pct`, `conversation.compact_keep_tail`, `conversation.idle_compact` (`on` by default: a provider thread is compacted shortly before its prompt cache expires — the cache lifetime is the ttl the request carried, else the model's `promptCacheTtl` when set, else what the provider publishes, else 5 minutes — unless it waits for an `exec_session` with `wake` or a working sidekick), `conversation.cache_keep_alive` (`on` by default: while a provider thread waits for such background work, small requests keep its prompt cache warm; they show as `keepalive` calls in Telemetry), `service.header_timeout`, `service.idle_timeout`, `agents.idle_timeout`, `storage.dir`, `log.max_lines`, `log.max_files`, `websearch.*`. `conversation` and `websearch` are reread per turn; `service`, `storage`, and `log` apply on restart.

## Backup

`nusashell backup` opens storage directly under the shared lease, so it runs while the server does (a migration's exclusive lease refuses it with the usual lease error). `backup preflight [--categories a,b,c]` prints per-category sizes as JSON; `backup create [--categories a,b,c] [--out FILE] [--password-stdin]` writes `./nusashell-backup-<timestamp>.zip` — or a sealed `.nsbak` — and prints `{"file","size","sealed","skipped"}` on stdout with one-line progress on stderr. Categories are `settings chats memory uploads credentials logs`; the default is all six, the only selection that copies `nusashell.db` whole — a partial selection exports the DB-backed domains as `domains/*.json` documents instead. An archive password arrives only on stdin via `--password-stdin`, never argv. The same surface exists on the API for the WebUI: `GET /api/backup/preflight`, `POST`/`GET`/`DELETE /api/backup`, `GET /api/backup/download`.

## Restore

`nusashell restore` drives the running server's restore API — it never opens storage directly, so `serve` must be up. `restore preview --file PATH [--password-stdin]` streams the archive (plain `.zip`, or a sealed `.nsbak` unlocked by one stdin password line — never argv) to `POST /api/restore/upload` and prints the `GET /api/restore` state: intake, preview modes and collisions, last result, confirm progress. `restore confirm --mode replace|extend [--categories a,b] [--restore-owner-password] --yes` posts the confirm — `extend` needs a non-empty subset of the archive's declared categories, `replace` needs the archive's whole `nusashell.db` — prints the opening progress JSON, and exits without polling through the restart the server then performs; `--yes` is required because running turns are interrupted. `restore status` re-reads the state; `restore discard` drops the staged archive. Exit codes: `0` ok, `1` failure, `2` usage. Browser-profile files are skipped (named in `skipped`) when the effective `browser.dir` resolves outside storage — never write into an external profile directory as part of a restore.

## Conversation import

`nusashell chat-import` imports one thread export — the `{exportedAt, conversation, messages}` document `GET /api/conversations/{id}/export` produces — through the running server; `serve` must be up and it never opens conversation storage itself. `chat-import preview --file PATH` posts the file's bytes unchanged to `/api/conversations/import/preview` and prints the plan JSON, including the opaque `state` token. `chat-import confirm --file PATH --state STATE --yes` sends the same file to `/api/conversations/import` with `If-Match: "<state>"` — `--state` is the preview's `state` value and `--yes` is required because an import can overwrite a room (picks, screenshots, thread view, media descriptions removed; nothing merges). Changed bytes answer `409 conversation_import_stale` — preview the current file again; a busy room answers `409 conversation_import_busy` and is never preempted; an identical document is a no-op. Exit codes: `0` ok, `1` failure (the coded API error prints on stderr), `2` usage. Studio rooms are refused `400 conversation_import_unsupported`.

## Troubleshooting

- WebUI unreachable: `nusashell serve status`, then the service log (`journalctl --user -u nusashell.service -n 60 --no-pager` with systemd; `~/.local/state/nusashell/nusashell.log` with OpenRC). Check the port and `server.bind`.
- `nusashell` not found in a terminal: open a new one first. If it is still missing, run `nusashell serve install --no-service` by its full path (`~/.local/bin/nusashell`, on Windows `%LOCALAPPDATA%\NusaShell\bin\nusashell.exe`); it puts the folder on `PATH` and leaves the service alone.
- Provider auth or "unknown model": verify the key reference, endpoint, and exact model id.
- Agent not detected: run its command as the NusaShell user; a service may have a different `PATH`.
- Cursor says Workspace Trust Required: NusaShell writes Cursor's workspace-trust marker for a Cursor room's folder when the session opens. You do not need to run `agent` interactively there, and the launch does not need `--yolo`.
- Channel silent: check `nusashell channel list`, then `nusashell contacts requests` (a sender or group turned away waits there), the sender's contact policy, and whether the contact is Off (`enabled` false, or the channel in `offChannels`); an Off sender leaves no request.
- Automation did not run: check `enabled`, next run time, time zone, and that the server was running.
- `exec`, `exec_session`, or the terminal refused with "An administrator can fix this; the Terminal tab shows the commands.": the Linux host's systemd user manager was not delegated the cpu or memory controller (`cpu_not_delegated` / `memory_not_delegated`). The same sentence is the `blocked.message` on `GET /api/terminal/sessions` with the administrator's commands and a note on what restarting `user@<uid>.service` ends; relay them to the owner, never run them yourself. A host fixed this way recovers on the next attempt or **Check again** without a server restart.
- `exec`, `exec_session`, or the terminal refused with "This container does not let NusaShell limit what local commands use" (`container_cgroup`): without a systemd user manager NusaShell sets the limits through its own cgroup, and this container mounts it read-only. The owner must create the container again with the option named in the refusal, with NusaShell running as root inside. Files, chat, and hosted models still work. `no_user_manager` is the same refusal outside a container; on a machine with OpenRC its note says to run `nusashell serve install`.
- OpenRC (Alpine): the service is `/etc/init.d/nusashell`, running as the user who installed it. Installing, starting, stopping, and removing it need root, so the CLI prints the commands; relay them to the owner. They must run outside NusaShell, because stopping the service ends every command it started. `serve install` over a running service updates it without root.

## Project links

- Guides: https://jahrulnr.github.io/NusaShell/
- Source: https://github.com/jahrulnr/NusaShell
- Releases and changelog: https://github.com/jahrulnr/NusaShell/releases
- Known issues and bug reports: https://github.com/jahrulnr/NusaShell/issues

Read these when this skill and the CLI help do not answer a question. The guides and source follow the newest code, so compare with `nusashell version` first. Issues are public: draft a report without secrets, private paths, or conversation text, and post it only when the owner approves the final text.

## Safety

Ask before deleting a provider, agent, automation, project, or thread, and before changing contacts, groups, or stranger rules or exposing the listener beyond loopback. Prefer reversible changes. Read `README.md`, `docs/cli-guide.md`, and `docs/tutorials/` in the NusaShell repository when they are available; the running binary is the final authority.
