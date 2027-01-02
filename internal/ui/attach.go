package ui

import (
	"encoding/json"
	"net/url"
	"strconv"
	"strings"

	g "maragu.dev/gomponents"
	. "maragu.dev/gomponents/html"

	"github.com/ZacxDev/muster/internal/cctranscript"
	"github.com/ZacxDev/muster/internal/features"
	"github.com/ZacxDev/muster/internal/uploads"
)

// FILE ATTACHMENTS IN THE COMPOSER (internal/uploads; internal/api's
// uploads.go).
//
// The paperclip in the composer's button row (and pasting an image, or
// dropping a file on the composer) uploads the file at once; it then sits
// ABOVE the input as a chip — a thumbnail for an image, an icon for anything else, its name and
// size, and × to take it off again (which revokes its link). On Send, each
// chip's line (uploads.AgentLine: a short description and a muster-signed
// link) is appended to the message, so the agent receives text it can act on
// and the person never sees the raw signed URL.
//
// 🔴 THE LINE IS ADDED WHERE THE TEXT IS SENT, BY THE COMPOSER'S OWN SCRIPT
// (window.musterAttach.compose, called by mirrorComposerScript's body() and by
// native() before the browser submits). Every send route, the queue
// included, receives an ordinary message: none of them needed to change, and
// the server's checks on a message (size, plain text, step-up) apply to the
// line exactly as if it had been typed.
//
// In a TRANSCRIPT the same line is drawn as the same chip (promptBody), its
// thumbnail through the OWNER's route (UploadFilePath, session-gated) — never
// through the signed link — with Revoke beside it. So is a message still on
// its way: the composer's pending bubble draws the chip the upload's reply
// carries (uploadReply.Chip, AttachmentChipHTML), and a message Claude Code
// holds in its queue is drawn with it too (cc_queued.go) — never the raw line.

// attachIDs names the elements of ONE composer's attachments, so the same
// control, chips box and script serve every composer that has a paperclip
// (one rule, one place): the mirrored and Terminal views' composer
// (composerAttach) and the chief's chat form (chatAttach, agents_detail.go).
type attachIDs struct {
	// Form is the composer's form: the script binds once per form, and
	// hangs its API on it (form.musterAttach), which that composer's own send
	// script reads at the press.
	Form string
	// Button and Picker are the paperclip and its hidden file input; Off is
	// the muted paperclip drawn when attachments are off on this server.
	Button, Picker, Off string
	// Box holds the chips, above the input; Input is the message box (a
	// paste of a file into it attaches the file); Drop is the element a
	// dropped file lands on.
	Box, Input, Drop string
	// Note is the status line the script says a refusal or "still
	// uploading" in. OwnNote: the composer has no such line of its own, so
	// attachNote draws one (the chief's chat form; the mirrored composer's is
	// its #mv-note).
	Note    string
	OwnNote bool
}

// composerAttach is the mirrored and Terminal views' composer
// (mirror_compose.go).
var composerAttach = attachIDs{Form: "mv-form", Button: "mv-attach", Picker: "mv-file", Off: "mv-attach-off",
	Box: "mv-attachments", Input: "mv-input", Drop: "mv-compose", Note: "mv-note"}

// chatAttach is the chief's chat form (agentChatPane): the same button, the
// same chips and the same script as composerAttach, on the chat form's own
// elements.
var chatAttach = attachIDs{Form: "chat-form", Button: "chat-attach", Picker: "chat-file", Off: "chat-attach-off",
	Box: "chat-attachments", Input: "chat-input", Drop: "chat-form", Note: "chat-attach-note", OwnNote: true}

// UploadPath is where the composer posts a file.
const UploadPath = "/uploads"

// UploadFilePath is the owner's view of upload id (thumbnail, Open).
func UploadFilePath(id string) string { return UploadPath + "/" + url.PathEscape(id) + "/file" }

// UploadRevokePath is where the owner revokes upload id's link.
func UploadRevokePath(id string) string { return UploadPath + "/" + url.PathEscape(id) + "/revoke" }

// The attach control's and chips' accessible names and inline messages.
const (
	attachLabel          = "Attach a file"
	AttachRemoveLabel    = "Remove attachment"
	AttachRevokeLabel    = "Revoke this link"
	AttachRevoked        = "Link revoked"
	AttachUploading      = "Uploading…"
	AttachFailed         = "That file could not be attached."
	AttachStillUploading = "Wait for the attachment to finish uploading."
)

// attachButtonClass is the paperclip's look: a 40px square in the mic's
// clothes (dictateButtonClass), one of the controls of the composer's BUTTON
// ROW, shown whether the box is collapsed or open (operator ask: "remove the
// absolutely positioned attachment icon button from the text area and just
// always show the dedicated attachment icon button"). It is never placed
// inside the input, so the input carries no padding for it.
const attachButtonClass = "press inline-flex min-h-[40px] min-w-[40px] shrink-0 items-center justify-center rounded-xl bg-s2 text-fg2 ring-1 ring-inset ring-line transition hover:bg-s3 hover:text-fg disabled:opacity-60"

// attachControlOrOff is the paperclip of the composer's button row:
// attachControl, or — when attachments are off on this server (path "" and
// off) — a MUTED paperclip in its place, linking to the feature's ⓘ sheet on the
// Features page — or, with why set, a muted paperclip saying why (a composer
// whose reader cannot fetch a file's link, whatever the feature's state).
// Nothing for neither.
func attachControlOrOff(ids attachIDs, path string, off bool, why string) g.Node {
	if path == "" && off {
		if why != "" {
			return attachUnreachableControl(ids, why)
		}
		return attachOffControl(ids)
	}
	return attachControl(ids, path)
}

// AttachOffLabel is the muted paperclip's accessible name and tooltip: that
// the feature is not on, who turns it on and where — never "on this server"
// or "how to turn them on" (the jargon audit's F027). One sentence for every
// viewer: its link is the feature's row on the Features page, whose setup is
// an admin's only (Features.Setup), so an admin following it finds the setup
// and anyone else is told to ask.
const AttachOffLabel = features.AttachmentsName + " aren't turned on. An admin turns them on under Features."

// attachOffControl is the muted paperclip: a link, not a button.
func attachOffControl(ids attachIDs) g.Node {
	return A(ID(ids.Off), Href(FeatureHref(features.Attachments)), g.Attr("data-feature-off", features.Attachments),
		g.Attr("aria-label", AttachOffLabel), g.Attr("title", AttachOffLabel),
		Class(attachButtonClass+" opacity-40 hover:opacity-100"),
		g.Raw(`<svg class="h-5 w-5" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="m21.44 11.05-9.19 9.19a6 6 0 0 1-8.49-8.49l8.57-8.57A4 4 0 1 1 18 8.84l-8.59 8.57a2 2 0 0 1-2.83-2.83l8.49-8.48"/></svg>`))
}

// attachUnreachableControl is the muted paperclip of a composer whose reader
// cannot open an attached file (ComposerView.UploadOffWhy): the same place
// and look as attachOffControl, saying why, and a link to nothing — turning
// the feature on would not change it.
func attachUnreachableControl(ids attachIDs, why string) g.Node {
	return Span(ID(ids.Off), g.Attr("role", "img"), g.Attr("data-attach-unreachable", ""),
		g.Attr("aria-label", why), g.Attr("title", why),
		Class(attachButtonClass+" opacity-40 hover:opacity-100"),
		g.Raw(`<svg class="h-5 w-5" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="m21.44 11.05-9.19 9.19a6 6 0 0 1-8.49-8.49l8.57-8.57A4 4 0 1 1 18 8.84l-8.59 8.57a2 2 0 0 1-2.83-2.83l8.49-8.48"/></svg>`))
}

// attachControl is the paperclip and its hidden file input. Nothing when path
// is "" (uploads are not configured).
func attachControl(ids attachIDs, path string) g.Node {
	if path == "" {
		return nil
	}
	return g.Group([]g.Node{
		// Outside the form's submitted fields: no name, and the script posts it
		// itself (a native submit never carries a file).
		Input(ID(ids.Picker), Type("file"), g.Attr("multiple", ""), g.Attr("hidden", ""), g.Attr("tabindex", "-1"),
			g.Attr("aria-hidden", "true")),
		Button(ID(ids.Button), Type("button"), g.Attr("data-upload", path),
			g.Attr("aria-label", attachLabel), g.Attr("title", attachLabel), Class(attachButtonClass),
			g.Raw(`<svg class="h-5 w-5" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="m21.44 11.05-9.19 9.19a6 6 0 0 1-8.49-8.49l8.57-8.57A4 4 0 1 1 18 8.84l-8.59 8.57a2 2 0 0 1-2.83-2.83l8.49-8.48"/></svg>`)),
	})
}

// attachBox is where the composer's chips sit, above the input. Hidden while
// empty. Nothing when path is "".
func attachBox(ids attachIDs, path string) g.Node {
	if path == "" {
		return nil
	}
	pad := "px-3 pt-2"
	if ids.OwnNote {
		// Inside the chat form, which has its own gutter: only room below.
		pad = "pb-2"
	}
	return Div(ID(ids.Box), g.Attr("hidden", ""), g.Attr("aria-label", "Attachments"),
		Class("flex flex-wrap gap-2 "+pad))
}

// attachNote is the status line a composer with no line of its own
// (attachIDs.OwnNote) says an attachment's refusal in: hidden while empty.
// Nothing for a composer that has one, or when path is "".
func attachNote(ids attachIDs, path string) g.Node {
	if path == "" || !ids.OwnNote {
		return nil
	}
	return P(ID(ids.Note), g.Attr("role", "status"), g.Attr("aria-live", "polite"), g.Attr("hidden", ""),
		Class("pb-2 text-xs break-words text-st-error-fg"))
}

// chipClass is a chip's frame, in the composer and in a transcript alike.
const chipClass = "inline-flex max-w-full items-center gap-2 rounded-xl bg-s2 px-2 py-1.5 text-xs text-fg ring-1 ring-inset ring-line"

// fileIcon is the chip's glyph for a file that is not an image.
const fileIcon = `<svg class="h-6 w-6 shrink-0 text-fg2" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M14 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V8z"/><path d="M14 2v6h6"/></svg>`

// attachmentChip is one attachment as a transcript shows it.
func attachmentChip(ref uploads.Ref) g.Node {
	preview := UploadFilePath(ref.PublicID)
	var thumb g.Node = g.Raw(fileIcon)
	if ref.IsImage() {
		thumb = Img(Src(preview), Alt(""), g.Attr("loading", "lazy"), g.Attr("data-attachment-thumb", ""),
			Class("h-10 w-10 shrink-0 rounded-lg bg-s3 object-cover"))
	}
	return Span(
		g.Attr("data-attachment-chip", ""), g.Attr("data-upload-id", ref.PublicID),
		Class(chipClass),
		A(Href(preview), Target("_blank"), Rel("noopener"), Class("inline-flex min-w-0 items-center gap-2"),
			g.Attr("title", "Open "+ref.Name),
			thumb,
			Span(Class("flex min-w-0 flex-col text-left"),
				Span(Class("truncate font-medium"), g.Text(ref.Name)),
				Span(g.Attr("data-attachment-meta", ""), Class("truncate text-muted"), g.Text(ref.ContentType+" · "+ref.Size)),
			),
		),
		Button(Type("button"), g.Attr("data-upload-revoke", UploadRevokePath(ref.PublicID)),
			g.Attr("aria-label", AttachRevokeLabel), g.Attr("title", AttachRevokeLabel),
			Class("press shrink-0 rounded-lg px-1.5 py-1 text-muted hover:text-st-error-fg"), g.Text("Revoke")),
	)
}

// promptBody is a message's text as a transcript bubble shows it: markdown,
// with every attachment line (uploads.AgentLine) drawn as its chip in place of
// the raw signed URL, and Claude Code's paste wrapper
// (`<pasted_content id="…">…</pasted_content id="…">`,
// cctranscript.SplitPastedContent) never shown as its tags or their id.
//
// 🔴 WHICH PASTE IS FOLDED (operator decision, PR #1085): a wrapper around
// the WHOLE message (nothing but white space outside it — how the CLI records
// every long message muster sends) is not a paste to the person: its text is
// drawn inline, exactly as the unwrapped message, so a long message's pending
// bubble and its row show the same thing. A block INSIDE a larger message is
// folded under "Pasted text · N lines" (pastedBlock) only when it is longer
// than pasteFoldLines; a shorter one is drawn inline too.
func promptBody(text string) g.Node {
	segs := cctranscript.SplitPastedContent(text)
	if len(segs) == 1 && !segs[0].Pasted {
		return textWithChips(segs[0].Text)
	}
	if body, ok := wholePaste(segs); ok {
		return textWithChips(body)
	}
	var out []g.Node
	for _, seg := range segs {
		switch {
		case seg.Pasted && pasteLines(seg.Text) > pasteFoldLines:
			out = append(out, pastedBlock(seg.Text))
		case strings.TrimSpace(seg.Text) != "":
			out = append(out, textWithChips(seg.Text))
		}
	}
	return g.Group(out)
}

// pasteFoldLines is the longest paste block inside a larger message that is
// drawn inline; a longer one is folded (operator decision, PR #1085).
const pasteFoldLines = 15

// wholePaste is the body of the one paste block segs hold when nothing but
// white space is outside it.
func wholePaste(segs []cctranscript.PastedSegment) (string, bool) {
	body, n := "", 0
	for _, seg := range segs {
		if seg.Pasted {
			body, n = seg.Text, n+1
		} else if strings.TrimSpace(seg.Text) != "" {
			return "", false
		}
	}
	return body, n == 1
}

// pasteText is a paste block's body with its attachment lines taken out (they
// are drawn as chips) and its edge newlines trimmed: what its fold shows, and
// what its line count counts.
func pasteText(body string) (string, []uploads.Ref) {
	var rest strings.Builder
	refs := uploads.FindRefs(body)
	at := 0
	for _, r := range refs {
		rest.WriteString(body[at:r.Start])
		at = r.End
	}
	rest.WriteString(body[at:])
	return strings.Trim(rest.String(), "\n"), refs
}

// WithoutAttachmentLines is text with every attachment line (uploads.AgentLine,
// read by uploads.FindRefs) taken out and its edge newlines trimmed: what is
// given back to a chat's box when a message was not sent (internal/api
// wsTurnError), so the box never shows a signed link — the files are attached
// again with the paperclip.
func WithoutAttachmentLines(text string) string {
	out, _ := pasteText(text)
	return out
}

// pasteLines is how many lines a paste block's text has (0 for none).
func pasteLines(body string) int {
	text, _ := pasteText(body)
	if strings.TrimSpace(text) == "" {
		return 0
	}
	return strings.Count(text, "\n") + 1
}

// textWithChips is text as markdown with each attachment line drawn as its
// chip, in place.
func textWithChips(text string) g.Node {
	refs := uploads.FindRefs(text)
	if len(refs) == 0 {
		return renderMarkdown(text)
	}
	var out []g.Node
	var chips []g.Node
	flush := func() {
		if len(chips) > 0 {
			out = append(out, attachmentsRow(chips))
			chips = nil
		}
	}
	at := 0
	for _, r := range refs {
		// (Two slices, not one with both bounds: Tailwind's scanner reads that
		// spelling in a .go file as an arbitrary-property class and emits a rule.)
		if seg := text[at:][:r.Start-at]; strings.TrimSpace(seg) != "" {
			flush()
			out = append(out, renderMarkdown(seg))
		}
		chips = append(chips, attachmentChip(r))
		at = r.End
	}
	flush()
	if seg := text[at:]; strings.TrimSpace(seg) != "" {
		out = append(out, renderMarkdown(seg))
	}
	return g.Group(out)
}

// attachmentsRow is a run of attachment chips, as a bubble shows them.
func attachmentsRow(chips []g.Node) g.Node {
	return Div(g.Attr("data-attachments", ""), Class("my-1 flex flex-wrap gap-2"), g.Group(chips))
}

// PastedTextName is what a paste block is called where its text is not shown.
const PastedTextName = "Pasted text"

// PastedTextLabel is a paste block's summary: "Pasted text · N lines".
func PastedTextLabel(lines int) string {
	if lines == 1 {
		return PastedTextName + " · 1 line"
	}
	return PastedTextName + " · " + strconv.Itoa(lines) + " lines"
}

// pastedBlock is the body of one LONG paste-wrapper block inside a larger
// message (promptBody decides): a <details> closed on
// its "Pasted text · N lines" summary, opening to the body drawn as message
// text is (markdown, escape-first — never raw HTML). An attachment line
// inside the paste is drawn as its chip BELOW the fold, so it stays in view.
func pastedBlock(body string) g.Node {
	text, refs := pasteText(body)
	var fold g.Node
	if strings.TrimSpace(text) != "" {
		fold = Details(g.Attr("data-pasted-content", ""), Class("group/paste my-1 rounded-xl bg-bg/40 ring-1 ring-inset ring-line"),
			Summary(g.Attr("data-pasted-summary", ""),
				Class("press flex min-h-[32px] cursor-pointer list-none items-center gap-1.5 px-2 text-xs text-fg2 [&::-webkit-details-marker]:hidden"),
				g.Raw(`<svg class="h-3.5 w-3.5 shrink-0 transition-transform group-open/paste:rotate-90" viewBox="0 0 20 20" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M7 5l5 5-5 5"/></svg>`),
				g.Text(PastedTextLabel(pasteLines(body)))),
			Div(g.Attr("data-pasted-body", ""), Class("border-t border-line px-2 py-1"), renderMarkdown(text)))
	}
	return g.Group([]g.Node{fold, refsRow(refs)})
}

// messageSnippet is a message as a one-line preview reads it: the paste
// wrapper's tags taken off (cctranscript.PastedPlainText), every attachment
// line taken out — returned, in order, to be drawn as its chip — and white
// space folded. A preview that was cut short (ending "…": the host's bound on
// a queued message, the send queue's preview) can end inside an attachment
// line, which then no longer parses: "[attached: " with no "]" after it, at
// the end, is dropped, leaving the "…"; and so is a paste wrapper's opening
// tag at the start whose close the cut removed.
func messageSnippet(s string) (string, []uploads.Ref) {
	s = cctranscript.PastedPlainText(s)
	// Cut before its block's close (a queued message's bound falls inside
	// every wrapped one): the opening tag left unread is not shown, so the
	// preview — and the pending bubble's match against it — begins with the
	// message itself.
	if strings.HasSuffix(s, "…") {
		s, _ = cctranscript.CutLeadingPastedOpenTag(s)
	}
	refs := uploads.FindRefs(s)
	var b strings.Builder
	at := 0
	for _, r := range refs {
		b.WriteString(s[at:r.Start])
		at = r.End
	}
	tail := s[at:]
	if strings.HasSuffix(tail, "…") {
		if i := strings.LastIndex(tail, "[attached: "); i >= 0 && !strings.Contains(tail[i:], "]") {
			tail = tail[:i] + "…"
		}
	}
	b.WriteString(tail)
	return strings.Join(strings.Fields(b.String()), " "), refs
}

// refsRow is refs drawn as the transcript's chips; nil for none.
func refsRow(refs []uploads.Ref) g.Node {
	if len(refs) == 0 {
		return nil
	}
	chips := make([]g.Node, 0, len(refs))
	for _, r := range refs {
		chips = append(chips, attachmentChip(r))
	}
	return attachmentsRow(chips)
}

// AttachmentChipHTML is the transcript's chip for every attachment line in
// line, as HTML: what POST /uploads answers as "chip", so the composer's
// pending bubble draws the attachment exactly as the transcript row that
// replaces it will — the same line, read by the same parser (uploads.FindRefs)
// into the same markup (attachmentChip). "" when line holds none.
func AttachmentChipHTML(line string) string {
	var b strings.Builder
	for _, r := range uploads.FindRefs(line) {
		_ = attachmentChip(r).Render(&b)
	}
	return b.String()
}

// attachScript wires one composer's attachments: the paperclip, paste, drop,
// the chips, and the form's musterAttach for that composer's send script
// (mirrorComposerScript; agentChatScript on the chief's chat). It also wires
// Revoke on every transcript chip of the page. Nothing when path is "".
//
// 🔴 THE API IS THE FORM'S, NOT THE WINDOW'S. It was window.musterAttach while
// only one composer had a paperclip; a page that holds two (the chief panel's
// chat over a view with its own composer) would then have one composer send
// the other's files.
func attachScript(ids attachIDs, path string) g.Node {
	if path == "" {
		return nil
	}
	el := func(id string) string { return "document.getElementById(" + jsString(id) + ")" }
	msgs := `{"uploading":` + jsString(AttachUploading) + `,"failed":` + jsString(AttachFailed) +
		`,"remove":` + jsString(AttachRemoveLabel) + `,"revoked":` + jsString(AttachRevoked) +
		`,"pending":` + jsString(AttachStillUploading) + `}`
	return Script(g.Raw(`
(function () {
  var M = ` + msgs + `;
  var form = ` + el(ids.Form) + `;
  var btn = ` + el(ids.Button) + `;
  var picker = ` + el(ids.Picker) + `;
  var box = ` + el(ids.Box) + `;
  var note = ` + el(ids.Note) + `;
  if (!form || !btn || !picker || !box || form.hasAttribute('data-attach-bound')) return;
  form.setAttribute('data-attach-bound', '');
  var input = ` + el(ids.Input) + `;
  var path = btn.getAttribute('data-upload');
  var items = [];
  // composed is what the last compose() put in a message.
  var composed = [];
  function say(msg) { if (!note) return; note.textContent = msg || ''; note.hidden = !msg; note.removeAttribute('data-ok'); }
  function sync() { box.hidden = items.length === 0; }
  function text(t, cls) { var s = document.createElement('span'); s.className = cls; s.textContent = t; return s; }
  function chip(item) {
    var el = document.createElement('span');
    el.setAttribute('data-attachment-chip', '');
    el.setAttribute('data-state', 'uploading');
    el.className = '` + chipClass + `';
    var thumb = document.createElement('span');
    thumb.className = 'inline-flex h-10 w-10 shrink-0 items-center justify-center';
    thumb.innerHTML = ` + jsString(fileIcon) + `;
    var col = document.createElement('span');
    col.className = 'flex min-w-0 flex-col text-left';
    var name = text(item.file.name || 'file', 'truncate font-medium max-w-[12rem]');
    var meta = text(M.uploading, 'truncate text-muted');
    meta.setAttribute('data-attachment-meta', '');
    col.appendChild(name); col.appendChild(meta);
    var x = document.createElement('button');
    x.type = 'button';
    x.className = 'press shrink-0 rounded-lg px-1.5 py-1 text-muted hover:text-st-error-fg';
    x.setAttribute('aria-label', M.remove);
    x.setAttribute('title', M.remove);
    x.textContent = '×';
    x.addEventListener('click', function () { remove(item, true); });
    el.appendChild(thumb); el.appendChild(col); el.appendChild(x);
    item.el = el; item.thumb = thumb; item.name = name; item.meta = meta;
    return el;
  }
  function remove(item, revoke) {
    var i = items.indexOf(item);
    if (i >= 0) items.splice(i, 1);
    if (item.el && item.el.parentNode) item.el.parentNode.removeChild(item.el);
    // Taken off before it was sent: its link is ended (the agent never had it).
    if (revoke && item.reply && item.reply.revoke) {
      try { fetch(item.reply.revoke, { method: 'POST', credentials: 'same-origin', headers: { 'X-Requested-With': 'XMLHttpRequest' } }); } catch (e) {}
    }
    sync();
  }
  function upload(file) {
    var item = { file: file, reply: null };
    items.push(item);
    box.appendChild(chip(item));
    sync();
    say('');
    var fd = new FormData();
    fd.append('file', file, file.name || 'pasted');
    fetch(path, { method: 'POST', body: fd, credentials: 'same-origin', headers: { 'X-Requested-With': 'XMLHttpRequest' } })
      .then(function (r) {
        if (!r.ok) return r.text().then(function (t) { throw new Error(t.trim() || M.failed); });
        return r.json();
      })
      .then(function (rep) {
        if (items.indexOf(item) < 0) {
          // Removed while it was uploading: end the link it was just given.
          try { fetch(rep.revoke, { method: 'POST', credentials: 'same-origin', headers: { 'X-Requested-With': 'XMLHttpRequest' } }); } catch (e) {}
          return;
        }
        item.reply = rep;
        item.el.setAttribute('data-state', 'ready');
        item.el.setAttribute('data-upload-id', rep.id);
        item.name.textContent = rep.name;
        item.meta.textContent = rep.type + ' · ' + rep.sizeLabel;
        if (rep.image) {
          var img = document.createElement('img');
          img.src = rep.preview;
          img.alt = '';
          img.setAttribute('data-attachment-thumb', '');
          img.className = 'h-10 w-10 shrink-0 rounded-lg bg-s3 object-cover';
          item.thumb.innerHTML = '';
          item.thumb.appendChild(img);
        }
      }, function (err) {
        remove(item, false);
        say((err && err.message) || M.failed);
      });
  }
  // An attached file shows its chip above the box: a collapsed box is
  // revealed with it (composer_reveal.go), so what is sent is in view.
  function addAll(files) { if (files.length && input) { ` + composerRevealCallJS("input") + ` } for (var i = 0; i < files.length; i++) upload(files[i]); }
  btn.addEventListener('click', function () { picker.click(); });
  picker.addEventListener('change', function () { addAll(picker.files || []); picker.value = ''; });
  if (input) input.addEventListener('paste', function (e) {
    var files = e.clipboardData && e.clipboardData.files;
    if (files && files.length) { e.preventDefault(); addAll(files); }
  });
  var drop = ` + el(ids.Drop) + ` || form;
  drop.addEventListener('dragover', function (e) { if (e.dataTransfer && Array.prototype.indexOf.call(e.dataTransfer.types || [], 'Files') >= 0) e.preventDefault(); });
  drop.addEventListener('drop', function (e) {
    if (e.dataTransfer && e.dataTransfer.files && e.dataTransfer.files.length) { e.preventDefault(); addAll(e.dataTransfer.files); }
  });
  form.musterAttach = {
    // say puts msg on the composer's status line ("" clears it).
    say: say,
    // count is how many attachments are on the composer (uploaded or not).
    count: function () { return items.length; },
    // pending is true while any is still uploading: Send waits for it.
    pending: function () { for (var i = 0; i < items.length; i++) if (!items[i].reply) return true; return false; },
    pendingMessage: M.pending,
    // compose is the message as sent: the text, then one line per attachment.
    compose: function (t) {
      var lines = [];
      composed = [];
      for (var i = 0; i < items.length; i++) if (items[i].reply) { lines.push(items[i].reply.line); composed.push(items[i]); }
      if (!lines.length) return t;
      return (t && t.trim() ? t.replace(/\s+$/, '') + '\n' : '') + lines.join('\n');
    },
    // chips is the transcript's chip (the server's HTML, uploadReply.Chip) of
    // each attachment the last compose() put in the message, in order: what
    // the pending bubble draws in place of their lines.
    chips: function () { var out = []; for (var i = 0; i < composed.length; i++) if (composed[i].reply && composed[i].reply.chip) out.push(composed[i].reply.chip); return out; },
    // sent clears the attachments that went with the message — only those: one
    // attached while the send was out stays for the next.
    sent: function () { var done = composed; composed = []; for (var i = 0; i < done.length; i++) remove(done[i], false); }
  };
})();
(function () {
  if (window.__musterAttachRevoke) return;
  window.__musterAttachRevoke = true;
  // Revoke on a transcript's chip: the link stops working at once.
  document.addEventListener('click', function (e) {
    var b = e.target && e.target.closest ? e.target.closest('[data-upload-revoke]') : null;
    if (!b || b.disabled) return;
    e.preventDefault();
    b.disabled = true;
    fetch(b.getAttribute('data-upload-revoke'), { method: 'POST', credentials: 'same-origin', headers: { 'X-Requested-With': 'XMLHttpRequest' } })
      .then(function (r) {
        if (!r.ok) { b.disabled = false; return; }
        var c = b.closest('[data-attachment-chip]');
        if (c) c.setAttribute('data-revoked', '');
        b.textContent = ` + jsString(AttachRevoked) + `;
      }, function () { b.disabled = false; });
  });
})();
`))
}

// jsString is s as a JavaScript string literal, safe inside a <script>
// element: json.Marshal escapes <, > and & (so no "</script>" can close it).
func jsString(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}
