# Try muster on this machine

muster runs on your own machine first, at `http://localhost:8105`, with no
account anywhere and no `.env` to fill in. Your phone comes later, in one step:
[Add your phone](#add-your-phone).

You need Docker with Compose v2 and tmux, on Linux or macOS (amd64 or arm64);
the full list, checked for you, is
[INSTALL.md, "Preflight (every machine)"](../INSTALL.md#step-0-preflight-every-machine).
On Windows only the `muster` CLI runs (Scoop, or the release's zip;
`muster host` needs tmux): use WSL for this page. Every platform and package
a release publishes, and how to verify a download, is in
[releases.md](releases.md).

## One line

```sh
curl -fsSL https://github.com/ZacxDev/muster/releases/latest/download/install.sh | sh
```

It starts the server in Docker (in `~/muster`), installs the `muster` binary
in `~/.local/bin` with a `muster-mirror` symlink to it (on Linux,
`MUSTER_PACKAGE=deb` or `rpm` installs the release's system package instead,
asking before it uses sudo: [releases.md](releases.md#installing-by-platform)),
runs `muster host` as a user service (`muster-mirror.service`) so this
machine's tmux windows show up, and finishes with `muster doctor`. Run again
on a machine an older release set up, it swaps the separate `muster-mirror`
program for the symlink and rewrites the service to run `muster host`. It
prints the address and the sign-in password at the end.

It is safe to run again: it keeps the password, the mirror token and any line
you added to `~/.config/muster-mirror/env`. It refuses, and changes nothing,
when it finds a muster it did not install (another `~/muster`, another compose
project of the same name, something already on the port, or muster-mirror
settings someone else wrote; `MUSTER_MIRROR_ADOPT=1` lets it take those
settings over, keeping every line it does not manage).

On another machine, the same script connects that machine's sessions to this
muster instead of starting a server: `MUSTER_JOIN_URL=https://…` (the hub's
HTTPS address, after [Add your phone](#add-your-phone)). With no mirror token
in `~/.config/muster-mirror/token` it prints a code, and you approve it in
muster on Account → Hosts → Add a machine
([mirroring.md](mirroring.md#join-a-machine-from-the-browser)).

Then start an agent in tmux, for example `tmux new -A -s work claude`, and
open the address.

**After a reboot.** The server comes back on its own (Docker restarts it).
`muster-mirror` is a user service, and a user service runs only while you are
logged in unless your user has *linger* on. The installer turns linger on with
`loginctl enable-linger` (it asks for `sudo` when your system requires it, and
says so if it could not). Without linger the mirror stops when you log out and
does not start at boot, so this machine's sessions stay missing from muster
until you log in again. Turn it on yourself any time:

```sh
sudo loginctl enable-linger "$USER"
```

(macOS: the installer uses a launchd agent, which starts when you log in.)

## By hand, from a clone

```sh
git clone https://github.com/ZacxDev/muster && cd muster
docker compose -f deploy/docker-compose.yml up -d --wait
docker compose -f deploy/docker-compose.yml exec muster /muster-server show-secret ui-password
```

Open `http://localhost:8105` and sign in with that password. A clone runs the
latest release: `deploy/docker-compose.yml` names it, and the release flow
opens the pull request that bumps it right after each release (CI warns for 3
days, then fails, while it names the previous release). A default below the
file's `x-muster-min-version` fails CI at once: those 3 days cover only "the
default is the previous release", never a default too old to start the file.
A release's own `docker-compose.yml`
runs that release. Set `MUSTER_VERSION` in `.env` to run another — not one
older than the file's `x-muster-min-version`, which cannot start it.

To show this machine's tmux windows, mint a token for it and run
`muster host` (the `muster` binary, from the release's
`muster_<os>_<arch>.tar.gz`):

```sh
mkdir -p ~/.config/muster-mirror
docker compose -f deploy/docker-compose.yml exec -T muster /muster-server mirror token create "$(hostname -s)" > ~/.config/muster-mirror/token
muster host -url http://localhost:8105 -token-file ~/.config/muster-mirror/token
```

Plain `http://` is accepted to this machine only (`localhost`, `127.0.0.1`,
`[::1]`): the token never leaves it. To any other address muster-mirror wants
`https://`.

### This machine is yours alone

The localhost setup assumes **you are the only person logged in to this
machine.** Plain `http://localhost` is private only from other machines, not
from other users of this one:

- whoever holds port 8105 receives what muster-mirror sends. While muster is
  down, another local user could start a listener on `127.0.0.1:8105` and
  receive this machine's mirror token (its `Authorization: Bearer` header) on
  the mirror's next connect;
- anyone in the `docker` group can read the sign-in password (`show-secret`,
  or the secrets volume itself: Docker access is root on the machine).

On a shared machine (a lab box, a multi-user server) put muster behind HTTPS
with [Add your phone](#add-your-phone) and point muster-mirror at that
`https://` address instead. `muster doctor` warns when it sees other users
logged in.

## What muster generated

On its first start muster generates every secret it needs and keeps it on the
`secrets` volume: the sign-in password, the hook token (the admin credential
of muster's machine API) and the push notification keys. It never prints the
sign-in password; its log names the command that shows it, any time:
`… exec muster /muster-server show-secret ui-password` (or `hook-token`). So
the password is not left in a container log that may be shipped elsewhere (a
log driver, Loki, a hosted service).

To set the sign-in password or the hook token yourself, put the line in a
`.env` beside `docker-compose.yml` (see `deploy/.env.example`) and run
`up -d --wait` again: a value in `.env` is used instead of the generated one,
on every start. `docker compose down -v` deletes the database **and** the
generated secrets.

### The database password

There is none. muster reaches Postgres over Postgres's Unix socket, on a
volume (`pgsocket`) that only the `postgres` and `muster` containers mount,
and Postgres listens on no network: nothing else on this machine's Compose
networks, and nothing outside, can reach the database at all. Postgres lets
the socket in without a password through its image's own `local all all
trust` rule, so `POSTGRES_PASSWORD` in `.env` does nothing to the database;
an `.env` from before muster generated its secrets may still set it, and
keeps its own push setting by it (muster then generates no push keys).

**An install made by an older `docker-compose.yml`** (with its `muster-init`
one-shot) keeps working on the new file: its database was created with a
password, but its `pg_hba.conf` has the same socket rule, so muster connects
the same way. The old one-shot's container is left behind, exited, until
`docker compose up -d --wait --remove-orphans` (install.sh passes it). The
`secrets` volume keeps everything `muster-init` wrote (the sign-in password,
the hook token, the push keys, the database's password and its
`DATABASE_URL`), and muster reads the same files, so the sign-in password and
the hook token stay the same. `muster-init` made that volume's directory
root's; the one-shot `secrets-owner` hands it to muster on every start, so a
secret missing later (an `.env` line you remove) is generated like on a new
install.

**A database whose `pg_hba.conf` was changed** so that the socket asks for a
password: muster tries the socket login first, and when Postgres refuses it
logs so and connects with the user and password in the `DATABASE_URL` file
the old `muster-init` kept on the `secrets` volume, over the same socket. The
boot log says which login it used, and `muster doctor`'s `database` check
reports it.

**Going back to an older `docker-compose.yml`** (rolling back this change):

- An **upgraded** install keeps every file the old one-shot wrote, so the old
  file runs on it as before.
- A **new** install made by this file has no database password to go back
  to. Its Postgres trusts the socket only: every TCP rule in its
  `pg_hba.conf` is `scram-sha-256`, so once the older file (which listens on
  every address) runs, the password you set now is what guards the database
  from the other containers on its network. Give the database one first,
  over the socket, then put the same value in `.env` and start the old file:

  ```sh
  # 1. with this file's stack up: the database itself, through the local
  #    socket (no password needed); psql asks for the new password twice
  #    (psql's \password runs ALTER ROLE for you)
  docker compose exec postgres psql -U muster -d muster -c '\password muster'
  # 2. the same value in the .env beside docker-compose.yml
  #      POSTGRES_PASSWORD=<that password>
  # 3. the older docker-compose.yml in place, then
  docker compose up -d --wait --remove-orphans
  ```

  The old `muster-init` keeps that password and builds muster's
  `DATABASE_URL` from it. `\password` quotes the password itself, so any
  character is safe. If you write `ALTER ROLE muster PASSWORD '…'` by hand
  instead, a single quote in the password must be doubled (`o''brien`).

## What works on localhost, and what needs HTTPS

On this machine's browser the core works: browsers treat `http://localhost`
as a secure origin, and muster sets its sign-in cookie there so every browser
keeps it (CI signs in on `http://localhost` with Chromium and WebKit, Safari's
engine). Push is on as well: its keys are generated with the rest.

What needs HTTPS is anything that is not this machine: your phone (installing
the app, notifications, the microphone), and other machines' sessions.
`muster doctor` says so on its `server` line, and draws no phone QR code for a
localhost address.

## When it does not start

A setting muster refuses (in your `.env`) stops muster before it writes
anything, so `up --wait` fails. Compose restarts it, and each start refuses
again, so the reason may be in the log more than once. It is the last line
of:

```sh
docker compose -f deploy/docker-compose.yml logs --tail 5 muster
```

## Add your phone

HTTPS for your phone comes from [Tailscale](https://tailscale.com): a private
network between your devices, with a real certificate for this machine's name.

1. Install Tailscale on this machine and on your phone, and sign in to the same
   account on both. In the [admin console](https://login.tailscale.com/admin/dns),
   turn on **MagicDNS** and **HTTPS Certificates**.
2. On this machine: `tailscale serve --bg 8107`, the browser listener (the
   port browsers and the phone use). It prints this machine's
   `https://<name>.<tailnet>.ts.net` address.
3. Put that address in the `.env` beside `docker-compose.yml`
   (`MUSTER_PUBLIC_URL=https://…`) and run `docker compose up -d --wait` again.
4. Open the address on your phone, sign in, and add muster to the home screen.
5. On this machine, use that address from now on too. With an `https`
   address muster gives its cookies [`__Host-` names](auth.md#cookie-names),
   which WebKit does not keep over plain http. So a sign-in at
   `http://localhost:8107` gets a page with a link to the `https` address,
   and you sign in there once. Browsers that were already signed in are
   signed out once as well.

To connect another machine's sessions too, its `muster-mirror` needs muster's
main port, which the browser listener refuses. Serve that on a second HTTPS
port, `tailscale serve --bg --https=8443 8105`, and follow
[INSTALL.md](../INSTALL.md) on the other machine with
`https://<name>.<tailnet>.ts.net:8443` as the address it joins
([Reaching muster](features.md#reaching-muster)).
