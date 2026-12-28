# Containers: Docker and Compose

## Look

```bash
docker compose ls; docker compose ps -a
docker logs --since 30m --timestamps NAME 2>&1 | tail -200
docker inspect NAME --format 'status={{.State.Status}} exit={{.State.ExitCode}} oom={{.State.OOMKilled}} restarts={{.RestartCount}} image={{.Config.Image}}'
docker stats --no-stream
docker system df
```

Full `docker inspect` and `docker compose config` print environment secrets. Use
`--format`, or `config -q` to validate only.

| Sign | Check |
|---|---|
| Exit 137, `oom=true` | Its memory limit |
| Exit 137, `oom=false` | Stopped with KILL: a slow shutdown, or the host's OOM killer |
| Exit 126 / 127 | Not executable / not found: wrong path, wrong architecture, CRLF in the entrypoint |
| Exit 0 and restarting | The main process went to the background |
| Up, but unreachable | The app listens on `127.0.0.1` inside the container; it must be `0.0.0.0` |
| `localhost` refused between containers | Use the service name and the **container** port |
| Healthy, but the site fails | The health check does not test what users use |

`depends_on` alone waits for start, not readiness. Use
`condition: service_healthy` with a real health check.

## Change

- Edit the Compose file, then `docker compose up -d SERVICE`. `restart` does not
  read a changed file or `.env`.
- Record the running image first, so you can go back:
  `docker inspect NAME --format '{{.Image}}'`, then
  `docker tag IMAGE_ID app:rollback-DATE`. A moving tag such as `latest` cannot be rolled
  back by name, and once it moves, a prune deletes the untagged old image.
- Run Compose from the same directory and project name. A different one makes a
  second, empty set of volumes: the data looks lost but is not.
- Published ports bypass `ufw` rules on most installs. Bind internal services to
  `127.0.0.1:PORT:PORT`.
- A bind mount of a single file keeps the old content after an editor replaces the
  file. Recreate the container or mount the directory.
- Fix file ownership by matching the UID, not with `chmod 777`.

## Clean up without losing data

Start with `docker builder prune`, then `docker image prune` once the rollback image has
a tag. These can delete data; ask first, and list what would go:

- `docker compose down -v`
- `docker volume prune`, and `docker system prune --volumes`
- `docker container prune` and plain `docker system prune`: stopped containers go, with
  any files written inside them
- `docker image prune -a` and `docker system prune -a`: they also delete a tagged rollback
  image, because no container uses it

A stopped container may be the only owner of a volume, and stopped is not unused.
Limit log growth with `max-size` and `max-file`; without them, json-file logs grow
until the disk is full.
