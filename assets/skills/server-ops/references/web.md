# Web: proxy, errors, DNS, TLS

## Locate the failing layer

```bash
dig +short example.com A; dig +short example.com AAAA
curl -sS -o /dev/null -w 'code=%{http_code} dns=%{time_namelookup} tcp=%{time_connect} tls=%{time_appconnect} ttfb=%{time_starttransfer} total=%{time_total} ip=%{remote_ip}\n' https://example.com/path
# skip the CDN
curl -sS -o /dev/null -D - --resolve example.com:443:ORIGIN_IP https://example.com/path
# skip the proxy
curl -sS -o /dev/null -D - -H 'Host: example.com' -H 'X-Forwarded-Proto: https' http://127.0.0.1:APP_PORT/path
```

Do not use `curl -I` for this: it sends HEAD, which many apps answer with 404 or 405.

The first hop where the answer turns bad owns the problem. Test a real failing
path: `/` can be cached while every other page is broken. A stale `AAAA` record
breaks the site only for IPv6 users.

| Answer | Usually |
|---|---|
| 502 | App down, wrong port or socket, or it died mid-response |
| 503 | No healthy backend, a rate limit, or maintenance mode |
| 504 | App reached but too slow. Find why; a longer timeout hides it |
| 499 in nginx | The client gave up first: the app is slow, or a balancer times out earlier |
| 413 | Body limit: check every hop, then the app's own limit |
| 403 | File permission, an access rule, or a WAF. The error log says which |
| 301/302 loop | TLS ends upstream and the app does not trust `X-Forwarded-Proto` |

nginx states the reason in its **error** log: "connection refused", "timed out",
"prematurely closed", "no live upstreams", and "too big header" have different
causes.

## Change nginx

```bash
nginx -T | less      # the config really in use, with every include
nginx -t && systemctl reload nginx
```

- Back up outside `conf.d/` and `sites-enabled/`; a copy there may be loaded too.
- `proxy_pass http://app/;` strips the location prefix, `http://app;` keeps it.
- `add_header` in a block drops every header inherited from the outer block.
- A hostname in `proxy_pass` is resolved once at start. After a container gets a
  new address, nginx answers 502 until it is reloaded. A `resolver` helps only with a
  variable in `proxy_pass`, or with `server NAME resolve;` in an upstream that has a
  `zone` (open source since 1.27.3). A variable also changes how the path is passed on;
  retest it.
- A successful reload with old behavior: another `server` block matches, an old
  worker still serves long connections, or a cache answers.
- `proxy_set_header Host` and `X-Forwarded-For` decide what the app logs and
  trusts. Trust forwarded headers only from known proxies.

## Certificates

```bash
echo | openssl s_client -connect example.com:443 -servername example.com 2>/dev/null \
  | openssl x509 -noout -subject -issuer -dates -ext subjectAltName
certbot certificates
certbot renew --dry-run
```

- Check what is **served**, not the file on disk. A renewed certificate is unused
  until the server reloads; add a deploy hook.
- Works in a browser and fails in `curl` or an app: the intermediate is missing.
  Serve the full chain.
- HTTP-01 needs port 80 reachable from the internet, and `/.well-known/` not
  redirected to a login. Wildcards need DNS-01.
- Repeat failures against the staging endpoint; production has strict rate limits.

## Cache

Read `Age`, `Cache-Control`, `X-Cache`, or `CF-Cache-Status` before blaming the
app. Purge the affected path, not everything: a full purge sends all traffic to
the origin at once.

## Before a DNS or domain move

Lower the TTL at least one old TTL ahead. Move the web records without dropping
MX, SPF, DKIM, and DMARC. Keep the old server answering until its log goes quiet.
