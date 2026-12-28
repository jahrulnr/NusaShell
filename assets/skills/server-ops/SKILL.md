---
name: server-ops
description: Use when a server, container, website, certificate, database, or log needs diagnosis or a safe change — "site is down", 502, disk full, high load, "kenapa lemot", a failed deploy, nginx or Docker config, TLS renewal, backup and restore — or when writing the incident report afterwards.
metadata:
  short-description: Diagnose servers and change them safely
---

# Server operations

Find the cause with read-only checks, change one thing, prove it from outside,
and leave a way back.

## 1. Fix the target

Establish these before the first command, from the request or by looking:

- **Which machine, which environment.** Run `hostname` and `id` on it. A
  command meant for staging run on production is the most expensive mistake here.
- **The symptom in one line:** who sees it, on which URL or job, the exact error,
  since when.
- **What changed near that time:** deploy, package upgrade, config edit, expired
  certificate, traffic, a full disk.
- **How it is run:** systemd, Compose, Kubernetes, a panel, or a managed service.
  Change it through that owner; an edit inside a container or a generated file is
  lost on the next deploy.

Use the access the owner already set up. Never ask for a password in chat, and
do not print secrets: `docker inspect`, `env`, `docker compose config`, and
process lists expose them, so select the fields you need.

## 2. Look before touching

Work from the user inward, and stop at the first layer that fails:

```text
DNS → TCP → TLS → proxy → app process → its dependencies (DB, cache, disk, API)
```

- Reproduce the symptom yourself and keep the output. It is the test for the fix.
- Compare with something that works: another host, path, or an hour earlier.
- Read logs around the first failure, not the last. Later errors are often echoes.
- Say what you know and what you guess. Name the check that would prove the guess
  wrong, and run it before changing anything.

Read only the reference that fits:

| Symptom or job | Read |
|---|---|
| Slow, high load, out of memory, disk full, service will not start | `references/host.md` |
| 4xx/5xx, proxy, DNS, certificate, redirect, cache | `references/web.md` |
| Docker or Compose: restart loop, network, volume, image, cleanup | `references/containers.md` |
| Slow queries, locks, connections, backup, restore, migration | `references/database.md` |
| Many log lines to triage; an incident to run or write up | `references/incident.md` |

## 3. Change safely

Before a change, state the command, its effect, and how to undo it.

- **One change at a time.** Two at once and you cannot tell which one worked.
- **Keep the previous version:** a dated copy outside any directory that is
  included by wildcard, the previous image tag, or a dump you have tested.
- **Validate before applying:** `nginx -t`, `sshd -t`, `docker compose config -q`,
  `visudo -c`, `systemd-analyze verify`. Prefer reload to restart.
- **Do not lock yourself out.** Before an SSH, firewall, or network change, schedule
  an automatic rollback on the host, as root: `systemd-run --unit=undo-change
  --on-active=5min` with the exact restore command. Confirm with `systemctl list-timers`
  that it is waiting, then apply. Run `systemctl stop undo-change.timer` only after a
  **new** connection works. The timer does not survive a reboot. Do not rely on a session
  staying open, or on `netplan try`: each of your commands may be its own connection.
- **Restarting is a mitigation, not a diagnosis.** It destroys evidence. Save the
  logs and state first, unless users are down and the owner wants it back now.

Stop and ask the owner, unless they asked for exactly this, before you: delete
data, volumes, or backups; drop or alter a table; restart or fail over something
shared; rotate a credential; reboot; open a port; or do anything that causes
downtime. Say what is affected and for how long.

## 4. Prove it

- Rerun the original failing check, from outside the machine where possible.
- Check the neighbours: other sites on the proxy, the queue, scheduled jobs.
- Watch long enough for the fault to return. A leak needs longer than a typo.
- Confirm it survives a restart: the unit is enabled, the change is in the
  deployed config and not only in the running process.

## 5. Report

```text
Status: fixed | mitigated | not fixed
Cause: one sentence, with the evidence. "Unknown" is allowed; a guess is labeled.
Changed: file or command, on which host, and how to undo it
Verified: the check and its result
Next: what can still go wrong, and who should do what
```

Report mitigated when the cause is still there. Never call it fixed because the
error stopped by itself.
