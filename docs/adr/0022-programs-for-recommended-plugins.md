# ADR-0022: A recommended plugin can bring one program

## Status

**Accepted — 2026-12-24 — #399.** In force for the plugin manifest reader, the
plugin use cases, and the pinned-program installer.

## Context

Installing a plugin copies files. It never runs a script and never downloads a
program, so a plugin whose MCP server is a separate program only works for people
who already have that program. The email plugin needs `himalaya`, a single binary
with releases for every system NusaShell supports.

Email also needs things the plugin format cannot express: a settings file for the
program, command-line switches that follow a setting, and a check of the sign-in.
The server starts normally with a wrong password, so "connected" proves nothing.

## Decision

1. **One block, one source.** A plugin manifest may carry a `nusashell` block. It
   is honoured only for a plugin whose source is `builtin`, which means it ships
   inside the NusaShell binary. From any other source it is ignored and reported
   as not supported. A marketplace, a folder, or a Git repository can never make
   NusaShell download a program through it.
2. **One pinned program.** `program` names one release: a base URL, and for each
   system a file, its SHA-256, and the command inside it. Nothing is unpacked
   before the checksum matches, and a mismatch leaves nothing behind. A system
   without a build makes the entry unavailable there. The card names the program
   and its size before the click. The download starts when the owner installs the
   plugin and never at startup.
3. **One installer.** Computer use and plugins share the same installer code
   (`infrastructure/service/program`), each with its own folder. A plugin's
   program lives in `<storage>/plugins/programs/<plugin>/<version>/`, is left out of
   backups, and is removed with the plugin. A missing program is downloaded again
   on Install or Update, never silently.
4. **Rendered files.** `files` maps a name in the plugin's data folder to a
   template in the package. Templates see the non-secret settings and the system
   name. Naming a secret setting in a template is an error, so a secret can never
   be written to a file this way. Files are written before a check and before a
   launch, readable by the owner only.
5. **Secrets go through the environment** of the plugin's server, resolved from
   the vault at launch. They are not in files, arguments, logs, or API answers.
   Another program running as the same user can still read a process's environment;
   that is the same exposure as every other key NusaShell hands to a server.
6. **Arguments that follow a setting.** `argsWhen` adds arguments when a yes/no
   setting is on. The email plugin uses it for changing and for sending mail, both
   off by default.
7. **Check before save.** `check` names a command that proves the settings. When
   one of the settings it lists changes, it runs with the typed values before they
   are stored. A failure is matched against the listed texts and shown in plain
   words; nothing is saved. Changing any other setting skips the check, so turning
   off sending works without a connection.
8. **Known providers.** `presets` maps the domain of a setting to values for other
   settings, a help link, or the reason why a provider cannot be used. The server
   sends them as data and the page applies them.

## Consequences

- A new version of a program needs a NusaShell release. That is intended: someone
  reads the release and pins the checksum.
- NusaShell has no mail code. Everything about IMAP and SMTP stays in Himalaya and
  in the package under `assets/plugins/email`.

## Rejected

- **Letting any plugin name a program.** That is an install script by another name.
- **`npx`, `uvx`, or a package manager.** It needs a runtime most people do not
  have, and pins less.
- **A mail client inside NusaShell.** The project would own protocol bugs, provider
  quirks, and OAuth for each provider.
