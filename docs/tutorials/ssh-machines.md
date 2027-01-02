# Run a thread on another machine

A thread can work on a server or another computer over SSH. The assistant's file tools and commands run there; the model, your memory, the browser, plugins, and the conversation itself stay on the computer NusaShell runs on. Nothing is installed on the other machine.

## What the machine needs

- An SSH server with SFTP, which OpenSSH has on by default.
- A shell: `/bin/sh` on Linux, macOS, a BSD, or WSL, or Windows 10, 11, or Server with its built-in OpenSSH Server, where commands run in `cmd.exe`.
- A way to sign in: a key this computer already has, a private key you paste, or a password.

NusaShell itself can run on Linux, macOS, Windows, or WSL. On Windows it uses the OpenSSH agent service or a key file. Inside WSL it uses WSL's own `~/.ssh`, not the Windows one.

## Add a machine

1. Open **Settings → SSH machines** and select **Add machine**.
2. Fill in a name, the host, and the user, then choose **Sign in with**:
   - **This computer's keys** (the default): leave **Key file** empty to use `ssh-agent` and the default keys in `~/.ssh`, or name one file. A file protected by a passphrase works through `ssh-agent` only.
   - **Private key**: paste the whole key file, with its passphrase if it has one.
   - **Password**: type the account's password.
3. **Folder** is where threads work. Empty means the user's home.
4. Save. NusaShell connects once and shows the result.

The first time, NusaShell shows the machine's key fingerprint. Compare it with the one the machine prints for `ssh-keygen -lf /etc/ssh/ssh_host_ed25519_key.pub`, then select **Trust**. If `~/.ssh/known_hosts` already has the machine, this step is skipped. When a known machine answers with a different key later, NusaShell refuses to connect until you remove the old entry yourself.

A pasted key or password is stored encrypted on the computer NusaShell runs on and is never shown again; to change it, type a new one. Changing how a machine signs in, or removing the machine, deletes it. The key that opens the vault is kept in the same NusaShell folder, so anyone who can read that whole folder can read them: keys this computer already holds are the safest choice.

The host, port, and user cannot be edited: threads remember the machine, so another address is another machine. Aliases in `~/.ssh/config` are not read, so type the real host name.

The same from a terminal: [`nusashell ssh`](../cli-guide.md#machines-over-ssh-nusashell-ssh).

## Windows machines

Turn on **OpenSSH Server** in Windows (**Settings → System → Optional features**) and start the `sshd` service. If the machine does not answer, check that the Windows firewall rule for SSH covers the network it is on.

Write the folder as `C:\Users\name` or `C:/Users/name`. Commands run in `cmd.exe`, the same shell NusaShell uses when it runs on Windows. A command cannot have a terminal (`tty`) or take Ctrl-C there; stop its session instead.

To sign in as an administrator with a key, put the public key in `C:\ProgramData\ssh\administrators_authorized_keys`, not in the user's `.ssh` folder.

## Use it in a thread

Pick the machine in the composer's workspace menu, for a new thread or an existing one. From the next message on, reading, writing, searching, and commands happen there, and `~` is that machine's home.

Machines are for threads outside a project: a project is a set of folders on this computer, so its threads work there and do not offer a machine. A thread on a machine cannot be moved into a project until you bring it back to this computer.

If the machines are greyed out, the thread runs an agent or a fusion that uses one. Pick a provider model first, or a [model combo](combos.md) that has one.

What the assistant remembers about a machine stays with that machine: a path or service it noted on the build server does not show up in a thread on this computer, and the other way round. Your preferences are shared everywhere. **Settings → Memory** shows which machine a memory is about and can filter by it. Removing a machine also forgets what was remembered about it; you can restore that for 30 days.

## What stays on this computer

- Files you attach and media the assistant makes are saved here. The assistant can read them in the thread, but a command on the other machine does not see them.
- The Files, Git, and terminal tabs show this computer only.
- Agents (Claude, Codex, Cursor, and others), fusions with an agent on either side, project threads, studio rooms, sandboxed automations, and NusaBoss run here only. A persona that suggests an agent still applies on a machine; the thread keeps its model.
- A contact with limited access cannot use a thread that works on another machine.

## When it cannot connect

A thread never falls back to this computer. A machine that is off or unreachable fails the tool call with the reason, and the assistant sees it. When a connection drops in the middle of a command, the result says the connection was lost: the command may still be running there.

If you remove a machine, its threads stay. Pick another machine, or this computer, to continue them.
