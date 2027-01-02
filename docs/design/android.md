# Design: a native Android app for muster

**Status: proposed; Phase 0 done; Phase 1 server in progress.** The
[Phase 0](#phase-0-spikes) spikes have run, on emulators and against a server,
and their results are folded in below ([Phase 0 results][p0]). Implemented in
muster so far: the push hardening (server change 21 and item 1: push sends
refuse redirects, and `MUSTER_PUSH_EXTRA_HOSTS` admits the operator's exact
push hosts, for paired phones only, re-checked at every send); the device
credential, pairing with the step-up key and its type and level (31's pairing
part), Account → Devices, the Phase 1 device routes, and the in-shell page
changes (server changes 4–6, 8–14, 24, 27, 29; see
[auth.md](../auth.md#paired-devices)); payload v2 for the existing events
and the silent `resolved` for Android devices, and the 4096-byte cap (server
changes 22a and 30; see [push.md](../push.md#paired-phones-payload-v2)). Built differently from the text below:
there is no `devices.revoked_at`, because every revocation deletes the phone.
Nothing for Phase 2 or later is implemented. The operator
decisions below are **decided**. Every other section is the recommended
design. Where this page states how muster works today, the code is the
authority (see [decisions.md](../decisions.md)). Where it states how Android,
UnifiedPush or a distribution channel behaves, it cites a public source with a
date, or the Phase 0 results file. Claims nothing confirmed are marked
**UNVERIFIED**. What Phase 0 could not measure (no physical phone) is listed
under [risks](#risks).

[p0]: https://github.com/ZacxDev/muster-android/blob/f652f3256bbe487e9babb467e5f509a41ef54068/docs/phase0-results.md
[p0-s3]: https://github.com/ZacxDev/muster-android/blob/f652f3256bbe487e9babb467e5f509a41ef54068/docs/phase0-results.md#s3-step-up-from-a-notification-action
[p0-s4]: https://github.com/ZacxDev/muster-android/blob/f652f3256bbe487e9babb467e5f509a41ef54068/docs/phase0-results.md#s4-device-credential-as-the-step-up
[p0-s7]: https://github.com/ZacxDev/muster-android/blob/f652f3256bbe487e9babb467e5f509a41ef54068/docs/phase0-results.md#s7-android-developer-verification-docs
[p0-s8]: https://github.com/ZacxDev/muster-android/blob/f652f3256bbe487e9babb467e5f509a41ef54068/docs/phase0-results.md#s8-obtainium-and-f-droid-index-v2-source
[p0-s9]: https://github.com/ZacxDev/muster-android/blob/f652f3256bbe487e9babb467e5f509a41ef54068/docs/phase0-results.md#s9-ntfy-measured-locally--source
[p0-s10]: https://github.com/ZacxDev/muster-android/blob/f652f3256bbe487e9babb467e5f509a41ef54068/docs/phase0-results.md#s10-muster--the-operators-ntfy-measured
[p0-s11]: https://github.com/ZacxDev/muster-android/blob/f652f3256bbe487e9babb467e5f509a41ef54068/docs/phase0-results.md#s11-lock-screen-privacy-measured
[p0-s12]: https://github.com/ZacxDev/muster-android/blob/f652f3256bbe487e9babb467e5f509a41ef54068/docs/phase0-results.md#s12-css-safe-area-insets-in-an-edge-to-edge-webview-measured
[p0-sum]: https://github.com/ZacxDev/muster-android/blob/f652f3256bbe487e9babb467e5f509a41ef54068/docs/phase0-results.md#summary-of-changes-the-spikes-imply-for-docsdesignandroidmd
[p0-app]: https://github.com/ZacxDev/muster-android/tree/f652f3256bbe487e9babb467e5f509a41ef54068
[p0-limits]: https://github.com/ZacxDev/muster-android/blob/f652f3256bbe487e9babb467e5f509a41ef54068/docs/phase0-results.md#what-did-not-run

## Summary

muster already ships as an installable PWA ([push.md](../push.md)). A PWA
cannot do what the operator wants from a phone: notification buttons that act,
inline replies, chat heads, home-screen widgets, and live status. This design
adds a **native Android app** in a **new, separate repository** (called *the
app repo* below), plus the server changes muster needs to serve it.

The design, in one line each:

- **Architecture:** a Kotlin + Jetpack Compose shell that hosts muster's
  existing htmx UI in a WebView, plus native modules for notifications,
  bubbles, widgets and live status. The web UI keeps updating from the server.
- **Push:** UnifiedPush with a self-hosted ntfy distributor. UnifiedPush
  endpoints are Web Push endpoints with VAPID, so muster's existing sender is
  reused. The server change is one operator-configured exact host in the
  push allowlist.
- **Auth:** a new **device credential**, minted from a signed-in WebView
  session, so "a token cannot mint a token" still holds. It is revoked by
  account disable, the session cutoff and Sign out everywhere, and it is
  listed on Account → Devices.
- **Step-up for native actions:** each privileged action runs in a small
  invisible activity: BiometricPrompt, then a signature over a single-use
  server challenge with a biometric-bound Keystore key registered at pairing,
  then the request, then `finish()`. From the lock screen the activity first
  asks the system to dismiss the keyguard, so a signed action there costs two
  touches. An inline reply cannot be biometric-gated, so the app holds the
  text and sends only after the same step-up.
- **Notifications:** MessagingStyle conversations per agent and per mirrored
  session, conversation shortcuts, a channel per event family, runtime
  POST_NOTIFICATIONS. A Live Update only for an agent run the user started;
  fleet status is a plain ongoing notification.
- **Chat heads:** the Bubbles API now. An always-on SYSTEM_ALERT_WINDOW
  overlay is a later, opt-in phase.
- **Widgets:** Jetpack Glance, updated from push.
- **Distribution:** sideloaded, signed APKs with a self-hosted update channel
  and an in-app updater. The package name and signing key are chosen now. No
  paid developer account: whether to register (free limited-distribution
  account) or stay unregistered is decided when verification is enforced in
  the operator's country.

## Goals

- Every operator must-have (below) works on a stock, sideloaded Android phone
  without Google Play services.
- No privileged action is weaker on the phone than in the browser. Every
  server-changing notification action is gated at least as strictly as the
  web route it mirrors, and most are stricter.
- muster's web UI stays the one UI. A UI change ships from the server, and only
  native modules need an APK.
- An attention notification is actionable as it stands: **it carries the
  question, its options and the suggested replies, on the lock screen too**
  (operator decision "Full text always", which replaced "WHO and WHERE, never
  WHAT"; [attention.md](../attention.md#what-is-in-it),
  [lock screen](#notifications)). Every other notification still says WHO and
  WHERE only.
- The server additions follow muster's existing rules: data per user under
  row-level security, nothing cached positively, every credential revocable on
  the next request.

## Non-goals

- An iOS app. Nothing here rules one out, but the native modules are
  Android-only.
- Google Play distribution, FCM, or any dependency on Google Play services.
- A rewrite of muster's screens in Compose. Only the bubble's chrome, the
  widgets and the pairing and settings screens are native.
- Always-on floating heads in the first release. They are
  [Phase 6](#phase-6-always-on-overlay-later-opt-in), later and opt-in.
- Passkey sign-in inside the shell in the first release. Password sign-in
  works without it, and it is the optional
  [Phase 7](#phase-7-asset-links-and-passkeys-in-the-shell-later-optional).
- An app-owned background service that watches agents.
- Action buttons in the **web** service worker. `web/static/sw.js` keeps
  rendering `actions: []` (see [reconciling the sw.js test](#reconciling-the-swjs-test)).

## Operator decisions

- **Must-haves:**
  - actionable notifications. The option the operator selected read:
    "Actionable notifications: inline reply (type into the notification),
    Send now / Approve / Cancel buttons — gated by a biometric step-up";
  - overlay chat heads;
  - home-screen widgets and live status.
- **Step-up on the phone is one rule:** every state-changing action is signed
  with the biometric-bound key, refusals included. The operator chose biometric
  gating, and one rule is simpler than mirroring the web's per-route gates
  ([which actions are gated](#which-actions-are-gated)). Inline replies use the
  held-reply flow ([inline reply](#inline-reply)).
- **Chat heads: Bubbles now, an overlay as an opt-in later.** The operator
  accepted the Bubbles API in place of always-on chat heads for the first
  release. An always-on SYSTEM_ALERT_WINDOW overlay, which a sideloaded app
  may hold, is a later opt-in
  [Phase 6](#phase-6-always-on-overlay-later-opt-in).
- **Distribution:** private sideload for now, with self-hosted over-the-air
  updates. No Play Store.
- **No paid developer account.** The operator declined the $25 full account.
  Developer verification is handled with the free limited-distribution account
  or by staying unregistered, chosen at enforcement
  ([developer verification](#-android-developer-verification)).
- **Push transport:** whichever the research recommends. It recommends
  UnifiedPush with self-hosted ntfy ([push design](#push-design)).
- **Deliverable:** this design doc in muster. The app's code lives in a new
  repository.

## Sources and notation

Research was done for this design, mostly from developer.android.com,
firebase.google.com, unifiedpush.org, docs.ntfy.sh, f-droid.org and the
Android Developers Blog. Each claim carries its source:

- **(updated YYYY-MM-DD)** is the page's own "last updated" date;
- **(accessed 2026-10-20)** means the page showed no date;
- **(Phase 0, Sn)** means spike Sn measured it, or read it from source, as
  recorded in the [Phase 0 results][p0];
- **UNVERIFIED** means nothing confirmed the claim.

Most pages were read through a summarising fetcher. Two summaries of the
Live Update page disagreed; a later reading of the page settled it (spike S5,
closed). The full source list is at the [end](#sources).

## Architecture

### Options compared

| option | actionable push | bubbles | widgets / live status | reuses muster's UI | UI updates | native work | verdict |
|---|---|---|---|---|---|---|---|
| **TWA** (Bubblewrap) | ✗ from web; the web Notification API has no RemoteInput or BubbleMetadata | ✗ | only through a separate native path with its own auth, since the host app cannot read the web session's cookies | ✓ | server | hand-maintained: `bubblewrap update` overwrites added files | ✗ |
| **Capacitor** | custom Kotlin plugin (inline reply is iOS-only in the stock plugin) | custom plugin | custom plugin | only by loading a remote URL, which its docs call "not intended for use in production" | server (remote) or APK (bundled) | the same Kotlin as the shell, plus a JS toolchain; the stock push plugin needs FCM | ✗ |
| **Kotlin + Compose shell, WebView, native modules** | ✓ native | ✓ native | ✓ Glance, ProgressStyle | ✓ | server; native modules by APK | medium | **recommended** |
| **Fully native Compose** | ✓ | ✓ | ✓ | ✗ rewrite every screen | APK for every change | highest | ✗ |
| **Compose Multiplatform / KMP** | ✓ (Android code) | ✓ (Android code) | ✓ (Android code) | ✗ rewrite | APK | highest; pays off only for a later iOS app | ✗ |
| **React Native, Flutter** | via native modules | via native modules | via native modules | ✗ rewrite | APK (or code push) | high, plus a third-party runtime | ✗ |

The reasons for the shell:

1. Every must-have is native-only whichever wrapper is picked, so a wrapper
   saves no native work.
2. The shell keeps muster's htmx UI and its server-side updates.
3. A WebView runs service workers like Chrome, so muster's offline shell works.
4. Sign-in in the WebView is muster's own sign-in page. The password works
   there unchanged; passkeys there are an optional later item (Phase 7).
5. No third-party JS runtime to keep current.

### The shell

- **One origin.** On first run the app asks for the muster server URL (an
  `https://` origin). The app repo carries no deployment's address. The
  WebView may navigate only on that origin; any other link opens in a Custom
  Tab.
- **WebView hardening:** `setAllowFileAccess(false)`, no
  `addJavascriptInterface`, and a bridge only through
  `WebViewCompat.addWebMessageListener` with `allowedOriginRules` naming the
  exact origin, never `*`.
- **The bridge carries four design messages, plus the app's own
  `touch-start`:** the pairing code (below), "open the app's notification
  settings", "request POST_NOTIFICATIONS", and the theme; then `touch-start`,
  which the app's pull-to-refresh script sends (next item). It never carries
  a credential from the app to the page. The listener's JavaScript object is
  named `musterApp` (`ui.AppBridgeName` in muster), and each message
  is a JSON string. The server's pages send two today, from Account → Devices:
  `{"type":"pair","code":…,"expires_at":…}` and
  `{"type":"open-notification-settings"}`. The object's presence is also how a
  page knows it is in the shell, to hide **Enable notifications** and
  **Install**.
- **`touch-start`: pull to refresh (muster-android #9).** This fifth message
  arrives on the same bridge, but muster's pages do not send it. The app's own
  document-start script (`PullProbeScript`) sends it. The app installs that
  script with `WebViewCompat.addDocumentStartJavaScript`, with
  `allowedOriginRules` set to the paired origin exactly, and it runs in the main
  frame only. At every one-finger `touchstart` it posts:

  ```json
  {"type":"touch-start","doc":"k3x9q2","seq":3,"doc_top":0,"inner_top":null,"owner":"page","editing":false}
  ```

  - `doc` is a random id for this document, `[0-9a-z]{1,16}`.
  - `seq` counts the gestures that started in this document, from 1. A
    gesture starts at a `touchstart` with no finger already down.
  - `doc_top` is the document's scroll offset plus `visualViewport.offsetTop`,
    in whole CSS px, rounded up.
  - `inner_top` is the largest `scrollTop` among the vertical scrollers between
    the touch target and the document. A vertical scroller here is an element
    whose `overflow-y` scrolls and whose content is taller than it is. The
    value is `null` when there are none.
  - `owner` is `overlay` when the finger is inside a fixed-position element or
    a dialog (`dialog[open]`, `[role=dialog]`, `[role=alertdialog]`,
    `[aria-modal=true]`), or when a modal `<dialog>` is open. It is `gestures`
    when an element on the way up takes its own vertical drags: a
    `touch-action` other than `auto` or `manipulation` that lacks `pan-y`, or
    an `.xterm`. Otherwise it is `page`.
  - `editing` is true when the focused element is a non-empty text field. The
    script reads the field's text to take its length, but only the boolean is
    sent: the text never leaves the page.

  The message carries geometry, a count and one boolean. It carries no text,
  no URL and nothing typed, and the app sends nothing back. `BridgeMessage`
  re-checks the origin and the main frame, and refuses a message whose fields
  do not have exactly these types. How the app uses it (matching a message to
  its gesture, when a pull reloads the page, the spinner) is documented in
  muster-android: the "Pull to refresh" entry in its README, and `PullGate` /
  `ShellRefreshLayout` in `feature/shell`.

  **What this couples to in muster:**
  - the route paths where a pull never refreshes, which the app matches on the
    URL: `/agents/{name}/terminal`, `/mirror/terminal` and `/mirror/view`;
  - the `xterm` class on the terminal;
  - inner scrollers (such as `#chat-log`, `overflow-auto`) that scroll with
    `overflow-y`;
  - overlays (sheets, menus, the open sidebar) that are fixed-position, and
    dialogs that use `<dialog>` or one of the dialog roles above;
  - `touch-action: manipulation` on `.press` (`web/css/input.css`), which the
    script treats as the page's own scrolling.

  If a route, the terminal's markup, or an overlay's positioning or role is
  changed, pull to refresh can fire on a page or an overlay that owns its
  drags. No muster test pins this coupling.
- **No Web Push in the WebView.** WebView has no PushManager, so the page must
  not offer **Enable notifications** inside the shell. The page feature-detects
  PushManager, and in the shell it points to the app's own settings instead.
- **Cookies stay in the WebView.** The native modules never read the session
  cookie through CookieManager. They use the device credential.
- **Back and insets:** predictive back (default at targetSdk 36) maps to
  WebView history through `OnBackPressedCallback`. Edge-to-edge is mandatory at
  targetSdk 36. **The native shell pads for insets, not the page:** it applies
  the system-bar, display-cutout and IME insets as padding on the WebView's
  container, and the container **consumes** the insets it pads for, so they
  are not passed on to the WebView as well. Inside a WebView, CSS `env(safe-area-inset-*)` is defined but
  reads 0 px on every side (measured on WebView 124 and 133, where the real
  insets were 51.8 dp top and 24 dp bottom), so a page that pads itself draws
  under the status bar. A newer WebView that does report `env()` then reports
  0 inside the padded, inset-consumed view, so nothing is padded twice
  ([Phase 0, S12][p0-s12]).

### What lives where

| surface | built with | data from |
|---|---|---|
| Every muster page | the WebView | muster, with the session cookie |
| Notifications, actions, inline reply | native | the push payload, then `/api/device/*` |
| A bubble's expanded view | a native activity hosting a WebView on muster's compact chat page | muster, with the session cookie |
| Widgets | Glance | the last push-delivered state, in DataStore |
| Live status | native notification | the push-delivered state |
| Pairing, server URL, updates | Compose | `/api/device/*`, the update channel |

## Push design

### Comparison

| option | delivery under Doze | battery | server change | Google dependence |
|---|---|---|---|---|
| FCM | high priority wakes the device; high-priority messages that show no notification are deprioritised | lowest (shared Play services socket) | a second sender (FCM HTTP v1) and a Google service-account secret | Firebase project and Play services |
| **UnifiedPush, self-hosted ntfy** | the distributor holds a foreground-service socket and survives Doze | ntfy claims about 0–1 % per 17 h | one allowlist host, a device kind | none |
| Web Push in the WebView | impossible: WebView has no PushManager | — | — | — |
| an app-owned socket | needs a foreground service, the same permanent notification as ntfy | about the same as ntfy | a new protocol | none |

**Recommendation: UnifiedPush, with a self-hosted ntfy as the distributor.**

- Since UnifiedPush's Android spec 3.0, endpoints are Web Push endpoints:
  RFC 8291 encryption and RFC 8292 VAPID are required. muster's sender
  (`webpush-go`, aes128gcm, VAPID, `Urgency`) sends to them unchanged.
- The payload is encrypted end to end, so the ntfy server sees ciphertext.
- ntfy is a single binary that the operator can run beside muster. A
  self-hosted ntfy always uses "instant delivery", a foreground-service socket,
  which costs one permanent notification in the ntfy app.
- No Google account, no Firebase project, no Play services.
- The app uses `org.unifiedpush.android:connector` (3.3.5, Apache-2.0). An
  embedded-FCM distributor exists as a fallback. It needs no Firebase project
  (v3.1.0, read from source), but it needs Play services on the phone, which
  the goals exclude, so this design does not ship it ([Phase 0, S9][p0-s9]).
- The ntfy app holds its socket in a `specialUse` foreground service, so
  Android 15's 6-hour `dataSync` cap does not apply to it (Phase 0, S9,
  source). Its battery figure is still ntfy's own claim.

### 🔴 Only decrypted pushes are trusted

ntfy's `up*` topics are written anonymously (the access rule UnifiedPush needs
is `up*` write-only for everyone), so anyone who learns a phone's endpoint URL
can publish to it. The connector hands the app every message as
`PushMessage(content, decrypted)`, including ones it could not decrypt.

**ntfy does not enforce VAPID on `up*` topics** (Phase 0, S9: measured on a
local ntfy 2.31.0 and on a deployed one; a publish with no `Authorization`
header, or with a bogus VAPID header, gets 200; ntfy's auth code accepts only
`Basic` and `Bearer` and treats anything else as anonymous). VAPID therefore
authenticates nothing at the distributor, and **the decrypted-only rule below
is the ONLY sender check. It is load-bearing, not defence in depth.** So:

- The app registers with muster's VAPID public key:
  `UnifiedPush.register(…, vapid = <key>)`, where the key comes from
  `GET /api/device/config`, because UnifiedPush requires it and a distributor
  that does check VAPID can use it. ntfy does not, so it is not relied on.
- **The app drops every message with `decrypted == false`**, before it
  parses anything. A message that decrypts was encrypted to this
  subscription's keys (RFC 8291), which only the phone and muster hold. A
  test in the app repo feeds an undecryptable message and checks that
  nothing is drawn and no state changes.
- ntfy also ignores the `Topic`, `Urgency` and `TTL` headers on publish
  (S9, source), so the Web Push `Topic` header, once considered for replacing
  an undelivered `status` push, is dropped. muster coalesces `status` on its
  own side instead.
- **A widget changes only by what the app reads from muster** (`GET
  /api/device/state`), never by what a push says. **As built**, no push carries
  a state delta: a `status` push only says "read it again", and one the app
  cannot decrypt is dropped like any other.
- The app still treats a decrypted payload as a hint: an action's target is
  re-read from muster before anything is shown as actionable, and muster
  re-checks everything when the action arrives.

### What muster changes

Today `AllowedPushService` (`internal/push/store.go`) admits only browser push
services, by host: FCM, Mozilla autopush, Apple and WNS, on `https` with the
default port. It is an allowlist because the endpoint is a URL a member chooses
and muster then POSTs to; without it, `fail_count` and `last_ok_at` would be a
reachability oracle for anything the pod can reach. An ntfy endpoint is
refused today.

The change:

1. **An operator-configured host list**, `MUSTER_PUSH_EXTRA_HOSTS`: exact host
   names, no suffixes, no wildcards. Empty by default, so nothing changes until
   the operator sets it. The `https`-only, default-port rule stays, so the
   ntfy server must be served on 443.
2. **Push sends refuse redirects.** Today `NewWebpushPusher`
   (`internal/push/push.go`) builds an `http.Client` with no `CheckRedirect`,
   so a send follows up to 10 redirects to **any** host, and the host
   allowlist checks only the first request. The change sets
   `CheckRedirect` to return `http.ErrUseLastResponse` and counts any 3xx as
   a failed send. This applies to every push, browser hosts included, and it
   is what makes the allowlist bound what muster connects to.
3. **No address check on the operator host.** UnifiedPush's server guidance
   says a server "should reject push endpoints that resolve to non-global IP
   addresses". That guards a server that accepts *any* host a member names.
   Here, with redirects refused, the exact-host allowlist bounds where a push
   can go: a member chooses only the path on a host the operator named. An
   address check would also refuse an in-cluster ntfy whose name resolves to a
   private address under split-horizon DNS, which is a reasonable deployment.
   So the operator host uses the same client as the browser hosts. Spike S10
   measured that no split horizon is involved in practice: from inside the
   deployment, the operator's push host resolves through public DNS to the
   same addresses the phone uses, and an anonymous `up*` POST on `https`/443
   gets 200 ([Phase 0, S10][p0-s10]). `MUSTER_PUSH_EXTRA_HOSTS` is that host's
   name, exactly.
4. **A test push on registration.** As UnifiedPush recommends, a new device
   endpoint is accepted only after muster has sent it a VAPID test push and got
   a 2xx response. Phase 0 found one more reason to keep it: an edge in front
   of ntfy can block some client user agents (S10), and without a test push a
   rule change there would fail silently.
5. **A size cap on Android pushes.** ntfy accepts an `up*` message over its
   message-size limit with 200 and **silently truncates** it to the limit;
   the phone then cannot decrypt it, and the message vanishes with no error
   anywhere ([Phase 0, S9][p0-s9], measured at the default). That limit is
   ntfy's `message-size-limit`, **4096 bytes by default and configurable**;
   the deployed server's value was not measured. muster does not depend on
   it: it uses a fixed 4096-byte cap, which holds under the default and under
   any larger setting. So muster **refuses to send an `android`
   push whose encrypted body is over 4096 bytes**, with a test that an
   over-budget payload is refused. The aes128gcm overhead (an 86-byte header,
   a 1-byte padding delimiter and a 16-byte tag) leaves a plaintext budget of
   3993 bytes, and payload v2 is sized well under it. This is a Phase 1
   server item (server change 30). **As built:** muster's sender pads every
   push to one 4096-byte record and refuses a larger plaintext itself, so its
   bodies never exceed ntfy's default; the cap's own value is that an
   over-budget payload is refused before sending, named `oversize`, rather
   than surfacing as an encryption failure against the phone.
6. **A device kind** on each subscription (`browser` or `android`), so native
   devices get payload v2, the native-only events, and the silent `resolved`
   withdrawal that Safari subscriptions are spared today. Payload v2 for the
   existing events, and the silent `resolved`, ship in Phase 1; the
   native-only events come with the phases that use them.

### Payload v2

Native devices get the browser notification's own lines, plus ids and, for
an ask, its chips:

```json
{"v": 2, "type": "attention", "id": "ask-41", "tag": "attention-ask-41",
 "title": "worker-7 is asking",
 "body": "Deploy the importer now?\nOptions: deploy now · wait until Monday",
 "url": "/asks/open/ask-41",
 "ask": {"id": 41, "options": ["deploy now", "wait until Monday"],
         "suggestions": ["Wait until Monday, after the backup"]},
 "update": true}
```

- `title` and `body` are the browser's own lines, cut to 100 and 200
  characters on a character boundary — the app's own `MAX_TITLE`/`MAX_BODY`,
  so it cuts nothing more. **For an ask and a held question they carry the
  WHAT** — the question and its options — on the lock screen too (operator
  decision "Full text always", which replaced "Summary only — WHO and WHERE,
  never WHAT" for them; [attention.md](../attention.md#what-is-in-it)). A waiting
  session and every other event still say WHO and WHERE only. The app draws
  the body whole with `BigTextStyle` (muster-android #16, `7af3250b7`, first
  in v0.1.5; still so at v0.4.0), so the options line shows once the
  notification is expanded.
- `ask` (an attention ask only): the ask's id, the asker's options and the
  suggested replies, at most three of each, each whole (a longer one than 140
  characters is left out, never cut; one a secret scan would redact is left
  out too). When the suggestions arrive after the first push, the same tag is
  pushed again with `"update": true`: the app should replace the notification
  without alerting again (`setOnlyAlertOnce(true)` for it). The app does both
  (muster-android #16, `7af3250b7`, first in v0.1.5; still so at v0.4.0): it
  draws the options as buttons plus Dismiss, at most three in all, never a
  suggestion (`AndroidNotifier.kt:104-110`, `AskPush.buttons()`,
  `MAX_BUTTONS = 3`), each pointed at the step-up activity (`MusterApp.kt:120`),
  and posts with `onlyAlertOnce(p) = p.update`, so the re-push does not alert
  again.
- `actions` names action ids, from the app's fixed table
  ([action ids](#action-ids)). The app maps each id to a fixed button and a
  fixed `/api/device/actions/*` route, so the server cannot make the app POST
  to an arbitrary path.
- `conv` is the conversation key (Phase 3; not sent yet). **There is no
  `state`**: a delta could be lost or arrive out of order, and would put names
  in every push, so the app reads the whole summary instead.
- Anything longer (a draft, the last messages of a conversation) is fetched
  after delivery with the device credential ([notifications](#notifications)).
- **Size: a fixed 4096-byte cap on the encrypted body.** ntfy truncates a
  body over its `message-size-limit` silently, with 200; that limit is 4096
  bytes by default and configurable, and the deployed value was not measured
  ([Phase 0, S9][p0-s9]). muster's cap is fixed at the default. Payload v2's title and body fit
  under it even at their bounds with every character escaped; an ask's chips
  are dropped, suggestions first, then options, before a push would not fit.
  muster refuses a larger Android push rather than send one ntfy would
  truncate (server change 30).

New event types, sent to `android` devices only:

| event | when | notes |
|---|---|---|
| `message` | a dispatched agent replied, or a mirrored Claude Code session finished a turn | feeds conversation notifications and bubbles |
| `queue` | a window's send queue changed | feeds the queued-messages notification with **Send now** and **Cancel** |
| `status` | the phone's own summary changed | **built**: silent, no content, only to a phone that registered `status-v1`; coalesced to at most one per device per 30 s, the last change always followed by one ([push.md](../push.md#the-silent-update-signal)) |

## Auth and step-up design

### What muster has today

- Browser sessions are HttpOnly, Secure cookies. In gotrue mode only the
  browser listener serves them ([auth.md](../auth.md)). The reverse holds too:
  in gotrue mode the browser listener refuses the shared hook and service
  tokens and admits only personal `mst_` tokens on the `/api/` tier
  (`refuseSharedTokenOnBrowserListener` in `internal/api/auth.go`).
- `mst_` personal tokens act as their user, are minted only in a browser, and
  cannot mint another token. Revocation and disable are read on every call.
- Step-up freshness is the sign-in time of **the session presented**
  (`amr` in gotrue mode, the cookie's issue time in password mode), inside
  `MUSTER_STEPUP_WINDOW` (default 12 h). "Freshness belongs to one browser
  session, never to the user"
  ([decisions.md](../decisions.md#step-up-twelve-hours-per-browser-session)).
- A queued message's step-up is decided when it is queued, and re-checked from
  the stored row when it is sent
  ([sending-and-step-up.md](../sending-and-step-up.md#queue-send-when-claude-code-is-idle)).

A notification action has no browser session, so none of this applies as is.

### The device credential

- **A new credential kind**, `mdv_…`, one per paired phone. It is opaque, only
  its sha256 is stored, and it is shown to the app once.
- **It is confined to `/api/device/*`.** Every other route refuses it, as
  every other route refuses a plugin's `mpl_` token. A stolen device
  credential therefore cannot use the rest of the API. What it can read there
  is listed in [decisions.md](../decisions.md#a-paired-phone-reads-a-short-summary-with-its-credential-alone).
- **Which listener.** The phone reaches muster through the public edge, which
  is the browser listener in gotrue mode, and that listener admits only `mst_`
  on `/api/` today. So the device tier is admitted on the browser listener
  **for `/api/device/*` only** (server change 29); the shared tokens stay
  refused there. In password mode there is one listener and nothing changes.
- **Minted from a signed-in session.** A page in the WebView calls
  `POST /account/devices/pair` with its session cookie. Any valid signed-in
  session may call it, however long ago it signed in. **Operator decision:**
  there is no recent-sign-in window for pairing. Pairing used to ask for a
  sign-in from the last five minutes, the rule for adding a passkey; the
  operator removed it as an arbitrary requirement. What still gates the route
  is a real browser session; a machine token, the hook token or a device
  credential never reaches it. In gotrue mode expired, signed-out and cut-off
  sessions are refused, and the session's sign-in time is stored as the
  phone's `paired_signin_at`, so Sign out everywhere and the session cutoff
  still cut the phone off. In password mode the session is a stateless 30-day
  cookie with no Sign out everywhere: Sign out clears only that browser's
  cookie, so a copied cookie can still pair a phone until it expires, and such
  a phone is cut off only by Remove on Account → Devices. It returns a one-time pairing code
  (single use, 60 s, stored as a hash). The page hands the code to the app over
  the bridge, and the app redeems it at `POST /api/device/pair` for the
  credential.
- **The push host is checked at pairing.** The UnifiedPush endpoint's host is
  whatever default server the ntfy app is set to, and with none set ntfy falls
  back to its public server ([Phase 0, S10][p0-s10], from ntfy-android's
  source). muster would refuse that endpoint, which is safe, but the user
  would see only "push registration failed". So before registering, the app
  compares the endpoint's host with the operator's push host from
  `GET /api/device/config`, and if they differ it tells the user to set
  ntfy's default server to the operator's push host. A device credential cannot ask for a pairing code, so "a token
  cannot mint a token" still holds.
- **Revocation, read on every request, nothing cached:**
  - the user removes the device on Account → Devices, or the app unpairs;
  - the account is disabled;
  - the pairing session's sign-in is at or before the account's session
    cutoff (moved by a disable or a password reset);
  - the pairing session's sign-in is at or before the account's latest
    **Sign out everywhere** (gotrue mode only). This one is a **recommendation** of this design,
    not an operator requirement: it is what that button is expected to mean.
    It is stricter than `mst_` tokens, which Sign out everywhere does not
    revoke today. A phone is a session-like thing, and "everywhere" should
    include it. It gets its own [decisions.md](../decisions.md) note (server
    change 25).
- **Account → Devices** lists each device: its name, app version, when it was
  paired, when it was last seen, whether push is registered, and its step-up
  key type (biometric, biometric or PIN, or none: read-only). Each has a
  **Remove** button. The 20-device limit per owner that push subscriptions
  already have applies here too.
- **On the phone** the credential is stored in DataStore, encrypted with
  AES-GCM under a Keystore key. `EncryptedSharedPreferences` is deprecated.
  Tokens are excluded from Auto Backup.

### The step-up key

At pairing the app generates a second key, **in Phase 1**, so every paired
phone has one before the signed actions of Phase 2 exist: an EC P-256 signing
key in the Android Keystore with

- `setUserAuthenticationRequired(true)`;
- `setUserAuthenticationParameters(0, AUTH_BIOMETRIC_STRONG)`: a fresh
  biometric on **every** use;
- `setInvalidatedByBiometricEnrollment(true)`: enrolling a new fingerprint or
  face destroys the key.

The public key is sent with the pairing request and stored on the device row.
If the key is invalidated, the app shows "Re-confirm this phone", which sends
the user to a fresh pairing in the WebView.

**Phones without a strong biometric** ([open question](#open-questions) 3,
now decided). Phase 0 measured the alternative, a key with
`AUTH_BIOMETRIC_STRONG | AUTH_DEVICE_CREDENTIAL` and timeout 0
([Phase 0, S4][p0-s4]; on the emulator's software keys only, hardware
behaviour expected but not measured). It works: a phone with a PIN and no biometric can
create it and sign with the PIN on every use. But it is weaker in two ways.
Anyone who knows the PIN can sign. And it is **not invalidated when a new
fingerprint is enrolled**: the platform reports `invalidatedByEnroll=false`
for it even when `setInvalidatedByBiometricEnrollment(true)` was requested,
and the key kept signing after a second fingerprint was enrolled. So anyone
with the PIN can enrol their own finger without triggering "Re-confirm this
phone". The coordinator's decision:

- **The default requires a biometric-only, hardware-backed key** (the key
  above). A phone that cannot make one pairs **read-only**: notifications and
  widgets, no actions.
- **Allowing PIN keys is a muster policy setting, off by default.** With it
  on, a phone without a strong biometric may register a biometric-or-PIN key.
  The app never falls back from one kind to the other silently.
- **The key type is recorded at pairing** (`biometric` or
  `biometric_or_credential`, plus its Keystore security level), **shown on
  Account → Devices**, and checked on every signed action: with the policy
  off, a signature from a `biometric_or_credential` key is refused.
- **Pairing refuses a software-only key.** The app reads
  `KeyInfo.securityLevel` and reports it; muster refuses `software`. (On an
  emulator every key is software, so Phase 0 could not measure hardware
  backing. Until [key attestation](#recommended-improvements) is built, the
  server trusts the app's report.)

### A gated action, step by step

```mermaid
sequenceDiagram
  participant N as Notification
  participant A as Invisible activity
  participant K as Keystore
  participant M as muster
  N->>A: tap "Send now" (PendingIntent.getActivity)
  opt the phone is locked
    A->>A: requestDismissKeyguard(), wait for onDismissSucceeded
  end
  A->>M: POST /api/device/challenge {action, target, text_sha256}
  M-->>A: nonce (single use, 2 min)
  A->>K: BiometricPrompt with CryptoObject(Signature)
  K-->>A: signature over the challenge
  A->>M: POST /api/device/actions/... {nonce, signature, …}
  M->>M: verify signature, re-check device, account, cutoff, sign-out
  M-->>A: result
  A->>N: update or cancel the notification, finish()
```

- **The activity** is a translucent `FragmentActivity` with no UI of its own,
  started straight from the notification's `PendingIntent.getActivity`. On
  targetSdk 31+ an activity cannot be started from a receiver or service that a
  notification launched (the trampoline rule), and BiometricPrompt needs a
  FragmentActivity or Fragment. Phase 0 confirmed the activity is required,
  and found that the block is **silent**: on API 35 and 36 the receiver's
  `startActivity` returns without an exception and only a system log line
  says it was blocked ([Phase 0, S3][p0-s3]). A receiver-based action would
  ship broken with no error, so **Phase 2 adds an instrumented test that every
  action PendingIntent is `getActivity` straight to the step-up activity.**
- **From the lock screen, dismiss the keyguard first.** Phase 0 measured (on
  software keys; hardware expected, not measured) the
  flow above failing on a locked phone: the system starts the activity behind
  the keyguard, and the prompt is cancelled (BiometricPrompt error 5,
  "Authentication canceled") within about 100–150 ms, so the finger only unlocks
  the phone and nothing is signed ([Phase 0, S3][p0-s3]). So when
  `KeyguardManager.isKeyguardLocked` is true, the activity calls
  `requestDismissKeyguard()` and shows BiometricPrompt only in
  `onDismissSucceeded`. If the dismiss is cancelled, the activity finishes and
  leaves the notification as it was. This costs **two touches** from the lock
  screen (the unlock, then the per-use key's own authentication, which a
  timeout of 0 makes unavoidable), and the app says so.
- **`setAuthenticationRequired(true)` is not a fix and not a gate.** Phase 0
  measured it making no difference on a locked phone: the system still starts
  the activity before the unlock, and the prompt is still cancelled. The design
  does not rely on it.
- **The challenge** is bound to the device, the action, the target id and, for
  a message, the sha256 of the exact text. It is single use, expires after
  2 minutes, and lives in the database so it holds across a rolling update.
- **The server** verifies the signature against the stored key, re-reads the
  device, account, cutoff and Sign out everywhere state, marks the nonce used,
  and performs the action in the same handler as the cookie route, under the
  owner's own principal. A failure says why, and the app shows it in the
  notification.
- **Freshness is per action.** A verified signature counts as a sign-in at the
  moment of verification, so the device route can hand the existing handlers a
  step-up time through the same context value the session routes use. This is
  stricter than the 12-hour window, and it is a **new freshness source**, which
  needs its own [decisions.md](../decisions.md) entry when it is built.
- **Password mode** works the same way for step-up: pairing needs a fresh
  cookie, and the signature is the freshness. Revocation differs: Sign out
  everywhere exists only in gotrue mode, so in password mode a device is cut
  off by removing it on Account → Devices.

### Inline reply

The design delivers the RemoteInput result to a BroadcastReceiver, so a
reply does not open an activity over whatever the user is doing. (The reply
PendingIntent could target an activity instead; that would allow a prompt at
once but loses the inline experience.) There is no biometric on that path,
and the text may not even have been typed by the user: a notification
listener or a paired wearable can fill RemoteInput too. So:

1. The app keeps the reply **on the phone**, encrypted, and replaces the
   notification with a held-reply notification with a **Confirm and send**
   action and a **Discard** action. It **shows the exact held text only while
   the phone is unlocked**, under the same rule as every other notification
   ([lock screen](#notifications)); while locked it says only "Reply held for
   <WHO>". A private version alone would not do: on a phone set to show all
   notification content, the lock screen shows it ([Phase 0, S11][p0-s11]).
2. **Confirm and send** runs the gated flow above, with the text's sha256 in
   the challenge, and **the BiometricPrompt's description repeats the exact
   text** (truncated with a visible marker when long, with **Discard** offered
   instead of sending a text the user cannot fully see). The hash binding means
   something only because the user sees what they approve.
3. The confirmed reply goes to the route its conversation uses: an agent's
   send, an ask's answer, or a mirrored window's **queue**. For a mirrored
   window it is queued, never pasted at once, so it waits for idle like any
   queued message.

This matches muster's rule that "step-up for a queued message is decided when
you queue it": the confirmed step-up **is** the queueing act, and the queued
row records the signature's time as its step-up time. The server never holds
unconfirmed text, so a phone lost with a held reply loses only that reply.

A server-held queue of unconfirmed replies was considered and rejected: it
adds a table, and it would put text on the server that the user never
confirmed.

### Which actions are gated

| action | web route today | web gate | native gate |
|---|---|---|---|
| Send now | `POST /send-queue/{id}/send-now` | fresh sign-in (12 h) | biometric signature |
| Cancel a queued message | `POST /send-queue/{id}/cancel` | none | biometric signature |
| Approve a reply draft | `POST /plugins/drafts/{id}/approve` | fresh sign-in (12 h) | biometric signature |
| Reject a reply draft | `POST /plugins/drafts/{id}/reject` | none | biometric signature |
| Answer an ask (option or text) | `POST /asks/asks/{id}/answer` | none | biometric signature |
| Dismiss an ask | `POST /asks/asks/{id}/cancel` | none | biometric signature |
| Message an agent | `POST /agents/{name}/send` | none | biometric signature |
| Queue into a mirrored window | `POST /send-queue` | fresh sign-in (12 h) | biometric signature |
| Approve a connector request | `POST /ui/connector-requests/{id}/approve` | fresh sign-in (12 h) | biometric signature |
| Deny a connector request | `POST /ui/connector-requests/{id}/deny` | none | biometric signature |

**Decided by the operator: one rule. Every action that changes server state
is signed.** The operator chose biometric gating for the phone's actions, and
one rule is simpler than mirroring the web's per-route gates. It is stricter
than the web, where refusing (Cancel, Reject, Dismiss) needs no fresh sign-in
because "refusing to send is never the risky direction". On a phone a lost
device credential is the threat, and a single rule leaves nothing to get wrong
per action.

### Action ids

**The app defines these wire ids, muster's payload v2 must use these exact
strings, and server change 26's route-ledger test checks against this
table.** Each id names exactly one route, so the same verb on two routes
cannot clash. The app refuses the bare verbs (`cancel`, `answer`, `approve`)
([app repo, merged at `f652f32`][p0-app]).

| wire id | route |
|---|---|
| `queue_send_now` | `/api/device/actions/send-queue/{id}/send-now` |
| `queue_cancel` | `/api/device/actions/send-queue/{id}/cancel` |
| `session_queue` | `/api/device/actions/send-queue` |
| `ask_answer` | `/api/device/actions/attention/asks/{id}/answer` |
| `ask_dismiss` | `/api/device/actions/attention/asks/{id}/cancel` |
| `draft_approve` | `/api/device/actions/plugins/drafts/{id}/approve` |
| `draft_reject` | `/api/device/actions/plugins/drafts/{id}/reject` |
| `agent_send` | `/api/device/actions/agents/{name}/send` |
| `connector_approve` | `/api/device/actions/connectors/requests/{id}/approve` |
| `connector_deny` | `/api/device/actions/connectors/requests/{id}/deny` |

### The signed ask actions, as built

The first signed actions muster serves are an ask's: `ask_answer` and
`ask_dismiss` (Phase 2). A connector request's `connector_approve` and
`connector_deny` follow the same contract
([below](#the-signed-connector-actions-as-built)); the other ids in the table
above are not routed yet. `GET /api/device/config`'s `features.actions` is
true where the asks are served, and a push offers only ids that are routed.
This is the whole contract the app builds against.

**1. The notification (payload v2 for an `attention` ask).**

```json
{"v": 2, "type": "attention", "id": "ask-41", "tag": "attention-ask-41",
 "title": "chief is asking",
 "body": "Ship the migration tonight?\nOptions: ship it · wait for Monday",
 "url": "/asks/open/ask-41",
 "ask": {"id": 41, "options": ["ship it", "wait for Monday"],
         "suggestions": ["Wait for Monday, until the backup is verified"]},
 "actions": [
   {"id": "ask_answer", "target": "41", "option": 0},
   {"id": "ask_answer", "target": "41", "option": 1},
   {"id": "ask_answer", "target": "41", "suggestion": 0},
   {"id": "ask_answer", "label": "Answer", "target": "41", "input": true},
   {"id": "ask_dismiss", "label": "Dismiss", "target": "41"}],
 "update": true}
```

- `actions` lists every option, then every suggestion, as an `ask_answer`
  that names its chip **by index** — `option: i` is `ask.options[i]`,
  `suggestion: i` is `ask.suggestions[i]` — whose text is both the button's
  label and the exact answer to send (each chip's text is in the push once, so
  the buttons cost the chips no room); then the inline-reply `ask_answer`
  (`input: true`: the user types the text, through the [held reply](#inline-reply));
  then `ask_dismiss`. Only the last two carry a `label`. The app picks which to show as buttons (Android shows at
  most three) and may show the rest as chips in an expanded view. `target` is
  the ask's id, the route's `{id}`.
- `update: true` arrives on the second push of the same tag, when the
  suggestions are ready: replace the notification without alerting again.
- A payload that would not fit in 4096 bytes drops the suggestions (and their
  actions), then the options (and theirs); `Answer` and `Dismiss` always stay.
- A `resolved` push with the same tag withdraws it.

**2. The challenge.** On a tap, after the keyguard is dismissed:

```
POST /api/device/challenge          (Authorization: Bearer mdv_…)
{"action": "ask_answer", "target": "41", "text_sha256": "<64 lowercase hex>"}
→ 200 {"nonce": "mdc_…", "expires_at": "…Z", "expires_in": 120,
       "message": "muster-device-action-v1\nmdc_…\nask_answer\n41\n<hex>"}
```

- `text_sha256` is the lowercase hex SHA-256 of the answer's UTF-8 bytes,
  exactly as it will be sent (no trimming on the phone). Required for
  `ask_answer`; absent for `ask_dismiss`.
- `confirms` is present only when the target is a **step-up confirmation
  card** whose decision is pending for the phone's owner
  ([mirroring.md](../mirroring.md#confirming-a-card-from-its-notification)):
  the card's own text, read from the pending decision. The app shows it in the
  prompt (step 3) so the owner sees what a Confirm or Refuse decides. It is
  display only: it changes nothing about what is signed or how muster checks
  it. Absent for every other ask and for a card already decided or lost.
- `target` is the ask id in decimal, no leading zeros.
- The nonce is single use and lives 2 minutes.

**3. The signature.** Show a `BiometricPrompt` whose description repeats the
exact answer text (for a step-up card, the challenge's `confirms`: the title
"Confirm this request?" or "Refuse this request?" and the card's text, cut to
1,000 characters with a visible marker), with a `CryptoObject` wrapping `Signature.getInstance(
"SHA256withECDSA")` initialised with the step-up key; sign the UTF-8 bytes of
`message` **exactly as returned** (lines joined by `\n`, no trailing newline:
`muster-device-action-v1`, the nonce, the action, the target, the text's hex
SHA-256 or an empty line for none). Send the DER signature, base64 (standard or
URL alphabet, padding optional). muster rebuilds the message from the stored
challenge, never from the request.

**4. The action.**

```
POST /api/device/actions/attention/asks/41/answer
{"nonce": "mdc_…", "signature": "<base64>", "answer": "ship it"}
→ 200 {"ok": true, "id": 41, "status": "answered"}

POST /api/device/actions/attention/asks/41/cancel
{"nonce": "mdc_…", "signature": "<base64>"}
→ 200 {"ok": true, "id": 41, "status": "cancelled"}
```

The answer is the Attention page's own answer, under the device owner's
principal: the notification is withdrawn on every device, the asker's wait
returns it, and an agent's answer is delivered into its session. Once the
action has run, an audit row `device.action` records the device, the action,
the ask, the text's hash and the **outcome**: the ask's new status
(`answered`, `cancelled`) or the refusal's code (`not_open`, `not_found`,
`invalid_answer`, `failed`). A challenge refused before the action
(`bad_signature`, `challenge_*`, `key_not_allowed`) runs nothing and writes no
row. The body may be up to 8000 characters of the answer at any UTF-8 width
(the body bound is the answer's own, so an over-long answer is
`invalid_answer`, not `bad_request`).

**5. Refusals.** Every refusal is JSON `{"error": "<sentence>", "code": "<code>"}`
(a bad or revoked device credential answers the device tier's own 401, with no
`code`). The challenge is spent before it is judged, so after any refusal of the
action route ask for a new challenge.

| code | status | meaning | the app |
|---|---|---|---|
| `bad_request` | 400 | malformed body, unknown action, bad target or `text_sha256` | a bug: report it |
| `no_stepup_key` | 403 | the phone paired read-only | offer "Re-confirm this phone" |
| `key_not_allowed` | 403 | a biometric-or-PIN key while the server refuses them | offer re-pairing |
| `challenge_invalid` | 401 | no such challenge for this phone, or one bound to another action, ask or text | new challenge |
| `challenge_used` | 401 | already spent (a replay, or a retry) | new challenge |
| `challenge_expired` | 401 | older than 2 minutes | new challenge |
| `bad_signature` | 401 | the signature does not verify against the stored key | if the key was invalidated, "Re-confirm this phone" |
| `not_found` | 404 | no such ask among the owner's | drop the notification |
| `not_open` | 409 | answered, dismissed or expired already | drop the notification, say so |
| `invalid_answer` | 400 | blank, or over 8000 characters | say so |
| `failed` | 500 | muster could not record it | keep the notification; retry later |

**6. An officer draft's card, signed with what was drawn.** A card whose
push carries `draft` ([push.md](../push.md#a-phone-that-draws-the-draft)) is
answered with what the phone drew of the draft, and the signed text is not the
answer alone:

```
text_sha256 = sha256( "<answer>\nmuster-shown-v1\nbody-sha256:<hex>\nmedia-sha256:<hex>[,<hex>…]" )

POST /api/device/actions/attention/asks/77/answer
{"nonce": "mdc_…", "signature": "<base64>", "answer": "Approve",
 "shown": {"body_sha256": "<hex>", "media_sha256": ["<hex>"]}}
```

The two hashes are the phone's own, computed over the text and the image
bytes it drew (in the draft's order; an empty media list for a text-only
draft). muster verifies the signature over that text when `shown` is present,
then refuses (`invalid_answer`, nothing recorded, the card open) `shown` sent
to an ask that is not a draft's card, hashes that are not the card's, and an
**Approve** of such a card without `shown`. The app builds the text itself
(`DeviceActionMessage.shownText`); both sides pin it as a literal
(`TestTheShownTextIsPinned`, `DraftCardNetTest`).

The step-up time is not handed on: answering and dismissing an ask need no fresh
sign-in on the web either, so no decisions.md "freshness source" entry is owed
yet; it is when the first gated web route (Send now, Approve) gets its device
twin.

### The signed connector actions, as built

An agent's connector request (an agent asking for a connector such as
`github`, [connectors.md](../connectors.md)) is decided from its notification
the same way: one tap on **Approve** or **Deny**, then the phone's step-up
prompt. It is the Connectors tab's own decision.

**1. The notification (payload v2 for a `connector` request).**

```json
{"v": 2, "type": "connector", "id": "17", "tag": "connector-17",
 "title": "Connector request: worker-7",
 "body": "github — to open the release PR",
 "url": "/connectors#connector-request-17",
 "actions": [
   {"id": "connector_approve", "label": "Approve", "target": "17"},
   {"id": "connector_deny", "label": "Deny", "target": "17"}]}
```

- `target` is the request's id, the push's own `id` and the route's `{id}`.
  Both buttons carry a `label` and no text.
- Only a **person's** request carries them. A team agent's request goes to
  the team's managers and carries none: a manager decides it as the team, on
  the team's page, and a phone acts only as its own owner.
- A request no decision could approve carries `connector_deny` alone: its
  connector has no credential yet, it is a pool worker's request for a
  GitHub-reaching connector, or the tab's Approve would refuse it for another
  reason. The push asks the decision's own question (connectorApprovalRefusal)
  when it is sent; a request that changes after that is still answered by the
  decision at the tap.
- A `resolved` push with the same tag withdraws it once the request is
  decided anywhere (the tab, a session, a shared approval, the phone).
- An app that does not know these ids draws no buttons for them: the
  notification shows as before, and a tap opens the request's card.

**2. The challenge** is the ask's, with no text:

```
POST /api/device/challenge
{"action": "connector_approve", "target": "17"}
→ 200 {"nonce": "mdc_…", "expires_at": "…Z", "expires_in": 120,
       "message": "muster-device-action-v1\nmdc_…\nconnector_approve\n17\n",
       "confirms": "worker-7 asks for connector github: to open the release PR"}
```

`text_sha256` must be absent (a challenge that carries one is `bad_request`).
`confirms` is who asks for which connector and why, read from the **pending**
request under the phone's owner (absent for one that is not theirs or no
longer pending). The prompt shows it, titled "Approve this connector
request?" or "Deny this connector request?". It is display only: the
signature binds the action and the request, never this text.

**3. The signature** is the ask's (step 3 above): the message's last line is
empty.

**4. The action.**

```
POST /api/device/actions/connectors/requests/17/approve
{"nonce": "mdc_…", "signature": "<base64>"}
→ 200 {"ok": true, "id": 17, "status": "approved", "shared": 1}

POST /api/device/actions/connectors/requests/17/deny
{"nonce": "mdc_…", "signature": "<base64>"}
→ 200 {"ok": true, "id": 17, "status": "denied", "shared": 0}
```

The decision is the Connectors tab's Approve or Deny (`decideConnectorGrant`),
under the device owner's principal: the grant and its credential source, the
**shared approval** (an approval becomes the owner's standing grant for the
connector and approves the requests already waiting that it covers; `shared`
counts them; a denial is never shared), the withdrawal of every settled
request's notification, and the audit line. The audit line names the phone:
"approved from paired phone device:3, signed by its step-up key". The
`device.action` audit row records the outcome: `approved`, `denied`, or the
refusal's code.

**5. Refusals** are the ask's table (step 5 above), with these meanings for a
request:

| code | status | meaning | the app |
|---|---|---|---|
| `not_found` | 404 | no such request among the owner's (another owner's and a team's read the same) | drop the notification |
| `not_open` | 409 | decided already | drop the notification, say so |
| `not_approvable` | 409 | muster will not approve it as it stands (its connector has no credential yet, or an officer's or a pool worker's request the tab refuses too); the error says why | drop the buttons, say why |
| `failed` | 500, 503 | muster could not record it (503: the owner's role could not be read just now) | keep the notification; retry later |

The challenge refusals (`bad_signature`, `challenge_*`, `no_stepup_key`,
`key_not_allowed`, `bad_request`) are the ask's, and run nothing.

🔴 **Approve is a gated web route, and the signature is its fresh proof.** On
the web, Approve needs a sign-in from the last 12 hours (Deny needs none).
From the phone both need the step-up key's signature over a challenge for that
one action on that one request, single use, two minutes
([decisions.md](../decisions.md#a-phone-approves-or-denies-a-connector-request-with-a-signed-action)).

### The signed message to the chief, as built

`POST /api/device/chief/message` sends the owner's chief a message, signed as an
ask's answer is. `GET /api/device/config`'s `features.chief_message` says
whether the server takes it; the summary's `chief` is `null` when the owner has
no chief to send to. No push offers it, so it is not in the
[action ids](#action-ids) table.

1. `POST /api/device/challenge` with
   `{"action": "chief_message", "target": "chief", "text_sha256": "<hex>"}`: the
   target is the word `chief`, and `text_sha256` the lowercase hex sha256 of the
   text's UTF-8 bytes, exactly as it will be sent. The phone signs the returned
   `message`; its prompt shows the text.
2. `POST /api/device/chief/message` with
   `{"nonce": "mdc_…", "signature": "<base64 DER>", "text": "…"}`, 1 to 4000
   characters → `200 {"ok": true, "status": "sent"}`, or `"waking"` for a chief
   that was [asleep](../provisioner.md#sleeping-agents): it is being started and
   gets the message once it is up. The turn runs after the
   answer, on the chief's primary chat, as the owner's own typed message on a
   fresh sign-in
   ([decisions.md](../decisions.md#a-paired-phone-sends-a-message-to-the-chief-with-a-signed-action)).

| code | status | meaning |
|---|---|---|
| `invalid_text` | 400 | empty, only spaces, or over 4000 characters |
| `no_chief` | 409 | the owner has no chief muster can chat with, or turned it off |
| `chief_not_running` | 409 | the chief is not running and not asleep, or is being replaced: nothing was queued, send it again later |
| `failed` | 500 | muster could not start it |

The challenge refusals (`challenge_*`, `bad_signature`, `no_stepup_key`,
`key_not_allowed`, `bad_request`) are the ask's, and send nothing. Each attempt
needs a new challenge, so a retry never sends a message twice. The
`device.action` audit row records `sent` or `waking`, or the refusal's code, with the text's
sha256 and never the text.

### Native passkeys are not on the path

Neither the step-up nor sign-in depends on passkeys:

- **Step-up** uses the Keystore device key above. A passkey assertion made by
  a native app presents an `android:apk-key-hash:<hash of the signing
  certificate>` origin, not `https://…`. GoTrue v2.197.0 accepts it when that
  exact string is in `GOTRUE_WEBAUTHN_RP_ORIGINS` (read from its source, S1;
  see [auth.md](../auth.md#passkeys-in-the-android-app)).
- **Sign-in in the shell** uses muster's sign-in page with the password, which
  stays mandatory in muster anyway.

Passkey sign-in inside the WebView (Credential Manager's "for app" mode, which
needs Digital Asset Links) is the optional
[Phase 7](#phase-7-asset-links-and-passkeys-in-the-shell-later-optional), with
its spikes S1 and S2.

## Server changes

Numbered for the [phased plan](#phased-plan). Migration numbers are the next
free ones when each phase lands.

**Configuration**

1. `MUSTER_PUSH_EXTRA_HOSTS`: operator push hosts (exact names, `https`,
   default port).
2. *Phase 7:* `MUSTER_ANDROID_PACKAGE` and `MUSTER_ANDROID_CERT_SHA256`: the
   package name and the SHA-256 fingerprints of the signing certificates, for
   asset links. Unset means no asset-links file (404). Pairing does not depend
   on them.
3. `MUSTER_ANDROID_UPDATE_URL` (optional): the update channel's manifest URL,
   which paired devices read from `/api/device/config`.
4. Rows for each variable in [configuration.md](../configuration.md), which a
   test requires, added in the phase that adds the variable.

**Migrations**

5. `devices`: `id`, `owner_id` (under FORCE row-level security, like
   `push_subscriptions`), `name`, `app_version`, `token_sha256` (unique),
   `stepup_pubkey` (SPKI), `stepup_key_type` (`biometric` |
   `biometric_or_credential`), `stepup_key_level` (the reported Keystore
   security level), `paired_signin_at` (the pairing session's sign-in
   time, for the cutoff and Sign out everywhere checks), `created_at`,
   `last_seen_at`, `revoked_at`.
6. `device_pairing_codes`: `code_sha256`, `owner_id`, `signin_at`,
   `expires_at`, `used_at`.
7. `device_challenges`: `nonce`, `device_id`, `action`, `target`,
   `text_sha256`, `expires_at`, `used_at`. Swept when expired.
8. `push_subscriptions`: add `kind` (`browser` | `android`, default
   `browser`) and a nullable `device_id`, cascading on device removal.

**Routes, session tier (browser listener, same origin)**

9. `POST /account/devices/pair`: any valid signed-in session, however old its
   sign-in (an operator decision: no recent-sign-in window); returns a pairing
   code.
10. `POST /account/devices/{id}/remove`, and the Account → Devices section on
    `/account`.

**Routes, device tier (`mdv_` only, confined to `/api/device/*`)**

11. `POST /api/device/pair`: redeems a pairing code (no credential needed;
    throttled like sign-in) with `{name, app_version, stepup_pubkey,
    stepup_key_type, stepup_key_level}`; refuses a `software` key, and a
    `biometric_or_credential` key while the PIN-key policy is off; returns the
    credential once. A phone without an acceptable key pairs with no step-up
    key, read-only.
12. `DELETE /api/device`: unpair this device.
13. `PUT /api/device/push` and `DELETE /api/device/push`: register or remove
    the UnifiedPush endpoint `{endpoint, p256dh, auth}`, with the test push.
14. `GET /api/device/config`: the VAPID public key, the operator's push host
    (for the pairing check), whether PIN keys are allowed, server version,
    update channel, and the feature switches the app needs.
15. `GET /api/device/state`: counts and per-agent status for widgets and live
    status. **Built** ([push.md](../push.md#the-phones-summary)), with a
    per-phone "numbers only" setting on Account → Devices.
16. `GET /api/device/items/{kind}/{id}`: the text of one ask, draft or
    queued message, for an unlocked phone.
17. `GET /api/device/conversations/{key}`: the last few messages of an agent
    or session conversation, for MessagingStyle.
18. `POST /api/device/challenge`: a single-use nonce for one action.
19. Signed action routes, each taking `{nonce, signature}` plus the web route's
    own fields and its one-time message nonce, so a retried action is applied
    once:
    - `POST /api/device/actions/send-queue/{id}/send-now`
    - `POST /api/device/actions/send-queue/{id}/cancel`
    - `POST /api/device/actions/send-queue` (queue into a mirrored window)
    - `POST /api/device/actions/attention/asks/{id}/answer`
    - `POST /api/device/actions/attention/asks/{id}/cancel`
    - `POST /api/device/actions/plugins/drafts/{id}/approve`
    - `POST /api/device/actions/plugins/drafts/{id}/reject`
    - `POST /api/device/actions/agents/{name}/send` (not built; a message to
      the chief is its own route,
      [below the action ids](#the-signed-message-to-the-chief-as-built))

**Public routes (later, optional: Phase 7)**

20. `GET /.well-known/assetlinks.json`: `delegate_permission/common.get_login_creds`
    only (the app verifies no links, so no `handle_all_urls`; the QR sign-in's
    hand-off is an unverified `intent:` link addressed to its package, see
    [qr-sign-in.md](qr-sign-in.md#the-android-app)) for the configured
    package and fingerprints; HTTP 200, `application/json`, no redirect. The
    deployment's edge must serve it without a redirect too.

Added after this list was written, for a deployment behind a single sign-on
proxy: `GET /api/device/web`, open (it is read before the first sign-in, so
before pairing), answers `{"sso_origins": [...]}` from
`MUSTER_ANDROID_SSO_ORIGINS` with `Cache-Control: no-store`. The shell lets
those origins load in the server's WebView, and nothing more. See
[auth.md](../auth.md#sign-in-origins-for-a-single-sign-on-proxy).

**Push and UI**

21. `AllowedPushService` also admits the operator hosts (item 1), by exact
    name only; the sender refuses redirects and counts a 3xx as a failed send,
    for every push (`CheckRedirect` returns `http.ErrUseLastResponse`).
22. Payload v2 for `android` devices: (a) the existing events and the silent
    `resolved` withdrawal (Phase 1); (b) the `message` and `queue` events
    (Phase 2); (c) the `status` event (Phase 4; **built**, without item 28).
23. A compact chat layout for a bubble (a query parameter on the existing
    agent and session pages: no header, no navigation).
24. Inside the shell, the page hides **Enable notifications** and
    **Install**, and links to the app's settings over the bridge.

**Docs and tests**

25. [decisions.md](../decisions.md) entries: native notification actions, and
    why the web worker still has none; the device key as a freshness source;
    device credentials revoked by Sign out everywhere (a recommendation of
    this design, recorded as the expected meaning of that button).
26. A route ledger test: every action id payload v2 can name maps to a
    registered `/api/device/actions/*` route, and every such route is in the
    ledger. The ledger is the app's id table ([action ids](#action-ids)),
    exact strings. This is the native counterpart of the service-worker test below.
27. A tier test: an `mdv_` credential is refused on every route outside
    `/api/device/*`, and a session cookie is refused on the `/api/device/*`
    routes.

**Added after review**

28. (Not built.) The `status` push, and `/api/device/state`, record **who
    started each run**: the user through a session or the app, versus the chief, a plugin
    or a machine token. Only a user-started run is promoted to a Live Update.
29. The device tier on the browser listener: in gotrue mode, admit `mdv_` on
    the browser listener for `/api/device/*` only. Shared hook and service
    tokens stay refused there, and `mdv_` stays refused everywhere else.

**Added after Phase 0** ([Phase 0 results][p0])

30. The Android push size cap: muster refuses an `android` push whose
    encrypted body is over 4096 bytes, with a test that an over-budget payload
    is refused (S9; Phase 1).
31. The step-up key type: the `devices` columns (item 5), the pairing checks
    (item 11), Account → Devices showing the type, the PIN-key policy setting
    (off by default; a row in [configuration.md](../configuration.md) if it is
    an environment variable), and the signed action routes (item 19) refusing
    a `biometric_or_credential` key while the policy is off (S4; Phase 1 for
    pairing, Phase 2 for the actions).

### Reconciling the sw.js test

`TestServiceWorkerOffersNoDecisionButtons` reads the shipped `web/static/sw.js`
and fails if it contains a decision route or an approve or deny action. The
routes it bans are the removed privilege route and the **permission router's**
decision route, which muster does not register and never will. The test exists
so that no button POSTs to a 404.

This design does not touch that file or that test:

- the web worker keeps `actions: []`;
- the native actions target muster's own routes, under `/api/device/actions/*`,
  and are defined in the app, not in `sw.js`;
- the new route ledger test (item 26) carries the same intent to the native
  side: no button the server can offer maps to a route that does not exist.

Re-adding actions is still a decision of its own, with its own gate (the
signed action) and its own [decisions.md](../decisions.md) entry (item 25).

## Notifications

- **Permission.** POST_NOTIFICATIONS (API 33) is asked for after pairing,
  with a line saying what is lost without it. The app checks
  `areNotificationsEnabled()` and shows the state in its settings.
- **Channels:**

  | channel | importance | carries |
  |---|---|---|
  | Asks and approvals | high | `attention`, `plugin`, `connector` |
  | Conversations | high, conversation | `message` |
  | Queued messages | default | `queue` |
  | Tasks | default | `review`, `created`, `comment`, `agent` |
  | Agent run | default; not MIN, so it can be promoted | the Live Update |
  | Fleet status | low, ongoing | the fleet summary |

- **Conversations.** One conversation per dispatched agent, per mirrored Claude
  Code session and for the chief: MessagingStyle, a `Person`, a long-lived
  dynamic shortcut (`setLongLived(true)`, `setPerson`, `setLocusId`) linked by
  `setShortcutId`. Conversations get the conversation space, priority marking
  and bubbles. Each conversation has a unique PendingIntent request code, or a
  reply can land in the wrong one.
- **Lock screen: a question's full text, always** (operator decision "Full
  text always", which REPLACED "WHAT only while unlocked" for asks and held
  questions). An ask's or held question's `title` and `body` carry the question
  and its options, and the app shows them as sent, locked or not:
  `VISIBILITY_PUBLIC` for them, no stripped public version, no re-post on
  `ACTION_SCREEN_OFF`. ([Phase 0, S11][p0-s11] measured that
  `VISIBILITY_PRIVATE` cannot keep text off the lock screen when the user shows
  all content anyway; the earlier design worked around that, and the operator
  chose to show it instead.) The app does so (muster-android #16,
  `7af3250b7`, first in v0.1.5; still so at v0.4.0): an ask (`ask` in the
  payload) is posted `VISIBILITY_PUBLIC` (`AndroidNotifier.kt:104-110`); a held
  question carries no `ask`, so it is posted `VISIBILITY_PRIVATE` with a public
  version built from the same title and body, and the lock screen shows the
  same lines. A waiting session, a reply draft
  and the other events still say WHO and WHERE only, so they have nothing to
  hide. Acting from the lock screen
  still needs the unlock and the step-up key ([a gated action](#a-gated-action-step-by-step)).
- **Actions per event:**

  | event | actions |
  |---|---|
  | `attention` (agent question) | the asker's options and the suggested replies (as `actions`; the app shows up to three as buttons), **Answer** (inline reply) and **Dismiss** — built ([the signed ask actions](#the-signed-ask-actions-as-built)) |
  | `attention` (a step-up confirmation card) | **Confirm**, **Refuse** and **Dismiss**: the card's two options as `ask_answer` buttons — built ([mirroring.md](../mirroring.md#confirming-a-card-from-its-notification)) |
  | `connector` (a person's request) | **Approve**, **Deny** — built ([the signed connector actions](#the-signed-connector-actions-as-built)) |
  | `attention` (mirrored Claude Code question) | Open only. A session's `AskUserQuestion` has no `/asks/asks/{id}/answer` route; it is answered in the session's rendered view |
  | `attention` (session waiting) | Open |
  | `plugin` | **Approve and send**, **Reject** |
  | `queue` | **Send now** (the next message), **Cancel** |
  | `message` | **Reply** (inline) |

  Every one that changes server state is signed ([step-up](#a-gated-action-step-by-step)).
- **Withdrawal.** `resolved` cancels by tag, as the web worker does.
- **PendingIntents** are `FLAG_IMMUTABLE` with explicit components, except
  the RemoteInput and bubble intents, which must be `FLAG_MUTABLE`.

## Bubbles (chat heads)

- **The Bubbles API, not SYSTEM_ALERT_WINDOW.** A bubble is a conversation
  notification with `BubbleMetadata` (intent, icon, `setDesiredHeight`). Its
  expanded activity is `resizeableActivity="true"` and `allowEmbedded="true"`.
  It needs no special permission. As of Android 17, bubbles are a windowing
  mode of their own.
- **What is in it:** a small activity hosting a WebView on muster's compact
  chat page (server change 23) for that agent or session. The WebView shares
  the app's cookie store, so it is signed in, and every gate the web UI has
  applies unchanged, the 12-hour step-up for mirrored sends included.
- **The limits, stated plainly:**
  - a bubble exists only while that conversation has a notification;
  - the user chooses, per app and per conversation, whether bubbles appear;
    only priority conversations bubble automatically;
  - there is no always-on floating head. That is
    [Phase 6](#phase-6-always-on-overlay-later-opt-in).

## Always-on overlay (later, opt-in)

The operator wants chat heads that stay on screen without a notification. A
sideloaded app may ask for SYSTEM_ALERT_WINDOW ("display over other apps"), so
this is buildable. It is a later phase, off by default, turned on per phone in
the app's settings.

- **The permission.** The user grants it in Settings, through
  `ACTION_MANAGE_OVERLAY_PERMISSION`. The app re-checks `canDrawOverlays()`
  on every start and turns the overlay off, saying why, when it is revoked.
- **A foreground service with a declared type.** An overlay window lives only
  as long as something hosts it, so a foreground service owns the
  `TYPE_APPLICATION_OVERLAY` window. Since Android 14 every foreground service
  declares a `foregroundServiceType` and its matching permission:
  - **`specialUse`**, with its required subtype property naming the use
    ("chat-head overlay"). It is the only fitting type;
  - not `dataSync`: Android 15 caps it at 6 h per 24 h, and it cannot start
    from `BOOT_COMPLETED`;
  - not `remoteMessaging`: that type is for transferring text messages, and
    this service transfers nothing.
  - The service shows its own ongoing notification, which is the cost of the
    overlay.
- **Its battery cost.** The service holds no socket. ntfy already does, and
  the head's badge and preview are updated by the same pushes as the widgets.
  Its cost is one resident process and one ongoing notification. No source
  gives a figure: spike S6 measures it against the ntfy baseline (about 0–1 %
  per 17 h, by ntfy's own claim).
- **Android 12's untrusted touches.** A `TYPE_APPLICATION_OVERLAY` window is
  untrusted: a touch that would pass *through* it to another app is blocked
  unless the window is at most 0.8 opaque, or invisible. So:
  - the head is a small window sized to its content, with
    `FLAG_NOT_TOUCH_MODAL` and `FLAG_NOT_FOCUSABLE`, so touches outside it reach
    the app below normally;
  - the expanded chat panel is focusable while open, and it closes on an outside
    tap instead of letting the tap through;
  - no full-screen translucent layer, ever.
- **Android 15's foreground-service gating.** An app holding the permission may
  start a foreground service from the background **only while it has a visible
  overlay window**. After a reboot, or after the system kills the process, there
  is no visible window, so the service cannot restart itself from the
  background. The head comes back when the user opens the app or taps a muster
  notification, both of which are allowed starts. The app says so in the
  overlay setting, rather than promising "always".
- **What it shows:** the same conversations as the bubbles, using the same
  compact chat page in a WebView, under the same gates. A head is not drawn on
  the lock screen.
- **Holding the permission also exempts the app from background
  activity-start limits.** The design does not rely on that: the step-up
  activity is still started only from a notification or from the head's own
  tap.
- **Spike S6, moved here from Phase 0:** check the platform's rules for
  granting the permission (including the Android Go limitation), confirm that
  `specialUse` is accepted for this use on current Android, measure battery
  over 24 h with the head on, and measure how restarts behave on Android 15 and
  later.
- **Effort:** server 0–0.5 days (a feature switch in `/api/device/config`),
  app 6–8 days including S6.

## Widgets

- **Jetpack Glance** (1.2.0 stable).
- **Widget 1, Attention:** the attention count, the review count, and the next
  item as WHO and WHERE. A tap opens `/asks` in the shell.
- **Widget 2, Agents:** each agent's name and status (running, waiting for
  you, idle, failed). A tap opens that agent.
- **Updates come from push.** On a silent `status` push, and on every other
  push, the app reads `/api/device/state`, stores it and calls `updateAll`.
  WorkManager runs a catch-up read (15 minutes at the shortest) for pushes that
  were missed.
  `updatePeriodMillis` is not used for freshness.
- **Limits:** on targetSdk 37, RemoteViews bitmaps have a memory cap; the
  widgets draw no images beyond icons.

## Live status

- **A Live Update only for a run the user started.** When the user dispatches
  an agent, from the shell or a notification, the app shows a promoted ongoing
  notification for that run (`setRequestPromotedOngoing(true)`, a
  `contentTitle`, ProgressStyle with an indeterminate tracker, and points for
  "started", "waiting for you" and "ready for review"). It ends when the task is
  ready for review or the agent stops. The app declares
  `POST_PROMOTED_NOTIFICATIONS` (a normal, install-time permission), checks
  `canPostPromotedNotifications()`, and offers
  `ACTION_MANAGE_APP_PROMOTED_NOTIFICATIONS` when promotion is off. Android's
  guidance is that Live Updates are for user-initiated journeys, and its
  Live Update page says "Don't allow activities triggered by other parties"
  and "Don't show ambient information". So a run the chief or a machine
  started is never promoted, and fleet status is not a Live Update. Knowing
  who started a run needs server change 28.
- **Fleet status is a plain ongoing notification** on the low-importance
  channel: for example "3 running · 1 waiting". It is opt-in.
- **No watcher service.** Android 15 caps `dataSync` foreground services at 6 h
  per 24 h, Android 16 applies job quotas even in the foreground, and a
  self-hosted ntfy already holds the one socket the phone needs. Live status is
  updated by `status` pushes, coalesced on the server, with WorkManager as the
  fallback.

## Distribution and over-the-air updates

### Channel

| option | infrastructure | unattended updates | verdict |
|---|---|---|---|
| **In-app updater** (PackageInstaller) against a self-hosted channel | a static HTTPS host: one manifest plus APKs | yes, for a self-updating installer at a high enough targetSdk | **recommended** |
| GitHub Releases + Obtainium | none | silent only if Obtainium did the first install, on Android 12+, with targetSdk ≥ device SDK − 3; otherwise every update prompts ([Phase 0, S8][p0-s8]) | supported as an alternative |
| Self-hosted F-Droid repo | a static host plus `fdroid` tooling | through an F-Droid client; the tooling still writes the v1 index beside v2, so every current client can read it (S8) | heavier; not needed for one app |
| Accrescent | — | — | not viable: new submissions unlikely, no private apps |
| Play internal testing | Play Console | yes | excluded by the operator decision |

**The in-app updater:**

- The channel is a manifest, `{version_code, version_name, url, sha256,
  min_supported}`, and the APKs, on any static HTTPS host the operator runs.
  muster tells paired devices where it is (`MUSTER_ANDROID_UPDATE_URL`,
  through `/api/device/config`), so the app repo carries no address.
- The app checks on start and daily through WorkManager, downloads, checks the
  sha256 **and** that the APK's signing certificate matches its own, and only
  then commits a PackageInstaller session. Android also refuses an update
  signed by another key.
- **Silent self-update** uses `setRequireUserAction(USER_ACTION_NOT_REQUIRED)`
  (API 31+). Following that method's documentation, every one of these must
  hold, or the install prompts the user:
  - the app declares `REQUEST_INSTALL_PACKAGES` (required for any install) and
    the user has turned on "install unknown apps" **for the muster app
    itself** (not only for the browser that installed it the first time);
  - the app is updating itself, or is the installer of record or the update
    owner (or holds `UPDATE_PACKAGES_WITHOUT_USER_ACTION`, which the method's
    documentation names as the permission for this; whether a sideloaded app
    must declare it to be silent is checked when Phase 5 is built);
  - its targetSdk is high enough for the phone's Android version: 33+ on
    Android 15, 34+ on Android 16 (API 36), 35+ on API 37.
  - If any is not met, **every** update shows the system install prompt. The
    app must handle `STATUS_PENDING_USER_ACTION` either way.
- **A failed install is reported, never retried silently.** After the 2027
  global rollout an unregistered app updates only while the advanced flow is
  on, and the 7-day option lapses ([developer verification](#-android-developer-verification)).
  When an install fails because the advanced flow has lapsed, the updater
  tells the user so, and how to turn it back on.
- The first install needs the "install unknown apps" permission for the
  browser or file manager used.
- GitHub Releases on the app repo carry the same APKs, so Obtainium also works
  for anyone who prefers it. Obtainium updates silently **only if Obtainium
  did the first install** (and on Android 12+, with the app's targetSdk at
  least the phone's SDK − 3); a phone that installed from a browser and then
  added the app to Obtainium is prompted on every update
  ([Phase 0, S8][p0-s8], read from Obtainium's source). The app repo's README
  says so.

### Signing-key custody

- One release key, generated offline, kept offline, with an encrypted backup
  in a second place. Losing it means no update can ever be installed over the
  app, and the package cannot be registered for developer verification.
- **CI never holds the release key.** CI builds an unsigned release APK and a
  debug-signed test APK. The operator signs the release offline with
  `apksigner` (zipalign first; v2 and v3 schemes) and publishes it
  ([release pipeline](#release-pipeline)).
- Record the certificate's SHA-256 fingerprint. It goes into the developer
  verification registration, and into `MUSTER_ANDROID_CERT_SHA256` for the
  asset links (Phase 7).
- Key rotation, if ever needed, uses `apksigner rotate` and a signing lineage.

### 🔴 Android developer verification

Google is requiring that apps installed on certified Android devices come from
a registered developer
([blog, updated 2026-09-29](https://android-developers.googleblog.com/2026/03/android-developer-verification-rolling-out-to-all-developers.html)):

| when | what |
|---|---|
| August 2026 | limited-distribution accounts and the "advanced flow" available everywhere |
| from 2026-09-30 | enforced in Brazil, Indonesia, Singapore and Thailand |
| 2027 and later | the global rollout |

- **ADB installs are exempt.** Without ADB, an unregistered app needs the
  advanced flow: a one-time setup in Developer options with a one-day wait,
  then enabling it **for 7 days or indefinitely**, then a warning on every
  install ([Phase 0, S7][p0-s7], from the developer-verification FAQ).
- **After the 2027 global rollout, an unregistered app installs and updates
  only while the advanced flow is on, or over ADB.** The FAQ: "if the advanced
  flow is disabled updates to unregistered apps will fail." With the 7-day
  option, updates fail once it lapses, and the in-app updater must tell the
  user. Whether each update also warns, and so whether silent self-update
  survives, is still **UNVERIFIED**: no Google page says, and no image with
  enforcement exists to test against.
- **Two ways to register:**

  | account | cost | identity | limit | fit |
  |---|---|---|---|---|
  | Limited distribution | free | Google account with 2-step verification and a payments profile; no government ID | up to 20 devices, each authorised by its user | framed for hobbyists and learners with "no commercial intent"; whether that is binding is unclear |
  | Full | $25 | government ID | none | declined by the operator |

- **Self-hosted over-the-air updates do not need an account today.** Nothing
  is enforced in the operator's country, so an unregistered app installs and
  updates normally through the in-app updater, Obtainium or an F-Droid repo.
- **Recommendation: choose the package name and the release key now**, since
  both are fixed at registration and a lost key can never be registered. Keep
  the key offline with a backup. Then, when enforcement reaches the operator's
  country, pick one of the two free paths, informed by S7:

  | path | after enforcement | cost to the operator |
  |---|---|---|
  | **Limited-distribution account** (free) | registered: installs and updates as today, on up to 20 authorised devices | registration, plus the "no commercial intent" framing: the terms say limited distribution "may be subject to different or additional terms", shown only at registration; whether devices can be swapped is undocumented (S7) |
  | **Stay unregistered** | each phone completes the advanced flow (one-day wait) and must **keep it on**: updates fail while it is off, and the 7-day option lapses; every install warns | whether every OTA update warns, which would end silent updates, is UNVERIFIED (S7) |

  ADB installs stay exempt either way, as a manual fallback. This does not
  block any phase.
- F-Droid publicly opposes verification and advises developers not to
  register. Not registering keeps the app installable only through ADB or the
  advanced flow after the global rollout.

## Security

- **TLS:** a network security config with `cleartextTrafficPermitted="false"`
  and no user-added CAs in release builds.
- **No certificate pinning.** Android's guidance does not recommend it, and a
  deployment behind a CDN or proxy that rotates certificates would break on
  every rotation.
- **Secrets on the phone:** the device credential in DataStore, encrypted with
  AES-GCM under a Keystore key. The step-up key never leaves the Keystore and
  needs a strong biometric on every use. `android:allowBackup` is off, or the
  data-extraction rules exclude the token store.
- **WebView:** one origin, origin-restricted message listener, no file access,
  no `addJavascriptInterface`, other origins in a Custom Tab.
- **Components:** only the launcher activity, the bubble activity and the
  UnifiedPush receiver are exported. The invisible step-up activity is not
  exported and is reachable only through the app's own PendingIntents.
- **SDK levels:** minSdk 30 (conversations and bubbles everywhere; passkeys
  need 28, direct reply 24, Glance 23; a `CryptoObject` with
  `DEVICE_CREDENTIAL` needs 30). **compileSdk 37**, because current AndroidX
  (core-ktx 1.19.1) requires it ([Phase 0][p0-sum]). **targetSdk stays 36**,
  planned 37. These also satisfy the PackageInstaller silent-update table and
  Obtainium's "within 3 of the device SDK" rule.
- **Platform defaults at targetSdk 36:** edge-to-edge, predictive back,
  and orientation locks ignored on large screens. The shell is built for all
  three.
- **Server side:** every `/api/device/*` route is throttled per device and per
  address; pairing codes and challenges are single use; nothing about a
  device is cached positively.

## Phased plan

Efforts are rough engineer-days, including tests and docs. **Server** is work
in muster; **app** is work in the app repo.

| phase | what | server | app | depends on |
|---|---|---|---|---|
| **0** | **Done.** Spikes S3, S4 and S7–S12 ([below](#phase-0-spikes)); results in the [Phase 0 results file][p0] | — | — | — |
| **1** | Shell and push. Server: items 1, 4, 5, 6, 8–14, 21, 22a, 24, 27, 29, 30, and 31's pairing part; Account → Devices with the key type. App: project and modules (compileSdk 37), server-URL screen, hardened WebView with password sign-in and native inset padding, bridge, pairing with the step-up key, its type and security level, encrypted token store, the push-host check, UnifiedPush registration with the VAPID key and the decrypted-only filter, channels, POST_NOTIFICATIONS, payload v2 notifications for the existing events and `resolved` withdrawal, the CI build and the offline signing script. | 6.5–7.5 | 8.5–10.5 | 0 |
| **2** | Actionable notifications. Server: items 7, 16–19, 22b, 25, 26, and 31's action part. App: the invisible activity with keyguard dismissal from the lock screen, the instrumented test that every action is `getActivity` straight to it, the signed action client, inline reply with the held reply shown in the notification (while unlocked) and the prompt, MessagingStyle conversations and shortcuts, lock-screen public versions, and the per-screen-state content swap (WHAT added on unlock, stripped on screen-off). | 6–8 | 8–10 | 1 |
| **3** | Bubbles. Server: item 23. App: bubble metadata, the expanded activity, per-conversation bubble settings. | 1–2 | 3–4 | 2 |
| **4** | Widgets and live status. Server: items 15, 22c (the `status` event, coalesced) and 28. App: two Glance widgets, the fleet ongoing notification, the Live Update for user-started runs, the WorkManager catch-up. | 3.5–4.5 | 5–6 | 1 |
| **5** | Updates and verification. Server: item 3. App: the in-app updater (manifest, sha256 and certificate checks, PackageInstaller, pending-user-action handling, reporting an install that failed because the advanced flow lapsed), the channel publishing script; developer verification (free limited-distribution registration, or none) once enforcement reaches the operator's country. | 0.5–1 | 4.5–5.5 | 1 |
| *6, later, opt-in* | The always-on overlay ([below](#phase-6-always-on-overlay-later-opt-in)), with spike S6. Server: a feature switch in `/api/device/config`. App: the overlay permission flow, the `specialUse` foreground service, the head and its expanded panel, restart handling, the battery measurement. | 0–0.5 | 6–8 | 3 |
| *7, later, optional* | Asset links and passkeys in the shell ([below](#phase-7-asset-links-and-passkeys-in-the-shell-later-optional)), with spikes S1 and S2. Server: items 2 and 20, and the edge serving the file without a redirect. App: Credential Manager in the WebView. | 1–1.5 | 1–2 | 1 |

Phase 0 is done. Phase 0 moved work into Phases 1, 2 and 5 (Phase 2 grew
most: keyguard handling and the per-screen-state content swap). Totals for
the remaining Phases 1–5: **server 17.5–23 days**, **app 29–36 days**. The later
Phases 6 and 7 add **server 1–2** and **app 7–10**. Phases 3, 4 and 5 are
independent after their dependencies. The shortest useful slice is Phases 1–2:
a paired phone with signed Send now, Approve and Cancel, and inline replies.

### Phase 0 spikes

**Done.** Each spike was an UNVERIFIED item a decision rested on. They ran on
API 35 and API 36 emulators (Pixel 7 profile, emulated fingerprint, WebView
124 and 133), on a local ntfy 2.31.0, and against the operator's deployed
ntfy; the evidence, the scripts and how to reproduce them are in the
[Phase 0 results file][p0]. S1 and S2 belong to Phase 7, and S6 to Phase 6,
and did not run; the numbers are kept so references stay stable.

| id | question | result | what changed here |
|---|---|---|---|
| S3 | Can BiometricPrompt sign through a CryptoObject from a UI-less activity started by a notification action, locked and unlocked? Is an activity required? | Unlocked: works. **Locked: fails** (prompt cancelled, error 5); works after `requestDismissKeyguard()`. `setAuthenticationRequired(true)` makes no difference. A receiver trampoline is **blocked silently**, so the activity is required. ([S3][p0-s3]) | [the gated action](#a-gated-action-step-by-step); a Phase 2 test |
| S4 | Can a key use `AUTH_BIOMETRIC_STRONG \| AUTH_DEVICE_CREDENTIAL` with a timeout of 0? | Works, also with no biometric enrolled; but the key is **not invalidated by a new fingerprint**. ([S4][p0-s4]) | [open question](#open-questions) 3, decided: biometric-only by default, PIN keys by policy |
| ~~S5~~ | **Closed** before Phase 0. The Live Update page says "Don't allow activities triggered by other parties" and "Don't show ambient information", so only user-started runs are promoted. Whether promotion works on a sideloaded app is checked in Phase 4 itself. | — | — |
| S7 | Developer verification details | Docs. Sideloading unaffected until the 2027 global rollout; then an unregistered app installs **and updates** only with the advanced flow on (7 days or indefinitely) or over ADB. Whether each update warns: **UNKNOWN**. ([S7][p0-s7]) | [developer verification](#-android-developer-verification); the updater reports a lapsed flow |
| S8 | Obtainium's unattended installs; F-Droid index v2 | Source. Obtainium is silent only as installer of record (Android 12+, targetSdk ≥ device SDK − 3). fdroidserver still writes the v1 index. ([S8][p0-s8]) | [channel](#channel) |
| S9 | ntfy and VAPID; ntfy's FGS type; embedded-FCM and Firebase | ntfy does **not** enforce VAPID on `up*`; it truncates an `up*` body over its size limit (default 4096 bytes, configurable; the deployed value not measured) with 200; ntfy uses `specialUse`; embedded FCM needs no Firebase project but needs Play services. ([S9][p0-s9]) | [decrypted-only](#-only-decrypted-pushes-are-trusted) is load-bearing; server change 30 |
| S10 | Does muster reach ntfy by the exact name in the phone's endpoint? | Yes, by its public name on `https`/443; no split horizon. The endpoint's host is the ntfy app's default server, else ntfy's public server. A real phone's registration was not observed. ([S10][p0-s10]) | `MUSTER_PUSH_EXTRA_HOSTS`; the pairing push-host check |
| S11 | Does the lock screen show only the public version of a `VISIBILITY_PRIVATE` notification? | **Only if the user's setting hides sensitive content.** ([S11][p0-s11]) | [the lock screen](#notifications); open question 4, decided, then reversed (full text always) |
| S12 | Do CSS `env(safe-area-inset-*)` values work in an edge-to-edge WebView? | **No** on WebView 124 and 133: 0 px on every side. ([S12][p0-s12]) | [the shell pads](#the-shell) |

### Phase 6: always-on overlay (later, opt-in)

The design is in [always-on overlay](#always-on-overlay-later-opt-in). Its spike:

| id | question | decides |
|---|---|---|
| S6 | The platform's rules for granting SYSTEM_ALERT_WINDOW (including the Android Go limitation); whether `specialUse` is accepted for an overlay host on current Android; the battery cost over 24 h against the ntfy baseline; how restarts behave under Android 15's gating | whether the overlay ships, and what its setting promises |

### Phase 7: asset links and passkeys in the shell (later, optional)

Not needed for anything above: sign-in in the shell uses the password, and the
step-up uses the Keystore device key. Built only if passkey sign-in inside the
app is wanted.

| id | question | decides |
|---|---|---|
| S1 | Does GoTrue accept an `android:apk-key-hash:` entry among its allowed WebAuthn origins? | whether native passkeys are ever an option. Answered from source: yes, as an exact string in `GOTRUE_WEBAUTHN_RP_ORIGINS` (GoTrue v2.197.0 passes the list to go-webauthn v0.16.5, whose `IsOriginInHaystack` compares a non-`http(s)` origin by string equality). Not yet observed end to end. |
| S2 | Which origin does a WebView in `WEB_AUTHENTICATION_SUPPORT_FOR_APP` mode put in clientDataJSON, and from which WebView version does it work? | whether passkey sign-in works in the shell with no GoTrue change |

Also not verified, and not blocking: the Android 17 release date; whether
Android 16 changed widgets; Compose's minSdk; Tink with DataStore as official
guidance; the Play fee.

## Risks

- 🔴 **A lost or stolen phone.** The device credential alone can read the
  summary through `/api/device/*`: counts, session names and states, and the
  first line of each question, and, where it asks, the titles of what the chief
  has in flight and of the owner's pages; or the counts alone for a phone set to
  numbers only ([decisions.md](../decisions.md#a-paired-phone-reads-a-short-summary-with-its-credential-alone)).
  It reads no conversation: items 16 and 17 below are not built. Every
  state-changing action needs the biometric key. Removing the device, Sign out
  everywhere, or a disable cuts it off on the next request.
- **Biometric enrolment changes** destroy the biometric-only step-up key. The
  phone falls back to "Re-confirm this phone"; that is the intended cost. A
  biometric-or-PIN key, allowed only by the policy setting, survives an
  enrolment (Phase 0, S4), so on such a phone anyone with the PIN can sign.
- **What Phase 0 could not verify, with no physical phone**
  ([Phase 0][p0-limits]):
  - **Hardware-backed keys.** The emulator keystore is software, so every key
    measured was `SOFTWARE`, and **S3 and S4 were measured on software keys
    only**. The same auth-binding behaviour (per-use biometric, enrolment
    invalidation, the PIN key surviving enrolment) is **expected** on TEE and
    StrongBox keys, because the framework and keystore enforce it, but it is
    not measured. That real phones yield TEE or StrongBox keys, and that the software-key refusal at pairing never trips on a
    phone that should pass, are unmeasured. Check `KeyInfo.securityLevel` on a
    real phone in Phase 1.
  - **OEM lock screens.** Lock-screen and biometric behaviour was measured on
    AOSP/Pixel SystemUI only. Another vendor's skin could treat the keyguard
    dismissal or the public version differently, and what OEM images default
    "sensitive notifications" to is unknown. The WHAT-only-while-unlocked rule
    is chosen so that this setting does not matter.
  - **The current WebView.** Only WebView 124 and 133 were measured, which
    cannot update on those images. The native inset padding works whatever
    `env()` reports, but re-check it on a real phone in Phase 1.
  - **A real ntfy registration.** No ntfy app ran on a device, so the
    endpoint a phone gets was read from ntfy-android's source, not observed.
  - **Updates after enforcement.** Whether every update of an unregistered app
    warns, and so whether silent self-update survives 2027, is UNVERIFIED;
    re-run S7 when an image with enforcement exists.
- **Push depends on a second service.** If ntfy is down, nothing arrives. The
  WorkManager catch-up keeps widgets roughly current, and the web UI still
  works.
- **The ntfy app's permanent notification** and its battery use are the price
  of not using FCM.
- **The push allowlist trusts the operator's host list.** With no address
  check, a wrong entry in `MUSTER_PUSH_EXTRA_HOSTS` lets members make muster
  POST to that host. The list is exact names, set only by the operator, and
  empty by default, and with redirects refused (server change 21) a push
  cannot be bounced from a listed host to an unlisted one.
- **The overlay (Phase 6) cannot promise "always".** Under Android 15's
  gating it does not come back by itself after a reboot or a kill, and it costs
  a second ongoing notification and a resident process.
- **Developer verification** could make sideloaded updates noisy or blocked
  from 2027 if the app is not registered, if the free limited-distribution
  terms change, or if their "no commercial intent" framing is enforced. With
  no paid account, these are the only registration paths.
- **Android policy churn:** background starts were tightened in Android 14, 15
  and 17; Live Update rules are new. Each targetSdk bump needs a pass over the
  step-up activity, bubbles and the Live Update.
- ~~**Note attachments are served inline, scripts included**~~ **Closed by
  #207.** `GET /tasks/{id}/attachments/{aid}` used to answer with the stored
  content type and `Content-Disposition: inline` under the app's ordinary CSP,
  so an HTML attachment's inline script ran on muster's origin (where, in the
  shell, the bridge listener answers). Every route that serves uploaded bytes
  now sniffs the bytes and sends `attachment` (except PNG/JPEG/GIF/WebP),
  `nosniff` and a `sandbox` CSP; see [uploads](../uploads.md#serving-uploaded-files).
- **The shell needs a `DownloadListener` (or equivalent) before its gate
  opens:** non-image attachments are now `Content-Disposition: attachment`,
  and a WebView does nothing on one without a listener to hand it to the
  system download manager.
- **The WebView is Chromium's, updated separately.** A WebView regression can
  break the shell without an APK change.
- **Two UIs for one conversation.** A notification and a bubble can show stale
  state when a push was missed; the item fetch re-reads the server before an
  action, and the server refuses an action on an item that has moved on.

## Open questions

1. **The app repo:** public, like muster, or private? Public makes GitHub
   Releases and Obtainium work without a token and holds nothing sensitive
   (the server URL is entered at run time and the release key is offline).
   **Recommended: public.**
2. ~~Refusals on the phone~~ **Decided:** Cancel, Reject and Dismiss stay
   behind the biometric. Every state-changing action is signed, as one rule
   ([which actions are gated](#which-actions-are-gated)).
3. ~~Phones without a strong biometric~~ **Decided** (coordinator, after
   Phase 0 S4): the default requires a biometric-only, hardware-backed key, and
   a phone without one pairs read-only. Allowing a biometric-or-PIN key is a
   muster policy setting, off by default, because such a key survives a new
   fingerprint enrolment. The key type is recorded at pairing and shown on
   Account → Devices, and software-only keys are refused
   ([the step-up key](#the-step-up-key)).
4. ~~Showing WHAT on an unlocked phone~~ **Decided, then reversed: full
   text always.** Phase 0 S11 showed `VISIBILITY_PRIVATE` cannot keep WHAT off
   the lock screen when the user shows all content, and the first decision was
   "WHAT only while unlocked". The operator then chose the opposite: an
   attention notification carries the question, its options and the
   suggested replies on the lock screen too, because a notification that
   cannot be acted on without opening it is the problem
   ([notifications](#notifications)).
5. **Connector approvals** from a notification: add them in a later phase, or
   keep them on the web page?

## Recommended improvements

- **Key attestation.** Verify the step-up key's Android Key Attestation chain
  at pairing, so the server knows the key is hardware-backed and
  biometric-bound rather than trusting the app's claim. It would turn the
  pairing's software-key refusal and key-type record (server change 31) from
  a report the app makes into a fact muster checks. Its value on sideloaded
  phones is UNVERIFIED.
- **Proof of possession on every call.** Bind the device credential to a
  second, non-biometric Keystore key and sign each request, so a copied token
  is useless without the phone.
- **Hide the app from Recents screenshots** on sensitive screens.
- **One decisions.md entry per server change** as it lands, and a `limits.md`
  line for what the phone cannot do (always-on chat heads, push without ntfy).

## App repository layout

```
<app repo>/
├── app/                 the application module: Application, launcher activity,
│                        manifest, network security config, backup rules
├── core/
│   ├── model/           payload v2, device state, action ids (pure Kotlin)
│   ├── net/             OkHttp client for /api/device/*, the signed action client
│   ├── auth/            pairing, the encrypted token store, the step-up key
│   └── data/            DataStore: device state, held replies, settings
├── feature/
│   ├── shell/           the WebView, origin policy, message bridge, back and insets
│   ├── push/            UnifiedPush receiver, payload decoding, routing
│   ├── notify/          channels, MessagingStyle, shortcuts, public versions
│   ├── stepup/          the invisible FragmentActivity and BiometricPrompt
│   ├── bubble/          the bubble's expanded activity
│   ├── widget/          the Glance widgets and their receivers
│   ├── live/            the Live Update and the fleet ongoing notification
│   └── update/          the update checker and PackageInstaller session
├── build-logic/         convention plugins
├── scripts/
│   ├── sign-release     offline: zipalign, apksigner sign, apksigner verify
│   └── publish-release  write the channel manifest, upload the APK
└── .github/workflows/   ci.yml, release.yml
```

Each `feature/*` module depends only on `core/*`; `app` wires them together.
`core/model` holds the action-id table that must match muster's route ledger
(server change 26).

## Release pipeline

1. **CI on every push and pull request:** lint, unit tests, an instrumented test
   run on an emulator for the step-up activity and notification routing, and a
   debug-signed APK as an artifact.
2. **A tag** `vX.Y.Z` builds the **unsigned** release APK reproducibly
   (`versionCode` from the tag) and attaches it, with its sha256, to a draft
   GitHub Release.
3. **Offline signing.** The operator downloads the unsigned APK, checks its
   sha256, and runs `scripts/sign-release` on the machine that holds the key:
   zipalign, `apksigner sign` (v2 and v3), `apksigner verify --print-certs`,
   and a check that the certificate fingerprint is the recorded one.
4. **Publish.** `scripts/publish-release` uploads the signed APK to the
   self-hosted channel, then writes the manifest (`version_code`, `url`,
   `sha256`, `min_supported`) last, so a phone never sees a manifest that
   points at a missing file. The signed APK is also attached to the GitHub
   Release, which Obtainium tracks.
5. **Rollout.** Phones pick it up on their next check. `min_supported` lets
   muster's server changes require a newer app when a route changes.

## Sources

Dates are the page's "last updated" date where it shows one; otherwise the
page was accessed 2026-10-20.

**Phase 0**

- Phase 0 spike results (S3, S4, S7–S12; measured on emulators and against ntfy; app repo `main` at merge commit `f652f32`): <https://github.com/ZacxDev/muster-android/blob/f652f3256bbe487e9babb467e5f509a41ef54068/docs/phase0-results.md>
- Developer verification terms (cited by S7): <https://developer.android.com/developer-verification/console/terms> (effective 2025-11-11)

**Android platform**

- Notifications, building, RemoteInput, mutable PendingIntents: <https://developer.android.com/develop/ui/views/notifications/build-notification> (updated 2026-10-16)
- Android 12 behaviour changes (trampolines, PendingIntent mutability): <https://developer.android.com/about/versions/12/behavior-changes-12> (updated 2026-10-16)
- Android 12 features (`setAuthenticationRequired`): <https://developer.android.com/about/versions/12/features> (updated 2026-10-16)
- Android 12 behaviour changes, all apps (untrusted touches): <https://developer.android.com/about/versions/12/behavior-changes-all> (updated 2026-10-16)
- Background activity starts: <https://developer.android.com/guide/components/activities/background-starts> (updated 2026-05-18)
- Biometric authentication: <https://developer.android.com/identity/sign-in/biometric-auth> (updated 2026-10-12)
- Conversations: <https://developer.android.com/develop/ui/views/notifications/conversations> (updated 2026-10-16)
- Notification permission: <https://developer.android.com/develop/ui/views/notifications/notification-permission> (accessed 2026-10-20)
- Progress-centric notifications: <https://developer.android.com/develop/ui/views/notifications/progress-centric> (updated 2026-10-16)
- Live Updates: <https://developer.android.com/develop/ui/views/notifications/live-update> (updated 2026-10-16)
- MetricStyle: <https://developer.android.com/develop/ui/views/notifications/metric-style> (accessed 2026-10-20)
- Bubbles: <https://developer.android.com/develop/ui/views/notifications/bubbles> (updated 2026-10-16)
- Foreground service types: <https://developer.android.com/develop/background-work/services/fgs/service-types> (updated 2026-10-16)
- Foreground service timeouts: <https://developer.android.com/develop/background-work/services/fgs/timeout> (updated 2026-10-16)
- Foreground services from the background: <https://developer.android.com/develop/background-work/services/fgs/restrictions-bg-start> (updated 2026-10-16)
- Android 15 behaviour changes: <https://developer.android.com/about/versions/15/behavior-changes-15> (updated 2026-10-16)
- Android 16 behaviour changes: <https://developer.android.com/about/versions/16/behavior-changes-all> (updated 2026-10-16)
- Android 17 behaviour changes: <https://developer.android.com/about/versions/17/behavior-changes-17> (updated 2026-10-16)
- Glance releases: <https://developer.android.com/jetpack/androidx/releases/glance> (updated 2026-10-12)
- Glance app widgets: <https://developer.android.com/develop/ui/compose/glance/glance-app-widget> (updated 2026-09-22)
- androidx.webkit releases: <https://developer.android.com/jetpack/androidx/releases/webkit> (accessed 2026-10-20)
- WebViewCompat reference: <https://developer.android.com/reference/androidx/webkit/WebViewCompat> (accessed 2026-10-20)
- Insecure WebView native bridges: <https://developer.android.com/privacy-and-security/risks/insecure-webview-native-bridges> (updated 2024-10-15)
- Credential Manager in WebView: <https://developer.android.com/identity/sign-in/credential-manager-webview> (updated 2026-02-26)
- Credential Manager prerequisites (asset links): <https://developer.android.com/identity/credential-manager/prerequisites> (updated 2026-02-26)
- PackageInstaller.SessionParams: <https://developer.android.com/reference/android/content/pm/PackageInstaller.SessionParams> (accessed 2026-10-20)
- apksigner: <https://developer.android.com/tools/apksigner> (updated 2026-03-05)
- Network security config: <https://developer.android.com/privacy-and-security/security-config> (updated 2026-08-28)
- Security with network protocols (pinning): <https://developer.android.com/privacy-and-security/security-ssl> (updated 2025-06-29)
- Cryptography (security-crypto deprecation): <https://developer.android.com/privacy-and-security/cryptography> (updated 2026-03-06)
- Target API level requirements: <https://developer.android.com/google/play/requirements/target-sdk> (updated 2026-10-16)

**Developer verification**

- Rolling out to all developers: <https://android-developers.googleblog.com/2026/03/android-developer-verification-rolling-out-to-all-developers.html> (posted 2026-03-30, updated 2026-09-29)
- Enforcement scope (participating stores, select regions, certified devices), a later post: <https://android-developers.googleblog.com/2026/06/android-developer-verification.html> (2026-06-18)
- FAQ: <https://developer.android.com/developer-verification/guides/faq> (accessed 2026-10-20)
- Limited distribution: <https://developer.android.com/developer-verification/guides/limited-distribution> (updated 2026-09-30)
- F-Droid's open letter: <https://f-droid.org/2026/02/24/open-letter-opposing-developer-verification.html> (2026-02-24)

**Push**

- UnifiedPush server guidance: <https://unifiedpush.org/developers/intro/> (accessed 2026-10-20)
- UnifiedPush distributors: <https://unifiedpush.org/users/distributors> (accessed 2026-10-20)
- UnifiedPush at five years (RFC 8291 and 8292 required): <https://f-droid.org/2026/01/08/unifiedpush-5-years.html> (2026-01-08)
- UnifiedPush Android connector: <https://central.sonatype.com/artifact/org.unifiedpush.android/connector> (accessed 2026-10-20)
- ntfy on a phone, instant delivery: <https://docs.ntfy.sh/subscribe/phone/> (accessed 2026-10-20)
- ntfy FAQ (battery): <https://docs.ntfy.sh/faq/> (accessed 2026-10-20)
- ntfy configuration (`up*` topics): <https://docs.ntfy.sh/config/> (accessed 2026-10-20)
- FCM server auth: <https://firebase.google.com/docs/cloud-messaging/auth-server> (updated 2026-10-16)
- FCM message priority: <https://firebase.google.com/docs/cloud-messaging/android/message-priority> (updated 2026-10-16)
- PushManager in WebView (browser-compat-data): <https://developer.mozilla.org/en-US/docs/Web/API/PushManager> (accessed 2026-10-20)

**Wrappers and distribution**

- Trusted Web Activity overview: <https://developer.chrome.com/docs/android/trusted-web-activity/overview> (2020-02-04)
- Bubblewrap: <https://github.com/GoogleChromeLabs/bubblewrap> (accessed 2026-10-20)
- Capacitor configuration (`server.url`): <https://capacitorjs.com/docs/config> (accessed 2026-10-20)
- Capacitor local notifications: <https://capacitorjs.com/docs/apis/local-notifications> (accessed 2026-10-20)
- Capacitor push notifications: <https://capacitorjs.com/docs/apis/push-notifications> (accessed 2026-10-20)
- Compose Multiplatform supported platforms: <https://kotlinlang.org/docs/multiplatform/supported-platforms.html> (updated 2025-09-10)
- Obtainium: <https://github.com/ImranR98/Obtainium> (accessed 2026-10-20)
- Self-hosted F-Droid repo: <https://f-droid.org/docs/Setup_an_F-Droid_App_Repo/> (accessed 2026-10-20)
- Accrescent's future: <https://accrescent.app/blog/posts/the-future-of-accrescent/> (2025-08-04)
- WebAuthn origins from native apps: <https://corbado.com/blog/webauthn-origin-validation-native-apps> (accessed 2026-10-20)
