# Continue conversations in WhatsApp or Telegram

Link a chat channel to send prompts to NusaShell and receive replies from the same conversation workspace you use in the browser.

## Connect WhatsApp

1. Open **Settings → Channels**.
2. In the WhatsApp section, choose **Connect** to display a pairing QR code.
3. On your phone, open WhatsApp → **Linked devices → Link a device**, then scan the code.
4. Configure the allowed senders before using the channel.

## Connect Telegram

1. In Telegram, create a bot with [BotFather](https://t.me/BotFather) and copy its token.
2. In **Settings → Channels**, open Telegram and enter the token.
3. Configure allowed senders and groups, then connect the bot.

## Link a chat to a conversation

When a message arrives, NusaShell routes it to a conversation. Replies can return to the originating chat, and a conversation can mirror final replies to its linked chats. Routing is configured from the conversation's linked-chat controls.

The browser keeps the full conversation stream. WhatsApp and Telegram receive the final reply, and can receive approval notifications when configured.

## Keep a channel read-only

Open **Settings → Channels**, and in the WhatsApp section turn on **Read-only archive**. Every inbound message is still kept for search, but none becomes a turn: no replies, no slash commands, no poll votes, and no approval requests. No contact, group, or policy opens it.

Sending still works. `nusashell channel whatsapp send` and automation results reach their chats as before; only inbound routing stops. Turning the switch off answers new messages again. Messages that arrived while it was on are not answered later, but they stay in the archive.

While the switch is on, the device does not mark incoming messages as read, so your unread chats stay unread on the phone: an archived message is not a message you have read.

## What the archive holds

The archive keeps text only. Photos, videos, and voice notes are kept as an `[Image]`, `[Video]`, or `[Audio]` marker, or as the caption of a photo or video that has one. Indexing never downloads a file. A message deleted for everyone loses its text, so a search for its words no longer finds it.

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
