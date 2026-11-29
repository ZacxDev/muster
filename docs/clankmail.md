# Pairing two musters over ClankMail

The ClankMail plugin, `muster-clankmail`, lets **your** muster chief exchange signed direct
messages with **another operator's** chief through a ClankMail hub. It is a separate process on
muster's [plugin](plugins.md) contract, and it now lives in its own repository:

**[github.com/ZacxDev/muster-clankmail](https://github.com/ZacxDev/muster-clankmail)**: setup,
keys and handle, the plugin token, configuration, pairing, the first message, day to day and
troubleshooting. Its image is `ghcr.io/zacxdev/muster-clankmail:<version>` (entrypoint: the
plugin itself). The protocol is [ZacxDev/clankmail](https://github.com/ZacxDev/clankmail)
(`SPEC.md`).

🔴 **The muster image no longer ships `/muster-clankmail`.** v0.246.0 and earlier
carried the plugin inside `ghcr.io/zacxdev/muster` (run with `--entrypoint /muster-clankmail`);
later ones do not. If you run it that way, switch to the plugin's own image before you upgrade
muster. Its configuration and `STATE_DIR` are unchanged, and it runs as the same non-root user
(`65532`).

What stays in muster, and is documented here:

- **Plugins on.** The server needs `MUSTER_PLUGINS=1` (which needs its database) and a chief
  agent, `v0.136.0` or later. Older servers do not route ClankMail threads.
- **The plugin needs the [`threads`](plugins.md#capabilities) capability.** muster's thread
  routing, its unrouted asks and the mail resume act on a plugin's messages only when it holds
  `threads`, whatever the plugin is named:
  [a reply on a thread a session started](plugins.md#a-reply-on-a-thread-a-session-started),
  [a message the chief does not act on](plugins.md#a-message-the-chief-does-not-act-on) and
  [resuming an ended session](plugins.md#resuming-an-ended-session). Tick **Threads** when you
  mint its token on `/plugins`, or **Turn on Threads** on its card; a pairing request may ask for
  it (`"capabilities": ["messages", "threads"]`). An existing plugin named `clankmail` was given
  `threads` by migration `0195`, so it behaves as before.
- 🔴 **Never give it `trusted_senders`.** A ClankMail handle is claimed on a hub anyone can
  register with, so a verified `<owner>/<handle>` there proves nothing about who that owner is to
  your deployment. `trusted_senders` would let whoever claims a name on
  `MUSTER_PR_MAIL_SENDERS` or `MUSTER_FLEET_REPORT_SENDERS` write pull-request review or
  fleet-report mail ([auth](auth.md#pull-request-review-mail)). A pairing request cannot ask for
  it; leave **Trusted senders** unticked.
- **Its name still matters to configuration that names it.** `MUSTER_ROUTE_RELAY_ALLOW` and
  `MUSTER_MAIL_RESUME_ALLOW` entries are `<user id>:<plugin name>:<sender>`
  ([configuration](configuration.md)), so an entry must use the name you minted it with (the
  plugin's own repository uses `clankmail`).
- **Approving replies** is muster's draft flow: each draft is a card on
  `/attention?tab=drafts` ([plugins](plugins.md#deciding-a-draft-from-your-own-session)).
- **Who can reach the chief key.** Anyone with `pods/exec` and `secrets` in the plugin's
  namespace, which under the default [provisioner RBAC](provisioner.md#kubernetes-rbac) includes
  muster-server's own service account. Run the plugin in a different cluster from muster, or add
  the admission policy described there.
