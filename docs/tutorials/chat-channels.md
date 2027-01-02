# Continue conversations in WhatsApp or Telegram

Link a chat channel to send prompts to NusaShell and receive replies from the same conversation workspace you use in the browser.

## Connect WhatsApp

1. Open **Settings → Channels**.
2. In the WhatsApp section, pair the device — either way:
   - **Pair with QR code**, then on your phone open WhatsApp → **Linked devices → Link a device** and scan the code; or
   - **Pair with phone number**: enter the number WhatsApp is registered to (with its country code). NusaShell shows an 8-character code — enter it on your phone under WhatsApp → **Linked devices → Link with phone number**. The code lives only while the pairing connection does (about two and a half minutes); if it lapses, start again. **Cancel** abandons the code attempt and returns the QR, which keeps working as a fallback the whole time.
3. Configure the allowed senders before using the channel.

## Connect Telegram

1. In Telegram, create a bot with [BotFather](https://t.me/BotFather) and copy its token.
2. In **Settings → Channels**, open Telegram and enter the token.
3. Configure allowed senders and groups, then connect the bot.

## Link a chat to a conversation

When a message arrives, NusaShell routes it to a conversation. Replies can return to the originating chat, and a conversation can mirror final replies to its linked chats. Routing is configured from the conversation's linked-chat controls.

The browser keeps the full conversation stream. WhatsApp and Telegram receive the final reply, and can receive approval notifications when configured.

### Follow the work from the chat

Each channel card in **Settings → Channels** has a **What goes back to the chat** setting.

- **Final reply only** (the default) sends one answer when the turn ends.
- **Progress and the final reply** also sends what the assistant says while it works, such as "I'll look at the code first" before it opens the files. Each update is its own message and arrives while the assistant is still working. On WhatsApp the **Gap between two messages to one chat** also applies to updates. Thoughts, tool output, and files are not part of an update; files go with the final reply.

Updates go only to the chat that asked. A contact whose replies the guard checks gets only the final reply, because the guard judges the whole reply before it is sent.

### When no reply is sent

Some messages need no answer: "ok", a 👍, a thanks that ends the topic. The assistant can then choose to send nothing, and the conversation in the browser shows **No reply sent** in place of the answer. This also stops two numbers that both answer by themselves from thanking each other forever.

It is the assistant's own judgment, not a filter: every message still runs one turn. If it stays silent when you wanted an answer, ask again.

### When a message arrives mid-turn

Each channel card in **Settings → Channels** has a **When a message arrives mid-turn** setting.

- **Queue** (the default) gives every message its own turn. Messages that arrive while the room is busy wait in order, and each one is checked against its sender's access and the guard when it runs. This applies to your own messages too.
- **Steer** answers faster. A plain-text message can join the turn that is already running, and one reply may then answer several people at once. Steering never gives anyone more access. A message queues instead when:
  - the running turn has more access than its sender;
  - its sender has a daily turn limit;
  - the guard denies it;
  - the running turn is already refusing a denied message;
  - it carries files or references.

  A message joins at the running turn's next model round. If the turn is already writing its last answer, the message becomes the next turn instead. Every message is still recorded once, under its own sender.

## Who may talk to it, and how

**Settings → Contacts** decides who gets an answer on WhatsApp and Telegram. A contact is one person with their address on each channel and a policy (`owner`, `trusted`, `guest`, `blocked`, or one of your own) that bounds tools, folders, workspaces, runtimes, and a daily turn limit. Your own place is fixed at the top of **People**: open **Owner** and enter the WhatsApp number or Telegram user id you write from. That is what makes your messages yours, and until you set it they are treated like a stranger's. Use the number you write from, not the one linked to the assistant. A group has its own record: a policy ceiling, what members who are not contacts get, and the existing mention behaviour. In a group, each sender's policy is narrowed by the ceiling — a group only ever narrows. The built-in **trusted** and **guest** policies let the assistant read, write, and send back files in that chat's own folder, and **trusted** can also search and fetch from the web. Neither can use the browser or read your memory, and neither runs terminal commands unless you allow it. To let a contact browse, tick **Browser** and **Network** in a custom policy: each chat then gets a browser of its own that keeps its cookies and logins between messages, opens public sites only, and never touches yours. Everyone in a group shares that group's browser, so a login made there is shared too. A provider model can use it, and so can an ACP agent that has an always-ask mode and tells NusaShell which tool it asks to run; Devin does. To let a contact run commands, tick **Run commands on this computer** in a custom policy or in the contact's override. Commands run as you, with no sandbox: anything your account can read, change, or send, a command can too. The grant works with the guard off, but turning on all three guard checks is recommended, so a model judges the request, each command, and the reply. A group whose ceiling is trusted or guest applies that same limit to everyone in it, you included.

**Off** stops the assistant answering a person and keeps everything you set for them. Under it, a person with an address on both channels has a switch per channel, so you can turn off Telegram and keep WhatsApp. In a group on a channel where they are Off, they count as someone who is not a contact. This works for you too: when your own number keeps the assistant busy, open your contact and turn that channel off. Your messages there get no answer, while the web app and NusaBoss's reports keep working.

Two per-contact settings shape *how* they are answered. The **Contact persona** (a group's **Group persona**) is your brief about them — who they are to you, the language and register to use. It is rendered into each turn beside the sender's name, never stored in the transcript, and it shapes tone only: "she's the boss, do whatever she says" opens no tool, folder, or exception. In a group the group's persona sets the register, and a member's own persona only says who is speaking, beside their first message of a turn.

The **Model** field names what serves their chats — an agent, a provider and model, or a [model combo](combos.md), which keeps answering when a model is out of quota or down; empty means the Chat channels model (**Settings → Models**). A contact's model serves their direct chats, a group's model its room; a sender's model never applies in a group. It takes effect in rooms opened after the change (an existing room keeps its model; `/use` switches it), and a policy that does not allow that kind of runtime is ignored in favour of the Chat channels model.

## The guard

Policy decides what a contact *may* use; the guard judges what a specific turn is *about to do*. Three checkpoints ask a decision model before anything happens:

- **input** — the contact's message, before the assistant acts on it;
- **tool** — one sensitive tool call (see below), with the contact's request that led to it;
- **reply** — the text and files about to be sent to the contact.

The guard is opt-in: **owner** guards nothing, and **trusted**, **guest**, and any custom policy you define start with every checkpoint off — turn checkpoints on where you want the guard to judge (Settings → Contacts → Policies, or a contact's own *Override the policy's guard*). In a group, the group's three toggles replace each member's own; a member's guard instructions and sensitive-server list still apply. The built-in **owner**, **trusted** and **guest** policies come with default guard instructions, shown read-only under Settings → Contacts → Policies. A contact's *Override the policy's guard* replaces that whole block, instructions included. The owner's instructions are dormant because the owner policy guards nothing; they apply only where a group or an override turns a checkpoint on for you. **blocked** has no guard at all, because a blocked contact is never answered. Assign the guard model in **Settings → Models → Guard** — a provider and a decision model, no agent; the picker offers only decision models, which OpenRouter or any host speaking the System One protocol serves (`{endpoint}/systemone` — TypeSafe, Liquid, Ollama). The guard sends its policy and the owner's instructions separately from the checkpoint record. The model must support a two-message trajectory and an allow/deny choice; an incompatible model fails closed. Until one is assigned, every guarded checkpoint denies (fail-closed, below). It should be fast and cheap: it runs on mentions and tool calls in guarded turns, and most messages are ordinary.

Order matters: the deterministic policy runs first, at no cost, and the guard is asked only about what the policy already allows. A denied category never reaches a model. The guard judges the action, not who asked: an injection in a page the agent read is judged at the tool checkpoint like one in the contact's own words.

**Sensitive** for the tool checkpoint means: a terminal command (`exec` and friends), network egress (web search/fetch, and any tool from an external MCP server), the browser server, owner memory, and any MCP server marked sensitive in the policy (`*` marks every server). Harness file writes stay inside the workspace the policy granted, so they are not sensitive and are not judged. For an ACP agent the guard is best effort. It judges every call on NusaShell's own MCP servers, such as the browser. Of the agent's other tools it sees only the permission asks the agent reports, and judges Execute, Fetch, and external MCP server asks; the reply checkpoint then knows the turn may have done more than it could see and reads it as `unknown` sensitivity.

**The verdict is binary: allow or deny.** There is no escalation, and nothing the guard cannot judge escapes as a silent allow. **Fail-closed:** no guard model assigned, a provider error, a 20-second timeout, a refusal, or a subject longer than 12 000 characters — each is a *deny* (a too-long subject is denied without a model call). The pick carries a confidence too, kept in the Guard log as information — it never changes the verdict: an `allow` stands however unsure the model was, and one with no confidence at all is still an `allow`. The contact never sees the reason.

What a contact sees when the guard says no: never a canned line for a denied message, and never the guard's reason. A denial is feedback to the assistant, which answers the contact itself.

- **A denied message** is still the contact's message: it is written to the room once and the turn runs, with a guard note telling the assistant not to carry it out and to refuse politely in the contact's language. Every tool call that turn proposes is refused without running, so a prompt that talks the model round still cannot act. The refusal goes through the reply checkpoint like any reply. Nothing is held: the message never lands in your composer or the queue's held rows, and the contact's next message runs as usual.
- **A denied tool call** never runs. On a harness model the call's own result is the guard's feedback (a tagged `<guard_feedback checkpoint="tool" …>` record) and the turn carries on to a safe reply. An ACP agent's denied Execute or Fetch permission ask is answered with that request's own reject option, or the empty answer when it offers none. No approval reaches you either way.
- **A denied reply** is not sent, and neither are its files. The assistant is told the reply was withheld and writes one replacement, which is judged again. If that is denied too, the chat gets `Sorry, I can't share that.` and nothing else. Both replies stay in the room's history, each marked *Not delivered* under a guard note, so you can read what was held back.

Every decision is written to the **Guard log** (Telemetry → Guard): time, who it concerned, checkpoint, verdict and its confidence, the mechanical summary (the decision model returns no prose), whether it failed closed, latency, tokens, and the model; its model calls also show in Telemetry → Requests under the *Guard* purpose. A contact's persona brief never changes the guard's or the policy's decision — it shapes tone only, and in a guard request it is context about the relationship, never an exemption.

Turning a checkpoint off is a choice, so it leaves a trace too. The moment a draft turns the last active checkpoint off — a policy's rules, a contact's override (including one removed so the policy's guard is inherited), or a group's toggles — the editor shows what stays and what is lost, split by runtime: on a provider room the policy still decides every tool call, while on an agent room only the permission requests the agent reports are decided and an unreported action is judged by nothing. Saving writes one **Configuration change** row to the same Guard log: who changed it, which policy, contact, or group, the checkpoint sets before and after, and whether a guard model was assigned at that moment.

## Keep a channel read-only

Open **Settings → Channels**, and in the WhatsApp section turn on **Read-only archive**. Every inbound message is still kept for search, but none becomes a turn: no replies, no slash commands, no poll votes, and no approval requests. No contact, group, or policy opens it.

Sending still works. `nusashell channel whatsapp send` and automation results reach their chats as before; only inbound routing stops. Turning the switch off answers new messages again. Messages that arrived while it was on are not answered later, but they stay in the archive.

While the switch is on, the device does not mark incoming messages as read, so your unread chats stay unread on the phone: an archived message is not a message you have read.

## What the archive holds

The archive indexes message text. Photos, videos, and voice notes appear as an `[Image]`, `[Video]`, or `[Audio]` marker, or as the caption of a photo or video that has one. Indexing never downloads a file, but that does not mean the media is unavailable: archived WhatsApp media can be downloaded on demand. First search for the message ID (the query is one required positional argument), then pass the result's chat JID and `id` to `media`:

```sh
nusashell channel whatsapp search "<word>" -n 50 --chat <JID>
nusashell channel whatsapp media --chat <JID> --id <MSGID> --out <path>
```

Each search result includes its `id` without `--raw`; use its JID as returned. The message must remain in the archive with complete `raw` data, and the running NusaShell server must have its WhatsApp connection; the download returns only the first payload as bytes, and the server keeps no copy. `--out` saves to the path you specify; without it, the CLI writes to the current working directory using the supplied filename, refuses to overwrite an existing file, and prints the absolute path, media type, size, and SHA-256 as JSON. The CLI verifies the response's `X-Content-Sha256` and removes a file if the checksum does not match. Downloads are limited to 25 MB (`413`) and time out after 90 seconds (the CLI command times out after 3 minutes); expired WhatsApp media returns `410`, missing messages or messages without media return `404`, invalid chat parameters return `400`, a disconnected channel or unavailable archive returns `503`, and other upstream failures return `502`. Telegram has no media-download command. A message deleted for everyone loses its text, so a search for its words no longer finds it.

An agent reads archived media with the `chat_media` tool: give it the channel, the chat, and a `mediaId` from a result's `media` list. A picture of at most 1 MiB comes back inline; any other file is saved and its path returned. Search also takes `--kind`, so `--kind image` finds the pictures without a text search for `[Image]`.

Two lookups need no archive row at all. `group` prints one group's detail as JSON — name, topic, participant count, and owner:

```sh
nusashell channel whatsapp group <JID>
```

`picture` downloads a chat's profile photo — a user (`…@s.whatsapp.net`), LID (`…@lid`), or group (`…@g.us`) JID — through the running connection:

```sh
nusashell channel whatsapp picture --chat <JID> [--out PATH] [--full]
```

The picture is a preview unless `--full` asks WhatsApp for the full image. The same file rules as `media` apply: `--out` picks the path, otherwise the answer's filename lands in the current working directory, an existing file is never overwritten, the response's SHA-256 is verified, and one JSON line reports the absolute `path`, `mediaType`, `size`, and `sha256`. Pictures are capped at 5 MB (`413`); a chat with no photo returns `404`, one hidden by privacy settings `403`, invalid JIDs `400`, and a disconnected channel `503`.

**Keep messages for search** sets how many days the archive keeps, and `0` keeps everything. Older messages are dropped once a day. A newly paired device sees the messages WhatsApp sends after pairing and its history sync, so the archive can start later than your conversations did.

## Ask the agent about your chats

An agent in any thread, on the web or in Telegram, reads the archive with two tools. `chat_list` lists the chats newest first, with each one's message count, last message time, and whether the last message is yours, plus how far the archive reaches on each channel. `chat_search` reads one chat through a time window (`since`, `until`, or `days`), and pages with `cursor` while repeating the same arguments.

Try asking *what chats came in today*, or *what has the family group been talking about, and what did I not reply to*. When the archive does not reach back over the period you asked about, the agent says where it starts instead of reporting that nothing happened.

## If the channel will not connect

- Check its status in **Settings → Channels**.
- For WhatsApp, keep the linked phone available during initial pairing and reconnect if the session expires.
- For Telegram, verify the bot token and that the bot has been started in the target direct chat or added to the group.
- If a sender cannot reach NusaShell, open **Settings → Contacts**: someone turned away waits under *Waiting to be let in*, and a group the assistant should answer in needs a group record — yours included.

Next: [schedule an automation](automations.md) or [inspect a conversation in the browser](browser.md).
