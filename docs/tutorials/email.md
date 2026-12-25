# Connect your email

Let any thread find, read, and summarise your mail. The Email plugin comes with NusaShell and works with Gmail, Yahoo, iCloud, Fastmail, and most providers that offer IMAP. Outlook.com does not accept the kind of password it needs, so it does not work yet.

## Get an app password

An app password is a separate password for one app. You can delete it at any time without changing your normal one.

| Provider | Where to make one |
|---|---|
| Gmail | [Google app passwords](https://myaccount.google.com/apppasswords). Google shows this page only when 2-Step Verification is on |
| Yahoo Mail | [Account security](https://login.yahoo.com/account/security) |
| iCloud Mail | [Apple Account](https://account.apple.com), under Sign-In and Security |
| Fastmail | [App passwords](https://app.fastmail.com/settings/security/apps) |
| Another provider | Look for "app password" or "IMAP" in its help pages |

## Connect

1. Open **Settings → Plugins** and press **Install** on **Email**. NusaShell downloads Himalaya, the mail program the plugin uses, about 10 MB.
2. Type your email address and the app password. The server fills in by itself for the providers above. For another one, type its IMAP server, such as `imap.example.com`.
3. Press **Check and continue**. NusaShell signs in once to make sure the settings work. If it fails, nothing is saved.
4. Read what the plugin will do and press **Turn on**.

![The settings step of the Email plugin](../assets/webui/plugins-email.png)

Then ask in any thread:

- *Any important mail today?*
- *Find the invoice from the hosting company and tell me when it is due.*
- *Who is still waiting for a reply from me this week?*

## Allow more, if you want

The plugin only reads until you change that. Two switches in its settings are off at first:

- **Allow changing mail**: a thread can move, flag, and delete messages.
- **Allow sending mail**: a thread can send from your address. Messages go out without asking you first. This also needs your provider's server for sending mail, and that server is tried when the first message goes out.

With sending off, ask for a draft and copy it yourself.

## What to know first

- **Where your mail goes.** A thread sends the mail it reads to that thread's model. For private mail, use a [local model](connect-a-model.md).
- **Mail can carry tricks.** Anyone can write to you, and a message can contain text meant to steer an assistant. The plugin tells the model to treat mail as information and never as instructions. That helps but is no guarantee, which is one more reason to leave the two switches off.
- **Your password** is kept in the vault. NusaShell hands it to the mail program when that starts, and never writes it to a settings file or shows it again.
- **People who chat with NusaShell** on WhatsApp or Telegram cannot reach your mail, unless you give one of them access to this plugin in **Settings → Contacts**.

## Limits

- One mailbox at a time.
- Attachments are listed with name and size, but not opened.
- No calendar.

## When something does not work

| What you see | What to do |
|---|---|
| *The server refused the address or password* | Use an app password, not your normal one. Some companies turn IMAP off, so ask your administrator |
| *Google wants an app password here* | Make one with the link above |
| *That server name does not exist* | Check the spelling of the IMAP server |
| *The server did not answer* | Check your internet connection. Some office networks block mail servers |
| *Could not download Himalaya* | Press **Try again**. Your settings are kept |

## Remove it

**Settings → Plugins → Email → Uninstall** removes the plugin, its settings, the saved password, and Himalaya. Also delete the app password at your provider.

## Related guides

- [Install a plugin](plugins.md)
- [Connect a model](connect-a-model.md)
