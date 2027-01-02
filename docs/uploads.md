# File attachments

The composer on a mirrored window's Rendered and Terminal views, on a
dispatched agent's Terminal view, on an officer's Chat tab
([Chat with it](officers-builtin.md#chat-with-it)), and in your chief's chat
([below](#the-chiefs-chat)) can attach files: tap the paperclip, paste an
image, or drop a file on the composer (an officer's Chat tab only where the
officer can fetch the file: [below](#an-officers-chat)). The file is uploaded at once and shows
above the input as a chip (a thumbnail for an image, an icon for anything else,
its name and size). × takes it off again and ends its link.

On Send, each attachment adds one line to the message:

```
[attached: shot.png (image/png, 312 KB) https://muster.example/f/<id>?exp=…&sig=… — download with curl -sSfo shot.png 'https://muster.example/f/<id>?exp=…&sig=…']
```

The agent gets a **short-lived link on muster's own public URL**, signed by
muster. muster streams the file from the object store when the link is
fetched, so the link works from any host that can reach muster, whether or not
it can reach the object store. In the transcript, the line is drawn as the same
chip, never as the raw link, with **Revoke** beside it.

## Configuration

See [configuration](configuration.md#muster-server-optional-features) for the
variables: `MUSTER_S3_ENDPOINT`, `MUSTER_S3_BUCKET`, `MUSTER_S3_ACCESS_KEY`,
`MUSTER_S3_SECRET_KEY`, `MUSTER_S3_REGION`, `MUSTER_UPLOAD_SIGNING_KEY`,
`MUSTER_UPLOAD_MAX_BYTES` and `MUSTER_UPLOAD_LINK_TTL`. `MUSTER_PUBLIC_URL`
and a database are also needed. With the Compose stack, the `s3` profile
bundles a store with its bucket and lifecycle rule, and two `.env` lines
(`S3_STORE_SECRET_KEY`, `MUSTER_UPLOAD_SIGNING_KEY`) turn attachments on: [features.md](features.md#attachments).

A partial or invalid set turns the feature **off**, not the server: no
paperclip is drawn, every upload route and `GET /f/{id}` answer 404, and the
boot banner's `file attachments:` line says `OFF (MISCONFIGURED)` and why.

The access key needs only this, on the bucket (S3/MinIO policy):

```json
{
  "Version": "2012-10-17",
  "Statement": [
    {"Effect": "Allow",
     "Action": ["s3:GetObject", "s3:PutObject", "s3:DeleteObject", "s3:AbortMultipartUpload"],
     "Resource": ["arn:aws:s3:::<bucket>/uploads/*", "arn:aws:s3:::<bucket>/pages/*",
                  "arn:aws:s3:::<bucket>/plugin-content/*"]},
    {"Effect": "Allow",
     "Action": ["s3:ListBucket", "s3:GetBucketLocation", "s3:GetLifecycleConfiguration",
                "s3:ListBucketMultipartUploads"],
     "Resource": ["arn:aws:s3:::<bucket>"]}
  ]
}
```

`pages/*` is where files sent through a [shareable page](pages.md#files) are
kept, until their page is deleted. Give it no lifecycle rule.

`plugin-content/*` is where the media of an [approved content
set](#content-set-media) are kept, until muster deletes them. Give it no
lifecycle rule either: with plugins on, a boot that finds one is refused (a key
that cannot write and delete there is only a boot WARNING, and content-set
binds fail until it can).

`s3:AbortMultipartUpload` and `s3:ListBucketMultipartUploads` are what let a
failed upload be cleaned up. A file over 5 MiB is written as a multipart
upload, and when the upload fails (the client goes away, the read deadline
passes, the file is over the cap) muster aborts it and removes anything it
left. Without these two permissions the parts stay in the bucket.
(`s3:ListMultipartUploadParts` is not needed: measured against MinIO, cleanup
works without it.)

Give the bucket a lifecycle rule for `uploads/` — **and only for `uploads/`**
(a rule with no prefix also expires `pages/` and `plugin-content/`) — that
does both of these:

- **expires objects** after longer than the link lifetime. An expired link
  stops working, but its object stays in the bucket.
- **aborts incomplete multipart uploads**, for a muster process killed in the
  middle of an upload, which cannot clean up after itself.

```json
{"Rules": [{"ID": "muster-uploads", "Status": "Enabled", "Filter": {"Prefix": "uploads/"},
            "Expiration": {"Days": 8},
            "AbortIncompleteMultipartUpload": {"DaysAfterInitiation": 1}}]}
```

Apply it with `mc ilm import <alias>/<bucket> < rule.json`, or your store's
equivalent. ⚠ **MinIO accepts the rule but drops its
`AbortIncompleteMultipartUpload` action** (measured: `mc ilm export` returns
the rule without it). On MinIO, abandoned uploads are removed by the server's
own `api stale_uploads_expiry` (24h by default) instead.

At boot muster reads the bucket's lifecycle (that is what
`s3:GetLifecycleConfiguration` is for). It logs a WARNING for each action that
no rule covers on `uploads/`, so on MinIO the incomplete-upload warning always
appears and names `stale_uploads_expiry`. Without the permission, it logs that
it could not tell.

## Behaviour

- **Gated like dictation.** `POST /uploads` needs a signed-in, same-origin
  request and asks no step-up: an upload types into nothing. The line reaches a
  session only through Send, which is gated as if it had been typed.
- **The type comes from the bytes**, never from the browser or the filename.
  Only PNG, JPEG, GIF and WebP are served inline. A PDF is an attachment typed
  `application/pdf`; HTML, SVG, XML and anything unrecognised is an attachment
  typed `application/octet-stream`. See [Serving uploaded files](#serving-uploaded-files)
  for the headers every response carries.
- **The object key is random** (`uploads/<128-bit id>`). The original filename
  is stored for the owner only; agents and download headers see a reduced name
  of `[A-Za-z0-9._-]` characters.
- **`GET /f/{id}` answers 404** for a bad or tampered signature, an expired
  link, a revoked upload or an unknown id: one answer for all of them. The
  signature is HMAC-SHA256 over the id and the expiry, compared in constant
  time.
- **Revoke** (in the transcript, or × in the composer) marks the upload
  revoked, so its link answers 404 at once, and deletes the object.
- **Thumbnails** are served through `GET /uploads/{id}/file`, which only the
  owner's session can read, never through the signed link.
- **Limits:** 25 MiB per file by default (up to 100 MiB). A file is streamed to
  the store in 5 MiB parts, never held whole. Each user can have 2 uploads in
  progress at once, under a server-wide ceiling of 8, and a request has 3
  minutes to deliver its body before it is cut off (408). A body that ends
  before its boundary is refused (400), never stored truncated.
- **Downloads are not time-limited.** A slow agent gets the whole file: only
  the store's first response is bounded (30 s), never the transfer. `HEAD` on a
  link answers from the object's metadata without fetching it.

## Serving uploaded files

A file someone uploaded is served from muster's own origin, so a file that a
browser renders as a page (HTML, SVG, XHTML, or anything it sniffs as one)
would run its script **as muster**, with the signed-in operator's session:
stored XSS. Seven routes serve uploaded bytes, and all seven answer through one
function, `uploads.SetServeHeaders`:

| Route | Who | Bytes |
|---|---|---|
| `GET /f/{id}?exp=…&sig=…` | anyone with the signed link (an agent) | an upload, from the object store |
| `GET /uploads/{id}/file` | the owner's session (thumbnails, Open) | an upload, from the object store |
| `GET /agent/officer/chat-files/{id}?chat=…&exp=…&sig=…` | an egress-locked officer's instance, with its own token and a credential for that file and that chat ([below](#the-in-pod-line)) | an upload, from the object store |
| `GET /tasks/{id}/attachments/{aid}` | a session | a task's attachment, from Postgres |
| `GET /asks/asks/{id}/attachments/{upload id}` | a session that may read the ask | an ask's attachment, from the object store ([below](#an-asks-attachments)) |
| `GET /s/{token}/assets/{id}` | a page's live share link (its shell) | an author asset the page's current version uses ([pages.md](pages.md#assets)) |
| `GET /pages/{id}/versions/{v}/assets/{asset id}` | the page owner's session (their view's shell) | an author asset version `v` uses |
| `GET /page-media/{cap}` | a page's frame's `<video>` or `<audio>`, with a stream cap its shell minted | a video or audio asset, in ranges ([pages.md](pages.md#how-a-page-gets-its-assets)) |

The asset routes differ from the rest: an asset's id never names other bytes, so they send `Cache-Control: private, max-age=31536000, immutable` in place of `no-store`; each goes out as its own asset type (never HTML), always as an attachment, under its own sandbox policy, and only to a fetch or a media element (`Sec-Fetch-Dest`); and each answers a `Range` ([pages.md](pages.md#never-a-page)).

Each response is decided from the type **sniffed from the bytes** at serve
time, never from what the uploader claimed (a task attachment's stored type is
not read: rows written before this rule hold the uploader's claim). Every
response carries all of:

- `Content-Disposition: attachment`, except for PNG, JPEG, GIF and WebP, which
  are `inline` so a thumbnail can show. SVG and PDF are attachments. The
  filename is reduced to `[A-Za-z0-9._-]`, so it cannot break out of its quotes.
- a `Content-Type` that never names markup: HTML, SVG and XML go out as
  `application/octet-stream`.
- `X-Content-Type-Options: nosniff`, so the browser keeps the type it was given.
- `Content-Security-Policy: default-src 'none'; img-src 'self'; style-src 'unsafe-inline'; frame-ancestors 'none'; sandbox`.
  `sandbox` with no `allow-*` token gives the response an opaque origin and runs
  no script, so even a file that some client did render as a page could not act
  as muster. It replaces the app's own page CSP, which allows inline script.
- `Cache-Control: private, no-store`.

A task attachment's stored `contentType` is the uploader's **label**, kept as
given so the UI can show it; it never decides how the file is served.

The `filename=` parameter is an ASCII fallback (`[A-Za-z0-9._-]`; a stem with
nothing ASCII left keeps its extension, so `報告.pdf` is `file.pdf`). When that
lost anything, an RFC 5987 `filename*=UTF-8''…` carries the original name,
percent-encoded byte by byte, so no quote, `;`, backslash or line break in a
name can reach the header.

muster never hands out a presigned object-store URL: every download is
streamed through muster, so these headers cannot be skipped by fetching the
object directly.

**A separate origin is not needed for this.** The headers above close the hole
for every route (a test opens an uploaded HTML file in a real browser and
watches it not run). A separate download origin (a different registrable
domain, so a script that did run would hold no muster cookie) would be a
further layer; it is recommended if muster ever needs to show an uploaded
document inline, which today it does not.

## An ask's attachments

An agent's [attention ask](attention.md#attachments-and-context) can carry up
to 4 files, stored in this same upload store as the asker's owner's uploads (no
second store). They arrive from where the agent is, never from a browser:

| Route | Who sends | Credential |
|---|---|---|
| `POST /mirror/ask-attachments?filename=<name>` | a mirror host's `muster-mirror`, for one of its sessions' `attention_ask` (of any runtime) | the host's mirror token, and the calling session, which the host must list running now: a Claude Code session's id in `X-Muster-Claude-Session`, or another runtime's session key in `X-Muster-Agent-Session` (`opencode:<id>`, `codex:<id>`; `muster-mirror` also sends `X-Muster-Client` with the runtime's name, which the route does not require, but a request carrying that marker must name the key), never both, by the same rule as the [MCP door](attention.md#mirrored-opencode-and-codex-sessions) |
| `POST /agent/ask-attachments?filename=<name>` | `ccd ask-attach <path>` in a dispatched claude-code agent's pod | the agent's own token (`X-Muster-Token`) |
| `DELETE /mirror/ask-attachments/{id}` | a mirror host taking back an upload whose ask was not filed | as the POST: the upload is revoked and its object deleted; only its owner's uploads (another id is 404) |

The body is the file itself. Each answers `201 {"id", "name", "type", "size"}`.
On top of the rules above, an ask's file is held to **10 MiB** (or the store's
own cap, if smaller), and its **sniffed** type must be PNG, JPEG, GIF, WebP,
PDF, plain text, XML (SVG) or ZIP: anything else is a 415, before a byte is
stored. The routes share the composer's in-flight limits. All three are 404
while attachments are off. A mirror host resolves a session's paths against
its working directory: a Claude Code session's process's, an opencode
session's as its opencode server records it
([attention.md](attention.md#attachments-and-context)). The senders never send a hidden file (a path whose
resolved location below the working directory has a part starting with `.`),
and open the file without following a link or blocking, refusing it unless it
is still the file they checked. An ask's upload's row lives **7 days** (the
longest an ask can stay open), not `MUSTER_UPLOAD_LINK_TTL`; no signed link is
ever minted for it.

They are served to people through the ask, never through a signed link:

| Route | Who | Bytes |
|---|---|---|
| `GET /asks/asks/{id}/attachments/{upload id}` | a session that may read the ask (its owner, or a member of the team that owns it) | an upload the ask names, from the object store |

with the same headers as every other route here. The route reads the upload's
row on every request: revoked or past its 7 days is 404, whether or not the
object is still in the bucket. The object itself lives as long as the
`uploads/` lifecycle rule keeps it (8 days in the example above).

## Content set media

An entry of an [approved content set](plugins.md#approved-content-sets) has
its media bound before its day, so its owner can see them during its veto
window, and the set's plugin reads them from muster on the day it posts. They
are kept under **`plugin-content/<entry>/<random id>`** — outside `uploads/`
— and served only to the owner (row-level security), on the Asks page's review
card and the officer's page, and to the set's own plugin.

🔴 **Give `plugin-content/` no lifecycle rule.** A set is scheduled up to 180
days ahead, so no fixed expiry is right for its media. These media used to be
kept under `uploads/plugin-content/`, where the `uploads/` rule (8 days, as in
the example above) deleted every medium of a set bound longer ago than that:
the plugin's read of the medium was then a 502 and nothing posted. With
plugins on, muster reads the bucket's lifecycle at boot and **refuses to
boot** when an enabled rule would expire objects under `plugin-content/` (a
rule with no prefix counts) — the one refusal, because that is a known hazard.
Everything else is a loud WARNING and the server boots: a lifecycle it cannot
read, a bucket that does not answer, and a key that cannot write and delete
one object there ([the policy above](#configuration)); binding a content
entry's media then fails with a 502 until the store takes it. (Shareable
pages refuse the boot on a failed write — but only with `MUSTER_PAGES=1`, an
explicit opt-in; content sets are on whenever plugins are.) The `uploads/`
rule may keep its short expiry.

**muster deletes them itself**, about hourly, once no post can need them:
the entry was vetoed or posted, or its set was rejected, suspended or has
expired. An entry still scheduled, due, in its veto window, or consumed by a
draft that has not gone out (a failed draft is retried by reading them again)
keeps its media until it is posted or its set expires. A delete that fails is
logged and tried again on the next pass. A re-binding deletes the objects it
replaced at once, as before. Once deleted, the owner's view shows "media
deleted" and the plugin's read answers 409.

Media bound before this change keep their `uploads/plugin-content/` keys:
they are still served and deleted as above, nothing moves them, and the
`uploads/` rule may still expire them first — they age out with their sets.

## The chief's chat

Your chief's chat, on its page and in its panel, has the same paperclip: the
same button, the same upload route and store, the same limits, chips, × and
refusal messages. Its Send adds the same line to the message, so the chief
gets a file exactly as an agent does: a short-lived signed link on muster's
public URL, which it downloads with the `curl` the line spells out.

Where the chief runs decides only how it reaches that URL:

| The chief runs | How it fetches the file |
|---|---|
| in a pod (Kubernetes) | over public HTTPS (443), the egress its NetworkPolicy allows, as a dispatched agent's pod does. It works when `MUSTER_PUBLIC_URL` resolves to a public address; one that resolves to a private address is outside that policy, for the chief and agents alike. |
| in the Compose add-on's container | over the network its container is on, which is not confined: it needs to reach `MUSTER_PUBLIC_URL` from that container. |
| on one of your machines | its chat is that window's Rendered view, whose composer already had the paperclip; the machine fetches the link as any of your sessions there does. |

Only the chief's **owner** gets the paperclip. This is a deliberate
difference from an agent's composer: a team's chief is a room every member of
the team reads, so its chat draws no paperclip for anyone, and neither does
anyone else's view of a person's chief. Sending is otherwise the same as an
agent's: the chief's send doors take a message with attachment lines as they
take any other, and the signed link in the line is what grants the file.

A guest account reaches none of these routes. The file itself is served to
people only through its owner's session (thumbnails, Open), as for every
upload; the signed link in the message is what the chief uses.

A message the chief's chat gives back to the box unsent (the chief stayed
busy) comes back without its attachment lines: the box never shows a signed
link. Attach the files again.

## An officer's chat

An officer's Chat tab has the same paperclip **only where the officer can
fetch the file**. Anyone who can chat with an officer can attach files there
(each person's chat with it is their own). Where its instances run decides how
the file reaches it:

| The officer runs | How it fetches the file |
|---|---|
| in a pod (Kubernetes), with the connect port offered (`MUSTER_AGENT_CONNECT_URL` set) | **through muster's connect port** — the one address its egress-locked pod reaches ([officers.md](officers.md#the-instances-network)), the same port its MCP tools and GitHub reads use. The officer is not sent the public link: the line it gets says to save it under `files/<chat>/<id>-<name>` in its working directory, with one `mkdir -p … && curl` inside its pod against `$MUSTER_CONNECT_URL/agent/officer/chat-files/<id>?chat=…&exp=…&sig=…` with its own token (`-H "X-Muster-Token: $MUSTER_HOOK_TOKEN"`), both read from the pod's environment ([below](#the-in-pod-line)). The live paperclip. |
| in a pod (Kubernetes), with no connect port offered | **it cannot.** Its pod reaches no public address and no muster port, so it could never open the file. Its Chat tab draws the **muted** paperclip, saying it can't open files attached here; tapping it does nothing. The officer egress settings (`MUSTER_OFFICER_EGRESS_CIDRS`, `MUSTER_OFFICER_EGRESS_DNS`) do not change this: they admit the model API's own address blocks, not muster's. |
| in the Compose add-on's container | over the network its container is on, which is not confined, as the Compose chief does: the public link, and the live paperclip. It needs to reach `MUSTER_PUBLIC_URL` from that container. |
| on one of your machines (`runtime: host`) | it has no Chat tab: you chat with it in its window, whose composer has the paperclip ([chief's chat](#the-chiefs-chat), last row). |

Which row applies is read off the same configuration the pod is built from
(`agentspec.OfficerReachesPublicAddresses` and
`agentspec.OfficerReachesConnectSurface`: the pod's network policy and whether
it is told `MUSTER_CONNECT_URL`), never set separately, so the paperclip cannot
offer a file the officer's pod cannot fetch. Nothing widens the pod's network.
With attachments off on the server, a locked officer with no connect port says
the officer's reason too: turning attachments on would not help it.

### The in-pod line

```
[attached: shot.png (image/png, 312 KB) — fetch it inside your pod into files/<chat>/<id>-shot.png with mkdir -p files/<chat> && curl -sSfo files/<chat>/<id>-shot.png -H "X-Muster-Token: $MUSTER_HOOK_TOKEN" "$MUSTER_CONNECT_URL/agent/officer/chat-files/<id>?chat=<chat>&exp=…&sig=…"]
```

The file is saved under its chat and its id (`files/<chat>/<id>-<name>`,
relative to the officer's working directory), never as a bare name: the chat
sessions of one instance share one workspace, so two people attaching
`image.png` would otherwise overwrite each other's file.

Only muster writes this line. In what a person types into the chat, muster
breaks the line's opening words ("fetch it inside your pod", any case) and
every spelling of `MUSTER_HOOK_TOKEN` before the officer sees it, so a typed
imitation cannot pass for it or have the officer send its own token.

Only the copy of your message the officer's Claude Code receives carries it.
The chat keeps the line you sent, so the transcript draws the same chip with
**Revoke**, and no credential is ever shown on screen.

The credential (`exp`, `sig`) is an HMAC under the upload signing key, in a
domain of its own (a public link's signature never works as one, nor one as a
public link). It covers the file's id, the chat's id — which names the person
and the officer — and its expiry: **one hour** after the message is sent, or
the upload's own expiry if that is sooner. `GET /agent/officer/chat-files/{id}`
serves the file only when **all** of these hold, and answers 404, one answer
for every refusal, otherwise:

- the caller presents an officer instance's **own** token (the shared hook and
  service tokens are refused, as on every agent route);
- the chat it names is **that** officer's chat with the person it names;
- the calling instance holds that chat now (its session there, with the lane
  secret muster keeps for it) — another officer's instance, or another of the
  same officer's instances, is refused;
- the signature verifies for **that** file and **that** chat, and it has not
  expired;
- the file is still **that person's** upload, not revoked and not past its own
  expiry — a credential naming another person's file is refused even if
  signed.

⚠ **These checks hold at the HTTP layer, and the pod is one trust domain.**
No credential opens another file, another person's chat, or works from
another officer's or another instance's token. But inside the pod, every
chat session of an instance — one per person chatting with it, up to the
instance's cap — runs as the same user in the same workspace, so a file one
person's chat saved there can be read by the instance's other chat sessions,
as any of their working files can. Separating people's chats inside one
pod is not something this path provides.

The route is on the connect listener (under `/agent/officer`, a prefix it
already serves), and answers 404 on a server whose officers reach a public
address or have no connect port.

## Not done

- A dispatched agent's chat page (not the chief's) has no paperclip; attach
  from the agent's Terminal view.
- Thumbnails are the original image scaled by the browser, not a resized copy.
