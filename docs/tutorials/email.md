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
2. On the **Accounts** step press **Add account**. Give it a short name — `work`, `home` — how you will ask for it later. Then type the email address and app password. The server fills in by itself for the providers above. For another one, type its IMAP server, such as `imap.example.com`.
3. Leave the password empty to finish later: the account waits as **Needs password**, and you can add the password in the app or from the terminal. With a password, NusaShell signs in once to make sure the settings work. If it fails, nothing is saved.
4. When at least one account is **Ready** and Himalaya is downloaded, press **Continue**, read what the plugin will do, and press **Turn on**.

If you connected Email before it kept several mailboxes, NusaShell moves those settings into an account named `main` — open **Settings → Plugins → Email** and press **Manage accounts** to check it.

You can also prepare an account from the terminal while the server runs — the owner finishes the password in the app:

```sh
nusashell plugin account add work address=me@work.example imap_server=imap.work.example
```

Then ask in any thread, naming the account:

- *Any important mail in work today?* — or *cek email akun work*.
- *Find the invoice from the hosting company in home and tell me when it is due.*
- *Who is still waiting for a reply from me this week?*

If you do not name an account and several are ready, the assistant asks which one to check. Each account's messages carry that account's name, so two inboxes never mix.

## Allow more, if you want

Each account only reads until you change that — the switches belong to the account, not the plugin. Two switches in an account's settings are off at first:

- **Allow changing mail**: a thread can move, flag, and delete messages in that account.
- **Allow sending mail**: a thread can send from that account's address. Messages go out without asking you first. This also needs your provider's server for sending mail, and that server is tried when the first message goes out.

With sending off, ask for a draft and copy it yourself.

## What to know first

- **Where your mail goes.** A thread sends the mail it reads to that thread's model. For private mail, use a [local model](connect-a-model.md).
- **Mail can carry tricks.** Anyone can write to you, and a message can contain text meant to steer an assistant. The plugin tells the model to treat mail as information and never as instructions. That helps but is no guarantee, which is one more reason to leave the two switches off.
- **Your password** is kept in the vault, one per account. NusaShell hands it to the mail program when that starts, and never writes it to a settings file or shows it again.
- **People who chat with NusaShell** on WhatsApp or Telegram cannot reach your mail, unless you give one of them access to this plugin in **Settings → Contacts**.

## Limits

- Each account is one mailbox — add another account for a second address.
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

**Settings → Plugins → Email → Uninstall** removes the plugin, its accounts, their settings and saved passwords, and Himalaya. `nusashell plugin account remove <account> --yes` removes one account and leaves the others. Also delete the app password at your provider.

## Related guides

- [Install a plugin](plugins.md)
- [Connect a model](connect-a-model.md)
