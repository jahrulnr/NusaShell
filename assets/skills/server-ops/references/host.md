# Host: load, memory, disk, services

Commands are for Linux. On another system, find the equivalent instead of
forcing these.

## Which resource is short

```bash
uptime; nproc; free -h; df -h; df -i
vmstat 1 5
ps -eo pid,user,stat,pcpu,pmem,etime,args --sort=-pcpu | head -15
cat /proc/pressure/{cpu,io,memory} 2>/dev/null
```

`args` can contain passwords. Do not paste it into a report unread.

| Reading | Means |
|---|---|
| Load high, CPU idle, `wa` high or processes in `D` | Waiting on disk or network storage, not CPU |
| Load high, `r` above the core count | CPU is short; find the process |
| `st` above a few percent | The hypervisor is taking CPU; nothing on this host fixes it |
| "free" low but "available" healthy | Normal: Linux uses spare memory as cache |
| `si`/`so` nonzero for a while | Real memory pressure |
| Pressure `some avg10` rising | The best single sign that tasks are being delayed |

**Killed for memory?** `journalctl -k --since "-2h" | grep -iE "out of memory|oom"`.
A cgroup limit kills a container or unit while the host still has memory free.

## Disk full

1. `df -h` and `df -i`. Free bytes with no free inodes gives the same error.
2. `du -xhd1 /var 2>/dev/null | sort -h | tail`, then follow the largest. `-x`
   stays on one filesystem.
3. `df` much larger than `du`: a deleted file is still open. Find it with
   `lsof +L1`. Restarting or signalling its process frees it; deleting more does not.
4. Truncate a live log (`: > file`), do not `rm` it. Then fix rotation, or it
   fills again.

Usual sources: logs, the systemd journal (`journalctl --disk-usage`), container
images and logs, old kernels, dumps left in `/tmp` or a home directory. Database
binary logs are removed through the database, never with `rm`.

## Service will not start or keeps dying

```bash
systemctl status NAME --no-pager -l
journalctl -u NAME -b --no-pager | tail -100
systemctl cat NAME
systemctl show NAME -p Result,ExecMainStatus,NRestarts,MemoryMax
ss -ltnp
```

- Works by hand and fails as a unit: a different user, working directory, `PATH`,
  environment, or a sandbox option in the unit.
- `Result=oom-kill` is memory. `status=9/KILL` (137 in a shell or container) only means
  SIGKILL: also check for a stop timeout or a manual kill. 203 is a wrong path or missing
  execute bit; 217 is a missing user.
- "Address already in use": find the holder with `ss`. Do not kill it before you
  know what it is.
- "Permission denied" with correct file modes: check every parent directory, then
  SELinux (`ausearch -m avc -ts recent`) or AppArmor (`journalctl -k | grep -i apparmor`).
- Change a packaged unit with `systemctl edit NAME`; the original is overwritten
  on upgrade.

## Scheduled jobs

A cron job that works in a shell usually fails on `PATH`, a relative path, `%` in
the crontab line, or the time zone. Check that it ran, then that it did its work:
exit 0 proves neither.
