# The usage ping

muster-server and muster-mirror each send one small, anonymous heartbeat a day,
so the project can tell whether anyone actually runs muster, on which versions,
and in which kind of deployment. It is **on by default**, and one setting turns
it off.

## Turning it off

| binary | turn it off with |
|---|---|
| muster-server | `MUSTER_USAGE_PING=off` in `.env` (or the server's environment), then restart |
| muster-mirror | `MUSTER_MIRROR_USAGE_PING=off` in its settings file, or `-usage-ping=false` |
| muster-server, Helm chart | `--set usagePing.enabled=false` (sets `MUSTER_USAGE_PING=off`; [kubernetes.md](kubernetes.md#values-per-feature)) |
| either | `DO_NOT_TRACK=1` in its environment (on Kubernetes, through `server.extraEnv`) |

`DO_NOT_TRACK` always wins: with it set, nothing is sent even if the binary's
own setting says `on`. muster-server's boot log says which, on its `usage ping:` line
(`usage ping: OFF (MUSTER_USAGE_PING=off) — nothing is sent`), and so does
muster-mirror's startup log; `muster doctor` reports both. The Compose stack
forwards `MUSTER_USAGE_PING` and `DO_NOT_TRACK` from `.env`.

## What is sent

One JSON object in a `POST`, about 200 bytes. muster-server sends:

```json
{"install_id":"3f9c2a7e5b1d4c8e9a0f6b2d7c4e1a95","kind":"server","version":"0.301.0","deploy":"compose","os":"linux","arch":"amd64","hosts":"2-5","agents":"6+"}
```

muster-mirror sends the same without `hosts` and `agents`:

```json
{"install_id":"8b0e4f1a2c3d5e6f7a8b9c0d1e2f3a4b","kind":"mirror","version":"0.301.0","deploy":"binary","os":"darwin","arch":"arm64"}
```

| field | what it is |
|---|---|
| `install_id` | 16 random bytes, made on first start and kept: in the server's database, or in muster-mirror's config directory (`~/.config/muster-mirror/usage-ping.json` on Linux). It is derived from nothing on the machine — not the hostname, a MAC address, a user or a path — so it tells installs apart and identifies nothing. Delete it to get a new one. |
| `kind` | `server` or `mirror`. |
| `version` | the release, e.g. `0.301.0`. |
| `deploy` | `compose` (the Compose stack sets `MUSTER_DEPLOY_MODE=compose`), `kubernetes` (any pod: the kubelet's `KUBERNETES_SERVICE_HOST` is set), or `binary` (anything else). |
| `os`, `arch` | Go's names, e.g. `linux` / `amd64`. |
| `hosts` | server only: the muster-mirror hosts connected right now, as a band: `0`, `1`, `2-5` or `6+`. |
| `agents` | server only: the windows on those hosts running Claude Code, opencode or Codex, in the same bands. |

That is all. No names, hostnames, paths, addresses, emails, prompts, session or
task content. The field set is pinned by a test (`TestPayloadKeysArePinned` in
`internal/usageping`), so adding one is a visible, reviewed change to this page.

## How often, and where

- Once a day: the first a few minutes after start (1 to 10, at random), so a new
  install is counted the day it starts, then every 24 hours. The last attempt
  is recorded before sending, so restarts never send more than once a day.
- To `https://ping.musterchief.com/v1/ping`. `MUSTER_USAGE_PING_URL`
  (muster-server) or `MUSTER_MIRROR_USAGE_PING_URL` / `-usage-ping-url`
  (muster-mirror) sends it to a collector you host instead.
- **The request passes through Cloudflare**, which proxies
  `ping.musterchief.com`. Like any proxy in front of a website, Cloudflare sees
  the sending machine's IP address and processes it under its own terms.
  muster's collector, behind it, never reads or stores the address (see
  below).
- muster-server sends only with a database (where its install id lives).
- A failure is harmless: one request with a 10-second timeout, no retry until
  the next day, nothing waits on it, and at most one log line per process.
  Redirects are not followed.

## The collector

The receiving end is `muster-ping-collector`, in this repository
(`cmd/muster-ping-collector`, `internal/pingcollector`), so what it does with
a heartbeat can be read:

- It accepts only the schema above (unknown fields, a raw count instead of a
  band, or a body over 1 KiB are refused). It has no per-install rate limit:
  a repeat the same day only replaces that day's row.
- It keeps **one row per install id, kind and UTC day**: the payload's fields
  and when that day's row was last written. A second heartbeat the same day
  replaces the row.
- The collector program **never reads, stores or logs the client's IP
  address**, and logs no request at all. Its table has no column for anything
  about the request. That is a claim about this program only: whatever sits in
  front of it (Cloudflare, an ingress, a reverse proxy) sees the address, and
  keeping it out of THOSE logs is the collector operator's job (see "Running
  your own").
- Rows are deleted after **180 days**.
- Its only read side is aggregate counts (installs and active hosts per day, by
  version and deploy mode, for the last 1-90 days) behind a bearer token, for
  the maintainers: as JSON (`GET /v1/stats`) or as a plain HTML table
  (`GET /v1/stats/page`). No install id is ever served.

### Running your own

`muster-ping-collector` needs a Postgres database (`DATABASE_URL`) and listens
on `MUSTER_PING_LISTEN` (default `:8080`); `MUSTER_PING_STATS_TOKEN` turns on
`GET /v1/stats` and `GET /v1/stats/page` ([configuration.md](configuration.md#muster-ping-collector-the-usage-pings-collector)).
It ships in muster's own image as `/muster-ping-collector` (like the preview
gateway): run that image with it as the command, for example

```sh
docker run -d -p 8080:8080 -e DATABASE_URL=postgres://… \
  --entrypoint /muster-ping-collector ghcr.io/zacxdev/muster:<version>
```

Point your servers and mirrors at it with `MUSTER_USAGE_PING_URL` and
`MUSTER_MIRROR_USAGE_PING_URL`.

**Keep client addresses out of your front end's logs.** The collector itself
never reads the address, but the TLS terminator, ingress controller or reverse
proxy you put in front of it does, and most log every request's client IP by
default. Turn its access log off for this host, or configure it not to record
the client address; otherwise the "no IP is kept" promise above holds for the
collector and not for your deployment.
