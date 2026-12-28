# Database: slow, stuck, backup, change

Start read-only, with a read-only account when there is one. Check that you are
on the intended server and whether it is a primary or a replica.

## Slow or stuck

| Question | MySQL / MariaDB | PostgreSQL |
|---|---|---|
| What runs now | `SHOW FULL PROCESSLIST` | `SELECT pid, state, wait_event_type, now()-xact_start AS age, left(query,200) FROM pg_stat_activity ORDER BY xact_start` |
| Who blocks whom | `sys.innodb_lock_waits`, `SHOW ENGINE INNODB STATUS` | `SELECT pid, pg_blocking_pids(pid) FROM pg_stat_activity WHERE cardinality(pg_blocking_pids(pid)) > 0` |
| Heaviest queries | slow log, `sys.statement_analysis` | `pg_stat_statements` |
| Connections against the limit | `Threads_connected`, `max_connections` | `pg_stat_activity`, `max_connections` |

- `EXPLAIN` plans; `EXPLAIN ANALYZE` **runs** the statement. Never use it on a
  write outside a transaction you roll back.
- "Too many connections" is usually slow queries or a leaking pool. Raising the
  limit adds memory pressure to a server already in trouble.
- "Idle in transaction", or a long `Sleep` that holds locks, is an application bug.
  Killing it is a mitigation; killing a long write starts a rollback that can take
  longer than the write did.
- An index helps when it matches the filter and the sort. A function or an
  implicit cast on the column disables it.

## Backup and restore

- A backup counts only after a restore. Restore into a **new** database, compare
  row counts of key tables, and open the app on it.
- A dump can name its own target and overwrite the live database wherever you point
  it. Search it first for `USE`, `CREATE DATABASE`, `DROP`, and `\connect`. If one names
  the live database, restore on a separate server.
- MySQL: `mysqldump --single-transaction --routines --triggers --events DB`. It is
  consistent for InnoDB only.
- PostgreSQL: `pg_dump -Fc DB`; add `pg_dumpall --globals-only` for roles.
- In a pipe such as `dump | gzip`, a failed dump still leaves a valid small file.
  Set `pipefail`, and compare the size with the last one.
- Pass credentials through an option file or `.pgpass`, not an argument that shows
  up in `ps` and shell history.

## Change data or schema

1. Take a backup you can restore, or save the affected rows to a table.
2. Run the `WHERE` as a `SELECT COUNT(*)` first, and state the count.
3. Put the write, the row-count check, and the commit or rollback in **one script on one
   connection**, where a wrong count raises an error. Split over two commands, the first
   connection closes and rolls back, and the later `COMMIT` does nothing. MySQL reports
   changed rows, which can be fewer than matched rows, and commits DDL implicitly.
4. For a large table, change in batches, and check how the engine and version lock
   for this exact `ALTER`. Even a fast one waits behind an open transaction, and
   everything after it waits too. Set a short lock timeout.
5. Keep the old column or table until the new code has run without it.
