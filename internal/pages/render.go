package pages

import (
	"crypto/rand"
	_ "embed"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"html"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/ZacxDev/muster/internal/siteroutes"
)

// ---------------------------------------------------------------------------
// THE SANDBOX (docs/design/pages.md#the-sandbox).
//
// 🔴 THE CONTENT'S CSP IS AN HTTP HEADER ON EVERY CONTENT RESPONSE, NOT ONLY
// THE FRAME'S sandbox ATTRIBUTE. `sandbox` without allow-same-origin gives the
// document an OPAQUE origin however it is reached — framed by the shell,
// opened directly in a tab, fetched — so agent-written script is never
// muster's origin: it cannot read document.cookie (it throws), storage, or any
// muster window, and its requests carry `Origin: null`, which every
// cookie-authenticated write refuses (requireSameOrigin). With nothing granted,
// connect-src 'none' and no external img/font/media source leave page script
// NO network at all: it reaches muster only through the shell's relay
// (ShellScript), which calls the two capability routes itself with
// credentials omitted. What a page's OWNER grants it beyond that (network to
// named https origins, WebAssembly, eval, workers, fullscreen, pointer lock,
// downloads; in their own view the camera, the microphone and trusted sends)
// is capabilities.go's, and PolicyFor builds the header from the granted set.
//
// The flags are Policy.Sandbox, and the frame's attribute and this header use
// the SAME string from the same PolicyFor: a browser applies the intersection
// of the two, so a flag in only one of them is a flag the page does not have.
//
// No allow-top-navigation (of any kind), allow-popups or allow-modals, whatever
// is granted (allow-downloads only with the downloads capability): page script
// cannot move the viewer's tab, open a window or show a dialog. A LINK in the
// page still opens: the SDK
// sends a click on one to the shell ({op:"open", href}, over its private
// port), and the SHELL checks the address (an http(s) URL, or a path naming
// one of muster's routes: internal/siteroutes) and opens it in a new tab,
// noopener — the page itself gains no window of its own (pageOpenJS).
// frame-ancestors 'self'
// lets only muster's shell frame it: 'self' is the origin of the response's
// URL, not the sandboxed document's opaque one, so the shell on muster's own
// origin may frame it (measured in Chromium by e2e/tests/pages.spec.ts, whose
// stranger reads the page through the shell's frame).
//
// TestTheContentHeadersAreExactlyTheSandbox and
// TestEachCapabilityIsExactlyItsPolicy (and the api route tests) assert the
// WHOLE value of each, so a weakened policy is a red test, not a review
// comment.
// ---------------------------------------------------------------------------

// ShellCSP is the shell's Content-Security-Policy for a script nonce: its one
// script, its own styles, the brand logo, and frames of this origin only.
func ShellCSP(nonce string) string { return shellCSP(nonce, "'none'") }

// EmbedShellCSP is ShellCSP for the OWNER's view framed in a session's panel
// (ShellView.Embed): the same policy, but muster's own origin may frame it.
func EmbedShellCSP(nonce string) string { return shellCSP(nonce, "'self'") }

func shellCSP(nonce, ancestors string) string {
	return "default-src 'none'; script-src 'nonce-" + nonce + "'; style-src 'unsafe-inline'; img-src 'self'; frame-src 'self'; " +
		"connect-src 'self'; frame-ancestors " + ancestors + "; base-uri 'none'; form-action 'none'"
}

// ShellHeaders is every header the shell is served with, for nonce.
func ShellHeaders(nonce string) map[string]string {
	return map[string]string{
		"Content-Security-Policy": ShellCSP(nonce),
		"X-Content-Type-Options":  "nosniff",
		"X-Frame-Options":         "DENY",
		"Referrer-Policy":         "no-referrer",
		"Permissions-Policy":      ContentPermissionsPolicy,
		"Cache-Control":           "no-store",
		"Content-Type":            "text/html; charset=utf-8",
	}
}

// EmbedShellHeaders is ShellHeaders for the owner's view framed in a
// session's panel: EmbedShellCSP and X-Frame-Options SAMEORIGIN, every other
// header the same.
//
// 🔴 ONLY THE OWNER'S OWN VIEW IS EVER SERVED SO (/pages/{id}/view?embed=1,
// signed in): a share link's shell (/s/{token}) is the page a stranger opens,
// and stays frame-ancestors 'none' — no page of any origin frames it.
func EmbedShellHeaders(nonce string) map[string]string {
	h := ShellHeaders(nonce)
	h["Content-Security-Policy"] = EmbedShellCSP(nonce)
	h["X-Frame-Options"] = "SAMEORIGIN"
	return h
}

// SetShellHeaders sets ShellHeaders on h.
func SetShellHeaders(h http.Header, nonce string) {
	for k, v := range ShellHeaders(nonce) {
		h.Set(k, v)
	}
}

// SetEmbedShellHeaders sets EmbedShellHeaders on h.
func SetEmbedShellHeaders(h http.Header, nonce string) {
	for k, v := range EmbedShellHeaders(nonce) {
		h.Set(k, v)
	}
}

// NewNonce is a fresh CSP nonce.
func NewNonce() string {
	b := make([]byte, 18)
	_, _ = rand.Read(b)
	return base64.RawStdEncoding.EncodeToString(b)
}

// RenderOptions is what Content needs beyond the version.
type RenderOptions struct {
	// Markdown renders a markdown block to SAFE HTML (every author character
	// escaped; only the renderer's own tags). nil shows the source as text.
	Markdown func(string) string
	// Uploads: the server can store files. Without it an upload block is drawn
	// disabled, saying so.
	Uploads bool
	// UploadsOff, when set, is what a disabled upload block says instead of
	// "File uploads are not available on this server." (a team member's own
	// view of a team's page: TeamUploadsOff).
	UploadsOff string
	// Assets are the author's assets the version refers to (Store.VersionAssets):
	// what the SDK asks the shell for, and how a markdown block's
	// ![alt](asset:<id>) is drawn (an <img>, or a <video> for a video). A
	// reference to anything else is left as it was written.
	Assets []Asset
	// ThemeCSS is the server's theme block (internal/theme.CSS of the
	// instance's preset and accent, the very rules /ui-kit/v1/theme.css
	// serves), or "" for the default theme. It is inlined after
	// contentThemeCSS, so the tenant's palette is the page's: its rules are
	// on `:root:root`, which out-rank the embedded palette's.
	ThemeCSS string
	// When writes a time of a fleet block (a session's last activity, a
	// message's time) in words: the server's is ui.RelativeWhen against the
	// request's now ("5 min ago"; the content document is no-store, so the
	// words are as fresh as the load). nil writes the day ("on Dec 6, 2026").
	When func(time.Time) string
	// Embeds is how this view draws the page's links to other pages
	// (embed.go); nil leaves each link as it was written.
	Embeds *Embeds
	// Starts is what each starting item came to (StartKey), for the owner's own
	// view; nil says nothing.
	Starts map[string]StartNow
	// StartLands reports whether an agent started in repo may ask the Lander to
	// land its work (review_start.go startBrief says which); nil is never.
	StartLands func(repo string) bool
	// embeds is the document's one pass over them, set by Content.
	embeds *embedPass
	// chatLangs are the page's chat languages (ChatVariants), set by Content:
	// each chat draws one text per language, and the page one switch.
	chatLangs []string
}

// TeamUploadsOff is what an upload block says in a team member's own view of
// a TEAM's page: files are not taken from a team page's view yet (0165).
const TeamUploadsOff = "Files can't be sent from a team page yet."

// Content is the content document of version v: muster's base styles, the
// SDK, then every block. It is served with ContentHeaders. A link's viewer
// and the page's owner get the same document but for its EMBEDS of other
// pages, which show each reader only what they may see (o.Embeds; embed.go).
// Whose a response is, is the shell's route's to say (ShellScript), never the
// content's.
//
// 🔴 ITS THEME IS THE APP'S, AND IT IS THE SAME FOR EVERY VIEWER. The <html>
// carries contentThemeClass, as every document of the app does, and the
// stylesheet is the app's palette (contentThemeCSS); nothing about the viewer
// (a cookie, a header, the device's colour scheme) is read for it, so no
// cache can hand one viewer's theme to another.
// The INSTANCE's theme (o.ThemeCSS) is inlined after it: the document
// depends on the server's branding, never on who is looking.
func Content(v Version, o RenderOptions) string {
	esc := html.EscapeString
	o.embeds = newEmbedPass(o)
	var blocks strings.Builder
	// The chats' one language switch, above every block (chat.go).
	if o.chatLangs = ChatVariants(v.Blocks); len(o.chatLangs) > 0 {
		blocks.WriteString(chatLangSwitch(o.chatLangs) + "\n")
	}
	for _, blk := range v.Blocks {
		blocks.WriteString(renderBlock(blk, o))
		blocks.WriteString("\n")
	}
	drawn := o.embeds.finish(blocks.String())
	// The blocks' styles its large embeds use, beside its own.
	large, fleet, chat := len(o.embeds.drew) > 0, HasFleet(v.Blocks), HasChat(v.Blocks)
	for _, r := range o.embeds.drew {
		fleet, chat = fleet || r.Fleet, chat || r.Chat
	}
	var b strings.Builder
	b.WriteString("<!doctype html>\n<html lang=\"en\" class=\"" + contentThemeClass + "\"><head><meta charset=\"utf-8\">" +
		"<meta name=\"viewport\" content=\"width=device-width, initial-scale=1\">" +
		"<title>" + esc(v.Title) + "</title>\n<style>" + contentThemeCSS + "\n" + themeBlock(o.ThemeCSS) + contentCSS)
	if HasGallery(v.Blocks) {
		b.WriteString("\n" + galleryCSS)
	}
	if HasReview(v.Blocks) {
		b.WriteString("\n" + reviewCSS)
	}
	if chat {
		b.WriteString("\n" + chatCSS)
	}
	if HasDisplay(v.Blocks) || fleet || large {
		// The fleet blocks use its .mp-sr too.
		b.WriteString("\n" + displayCSS)
	}
	if fleet {
		b.WriteString("\n" + fleetCSS)
	}
	if len(o.embeds.held) > 0 {
		b.WriteString("\n" + embedCSS)
	}
	if large {
		b.WriteString("\n" + readCSS)
	}
	if !HasHTML(v.Blocks) {
		// The owner's field microphones (field_dictate.go): never on a
		// version with an html block.
		b.WriteString("\n" + fieldDictateCSS)
	}
	b.WriteString("</style>\n<script>")
	b.WriteString(sdkScript(v, drawn, o.Assets))
	b.WriteString("</script></head>\n<body><main class=\"mp\"></main></body></html>\n")
	return b.String()
}

// keysHint is the hint drawn beside a built-in component's submit: the SDK
// writes "⌘+Enter" in its place on a Mac (sdkScript), and CSS hides it on a
// touch screen.
const keysHint = `<span class="mp-kbd" aria-hidden="true" data-muster-keys>Ctrl+Enter</span>`

// sendRow is a built-in component's submit button, named label, and the
// keyboard hint beside it: Ctrl+Enter (⌘+Enter) anywhere in the component
// presses it (sdkScript).
func sendRow(label string) string {
	return `<div class="mp-send"><button type="submit" aria-keyshortcuts="Control+Enter Meta+Enter">` + html.EscapeString(label) + `</button>` + keysHint + `</div>`
}

// changeButton is a chat's and an approval's Change, drawn hidden: once a
// decision is sent the SDK hides the decision buttons and shows it (decided),
// and pressing it gives them back for another decision.
const changeButton = `<button type="button" class="mp-secondary" data-muster-change hidden>Change</button>`

func submitLabel(b Block, def string) string {
	if b.SubmitLabel != "" {
		return b.SubmitLabel
	}
	return def
}

func renderBlock(b Block, o RenderOptions) string {
	esc := html.EscapeString
	id := esc(b.ID)
	open := `<section class="mp-block mp-` + b.Type + `" data-muster-component="` + id + `" data-muster-kind="` + b.Type + `">`
	status := `<p class="mp-status" role="status" data-muster-status></p>`
	switch b.Type {
	case BlockMarkdown:
		if o.Markdown != nil {
			return `<section class="mp-block mp-markdown">` + markdownWithAssets(b.Text, o) + `</section>`
		}
		return `<section class="mp-block mp-markdown"><pre>` + esc(b.Text) + `</pre></section>`
	case BlockHTML:
		// 🔴 VERBATIM, ON PURPOSE: this is the page's own markup and script.
		// It runs inside the sandbox (PolicyFor's CSP), never as muster.
		return `<section class="mp-block mp-html">` + b.HTML + `</section>`
	case BlockQuestion:
		input := `<input type="text" id="` + id + `-a" name="answer" maxlength="4000"` + req(b.Required) + `>`
		if b.Multiline {
			input = `<textarea id="` + id + `-a" name="answer" rows="5" maxlength="4000"` + req(b.Required) + `></textarea>`
		}
		return open + `<form data-muster-form><label for="` + id + `-a">` + esc(b.Label) + `</label>` + input +
			sendRow(submitLabel(b, "Send")) + status + `</form></section>`
	case BlockChoice:
		typ := "radio"
		if b.Multiple {
			typ = "checkbox"
		}
		var opts strings.Builder
		for i, opt := range b.Options {
			oid := id + "-" + strconv.Itoa(i)
			opts.WriteString(`<label class="mp-option" for="` + oid + `"><input type="` + typ + `" id="` + oid + `" name="choice" value="` +
				esc(opt) + `"> ` + esc(opt) + `</label>`)
		}
		return open + `<form data-muster-form><fieldset><legend>` + esc(b.Label) + `</legend>` + opts.String() + `</fieldset>` +
			sendRow(submitLabel(b, "Send")) + status + `</form></section>`
	case BlockForm:
		var fields strings.Builder
		for _, f := range b.Fields {
			fields.WriteString(renderField(b.ID, f))
		}
		legend := ""
		if b.Label != "" {
			legend = `<legend>` + esc(b.Label) + `</legend>`
		}
		return open + `<form data-muster-form><fieldset>` + legend + fields.String() + `</fieldset>` +
			sendRow(submitLabel(b, "Send")) + status + `</form></section>`
	case BlockUpload:
		multi := ""
		if b.Multiple {
			multi = " multiple"
		}
		if !o.Uploads {
			off := "File uploads are not available on this server."
			if o.UploadsOff != "" {
				off = o.UploadsOff
			}
			return open + `<form data-muster-form><label for="` + id + `-f">` + esc(b.Label) + `</label><input type="file" id="` + id +
				`-f" name="file" disabled><p class="mp-status" role="status" data-muster-status>` + esc(off) + `</p></form></section>`
		}
		return open + `<form data-muster-form><label for="` + id + `-f">` + esc(b.Label) + `</label><input type="file" id="` + id +
			`-f" name="file" required` + multi + `>` + sendRow(submitLabel(b, "Upload")) + status + `</form></section>`
	case BlockApproval:
		comment := ""
		if b.Comment {
			comment = `<label for="` + id + `-c">Comment (optional)</label><textarea id="` + id + `-c" name="comment" rows="3" maxlength="4000"></textarea>`
		}
		return open + `<form data-muster-form><p class="mp-label">` + esc(b.Label) + `</p>` + comment +
			`<div class="mp-buttons"><button type="submit" name="decision" value="approve">Approve</button>` +
			`<button type="submit" name="decision" value="decline" class="mp-secondary">Decline</button></div>` + status + changeButton + `</form></section>`
	case BlockGallery:
		return renderGallery(b)
	case BlockReview:
		return renderReview(b, o)
	case BlockChat:
		return renderChat(b, o)
	case BlockCallout:
		return renderCallout(b, o)
	case BlockStats:
		return renderStats(b)
	case BlockSections:
		return renderSections(b, o)
	case BlockSession:
		return renderSessionBlock(b, o)
	case BlockFleet:
		return renderFleet(b, o)
	case BlockOfficers:
		return renderOfficers(b)
	case BlockPage:
		if o.embeds == nil {
			o.embeds = newEmbedPass(o)
			return o.embeds.finish(o.embeds.block(b))
		}
		return o.embeds.block(b)
	}
	return ""
}

// renderGallery is a gallery's markup: its label, a thumbnail per item (a
// real button that opens the item full size, named for it), a group heading
// wherever an item's group differs from the one before, and — with Pick — a
// Pick toggle under each item and the bar that saves the picks. Everything
// the viewer does (the full-size dialog, the picks) is the SDK's
// (galleryJS, gallery.go); nothing here runs.
//
// Every author string is escaped; the item's asset id is written without its
// "asset:" (data-muster-asset-id) so the SDK's swap of each reference for its
// placeholder touches only the thumbnail's src.
func renderGallery(b Block) string {
	esc := html.EscapeString
	id := esc(b.ID)
	layout := b.Layout
	if layout == "" {
		layout = GalleryGrid
	}
	attrs := ` data-muster-layout="` + layout + `" data-muster-items="` + strconv.Itoa(len(b.Items)) + `"`
	if b.Pick != nil {
		mode := "one"
		if b.Pick.PicksSeveral() {
			mode = "several"
		}
		attrs += ` data-muster-pick="` + mode + `"`
		if b.Pick.Required {
			attrs += ` data-muster-required`
		}
	}
	var out strings.Builder
	out.WriteString(`<section class="mp-block mp-gallery" data-muster-component="` + id + `" data-muster-kind="gallery"` + attrs)
	if b.Label != "" {
		out.WriteString(` aria-labelledby="` + id + `-l"><p class="mp-label" id="` + id + `-l">` + esc(b.Label) + `</p>`)
	} else {
		out.WriteString(` aria-label="Gallery">`)
	}
	group, open := "", false
	for i, it := range b.Items {
		if !open || it.Group != group {
			if open {
				out.WriteString(`</ul>`)
			}
			if it.Group != "" {
				out.WriteString(`<h3 class="mp-gallery-group">` + esc(it.Group) + `</h3>`)
			}
			out.WriteString(`<ul class="mp-gallery-grid" role="list">`)
			group, open = it.Group, true
		}
		name := esc(galleryItemName(it.Caption, i))
		alt := esc(it.Caption)
		if it.Caption == "" {
			alt = "Image " + strconv.Itoa(i+1) + " of " + strconv.Itoa(len(b.Items))
		}
		ref := strings.TrimPrefix(it.Asset, AssetScheme)
		out.WriteString(`<li class="mp-gallery-item" data-muster-item="` + strconv.Itoa(i) + `" data-muster-asset-id="` + esc(ref) +
			`" data-muster-caption="` + esc(it.Caption) + `" data-muster-name="` + name + `">` +
			`<button type="button" class="mp-gallery-open" aria-label="Open ` + name + ` full size"><img src="` + AssetScheme + esc(ref) + `" alt="` + alt + `">` +
			`<span class="mp-gallery-badge" aria-hidden="true">✓</span></button>`)
		if it.Caption != "" {
			out.WriteString(`<p class="mp-gallery-cap">` + esc(it.Caption) + `</p>`)
		}
		if b.Pick != nil {
			out.WriteString(`<button type="button" class="mp-gallery-pick mp-secondary" aria-pressed="false" aria-label="Pick ` + name + `">Pick</button>`)
		}
		out.WriteString(`</li>`)
	}
	if open {
		out.WriteString(`</ul>`)
	}
	if b.Pick != nil {
		out.WriteString(`<div class="mp-gallery-bar"><span data-muster-picked>0 picked</span><span aria-hidden="true">·</span>` +
			`<button type="button" data-muster-save aria-keyshortcuts="Control+Enter Meta+Enter">` + esc(submitLabel(Block{SubmitLabel: b.Pick.SubmitLabel}, "Save")) + `</button>` + keysHint +
			`<p class="mp-status" role="status" data-muster-status></p></div>`)
	}
	out.WriteString(`</section>`)
	return out.String()
}

func req(r bool) string {
	if r {
		return " required"
	}
	return ""
}

// assetPlaceholder begins an asset's placeholder in the page's markup until
// its bytes arrive (sdkScript): a 1x1 transparent GIF the page's policy
// allows (img-src data:), then a fragment the SDK appends the asset's id to,
// so each asset's elements can be found again.
const assetPlaceholder = "data:image/gif;base64,R0lGODlhAQABAIAAAAAAAP///yH5BAEAAAAALAAAAAABAAEAAAIBRAA7#muster-asset-"

// markdownAssetImage is a markdown image whose address is an asset reference:
// ![alt](asset:<id>). The renderer (o.Markdown) draws no image of its own.
var markdownAssetImage = regexp.MustCompile(`!\[([^\]\n]{0,200})\]\(asset:([A-Za-z0-9_-]{22})\)`)

// markdownDataImage is a markdown image written inline as a data: URI of one
// of the raster types an asset may be: ![alt](data:image/png;base64,...).
//
// 🔴 THE ADDRESS CANNOT LEAVE THE ATTRIBUTE: the media type is one of four
// literals (never image/svg+xml, a document with script of its own), and the
// payload is the base64 alphabet only (no quote, space, parenthesis, < or &),
// then checked to decode (dataImageDecodes). Anything else stays the
// renderer's text.
var markdownDataImage = regexp.MustCompile(`!\[([^\]\n]{0,200})\]\((data:image/(?:png|jpeg|webp|gif);base64,([A-Za-z0-9+/]+={0,2}))\)`)

// dataImageDecodes reports whether a markdownDataImage's payload is base64
// that decodes (the alphabet alone admits "A" or "AB=C").
func dataImageDecodes(b64 string) bool {
	_, err := base64.StdEncoding.DecodeString(b64)
	return err == nil
}

// MarkdownImageDrawn reports whether m, ONE markdown image as written
// (![alt](address)), is one a page's markdown block can draw: an asset
// reference (drawn when it names one of the page's assets), or a data: image
// markdownDataImage accepts that decodes. It is the rule markdownWithAssets
// draws by, so the phone check (internal/ui PagePhoneNotes) cannot disagree
// with it.
func MarkdownImageDrawn(m string) bool {
	if loc := markdownAssetImage.FindStringIndex(m); loc != nil && loc[0] == 0 && loc[1] == len(m) {
		return true
	}
	sub := markdownDataImage.FindStringSubmatchIndex(m)
	return sub != nil && sub[0] == 0 && sub[1] == len(m) && dataImageDecodes(m[sub[6]:sub[7]])
}

// markdownWithAssets is markdown text through o.Markdown, with each
// ![alt](asset:<id>) naming one of o.Assets drawn as that asset: an <img> for
// an image, a <video controls> for a video, an <audio controls> for audio (any
// other kind is left as written), its src the reference itself (the SDK puts the
// asset's blob: URL in its place, sdkScript) — and each inline
// ![alt](data:image/png|jpeg|webp|gif;base64,...) (markdownDataImage) drawn as
// an <img> of it (the content document's policy allows img-src data:). Any
// other image syntax is the renderer's to draw as text.
//
// A link to another page is drawn as its embed (embedPass.markdown).
//
// It is the PAGE's markdown only: ui.MarkdownHTML, which task bodies, chat
// and comments also use, draws no image at all.
//
// 🔴 THE RENDERER STILL ESCAPES EVERY AUTHOR CHARACTER: each such image is
// swapped for a placeholder (letters and digits around a per-render random
// nonce, which no markdown rule changes and no author can predict) before the
// text is rendered, and the placeholder for muster's own tag after; the alt
// text is escaped here.
func markdownWithAssets(text string, o RenderOptions) string {
	kinds := map[string]string{}
	for _, a := range o.Assets {
		kinds[a.PublicID] = a.ContentType
	}
	hasAsset := len(kinds) > 0 && strings.Contains(text, "](asset:")
	hasData := strings.Contains(text, "](data:image/")
	if !hasAsset && !hasData {
		return o.embeds.markdown(o.Markdown(text))
	}
	nonce := make([]byte, 9)
	_, _ = rand.Read(nonce)
	mark := "MUSTERASSET" + strings.ToUpper(hex.EncodeToString(nonce))
	var tags, literals []string
	hold := func(m, tag string) string {
		tags, literals = append(tags, tag), append(literals, html.EscapeString(m))
		return mark + "N" + strconv.Itoa(len(tags)-1) + "X"
	}
	if hasAsset {
		text = markdownAssetImage.ReplaceAllStringFunc(text, func(m string) string {
			sub := markdownAssetImage.FindStringSubmatch(m)
			ct, ok := kinds[sub[2]]
			if !ok {
				return m
			}
			alt, src := html.EscapeString(sub[1]), AssetScheme+sub[2]
			var tag string
			switch {
			case IsImage(ct):
				tag = `<img src="` + src + `" alt="` + alt + `">`
			case IsVideo(ct):
				tag = `<video src="` + src + `" controls playsinline preload="metadata" aria-label="` + alt + `"></video>`
			case IsAudio(ct):
				tag = `<audio src="` + src + `" controls preload="metadata" aria-label="` + alt + `"></audio>`
			default:
				// A model, script, font or data file is the page's script's
				// to use (muster.asset), not a picture: left as written.
				return m
			}
			return hold(m, tag)
		})
	}
	if hasData {
		text = markdownDataImage.ReplaceAllStringFunc(text, func(m string) string {
			sub := markdownDataImage.FindStringSubmatch(m)
			if !dataImageDecodes(sub[3]) {
				return m
			}
			return hold(m, `<img src="`+sub[2]+`" alt="`+html.EscapeString(sub[1])+`">`)
		})
	}
	return o.embeds.markdown(spliceAssets(o.Markdown(text), mark, tags, literals))
}

// placeholderAt matches a placeholder's number at the start of what follows
// its mark.
var placeholderAt = regexp.MustCompile(`^N([0-9]+)X`)

// spliceAssets puts tags[i] where placeholder i is TEXT in out, the
// renderer's HTML — and literals[i] (the markdown as written, escaped) where
// it is not: inside a tag (an attribute: a link's address that held the
// image syntax) or inside a code span or block, which shows its markdown as
// it was written. A tag spliced into either would break the markup (or turn
// code into an image).
//
// out is the renderer's own HTML, every author character escaped, so a "<"
// in it always begins one of the renderer's tags: the walk can trust it.
func spliceAssets(out, mark string, tags, literals []string) string {
	var b strings.Builder
	inTag, code := false, 0
	for i := 0; i < len(out); {
		if strings.HasPrefix(out[i:], mark) {
			if m := placeholderAt.FindStringSubmatch(out[i+len(mark):]); m != nil {
				if n, err := strconv.Atoi(m[1]); err == nil && n < len(tags) {
					if inTag || code > 0 {
						b.WriteString(literals[n])
					} else {
						b.WriteString(tags[n])
					}
					i += len(mark) + len(m[0])
					continue
				}
			}
		}
		c := out[i]
		switch {
		case !inTag && c == '<':
			inTag = true
			rest := out[i:]
			switch {
			case strings.HasPrefix(rest, "<code") || strings.HasPrefix(rest, "<pre"):
				code++
			case (strings.HasPrefix(rest, "</code") || strings.HasPrefix(rest, "</pre")) && code > 0:
				code--
			}
		case inTag && c == '>':
			inTag = false
		}
		b.WriteByte(c)
		i++
	}
	return b.String()
}

func renderField(component string, f Field) string {
	esc := html.EscapeString
	fid := esc(component + "-" + f.Name)
	label := f.Label
	if label == "" {
		label = f.Name
	}
	attrs := ` id="` + fid + `" name="` + esc(f.Name) + `" data-muster-field="` + f.Type + `"` + req(f.Required)
	lab := `<label for="` + fid + `">` + esc(label) + `</label>`
	switch f.Type {
	case FieldTextarea:
		return `<div class="mp-field">` + lab + `<textarea` + attrs + ` rows="4" maxlength="8000"></textarea></div>`
	case FieldSelect:
		var opts strings.Builder
		opts.WriteString(`<option value="">Choose…</option>`)
		for _, o := range f.Options {
			opts.WriteString(`<option value="` + esc(o) + `">` + esc(o) + `</option>`)
		}
		return `<div class="mp-field">` + lab + `<select` + attrs + `>` + opts.String() + `</select></div>`
	case FieldCheckbox:
		return `<div class="mp-field mp-check"><input type="checkbox"` + attrs + `>` + lab + `</div>`
	case FieldNumber:
		return `<div class="mp-field">` + lab + `<input type="number" step="any"` + attrs + `></div>`
	case FieldEmail, FieldDate:
		return `<div class="mp-field">` + lab + `<input type="` + f.Type + `"` + attrs + `></div>`
	}
	return `<div class="mp-field">` + lab + `<input type="text" maxlength="1000"` + attrs + `></div>`
}

// jsString is s as a JavaScript string literal safe inside a <script> element
// (json.Marshal escapes <, > and & as <… by default).
func jsString(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

// sdkScript is the SDK every content document carries (docs/pages.md#the-sdk),
// and the page's blocks (markup, its whole HTML, as one string).
//
// 🔴 IT HOLDS NO CREDENTIAL AND MAKES NO REQUEST: the document has no network
// (PolicyFor's CSP, unless its owner granted network to named origins), and
// the token is the shell's, not the SDK's. The parent is
// muster's shell because only 'self' may frame the document (frame-ancestors).
//
// 🔴 EVERYTHING BETWEEN THE PAGE AND THE SHELL GOES OVER ONE PRIVATE PORT THE
// PAGE'S OWN SCRIPT NEVER HOLDS — sends, their answers, and the scroll
// reports that hide the shell's header:
//   - The page's markup is NOT in the document: it is blocks, a string in this
//     script (JSON-escaped, so no "</script>" in it ends this one). This
//     script — the document's only one until then — asks the shell for the
//     port ("hello", repeated until it comes), takes it in a capture listener
//     on window registered first, and only THEN, once the document is parsed,
//     puts the blocks in the page (createContextualFragment, so the page's own
//     <script>s run, in order). So no script of the page's runs before the
//     port is held here: not even one that replaces the document
//     (document.open erases every listener; before this order a page that
//     did it took the port — measured, at 390x844 and 1280x800).
//   - After those scripts run, DOMContentLoaded is dispatched to document
//     (and on to window), and load to window when it has already passed —
//     once each. The insertion is a task AFTER the real DOMContentLoaded, so
//     a window listener the page adds never sees both. A type="module"
//     script runs later still, after both: it should not wait for either.
//   - The functions the port's safety rests on are saved before any page
//     script and called through Reflect.apply — postMessage (a patched one
//     would be handed the port as this), the message-event getters, the
//     scroll offset — and every message is an object literal the SDK builds,
//     with its own op: a page cannot post a scroll report, whatever it does
//     to Array or Object prototypes (what it CAN choose — a send's data —
//     it could send anyway).
//     Kept on purpose (round 3's D1): the header's guarantee rests on the
//     port being muster's alone, and a patched postMessage would be handed
//     it.
//
// What the page sends is NOT checked here: in the owner's view the SHELL
// shows it to the owner and posts it only on their own tap (ShellScript);
// through a link it is recorded, as it always was.
func sdkScript(v Version, blocks string, assets []Asset) string {
	list, types, sizes := make([]string, 0, len(assets)), map[string]string{}, map[string]int64{}
	for _, a := range assets {
		list = append(list, a.PublicID)
		types[a.PublicID], sizes[a.PublicID] = a.ContentType, a.Size
	}
	ids, _ := json.Marshal(list)
	typesJSON, _ := json.Marshal(types)
	sizesJSON, _ := json.Marshal(sizes)
	return `(function(){"use strict";
var R=Reflect.apply,W=window,D=document,PARENT=W.parent,gd=function(p,k){var x=p&&Object.getOwnPropertyDescriptor(p,k);return x&&x.get;},
 PM=MessagePort.prototype.postMessage,RAF=W.requestAnimationFrame,AEL=EventTarget.prototype.addEventListener,SIP=Event.prototype.stopImmediatePropagation,
 DE=EventTarget.prototype.dispatchEvent,EV=W.Event,P=W.Promise,ST=W.setTimeout,BL=W.Blob,COU=URL.createObjectURL,
 PT=P.prototype.then,BT=BL.prototype.text,BAB=BL.prototype.arrayBuffer,FRD=W.FileReader,FRU=FRD&&FRD.prototype.readAsDataURL,
 QSA=Document.prototype.querySelectorAll,CLO=Element.prototype.closest,SA=Element.prototype.setAttribute,RA=Element.prototype.removeAttribute,GA=Element.prototype.getAttribute,ML=HTMLMediaElement.prototype.load,
 gTag=gd(Element.prototype,"tagName"),gPar=gd(Node.prototype,"parentNode"),
 gSrc=gd(MessageEvent.prototype,"source"),gData=gd(MessageEvent.prototype,"data"),gPorts=gd(MessageEvent.prototype,"ports"),
 gTarget=gd(Event.prototype,"target"),gFocus=gd(Document.prototype,"activeElement"),gTop=gd(Element.prototype,"scrollTop"),gRS=gd(Document.prototype,"readyState"),
 SE=D.scrollingElement||D.documentElement,
 BLOCKS=` + jsString(blocks) + `,ASSETS=` + string(ids) + `,TYPES=` + string(typesJSON) + `,SIZES=` + string(sizesJSON) + `,PH=` + jsString(assetPlaceholder) + `,urls=Object.create(null),
 blobs=Object.create(null),texts=Object.create(null),datas=Object.create(null),streamed=Object.create(null),settled=Object.create(null),waits=Object.create(null),loading=false,port=null,shown=false,waitedDCL=false,queued=false,seq=0,waiting=Object.create(null),tries=0;
// onBack is what the shell's "back" closes (a gallery's open viewer), null
// when nothing is open: the shell pops the history entry viewer(true) pushed.
var onBack=null;
// LIVE DATA (live.go): the page's keyed data, as the shell's live stream
// delivers it ("data" on the port), and the page's subscriptions to it.
// scrollY: where the shell asks the page to be once it is shown (a reload
// for a new version keeps the reader's place). dirty: the reader has typed
// into the page, so a new version waits for their Reload.
var DATA=Object.create(null),SUBS=Object.create(null),scrollY=-1,dirty=false;
function dataIn(k,v){
 if(v===null||v===undefined)delete DATA[k];else DATA[k]=v;
 var l=(SUBS[k]||[]).concat(SUBS["*"]||[]);
 for(var i=0;i<l.length;i++){try{l[i](DATA[k]===undefined?null:DATA[k],k);}catch(e){(function(x){R(ST,W,[function(){throw x;},0]);})(e);}}
}
function scrollToY(){if(scrollY>=0&&shown){try{SE.scrollTop=scrollY;}catch(e){}scrollY=-1;}}
// swKey: the shell has a page switcher, so Ctrl+K (⌘K) is handed on to it.
var swKey=false;
function later(){R(ST,W,[show,0]);}
// RENDER FIRST, FILL IN (asset.go). The page goes in at once, each asset:<id>
// in its markup a placeholder (PH+id: a 1x1 transparent image, drawn as a
// box by data-muster-asset, contentCSS); load asks the shell for each asset
// the version refers to (the frame has no network: the shell fetches it) and,
// as each Blob arrives, fill puts a blob: URL of it in every src or poster
// still holding its placeholder. One that fails keeps the placeholder,
// marked failed. A page's own script reading one before it arrives sees the
// placeholder; the element's own load (or loadedmetadata) follows the swap.
function ph(a){return PH+a;}
function els(a){return R(QSA,D,['[src="'+ph(a)+'"],[poster="'+ph(a)+'"]']);}
function mark(a,state){var l=els(a);for(var i=0;i<l.length;i++)R(SA,l[i],["data-muster-asset",state]);}
function fill(a){
 var u=urls[a],l=els(a);if(!u)return;
 for(var i=0;i<l.length;i++){var e=l[i],t=R(gTag,e,[]);
  if(R(GA,e,["poster"])===ph(a))R(SA,e,["poster",u]);
  if(R(GA,e,["src"])===ph(a))R(SA,e,["src",u]);
  R(RA,e,["data-muster-asset"]);
  if(t==="SOURCE"){var p=R(gPar,e,[]);if(p instanceof HTMLMediaElement)R(ML,p,[]);}}
}
// AN ASSET THE PAGE'S CODE USES (asset.go, docs/pages.md "Assets"). The
// frame has no network, so nothing here loads by URL from muster: each asset
// comes from the shell as a Blob, and
//  - a script element whose src is asset:<id> (a JavaScript asset) becomes
//    an INLINE script of its text, and a stylesheet link whose href is
//    asset:<id> (a CSS asset) a style element of its text, each in its
//    place, so they run in
//    document order with the page's own (the content policy's
//    'unsafe-inline', which a page's script has anyway: no source is added);
//  - a font asset the page's styles name (url(asset:<id>)) becomes a data:
//    URL (font-src data:);
//  - show() waits for those (the scripts and stylesheets the page's markup
//    names, and every font) before the page goes in; images and video fill
//    in after, as before;
//  - muster.asset(id) is {url, type, size} (a blob: URL, or a stream's),
//    and muster.assetBytes(id) its bytes as an ArrayBuffer (a model, a
//    WebAssembly module, JSON).
//  - a video or audio asset is asked for as a STREAM: the shell answers a
//    stream's URL when the frame may play one (page_asset_stream.go), and
//    the Blob otherwise; a stream that will not play is fetched whole.
function kind(a){var t=TYPES[a]||"";return t==="text/javascript"?"script":t==="text/css"?"style":t.indexOf("font/")===0?"font":t.indexOf("video/")===0||t.indexOf("audio/")===0?"media":"";}
function code(a){var k=kind(a);return k==="font"||(k==="script"||k==="style")&&BLOCKS.indexOf("asset:"+a)>=0;}
function ready(){for(var i=0;i<ASSETS.length;i++)if(code(ASSETS[i])&&!settled[ASSETS[i]])return false;return true;}
function settle(a){
 settled[a]=true;var w=waits[a]||[];delete waits[a];for(var i=0;i<w.length;i++)w[i]();
 if(!shown){if(ready())later();return;}
 if(urls[a])fill(a);else mark(a,"failed");
}
function got(a,x,done){
 if(x instanceof BL){
  blobs[a]=x;try{urls[a]=R(COU,URL,[x]);}catch(e){}
  var k=kind(a);
  if(k==="script"||k==="style"){R(PT,R(BT,x,[]),[function(t){texts[a]=t;done();},done]);return;}
  if(k==="font"&&FRD){var fr=new FRD();fr.onload=function(){datas[a]=String(fr.result);done();};fr.onerror=done;R(FRU,fr,[x]);return;}
 }else if(x&&typeof x.stream==="string"){urls[a]=x.stream;streamed[a]=true;}
 done();
}
function load(){
 if(loading)return;loading=true;
 ASSETS.forEach(function(a){send("asset",a,kind(a)==="media",function(ok,x){
  if(ok)got(a,x,function(){settle(a);});else settle(a);
 });});
}
// whole is a streamed asset fetched whole after its stream would not play:
// every element still playing the stream's URL is given the Blob's.
function whole(a){
 if(!streamed[a])return;streamed[a]=false;var old=urls[a];
 send("asset",a,false,function(ok,x){
  if(!(ok&&x instanceof BL)){delete urls[a];mark(a,"failed");return;}
  blobs[a]=x;try{urls[a]=R(COU,URL,[x]);}catch(e){return;}
  var l=R(QSA,D,['[src="'+old+'"]']);
  for(var i=0;i<l.length;i++){var e=l[i];R(SA,e,["src",urls[a]]);
   if(R(gTag,e,[])==="SOURCE"){var p=R(gPar,e,[]);if(p instanceof HTMLMediaElement)R(ML,p,[]);}}
 });
}
R(AEL,D,["error",function(ev){
 var e=R(gTarget,ev,[]);if(!(e instanceof HTMLMediaElement||e instanceof HTMLSourceElement))return;
 var src=R(GA,e,["src"]);for(var a in streamed)if(streamed[a]&&urls[a]===src){whole(a);return;}
},true]);
// aid is an asset's id as the page's script names it: asset:<id> (which the
// markup swap made PH+id before the script ran), or the bare id. Only an
// asset the version refers to as asset:<id> is one of its assets.
function aid(x){x=String(x);if(x.indexOf(PH)===0)x=x.slice(PH.length);return x.replace(/^asset:/,"");}
function when(a,cb){if(settled[a])cb();else(waits[a]=waits[a]||[]).push(cb);}
// cssText is a stylesheet asset's text with each asset:<id> it names as the
// asset's address: a font's data: URL, anything else's blob: URL.
function cssText(t){ASSETS.forEach(function(b){var u=datas[b]||(streamed[b]?"":urls[b]);if(u)t=t.split("asset:"+b).join(u);});return t;}
// inline puts each script and stylesheet asset of fragment f in its place,
// as an inline script or style element of its text.
function inline(f){
 ASSETS.forEach(function(a){
  var k=kind(a);if(k!=="script"&&k!=="style")return;
  var l=f.querySelectorAll(k==="script"?'script[src="'+ph(a)+'"]':'link[href="'+ph(a)+'"]');
  for(var i=0;i<l.length;i++){var o=l[i],n;
   if(typeof texts[a]!=="string"){R(SA,o,["data-muster-asset","failed"]);if(k==="script")R(RA,o,["src"]);continue;}
   if(k==="script"){n=D.createElement("script");
    for(var j=0;j<o.attributes.length;j++){var at=o.attributes[j].name;if(at!=="src"&&at!=="async"&&at!=="defer"&&at!=="integrity")n.setAttribute(at,o.attributes[j].value);}
    n.text=texts[a]+"\n//# sourceURL=asset-"+a+".js";}
   else{n=D.createElement("style");if(o.hasAttribute("media"))n.setAttribute("media",o.getAttribute("media"));n.textContent=cssText(texts[a]);}
   o.parentNode.replaceChild(n,o);}
 });
}
function show(){
 if(shown)return;var m=D.querySelector("main.mp");
 if(!m||R(gRS,D,[])==="loading"){if(!waitedDCL){waitedDCL=true;R(AEL,D,["DOMContentLoaded",later]);}return;}
 if(port&&!ready())return;
 ASSETS.forEach(function(a){BLOCKS=BLOCKS.split("asset:"+a).join(datas[a]||ph(a));});
 shown=true;var r=D.createRange();r.selectNodeContents(m);var fr=r.createContextualFragment(BLOCKS);inline(fr);m.appendChild(fr);
 ASSETS.forEach(function(a){if(kind(a)==="script"||kind(a)==="style"||datas[a])return;if(urls[a])fill(a);else if(settled[a])mark(a,"failed");else mark(a,"loading");});
 gal();rev();chat();large();toc();keyHints();mics();
 R(DE,D,[new EV("DOMContentLoaded",{bubbles:true})]);
 if(R(gRS,D,[])==="complete")R(DE,W,[new EV("load")]);
 scrollToY();
}
function report(){queued=false;if(port)R(PM,port,[{muster:1,op:"scroll",y:R(gTop,SE,[])}]);}
function answer(ev){
 var d=R(gData,ev,[]);if(!d||d.muster!==1)return;
 if(d.op==="back"&&d.id===undefined){var b=onBack;onBack=null;if(b)b();return;}
 if(d.op==="keys"&&d.id===undefined){swKey=d.switcher===true;return;}
 if(d.op==="dictate"&&d.id===undefined){dictate(d);return;}
 if(d.op==="data"&&d.id===undefined&&typeof d.key==="string"){dataIn(d.key,d.value);return;}
 if(d.op==="scrollTo"&&d.id===undefined&&typeof d.y==="number"&&isFinite(d.y)&&d.y>=0){scrollY=d.y;scrollToY();return;}
 if(typeof d.id!=="string")return;
 var cb=waiting[d.id];if(!cb)return;delete waiting[d.id];
 if(d.ok===true)cb(true,d.result);else cb(false,typeof d.error==="string"?d.error:"Not sent.");
}
R(AEL,W,["message",function(ev){
 if(R(gSrc,ev,[])!==PARENT)return;var ps=R(gPorts,ev,[]);if(!ps||!ps.length)return;
 R(SIP,ev,[]);var d=R(gData,ev,[]);
 if(!port&&ps.length===1&&d&&d.muster===1&&d.op==="port"){port=ps[0];port.onmessage=answer;report();show();load();}
},true]);
// Only the browser's own scroll of the document reports: not a dispatched
// "scroll" (isTrusted is unforgeable), not an inner element's.
R(AEL,W,["scroll",function(ev){if(ev.isTrusted!==true||R(gTarget,ev,[])!==D)return;if(port&&!queued){queued=true;R(RAF,W,[report]);}},{capture:true,passive:true}]);
function hello(){
 if(port)return;
 if(++tries>50){var m=D.querySelector("main.mp");if(m)m.textContent="This page could not be loaded. Reload it.";return;}
 PARENT.postMessage({muster:1,op:"hello"},"*");R(ST,W,[hello,200]);
}
if(PARENT===W)show();else hello();
// A LINK'S CLICK GOES TO THE SHELL (pageOpenJS): the sandbox gives this
// document no window of its own, so a trusted click (any button but the
// context menu's; a modified one too) on an anchor whose href is http(s) or a
// /path is held back here and sent; the shell decides whether to open it.
// Anything else (an in-page #link, a relative name) is the browser's, as ever.
function linkOpen(ev){
 if(ev.isTrusted!==true||!port||ev.defaultPrevented)return;
 if(ev.type==="auxclick"&&ev.button!==1)return;
 var a=null;try{a=R(CLO,R(gTarget,ev,[]),["a[href]"]);}catch(x){}if(!a)return;
 var h=R(GA,a,["href"]);if(typeof h!=="string"||!/^(https?:\/\/|\/)/i.test(h))return;
 ev.preventDefault();R(PM,port,[{muster:1,op:"open",href:h}]);
}
R(AEL,W,["click",linkOpen]);R(AEL,W,["auxclick",linkOpen]);
// The reader typed into the page: told once, so a new version waits for
// their Reload rather than taking what they typed (the shell's live stream).
R(AEL,D,["input",function(ev){if(ev.isTrusted===true&&!dirty&&port){dirty=true;R(PM,port,[{muster:1,op:"dirty"}]);}},true]);
// send posts one message, an object literal with its own op, and calls
// done(ok, x) with the shell's answer.
function send(op,component,value,done){
 if(!port)return done(false,"open this page through its link");
 var id="m"+(++seq);waiting[id]=done;
 R(PM,port,[op==="asset"?{muster:1,id:id,op:"asset",asset:component,stream:value===true}:op==="upload"?{muster:1,id:id,op:"upload",component:component,files:value}:
  op==="keep"?{muster:1,id:id,op:"keep",key:component,value:value}:op==="recall"?{muster:1,id:id,op:"recall",key:component}:{muster:1,id:id,op:"submit",component:component,data:value}]);
 R(ST,W,[function(){var c=waiting[id];if(c){delete waiting[id];c(false,"No answer came back. Try again.");}},` + sdkWaitMs + `]);
}
// viewer tells the shell a full-size viewer opened (it pushes a history
// entry, so Back closes it: the shell answers "back") or closed (it pops it).
function viewer(open){if(port)R(PM,port,[{muster:1,op:"viewer",open:open===true}]);}
function promise(op,component,value){return new P(function(res,rej){send(op,component,value,function(ok,x){if(ok)res(x);else rej(new Error(x));});});}
function name(o){return o&&typeof o.component==="string"?o.component:"custom";}
W.muster=Object.freeze({
 page:Object.freeze({title:` + jsString(v.Title) + `,version:` + strconv.Itoa(v.Version) + `}),
 submit:function(data,o){return promise("submit",name(o),data===undefined?null:data);},
 upload:function(file,o){
  if(!(file instanceof Blob))return P.reject(new TypeError("muster.upload takes a File"));
  return promise("upload",name(o),[{file:file,name:String(file.name||"file")}]);
 },
 // One of the version's assets, once loaded: {url, type, size}. The url is
 // a blob: URL (a stream's, for a streamed video), for an <img>, a <video>,
 // an import() of a module, a Worker where the policy allows one.
 asset:function(id){return new P(function(res,rej){
  id=aid(id);if(!TYPES[id])return rej(new Error("no such asset in this version: "+id));
  if(!port)return rej(new Error("open this page through its link"));
  when(id,function(){if(urls[id])res(Object.freeze({url:urls[id],type:TYPES[id],size:SIZES[id]}));else rej(new Error("the asset could not be loaded"));});
 });},
 // Its bytes, as an ArrayBuffer: a model to parse, a WebAssembly module, a
 // JSON or CSV file (a streamed video's are fetched whole for this).
 assetBytes:function(id){return new P(function(res,rej){
  id=aid(id);if(!TYPES[id])return rej(new Error("no such asset in this version: "+id));
  if(!port)return rej(new Error("open this page through its link"));
  when(id,function(){
   if(blobs[id])return R(PT,R(BAB,blobs[id],[]),[res,rej]);
   send("asset",id,false,function(ok,x){if(ok&&x instanceof BL){blobs[id]=x;R(PT,R(BAB,x,[]),[res,rej]);}else rej(new Error("the asset could not be loaded"));});
  });
 });},
 // The page's live data (docs/pages.md "Live updates"): get, keys, and
 // subscribe(key or "*", fn(value, key)) → unsubscribe. A subscriber is
 // called at once (in a task) with each value there is, then on each change;
 // a deleted key arrives as null.
 data:Object.freeze({
  get:function(k){var v=DATA[String(k)];return v===undefined?null:v;},
  keys:function(){return Object.keys(DATA).sort();},
  subscribe:function(k,fn){
   if(typeof fn!=="function")throw new TypeError("muster.data.subscribe takes a key and a function");
   k=String(k);(SUBS[k]=SUBS[k]||[]).push(fn);
   (k==="*"?Object.keys(DATA):(DATA[k]!==undefined?[k]:[])).forEach(function(x){var v=DATA[x];R(ST,W,[function(){fn(v,x);},0]);});
   return function(){var l=SUBS[k]||[],j=l.indexOf(fn);if(j>=0)l.splice(j,1);};
  }
 })
});
function collect(kind,form,submitter){
 if(kind==="question")return {answer:form.elements.answer.value};
 if(kind==="choice"){var c=[];form.querySelectorAll("input[name=choice]").forEach(function(i){if(i.checked)c.push(i.value);});return {choices:c};}
 if(kind==="approval"){var d={decision:submitter&&submitter.value||""};if(form.elements.comment&&form.elements.comment.value)d.comment=form.elements.comment.value;return d;}
 if(kind==="chat"){var cd={decision:submitter&&submitter.value||""};if(cd.decision==="feedback")cd.feedback=form.elements.feedback?form.elements.feedback.value:"";return cd;}
 var f={};form.querySelectorAll("[data-muster-field]").forEach(function(el){
  var t=el.getAttribute("data-muster-field");
  if(t==="checkbox")f[el.name]=el.checked;else if(el.value!=="")f[el.name]=el.value;
 });
 return {fields:f};
}
R(AEL,D,["submit",function(ev){
 var form=ev.target,sec=form.closest&&form.closest("[data-muster-component]");
 if(!sec)return;
 ev.preventDefault();
 // The recording box's "Transcribe & send" (field_dictate.go micSend): held
 // until the transcript is in, then sent through this same path.
 if(micSend(ev.submitter))return;
 var id=sec.getAttribute("data-muster-component"),kind=sec.getAttribute("data-muster-kind");
 // A DECIDED chat or approval sends nothing more until its Change (decided):
 // its buttons are hidden and held too, but a press that still reaches here
 // (a page's own requestSubmit, a stale event) must not record the same
 // decision twice.
 if(decides(kind)&&sec.hasAttribute("data-muster-decided"))return;
 var status=form.querySelector("[data-muster-status]"),btns=form.querySelectorAll("button");
 function say(t,bad){if(status){status.textContent=t;status.className="mp-status"+(bad?" mp-bad":" mp-good");}}
 var value;
 if(kind==="upload"){
  var fl=form.elements.file.files,files=[],i;
  for(i=0;fl&&i<fl.length;i++)files.push({file:fl[i],name:String(fl[i].name||"file")});
  if(!files.length){say("Choose a file first.",true);return;}
  value=files;
 }else value=collect(kind,form,ev.submitter);
 // A chat's Feedback needs its note (chat.go): nothing is sent without one.
 if(kind==="chat"&&value.decision==="feedback"&&!String(value.feedback||"").trim()){say("Write your feedback first.",true);if(form.elements.feedback)form.elements.feedback.focus();return;}
 var sub=ev.submitter;
 btns.forEach(function(b){b.disabled=true;});say("Sending…");
 // The pressed decision itself reads "Sending…" until the answer: the status
 // line under the buttons can be below the fold on a phone.
 var pend=decides(kind)&&sub&&sub.closest&&sub.closest(".mp-buttons")?sub:null,plbl="";
 if(pend){plbl=pend.textContent;pend.textContent="Sending…";pend.setAttribute("aria-busy","true");}
 // Every file goes in one send (the owner confirms them together; the shell
 // sends them in turn and stops at the first refusal).
 send(kind==="upload"?"upload":"submit",id,value,function(ok,x){
  if(pend){pend.textContent=plbl;pend.removeAttribute("aria-busy");}
  btns.forEach(function(b){b.disabled=false;});
  if(ok){say("Sent. Thank you.");form.reset();if(decides(kind))decided(sec,sub,kind);next(sec);}else say(x||"It could not be sent.",true);
 });
}]);
// THE DECIDED STATE (docs/pages.md#chat, #approval). A chat's or an
// approval's decision, once sent, SETTLES: the status names it ("Sent:
// Approve & send."), the decision buttons are hidden and held, and a Change
// button stands in their place. Nothing is sent again until Change is pressed
// (the submit path above refuses a decided component), so a repeat tap — the
// same decision, seconds later — records nothing; Change gives the buttons
// back, and the next press records another response, as ever.
function decides(kind){return kind==="chat"||kind==="approval";}
function decided(sec,sub,kind){
 var d=sub&&sub.value||"",form=sec.querySelector("form[data-muster-form]");if(!form)return;
 var w=kind==="chat"?chatWord(sec,sub):(sub?sub.textContent:"");
 sec.setAttribute("data-muster-decided",d);
 var st=form.querySelector("[data-muster-status]");if(st){st.textContent="Sent: "+w+".";st.className="mp-status mp-good mp-sent";}
 if(kind==="chat")chatSent(sec,sub);
 var bt=form.querySelectorAll("button"),ch=form.querySelector("[data-muster-change]"),row=form.querySelector(".mp-buttons");
 for(var j=0;j<bt.length;j++)if(bt[j]!==ch)bt[j].disabled=true;
 if(row)row.hidden=true;
 if(ch){ch.hidden=false;ch.disabled=false;}
}
R(AEL,D,["click",function(ev){
 var t=R(gTarget,ev,[]),ch=t&&t.closest?t.closest("[data-muster-change]"):null;if(!ch||ev.isTrusted!==true)return;
 var sec=ch.closest("section[data-muster-component]"),form=sec&&sec.querySelector("form[data-muster-form]");if(!form)return;
 sec.removeAttribute("data-muster-decided");ch.hidden=true;
 var row=form.querySelector(".mp-buttons");if(row)row.hidden=false;
 var bt=form.querySelectorAll("button");for(var j=0;j<bt.length;j++)if(bt[j]!==ch)bt[j].disabled=false;
 var st=form.querySelector("[data-muster-status]");if(st){st.textContent="";st.className="mp-status";}
 var f=row&&row.querySelector("button");if(f)f.focus();
}]);
// THE KEYBOARD (docs/pages.md "Answering by keyboard"). Tab walks every
// control of the built-in components in document order (native elements:
// each option's input, Approve and Decline, the fields, a gallery's Pick
// buttons, the submit), Space picks or presses what has focus (natively), and
// Ctrl+Enter (⌘+Enter) anywhere in a component presses ITS submit, as a click
// of it would: a trusted keydown only, never a repeat. An approval has no one
// submit: Ctrl+Enter on Approve or Decline is that decision, anywhere else in
// it asks for one. A repeating Enter in a component (other than in a
// multi-line answer, where it is a new line) does nothing: a held key never
// sends twice, nor sends the component focus moved on to (next).
R(AEL,D,["keydown",function(ev){
 if(ev.isTrusted!==true||ev.key!=="Enter")return;
 var t=R(gTarget,ev,[]),sec=t&&t.closest?t.closest("section[data-muster-component]"):null;if(!sec)return;
 if(ev.repeat){if(t.tagName!=="TEXTAREA"||ev.ctrlKey||ev.metaKey)ev.preventDefault();return;}
 if(!(ev.ctrlKey||ev.metaKey)||ev.shiftKey||ev.altKey)return;
 ev.preventDefault();
 var kind=sec.getAttribute("data-muster-kind");
 if(kind==="gallery"||kind==="review"){var sb=sec.querySelector("[data-muster-save]");if(sb&&!sb.disabled)sb.click();return;}
 var form=sec.querySelector("form[data-muster-form]");if(!form)return;
 // A decided chat or approval takes no key until its Change (decided): its
 // "Sent: …" stays as it is.
 if(decides(kind)&&sec.hasAttribute("data-muster-decided"))return;
 // An approval and a chat have no one submit: the decision that has the
 // keyboard, or in a chat's note its Send (never Approve).
 var pick=kind==="approval"||kind==="chat",sub=pick?(t.getAttribute("name")==="decision"&&t.type==="submit"?t:null):form.querySelector('button[type="submit"]');
 if(!sub&&kind==="chat"&&t.getAttribute("name")==="feedback")sub=form.querySelector('button[name="decision"][value="feedback"]');
 if(!sub){
  if(pick){var st=form.querySelector("[data-muster-status]");if(st){st.textContent=kind==="chat"?"Choose a decision.":"Choose Approve or Decline.";st.className="mp-status mp-bad";}}
  return;
 }
 if(!sub.disabled)form.requestSubmit(sub);
}]);
// THE PAGE SWITCHER'S SHORTCUT (the owner's view: pages.SwitcherShortcut).
// While the keyboard is in the page, a trusted Ctrl+K (⌘K) — not a repeat,
// not in a text box, a select or editable text, and not one the page's own
// script already took (defaultPrevented), where it is the page's — is handed
// to the shell, which opens its switcher; only once the shell said it has one
// (swKey), so a link's viewer keeps the browser's own Ctrl+K.
R(AEL,W,["keydown",function(ev){
 if(ev.isTrusted!==true||!swKey||!port||ev.defaultPrevented||ev.repeat||!(ev.ctrlKey||ev.metaKey)||ev.altKey||ev.shiftKey||(ev.key!=="k"&&ev.key!=="K"))return;
 var t=R(gTarget,ev,[]);if(t&&(t.isContentEditable||t.tagName==="SELECT"||texty(t)))return;
 ev.preventDefault();R(PM,port,[{muster:1,op:"switcher"}]);
}]);
// keyHints writes the submit hints as a Mac spells the shortcut.
function keyHints(){
 if(!/Mac|iPhone|iPad|iPod/.test(W.navigator.platform||""))return;
 var l=D.querySelectorAll("[data-muster-keys]");for(var i=0;i<l.length;i++)l[i].textContent="⌘+Enter";
}
// next moves on after sec was sent: the first component AFTER it, in
// document order, that can still be answered and has not been sent in this
// view, is scrolled into view and its first control focused. None: nothing.
// (The frame does not know what was answered before it loaded.)
var sentHere=[];
function answerable(s){
 var k=s.getAttribute("data-muster-kind");if(k==="gallery"||k==="review")return !!s.querySelector("[data-muster-save]");
 return !!s.querySelector('form[data-muster-form] button[type="submit"]');
}
function next(sec){
 if(sentHere.indexOf(sec)<0)sentHere.push(sec);
 var l=D.querySelectorAll("section[data-muster-component]"),after=false;
 for(var i=0;i<l.length;i++){
  var s=l[i];if(s===sec){after=true;continue;}
  if(!after||sentHere.indexOf(s)>=0||!answerable(s))continue;
  var sk=s.getAttribute("data-muster-kind"),c=s.querySelector(sk==="gallery"?".mp-gallery-pick,[data-muster-save]":sk==="review"?"[data-muster-decide],[data-muster-save]":
   'input:not([disabled]):not([type="hidden"]),select:not([disabled]),textarea:not([disabled]),button:not([disabled])');
  if(!c)continue;
  try{s.scrollIntoView({block:"center"});}catch(e){}
  landEl=c;landAt=Date.now();
  c.focus({preventScroll:true});return;
 }
}
// THE LANDING WINDOW (audit round 1, 🟡-1): for landMs after next() moved
// focus to a control, THAT control is not pressed and sends nothing — a
// second press of the key (or tap) that sent the last ask must not answer
// this one too (an approval's Approve takes focus). A trusted keydown or
// press on it inside the window starts it again, as the shell's bar does.
// Tab still moves, and typing that changes it (a text box's input) ends the
// window: only Enter
// or Space on it, or an Enter that would send from it, is held back; a click
// on it, and a submit it makes (its press, an implicit submission, a
// Ctrl+Enter while it has focus), is cancelled. Every other control is as it
// always is.
var landEl=null,landAt=0;
function landing(t){
 if(!landEl||!t||t!==landEl)return false;
 if(Date.now()-landAt>=` + landMs + `){landEl=null;return false;}
 return true;
}
function texty(t){var n=t.tagName;return n==="TEXTAREA"||(n==="INPUT"&&!/^(checkbox|radio|button|submit|reset|file|image)$/.test(t.type));}
R(AEL,W,["keydown",function(ev){
 var t=R(gTarget,ev,[]);if(ev.isTrusted!==true||!landing(t))return;
 // In a text box every key but an Enter that would send types as ever (a
 // new line in a multi-line one included); what ends the window is the box
 // CHANGING (its input event, below), never a bare Ctrl, Shift, Meta or Alt
 // — so a second Ctrl+Enter still lands in the window (audit round 2, 🟡-A).
 if(texty(t)&&(ev.key!=="Enter"||(t.tagName==="TEXTAREA"&&!(ev.ctrlKey||ev.metaKey))))return;
 landAt=Date.now();
 if(ev.key==="Enter"||ev.key===" "){ev.preventDefault();R(SIP,ev,[]);}
},true]);
R(AEL,W,["keyup",function(ev){var t=R(gTarget,ev,[]);if(ev.key===" "&&landing(t)&&!texty(t)){ev.preventDefault();R(SIP,ev,[]);}},true]);
R(AEL,W,["input",function(ev){if(ev.isTrusted===true&&landEl&&R(gTarget,ev,[])===landEl)landEl=null;},true]);
R(AEL,W,["pointerdown",function(ev){if(ev.isTrusted===true&&landing(R(gTarget,ev,[])))landAt=Date.now();},true]);
R(AEL,W,["click",function(ev){if(landing(R(gTarget,ev,[]))){ev.preventDefault();R(SIP,ev,[]);}},true]);
R(AEL,W,["submit",function(ev){if(landing(ev.submitter)||landing(R(gFocus,D,[]))){ev.preventDefault();R(SIP,ev,[]);}},true]);
` + galleryJS(v) + `
` + reviewJS(v) + `
` + chatJS(v) + `
` + largeJS(blocks) + `
` + fieldMicJS(v) + `
// THE JUMP LIST (docs/pages.md "On this page"). A page with three or more
// headings — a markdown block's ## (never one inside a review's body) and a
// review's group headings — gets a list of them at the top of its content,
// each link an in-document anchor that scrolls to its heading (and gives it
// the keyboard). On a phone it is one folded row. Drawn once, after the
// blocks are in the page.
function toc(){
 var m=D.querySelector("main.mp");if(!m)return;
 var hs=m.querySelectorAll("section.mp-markdown h2,.mp-review-group");if(hs.length<3)return;
 var nav=D.createElement("nav");nav.className="mp-toc";nav.setAttribute("aria-label","On this page");nav.setAttribute("data-muster-toc","");
 var dt=D.createElement("details");dt.open=!(W.matchMedia&&W.matchMedia("(max-width: 640px)").matches);
 var sm=D.createElement("summary");sm.textContent="On this page";dt.appendChild(sm);
 var ol=D.createElement("ol");
 for(var i=0;i<hs.length;i++)(function(h,k){
  if(!h.id)h.id="mp-h-"+k;h.setAttribute("tabindex","-1");
  var li=D.createElement("li"),a=D.createElement("a");a.href="#"+h.id;a.textContent=h.textContent;a.setAttribute("data-muster-toc-link","");
  a.addEventListener("click",function(e){e.preventDefault();try{h.scrollIntoView({block:"start"});}catch(x){}h.focus({preventScroll:true});});
  li.appendChild(a);ol.appendChild(li);
 })(hs[i],i+1);
 dt.appendChild(ol);nav.appendChild(dt);m.insertBefore(nav,m.firstChild);
}
})();`
}

// themeBlock is an inlined theme stylesheet and the newline after it, or
// nothing (the default theme: the embedded palette already is it).
func themeBlock(css string) string {
	if css == "" {
		return ""
	}
	return css + "\n"
}

// contentThemeClass is the class on the content document's and the shell's
// <html>: the app's one theme. Every document the app draws carries class="dark" (internal/ui's
// layouts; the light theme has no toggle since the theme head forces dark), and
// the palette (web/css/tokens.css) selects its dark block by it, its light one
// by its absence.
const contentThemeClass = "dark"

// contentThemeCSS is the app's palette and the utilities ui.MarkdownHTML
// writes, scoped under .mp-markdown: built by `make css` from
// web/css/page-content.css (tailwind.pages.config.js), from the same palette
// and theme as web/static/app.css, and checked fresh by `make css-check`.
// TestEveryMarkdownClassHasARule fails on a class the renderer writes that it
// does not define.
//
//go:embed content_theme.css
var contentThemeCSS string

// contentCSS is the content document's base styles: readable, phone-first,
// and overridable by the page's own. Its colours are the palette's roles
// (contentThemeCSS defines --mu-*, the instance's theme overrides them); the
// short names (--bg, --fg, --s1, --line, --accent, ...) are the tokens a page's
// own HTML is told to use (docs/pages.md "Styling: theme and width",
// pageBlocksSchema), so they follow the theme too.
//
// .mp is the full width of the frame, for every block: 16px side gutters and
// room for the shell's header at the top, no max-width.
//
// The .mp-markdown rules are the part of the app's reset (Tailwind's
// preflight, which this document does not load) the renderer's utilities rely
// on, plus a document's headings: scoped to a markdown block, so a page's own
// HTML is never reset. A page's own styles still win over every global rule
// here: those are element selectors, or :where() (no specificity at all).
//
// A markdown block never makes the page wider than a phone: its text breaks
// anywhere a line cannot otherwise fit (a long code span, URL or base64 run),
// and a table keeps its cells at least 6rem wide and normal word breaking, so
// a wide one scrolls inside its own box (the renderer's overflow-x-auto)
// instead of being crushed into one-letter columns. e2e/tests/pages-phone.spec.ts
// measures both at 390x844.
const contentCSS = `:root{--fg:rgb(var(--mu-text));--fg2:rgb(var(--mu-text2));--bg:rgb(var(--mu-bg));--line:rgb(var(--mu-line));--edge:rgb(var(--mu-edge));` +
	`--s1:rgb(var(--mu-s1));--s2:rgb(var(--mu-s2));--accent:rgb(var(--mu-accent));--on-accent:rgb(var(--mu-on-accent));--bad:rgb(var(--mu-st-error-fg));--good:rgb(var(--mu-st-complete-fg))}
*{box-sizing:border-box}html,body{margin:0;background:var(--bg);color:var(--fg);font:16px/1.5 system-ui,-apple-system,"Segoe UI",sans-serif}
:where(a){color:var(--accent)}
.mp-markdown *{border:0 solid var(--line)}
.mp-markdown :is(p,blockquote,pre,hr,ul,ol,figure){margin:0}.mp-markdown :is(ul,ol){padding:0}
.mp-markdown hr{height:0;color:inherit;border-top-width:1px}
.mp-markdown :is(h1,h2,h3,h4,h5,h6){margin:1.1em 0 .4em;line-height:1.25;font-weight:600;color:var(--fg)}
.mp-markdown h1{font-size:1.6em}.mp-markdown h2{font-size:1.35em}.mp-markdown h3{font-size:1.15em}.mp-markdown :is(h4,h5,h6){font-size:1em}
.mp-markdown :is(h4,h5,h6){color:var(--fg2)}.mp-markdown :is(h1,h2,h3,h4,h5,h6):first-child{margin-top:0}
.mp-markdown :is(code,pre){font-family:ui-monospace,SFMono-Regular,Menlo,Consolas,monospace}
.mp-markdown table{text-indent:0;border-color:inherit}.mp-markdown :is(th,td){vertical-align:top}.mp-markdown th{font-weight:600}
.mp-markdown summary{list-style:none}.mp-markdown details{color:var(--fg)}
.mp-markdown{overflow-wrap:anywhere}.mp-markdown :is(th,td){overflow-wrap:break-word;min-width:6rem}
html{scroll-padding-top:` + shellHeaderPx + `px}
.mp{padding:` + contentTopPx + `px 16px 16px}.mp-block{margin:0 0 20px}
img,video{max-width:100%;height:auto}pre{white-space:pre-wrap;overflow-wrap:anywhere}
form{display:flex;flex-direction:column;gap:10px;padding:14px;border:1px solid var(--line);border-radius:12px}
fieldset{border:0;margin:0;padding:0;display:flex;flex-direction:column;gap:10px}legend,.mp-label{font-weight:600;padding:0;margin:0 0 4px}
label{font-weight:500}.mp-option,.mp-check{display:flex;align-items:center;gap:8px;font-weight:400}
input[type=text],input[type=email],input[type=number],input[type=date],select,textarea{width:100%;font:inherit;color:inherit;background:transparent;
border:1px solid var(--edge);border-radius:8px;padding:10px;min-height:44px}
button{font:inherit;min-height:44px;padding:8px 18px;border:0;border-radius:10px;background:var(--accent);color:var(--on-accent);font-weight:600;cursor:pointer;align-self:flex-start}
button.mp-secondary{background:transparent;color:var(--fg);border:1px solid var(--line)}button:disabled{opacity:.6}
.mp-buttons{display:flex;gap:10px;flex-wrap:wrap}.mp-status{margin:0;font-size:14px;color:var(--fg2);min-height:1.5em}
.mp-status.mp-bad{color:var(--bad)}.mp-status.mp-good{color:var(--good)}
.mp-status.mp-sent{font-size:16px;font-weight:600}.mp-status.mp-sent::before{content:"\2713  "}
.mp-buttons[hidden],[data-muster-change][hidden]{display:none}
:focus-visible{outline:2px solid var(--accent);outline-offset:2px}
.mp-option:has(input:focus-visible),.mp-check:has(input:focus-visible){outline:2px solid var(--accent);outline-offset:2px;border-radius:6px}
.mp-send{display:flex;align-items:center;flex-wrap:wrap;gap:6px 12px}
.mp-kbd{font:12px/1.5 ui-monospace,monospace;color:var(--fg2);padding:0 5px;border:1px solid var(--line);border-radius:4px}
@media (hover:none) and (pointer:coarse){.mp-kbd{display:none}}
[data-muster-asset]{display:block;width:100%;aspect-ratio:16/9;background:var(--line);border-radius:8px;object-fit:contain;max-height:80vh}
audio[data-muster-asset]{aspect-ratio:auto;height:54px}
audio{display:block;width:100%}
.mp-toc{margin:0 0 20px;border:1px solid var(--line);border-radius:12px;padding:4px 14px}
.mp-toc summary{min-height:44px;display:flex;align-items:center;font-weight:600;cursor:pointer}
.mp-toc ol{margin:0 0 10px;padding-left:1.4em;display:flex;flex-direction:column;gap:4px}
.mp-toc a{display:inline-block;padding:4px 0;overflow-wrap:anywhere}`

// The shell's header is ONE slim row (shellHeaderPx high) laid OVER the frame,
// which fills the window; the content document leaves room for it at its top
// (contentTopPx: the header and the page's own 16px), so hiding the header
// moves nothing: it slides away by a transform, and the frame never moves
// (no layout shift).
const (
	shellHeaderPx = "40"
	contentTopPx  = "56"
	// revealMs is how long a hidden header waits for the next report further
	// down before it comes back on its own (ShellScript).
	revealMs = "3000"
	// hideCapMs is the longest the header stays hidden, whatever the reports
	// say (ShellScript).
	hideCapMs = "8000"
	// confirmGuardMs is the owner's confirm's quiet window: a press of the bar
	// inside it does nothing and starts it again (ShellScript).
	confirmGuardMs = "500"
	// landMs is the content frame's landing window: how long after a send
	// moved focus to the next component nothing in it is pressed (sdkScript).
	landMs = "500"
	// confirmWaitMs is how long the owner's confirm waits before it answers
	// the page "Not sent" on its own; sdkWaitMs, how long the SDK waits for any
	// answer — longer, so the page is never told "No answer came back"
	// while the bar could still be confirmed (and a send it approves has
	// sdkWaitMs - confirmWaitMs to finish).
	confirmWaitMs = "600000"
	sdkWaitMs     = "1800000"
	// confirmMaxChars bounds the confirm's summary: a send whose summary is
	// longer is refused, never shown in part.
	confirmMaxChars = "65536"
	// maxKeeps bounds the kept state under one page path (the shell's relay):
	// keys — a gallery's picks, a review's decisions, the review variant —
	// each at most MaxReviewSubmitBytes characters of JSON (a review's is the
	// large one: its decisions, notes and ranks; for printable text the
	// largest a page keeps is 843,328 characters,
	// TestARankedReviewsKeepFitsItsBound — a control character escapes
	// larger, so notes of them can pass the bound, which fails safe: the keep
	// is answered "not kept" and Save still sends), and all
	// of them together at most maxKeepTotal characters. 16 keys at the
	// per-key bound would be 19.9M characters, past a 5 MB sessionStorage;
	// maxKeepTotal (2M characters, 4 MiB as UTF-16) is under it however the
	// browser counts. A keep past either bound, or one the browser refuses
	// (QuotaExceeded), is answered "not kept": the page goes on, unsaved
	// decisions just do not survive a reload (reviewJS says so), and Save
	// still sends them.
	maxKeeps     = "16"
	maxKeepTotal = "2097152"
)

// ShellView is what the shell draws.
type ShellView struct {
	// Title is the page's title (an agent's words, escaped here). The header
	// draws it on one line, truncated, with the whole of it in its title
	// attribute.
	Title string
	// BrandName and BrandLogo are the instance's branding as every branded
	// surface draws it (ui.Brand): the name drawn beside the logo ("" when none
	// is set, or the logo already spells it — Brand.DrawsName), the logo's URL
	// ("" for none) and its alt text (Brand.LogoAlt). No muster mark is drawn
	// without them.
	BrandName    string
	BrandLogo    string
	BrandLogoAlt string
	// Icon is the page's favicon and touch icon (Brand.Icon192: the
	// instance's app icon or logo icon, muster's own when none is set).
	Icon string
	// FrameSrc is the content document's path.
	FrameSrc string
	// Base is the path the relay posts to (Base+"/submit", Base+"/upload").
	Base string
	// Nonce is the script's CSP nonce (ShellCSP).
	Nonce string
	// Owner is the page's signed-in OWNER's own view (/pages/{id}/view): the
	// relay sends their session, and the header draws the version chip. nil
	// for a link's viewer, who gets the same header without it.
	Owner *OwnerChrome
	// Embed: the owner's view framed in a session's panel (?embed=1, served
	// with EmbedShellHeaders): the popover's links to muster's own screens
	// (Page details, Made by) open in a new tab (the panel's frame grants no
	// top navigation, ui.SessionPageSandbox).
	Embed bool
	// StepUp is "Confirm it's you" for the owner's view of a version with an
	// item that starts an agent (stepup_shell.go); nil draws none.
	StepUp *StepUpChrome
	// Keeps are the only keys the shell keeps a gallery's unsaved picks under
	// for the frame (KeepKeys of the version it shows); none keeps nothing.
	Keeps []string
	// ThemeCSS is the server's theme block, as RenderOptions.ThemeCSS: the
	// header is drawn in the instance's palette, as the frame is.
	ThemeCSS string
	// Preview is what a chat app draws of the link (preview.go), set for a
	// LIVE share link's shell only. The owner's view draws none, whatever is
	// set here.
	Preview *LinkPreview
	// Live is the shell's live stream (liveJS; internal/api page_live.go):
	// a new version reloads the page, and its live data reaches the page's
	// script. nil draws none.
	Live *LiveChrome
	// Policy is what the page's granted capabilities make of this view
	// (PolicyFor, capabilities.go): the frame's sandbox and allow attributes
	// come from it, and the content route serves the SAME policy's headers.
	// The zero value draws the policy of a page granted nothing.
	Policy Policy
	// Dictation is the recorder for the page's own text boxes
	// (field_dictate.go), drawn only where ShellDictates holds; nil draws
	// none.
	Dictation *DictationChrome
	// MediaStream: the content document's policy lets its <video> and
	// <audio> play a stream (MediaStreamAllowed), so the relay mints one
	// for a video or audio asset (internal/api page_asset_stream.go) instead
	// of fetching it whole. false hands every asset over whole, as before.
	MediaStream bool
}

// OwnerChrome is what the owner's own view draws beyond a link's: the
// breadcrumbs, the title's popover, the version chip and its popover, and
// Share.
type OwnerChrome struct {
	// PageID is the page's id: the title's popover shows it ("Page #7") and
	// its Copy ID copies it.
	PageID int64
	// Crumbs are the breadcrumbs drawn before the title, in place of the
	// brand's name: Pages, and on a team's page the team. None draws the
	// brand's name, as a link's header does.
	Crumbs []Crumb
	// Updated is when the page last changed, in words (ui.PlainWhen), which
	// ShareScript redraws in the reader's own zone with its time from
	// UpdatedMS; UpdatedMS 0 leaves it out of the title's popover.
	Updated   string
	UpdatedMS int64
	// Version is the version the frame shows.
	Version int
	// Versions is every version, newest first.
	Versions []ShellVersion
	// DetailHref is the page's own screen (links, responses, delete).
	DetailHref string
	// SessionHref is where the session that made the page is NOW (internal/api
	// pageSessionLink: a mirrored session's current window, or an agent's
	// page), and SessionLabel its short name. "" when it cannot be resolved:
	// then no session button and no "Made by" link are drawn — never a guess.
	SessionHref  string
	SessionLabel string
	// ShareButton is the page's Share button (ui.PageShareIconButton), drawn at
	// the header's end, and ShareScript its behaviour (ui.PageShareScript):
	// the ONE share flow, the chat's and the Pages screens' own. "" draws no
	// Share: the caller sets it only for a reader who may manage the page
	// (pages.MayManage). ShareScript is drawn either way (it also redraws
	// the popovers' times).
	//
	// 🔴 TRUSTED MARKUP AND SCRIPT, written as they are: muster's own
	// renderer's output (every page-derived value in it escaped there), never
	// a page's words.
	ShareButton string
	ShareScript string
	// ScriptFree is the SERVER's word that the version shown holds no html
	// block (!HasHTML of its blocks, set where the shell is rendered): its
	// content document then runs no script but muster's own, so a send from
	// it is the reader's own press of a built-in component. The shell then
	// posts a send at once, without the "Send as you?" bar (the operator's
	// decision; docs/design/pages.md "The owner's confirm").
	//
	// 🔴 ITS ZERO VALUE KEEPS THE BAR, and nothing the frame says sets it:
	// only the route that knows the version's blocks may.
	ScriptFree bool
	// MenuSrc is the route of the sidebar's own document (ui.NavFramePath):
	// the header then starts with the menu button that opens it over the page
	// (shell_menu.go). "" draws none, and nor does ShellView.Embed.
	MenuSrc string
	// Switcher draws the page switcher: the first crumb ("Pages" and its
	// chevron) as the one button that opens its dropdown (a bottom sheet on a
	// phone), whose "All pages" goes where the crumb would have, and its
	// shortcut. nil draws none, and leaves the crumb a link. Only the owner's
	// view has an OwnerChrome, so a link's viewer is never drawn one.
	Switcher *SwitcherChrome
}

// SwitcherChrome is the owner's header's page switcher (internal/api
// page_switcher.go answers its cards).
type SwitcherChrome struct {
	// Src is the switcher's route (ui.PageSwitcherPath, with embed=1 in a
	// session's panel), fetched when the switcher is OPENED and for each
	// search, never when the view is rendered.
	Src string
	// DebounceMS is how long the search waits after the last keystroke (the
	// Pages list form's own: ui.PagesSearchDebounce).
	DebounceMS int
	// Script redraws the cards' relative times (ui.RelativeWhenScript).
	// 🔴 TRUSTED SCRIPT, written as it is: muster's own, never a page's.
	Script string
}

// SwitcherShortcut is the page switcher's keyboard shortcut, as
// aria-keyshortcuts spells it: Ctrl+K, or ⌘K on a Mac. The shell takes it
// while the keyboard is in the shell (on a Mac only ⌘K in a text field of
// the shell's own, where Ctrl+K deletes to the end of the line); the SDK hands
// it on from the frame (sdkScript), outside a text box and unless the page's
// own script took it.
const SwitcherShortcut = "Control+K Meta+K"

// SwitcherListID is the element id of the listbox the switcher's route
// answers (ui.PageSwitcherHTML): the search box's aria-controls.
const SwitcherListID = "page-switcher-options"

// Crumb is one breadcrumb of the owner's header: its words, and where a tap
// goes ("" draws it as words alone).
type Crumb struct {
	Label string
	Href  string
}

// ShellVersion is one version as the popover lists it.
type ShellVersion struct {
	Version int
	// Made is when it was made, in words: the day ("today"), which
	// ShareScript redraws in the reader's own zone with its time ("today at
	// 9:14") from AtMS, when AtMS is set.
	Made string
	// AtMS is when it was made, in Unix milliseconds; 0 draws Made as it is.
	AtMS int64
	// Current: the page's current version (what its links show).
	Current bool
	// Href views it (/pages/{id}/view?v=N).
	Href string
}

// sessionIcon is the session button's icon: a terminal prompt, drawn inline
// (the shell's CSP takes no image but its brand logo).
const sessionIcon = `<svg viewBox="0 0 16 16" aria-hidden="true" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round">` +
	`<rect x="1.5" y="2.5" width="13" height="11" rx="2"/><path d="M4.5 6.5 6.5 8.5 4.5 10.5M8.5 10.5h3"/></svg>`

// chevronIcon is the small chevron after a header button's words that says it
// opens a list: the "Pages" crumb's and the version selector's.
const chevronIcon = `<svg class="cv" viewBox="0 0 12 12" aria-hidden="true" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round"><path d="M2.5 4.5 6 8l3.5-3.5"/></svg>`

// shellCSS is the shell's styles. The popover is a bottom sheet on a phone
// and anchored under the chip from 640px, every target in it at least 44px.
// The session button, the version selector and Share are 30px boxes at y 5 to
// 35 (border-box, top aligned, so all sit exactly there); each takes taps over
// 44px, its ::after from y -4 (past the screen's top edge) to 40, the header's
// bottom: never over the page below. (An ::after is placed against the padding
// box, so the session button's, inside its 1px border, is bottom -6px where
// the two borderless ones' is -5px.) Those two are drawn as text and as an
// icon, and are still at least 40px wide to a finger. The "Pages" crumb's
// button is the header's whole height, its padding reaching to the "›".
//
// Its colours are the app's palette, the same contentThemeCSS the frame
// carries (Shell writes it first), named by role as the app names them: the
// header is the app header's ground (bg) and hairline (line), a menu or the
// confirm bar a surface (s1), a control's edge `edge`, the confirm's Send the
// accent. TestTheShellIsTheAppsTheme resolves them.
const shellCSS = `:root{--bg:rgb(var(--mu-bg));--s1:rgb(var(--mu-s1));--s2:rgb(var(--mu-s2));--fg:rgb(var(--mu-text));--fg2:rgb(var(--mu-text2));--muted:rgb(var(--mu-muted));--line:rgb(var(--mu-line));--edge:rgb(var(--mu-edge));--accent:rgb(var(--mu-accent));--on-accent:rgb(var(--mu-on-accent))}html,body{margin:0;height:100%;overflow:hidden;background:var(--bg);color:var(--fg);font:15px/1.4 system-ui,-apple-system,"Segoe UI",sans-serif}
header{position:fixed;top:0;left:0;right:0;z-index:2;box-sizing:border-box;height:` + shellHeaderPx + `px;display:flex;align-items:center;gap:8px;padding:0 8px 0 12px;
background:var(--bg);border-bottom:1px solid var(--line);transition:transform .18s ease-out}
header[data-hidden]:not(:focus-within){transform:translateY(-100%)}
header img{flex:none;height:20px;width:auto;max-width:6rem;object-fit:contain}
header .n{flex:none;max-width:30%;overflow:hidden;text-overflow:ellipsis;white-space:nowrap;color:var(--muted)}
header .t{flex:1;min-width:0;font-weight:600;overflow:hidden;text-overflow:ellipsis;white-space:nowrap}
header button.t{flex:1 1 0;min-width:3.5rem;height:` + shellHeaderPx + `px;margin:0;padding:0;border:0;background:transparent;color:inherit;font:inherit;font-weight:600;text-align:left;cursor:pointer}
header a,header button{-webkit-tap-highlight-color:transparent}header .crumbs{display:contents}
header .cr{flex:none;display:block;height:` + shellHeaderPx + `px;line-height:` + shellHeaderPx + `px;color:var(--muted);text-decoration:none;white-space:nowrap;overflow:hidden;text-overflow:ellipsis}
header a.cr:hover,header a.cr:focus-visible{color:var(--fg);text-decoration:underline}
header .cr.team{flex:0 1 auto;min-width:1.5em;max-width:30%}
header .sep{flex:none;color:var(--muted)}
header form{display:contents}
header form>button{position:relative;box-sizing:border-box;align-self:flex-start;margin-top:5px;flex:none;display:flex;align-items:center;justify-content:center;width:36px;height:30px;padding:0;
border:0;border-radius:8px;background:transparent;color:var(--muted);cursor:pointer}header form>button svg{width:18px;height:18px}
header form>button::after{content:"";position:absolute;left:-2px;right:-2px;bottom:-5px;height:44px}
header form>button:hover,header form>button:focus-visible{color:var(--fg);background:var(--s2)}
header form>button[aria-busy=true]{opacity:.5}
iframe{position:fixed;top:0;left:0;width:100%;height:100%;border:0}
.sess{position:relative;box-sizing:border-box;align-self:flex-start;margin-top:5px;flex:none;display:flex;align-items:center;gap:4px;height:30px;max-width:9rem;padding:0 8px;border-radius:999px;
border:1px solid var(--edge);color:inherit;text-decoration:none;font-size:13px}
.sess::after{content:"";position:absolute;left:-2px;right:-2px;bottom:-6px;height:44px}.sess svg{flex:none;width:14px;height:14px}
.sess .sl{min-width:0;overflow:hidden;text-overflow:ellipsis;white-space:nowrap}
@media (max-width:480px){.sess{max-width:5.5rem}header .n{max-width:22%}header{gap:6px}}
.chip{position:relative;box-sizing:border-box;align-self:flex-start;margin-top:5px;flex:none;display:flex;align-items:center;justify-content:center;gap:3px;min-width:36px;height:30px;padding:0 4px;
border:0;background:transparent;color:var(--muted);font:inherit;font-size:13px;cursor:pointer}.chip::after{content:"";position:absolute;left:-2px;right:-2px;bottom:-5px;height:44px}
.chip:hover,.chip:focus-visible,.chip[aria-expanded=true]{color:var(--fg)}.cv{flex:none;width:10px;height:10px}
.scrim{position:fixed;inset:0;z-index:3;background:rgb(0 0 0/.35)}
.pop{position:fixed;z-index:4;left:0;right:0;bottom:0;box-sizing:border-box;max-height:75vh;overflow:auto;background:var(--s1);
padding:8px 8px calc(8px + env(safe-area-inset-bottom));border-radius:14px 14px 0 0;box-shadow:0 -4px 24px rgb(0 0 0/.25)}
@media (min-width:640px){.scrim{background:transparent}.pop{left:auto;bottom:auto;top:44px;right:8px;width:24rem;max-width:calc(100vw - 16px);border-radius:12px;padding:8px;
box-shadow:0 6px 24px rgb(0 0 0/.25);border:1px solid var(--line)}}
.scrim[hidden],.pop[hidden]{display:none}
.pop h2{margin:4px 12px 4px;font-size:13px;font-weight:600;color:var(--muted)}
.pop ul{list-style:none;margin:0;padding:0}.pop form{display:contents}
.pop a,.pop button{box-sizing:border-box;display:flex;align-items:center;gap:8px;width:100%;min-height:44px;padding:0 12px;border:0;border-radius:8px;
background:transparent;color:inherit;font:inherit;text-align:left;text-decoration:none;white-space:nowrap;cursor:pointer}
.pop a:hover,.pop button:hover,.pop a:focus-visible,.pop button:focus-visible{background:var(--s2)}
.pop a[aria-current]{font-weight:600}.pop .w{margin-left:auto;min-width:0;overflow:hidden;text-overflow:ellipsis;font-size:13px;font-weight:400;color:var(--muted)}
.pop hr{border:0;border-top:1px solid var(--line);margin:6px 4px}
.pop summary{display:flex;align-items:center;min-height:44px;padding:0 12px;border-radius:8px;cursor:pointer;list-style:none;font-size:13px;color:var(--muted)}
.pop summary::-webkit-details-marker{display:none}.pop summary:hover,.pop summary:focus-visible{background:var(--s2)}
@media (min-width:640px){.pop.about{right:auto;left:8px}}
header .psw-btn{display:flex;align-items:center;gap:4px;box-sizing:border-box;margin:0 -6px;padding:0 6px;border:0;background:transparent;font:inherit;cursor:pointer}
header .psw-btn:hover,header .psw-btn:focus-visible,header .psw-btn[aria-expanded=true]{color:var(--fg)}
header .psw-btn:focus-visible,header .chip:focus-visible,header form>button:focus-visible{outline:2px solid var(--accent);outline-offset:-2px;border-radius:8px}
.pop.psw:not([hidden]){display:flex;flex-direction:column;overflow:hidden;padding:0 0 env(safe-area-inset-bottom)}
@media (min-width:640px){.pop.psw{right:auto;left:8px;width:26rem;max-height:min(70vh,36rem)}}
.psw-q{flex:none;box-sizing:border-box;margin:8px;width:calc(100% - 16px);min-height:44px;padding:0 12px;border:1px solid var(--edge);border-radius:10px;background:var(--bg);color:var(--fg);font:inherit;font-size:16px}
.pop a.psw-all{flex:none;margin:0 8px 4px;width:calc(100% - 16px);font-size:14px;color:var(--fg2)}
.psw-list{position:relative;flex:1 1 auto;min-height:0;overflow:auto;overscroll-behavior:contain;padding:0 8px 8px}
.pop a.psw-opt{flex-direction:column;align-items:stretch;justify-content:center;gap:2px;padding:8px 12px;white-space:normal;font-weight:400}
.pop a.psw-opt[aria-selected=true]{background:var(--s2)}.pop a.psw-opt[aria-current]{box-shadow:inset 3px 0 0 var(--accent);font-weight:400}
.psw-t{display:block;overflow:hidden;text-overflow:ellipsis;white-space:nowrap;font-weight:600}
.psw-m{display:block;overflow:hidden;text-overflow:ellipsis;white-space:nowrap;font-size:13px;color:var(--muted)}
.psw-empty{margin:8px 12px 12px;font-size:14px;color:var(--muted)}
.about .ft{margin:8px 12px 4px;font-weight:600;white-space:normal;overflow-wrap:anywhere}.about .meta{margin:0 12px 6px;font-size:13px;color:var(--muted)}
#action-toasts{position:fixed;z-index:5;left:50%;bottom:16px;transform:translateX(-50%);display:flex;flex-direction:column;gap:8px;max-width:90vw}
.confirm{position:fixed;z-index:6;left:0;right:0;bottom:0;box-sizing:border-box;max-height:60vh;overflow:auto;background:var(--s1);
padding:12px 16px calc(12px + env(safe-area-inset-bottom));border-top:1px solid var(--line);box-shadow:0 -4px 24px rgb(0 0 0/.25)}
@media (min-width:640px){.confirm{left:50%;right:auto;bottom:16px;transform:translateX(-50%);width:26rem;max-width:calc(100vw - 32px);border-radius:12px;border:1px solid var(--line)}}
.confirm kbd{margin-left:8px;padding:0 5px;border:1px solid currentColor;border-radius:4px;font:12px/1.5 ui-monospace,monospace;opacity:.75}
@media (hover:none) and (pointer:coarse){.confirm kbd{display:none}}
.confirm[hidden]{display:none}.confirm:focus{outline:none}
.confirm .ch{margin:0 0 4px;font-weight:600}.confirm .cw{margin:0 0 6px;color:var(--fg2);font-size:14px}
.confirm .cs{margin:0 0 10px;max-height:40vh;overflow:auto;white-space:pre-wrap;overflow-wrap:anywhere;font:13px/1.4 ui-monospace,monospace;
padding:8px;border-radius:8px;background:var(--s2)}
.confirm .cb{display:flex;justify-content:flex-end;gap:8px}
.confirm button{min-height:44px;min-width:5.5rem;padding:0 16px;border-radius:10px;font:inherit;font-weight:600;cursor:pointer;color:inherit;
background:transparent;border:1px solid var(--edge)}.confirm button.go{background:var(--accent);border-color:var(--accent);color:var(--on-accent)}
#action-toasts>*{padding:8px 12px;border-radius:8px;background:var(--fg);color:var(--bg);font-size:14px;overflow-wrap:anywhere}`

// Shell is the shell document: the instance branding and the title in one
// slim header (and, for the owner, breadcrumbs in the brand name's place, the
// title as the button of its popover, the version chip and Share), the
// sandboxed frame of the content and the relay script (ShellScript).
func Shell(v ShellView) string {
	esc := html.EscapeString
	var b strings.Builder
	b.WriteString(`<!doctype html>
<html lang="en" class="` + contentThemeClass + `"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1, viewport-fit=cover">
<meta name="referrer" content="no-referrer"><meta name="robots" content="noindex, nofollow">
<title>` + esc(v.Title) + `</title>
`)
	// Early in the document: some readers of these tags stop after its first
	// few KiB.
	if v.Preview != nil && v.Owner == nil {
		b.WriteString(v.Preview.tags())
	}
	if v.Icon != "" {
		b.WriteString(`<link rel="icon" type="image/png" sizes="192x192" href="` + esc(v.Icon) + `"><link rel="apple-touch-icon" href="` + esc(v.Icon) + `">
`)
	}
	css := shellCSS
	if v.Live != nil {
		css += "\n" + liveCSS
	}
	if menuDrawn(v) {
		css += "\n" + menuCSS
	}
	if shellAsks(v) {
		css += "\n" + stepUpCSS
	}
	b.WriteString(`<style>` + contentThemeCSS + "\n" + themeBlock(v.ThemeCSS) + css + `</style></head>
<body><header data-page-brand>`)
	if menuDrawn(v) {
		b.WriteString(menuButton(v.Owner.MenuSrc))
	}
	if v.BrandLogo != "" {
		b.WriteString(`<img src="` + esc(v.BrandLogo) + `" alt="` + esc(v.BrandLogoAlt) + `" data-brand-logo>`)
	}
	o := v.Owner
	top := ""
	if v.Embed {
		top = ` target="_blank" rel="noopener"`
	}
	// The owner's breadcrumbs take the brand name's place; a link's viewer
	// (no Owner) gets the brand, never a crumb into screens they cannot open.
	if o != nil && len(o.Crumbs) > 0 {
		b.WriteString(`<nav class="crumbs" aria-label="Breadcrumb" data-page-crumbs>`)
		for i, c := range o.Crumbs {
			cls := "cr"
			if i > 0 {
				cls += " team"
			}
			if i == 0 && o.Switcher != nil {
				// The whole crumb, its word and its chevron, opens the page
				// switcher, whose "All pages" is the link it takes the place of.
				b.WriteString(`<button type="button" class="cr psw-btn" data-page-crumb data-page-switcher-open aria-haspopup="dialog" aria-expanded="false" aria-controls="page-switcher" ` +
					`aria-label="` + esc(c.Label) + `: switch to another page" title="Switch page" aria-keyshortcuts="` + SwitcherShortcut + `">` + esc(c.Label) + chevronIcon + `</button>`)
			} else if c.Href != "" {
				b.WriteString(`<a class="` + cls + `" href="` + esc(c.Href) + `"` + top + ` data-page-crumb>` + esc(c.Label) + `</a>`)
			} else {
				b.WriteString(`<span class="` + cls + `" title="` + esc(c.Label) + `" data-page-crumb>` + esc(c.Label) + `</span>`)
			}
			b.WriteString(`<span class="sep" aria-hidden="true">›</span>`)
		}
		b.WriteString(`</nav>`)
	} else if v.BrandName != "" {
		b.WriteString(`<span class="n" data-brand-name>` + esc(v.BrandName) + `</span>`)
	}
	if o != nil {
		b.WriteString(`<button type="button" class="t" data-page-title title="` + esc(v.Title) + `" aria-haspopup="dialog" aria-expanded="false" aria-controls="page-about">` +
			esc(v.Title) + `</button>`)
	} else {
		b.WriteString(`<span class="t" data-page-title title="` + esc(v.Title) + `">` + esc(v.Title) + `</span>`)
	}
	if o != nil && o.SessionHref != "" {
		b.WriteString(`<a class="sess" href="` + esc(o.SessionHref) + `" data-page-session title="Made by ` + esc(o.SessionLabel) +
			`" aria-label="Open the session that made this page: ` + esc(o.SessionLabel) + `">` + sessionIcon + `<span class="sl">` + esc(o.SessionLabel) + `</span></a>`)
	}
	if o != nil {
		vn := strconv.Itoa(o.Version)
		b.WriteString(`<button type="button" class="chip" data-version-chip aria-haspopup="dialog" aria-expanded="false" aria-controls="page-versions" ` +
			`aria-label="Version ` + vn + `: show versions">v` + vn + chevronIcon + `</button>` + o.ShareButton)
	}
	pol := v.Policy
	if pol.Sandbox == "" {
		pol = NoCaps()
	}
	allow := ""
	if pol.FrameAllow != "" {
		allow = ` allow="` + esc(pol.FrameAllow) + `"`
	}
	b.WriteString(`</header>
<iframe id="page" title="` + esc(v.Title) + `" src="` + esc(v.FrameSrc) + `" sandbox="` + esc(pol.Sandbox) + `"` + allow + ` referrerpolicy="no-referrer"></iframe>
`)
	// The bar is kept for every owner's view but one whose version the
	// server said holds no html block (OwnerChrome.ScriptFree), or whose page
	// its owner granted trusted-sends (Policy.TrustedSends: PolicyFor sets it
	// only for the owner's own view).
	confirm := o != nil && !o.ScriptFree && !pol.TrustedSends
	script := shellScript(v.Base, o != nil, confirm, v.MediaStream, v.Keeps...)
	if v.Live != nil {
		// The live stream's "Updated" notice, muster's own markup in the
		// shell, and its script.
		b.WriteString(`<div class="live-note" role="status" aria-live="polite" data-live-note hidden></div>
`)
		script += "\n" + liveJS(*v.Live)
	}
	if shellAsks(v) {
		b.WriteString(v.StepUp.Dialog + "\n")
		script += "\n" + v.StepUp.Script
	}
	// The page's own text boxes' microphones (field_dictate.go): the owner's
	// view of a version with no html block only.
	if ShellDictates(v) {
		b.WriteString(fieldDictateHTML(v.Dictation))
		script += "\n" + v.Dictation.Script + "\n" + fieldDictateShellJS()
	}
	if o != nil {
		if o.Switcher != nil {
			// The page switcher's dropdown: a search box (a combobox over the
			// listbox the route answers), the link to the whole list, and the
			// cards, fetched on open. "All pages" is the shell's own markup,
			// outside what a fetch replaces: there before the cards are, and
			// when they fail to load. It is no option of the listbox: Tab
			// from the search box reaches it.
			all := ""
			if len(o.Crumbs) > 0 && o.Crumbs[0].Href != "" {
				all = `<a class="psw-all" href="` + esc(o.Crumbs[0].Href) + `"` + top + ` data-page-switcher-all>All pages</a>`
			}
			b.WriteString(`<div class="scrim" data-page-switcher-scrim hidden></div>
<div class="pop psw" id="page-switcher" role="dialog" aria-label="Switch to another page" data-page-switcher data-src="` + esc(o.Switcher.Src) +
				`" data-debounce="` + strconv.Itoa(o.Switcher.DebounceMS) + `" hidden>
<input type="search" class="psw-q" role="combobox" aria-expanded="true" aria-controls="` + SwitcherListID + `" aria-autocomplete="list" aria-label="Search pages" ` +
				`placeholder="Search pages" autocomplete="off" spellcheck="false" enterkeyhint="go" data-page-switcher-search>` + all +
				`<div class="psw-list" data-page-switcher-list></div></div>
`)
		}
		b.WriteString(`<div class="scrim" data-versions-scrim hidden></div>
<div class="pop" id="page-versions" role="dialog" aria-label="Versions of this page" data-versions hidden>
<h2>Versions</h2><ul>`)
		item := func(x ShellVersion) {
			xn := strconv.Itoa(x.Version)
			cur, what := "", esc(x.Made)
			if x.AtMS > 0 {
				// ui.PlainWhenHTML's <time>, which the script redraws.
				what = `<time data-plain-when="` + strconv.FormatInt(x.AtMS, 10) + `" data-plain-when-prefix="">` + what + `</time>`
			}
			if x.Version == o.Version {
				cur = ` aria-current="page"`
			}
			if x.Current {
				what = "current · " + what
			}
			b.WriteString(`<li><a href="` + esc(x.Href) + `" data-version-link="` + xn + `"` + cur + `>Version ` + xn + `<span class="w">` + what + `</span></a></li>`)
		}
		// The newest VersionListLimit; the older ones fold behind "Show N
		// older versions", which opens in place (a page may hold
		// MaxRollingVersions).
		// The current version is always listed above the fold: older than
		// the newest, it follows them in its own place in the order.
		shown, older := o.Versions, []ShellVersion(nil)
		if len(shown) > VersionListLimit {
			shown = append([]ShellVersion(nil), o.Versions[:VersionListLimit]...)
			for _, x := range o.Versions[VersionListLimit:] {
				if x.Current {
					shown = append(shown, x)
				} else {
					older = append(older, x)
				}
			}
		}
		for _, x := range shown {
			item(x)
		}
		if len(older) > 0 {
			label := "Show " + strconv.Itoa(len(older)) + " older versions"
			if len(older) == 1 {
				label = "Show 1 older version"
			}
			b.WriteString(`<li><details data-versions-older><summary data-versions-older-summary>` + label + `</summary><ul>`)
			for _, x := range older {
				item(x)
			}
			b.WriteString(`</ul></details></li>`)
		}
		made := ""
		if o.SessionHref != "" {
			made = `<a href="` + esc(o.SessionHref) + `"` + top + ` data-page-made-by>Made by ` + esc(o.SessionLabel) + `</a>`
		}
		b.WriteString(`</ul><hr>` + made + `<a href="` + esc(o.DetailHref) + `"` + top + ` data-page-details>Page details</a></div>
`)
		// The title's popover: the whole title, wrapped; the page's id,
		// the version shown and when the page last changed; Copy ID.
		pid := strconv.FormatInt(o.PageID, 10)
		meta := `Page #` + pid + ` · v` + strconv.Itoa(o.Version)
		if o.UpdatedMS > 0 {
			meta += ` · updated <time data-plain-when="` + strconv.FormatInt(o.UpdatedMS, 10) + `" data-plain-when-prefix="">` + esc(o.Updated) + `</time>`
		}
		b.WriteString(`<div class="scrim" data-about-scrim hidden></div>
<div class="pop about" id="page-about" role="dialog" aria-label="About this page" data-page-about hidden>
<p class="ft" data-page-about-title>` + esc(v.Title) + `</p><p class="meta" data-page-about-meta>` + meta + `</p>` +
			`<button type="button" data-copy-page-id="` + pid + `">Copy ID</button></div>
<div id="action-toasts" aria-live="polite"></div>
`)
		if confirm {
			b.WriteString(`<div class="confirm" role="dialog" aria-labelledby="send-confirm-h" aria-describedby="send-confirm-what send-confirm-summary" tabindex="-1" data-send-confirm hidden>
<p class="ch" id="send-confirm-h">Send as you?</p><p class="cw" id="send-confirm-what" data-send-what></p><pre class="cs" id="send-confirm-summary" data-send-summary></pre>
<div class="cb"><button type="button" data-send-cancel aria-keyshortcuts="Escape">Cancel<kbd aria-hidden="true">Esc</kbd></button>` +
				`<button type="button" class="go" data-send-go aria-keyshortcuts="Enter">Send<kbd aria-hidden="true">Enter</kbd></button></div></div>
`)
		}
		script += "\n" + ownerScript + "\n" + o.ShareScript
		if o.Switcher != nil {
			script += "\n" + o.Switcher.Script
		}
		if menuDrawn(v) {
			script += "\n" + menuScript
		}
	}
	b.WriteString(`<script nonce="` + esc(v.Nonce) + `">` + script + `</script>
</body></html>
`)
	return b.String()
}

// ShellScript is the relay (docs/design/pages.md#how-the-sdk-talks-to-muster-postmessage-to-the-shell),
// the owner's confirm, and the header's hide-on-scroll.
//
// 🔴 THE SHELL IS THE ONLY CODE ON MUSTER'S ORIGIN A VIEWER RUNS, SO IT TRUSTS
// NOTHING IT IS SENT. From window messages it takes ONE thing: its own
// frame's first "hello", answered with a MessagePort (sdkScript holds it
// before any script of the page's runs). Everything else comes on that port
// or not at all. A send is checked on receipt, in the shell's own realm, on
// the shell's own structured-clone copy: a fixed field set; a submit's data
// normalised by a JSON round-trip (undefined dropped, a Date its ISO string,
// NaN null — what a link's viewer's sends always became) and then measured
// in BYTES against the server's cap; an upload's files 1 to 20
// {file: Blob, name} pairs. That one copy is what is shown and what is posted.
//
// A link's shell posts it at once, with credentials omitted (the link in base
// is the credential), as it always has.
//
// 🔴 THE OWNER'S SHELL (owner) OF A VERSION WITH AN HTML BLOCK (confirm,
// below) POSTS NOTHING THE OWNER HAS NOT CONFIRMED HERE, in muster's own realm, where the page's script cannot reach (another
// origin, a sandboxed frame): a send opens the shell's "Send as you?" bar —
// the component and EVERY field, one per line, name and value as JSON with
// control, invisible and direction-changing characters escaped (show), so a
// newline cannot fake a second field nor U+202E reorder one; never cut (a
// summary over confirmMaxChars is refused, not shown in part); or the files'
// names and sizes — and only the owner's tap on its Send posts exactly that
// copy, with their session, same-origin (the route's own session and Origin
// checks; the same-origin referrer policy keeps a Referer for
// requireSameOrigin's fallback). Cancel, Escape (while the keyboard is in the
// shell: inside the frame the shell cannot see keys, and Cancel is the
// reliable path), or confirmWaitMs of nothing records nothing.
// Send is not focused when the bar opens (the bar itself is). A press of the
// bar within confirmGuardMs does nothing and starts the window again, so a
// burst of taps that opened the bar never reaches Send; Send then takes a
// press that begins on it after the window, or a fresh Enter after it (confirm,
// below). One send waits at a time:
// another while the bar is open is answered "Another send is waiting for
// your answer." and dropped.
//
// Requests go one at a time, in the order received; a several-file upload's
// files in turn, stopping at the first one refused.
//
// 🔴 THE HEADER IS THE BRAND, THE TRUST SIGNAL OF A SHARE LINK, AND A PAGE'S
// SCRIPT MUST NEVER BE ABLE TO KEEP IT HIDDEN FOR GOOD. It hides on a scroll
// down and returns on a scroll up, by these rules, and only these:
//   - it is visible on load (nothing hides it until a report arrives);
//   - a report at or near the top (y no more than the header's height) shows it;
//   - any report above the last one (a scroll up) shows it;
//   - only a report below the last one, past the header's height AND more
//     than the header's height below where it last came back, hides it;
//   - keyboard focus inside it (CSS :focus-within) and an open popover of
//     its own (the version chip's, the title's) or the open menu
//     (shell_menu.go) show it whatever the reports say;
//   - 🔴 and, needing nothing of the page: it comes back once no report
//     FURTHER DOWN has arrived for revealMs, and in any case hideCapMs after
//     it hid, whatever the reports say. So it is never hidden for longer
//     than hideCapMs at a time, and after that only a fresh scroll down past
//     its own height hides it again: a page creeping down by script a pixel
//     at a time, re-dispatching scroll events, or scrolling an inner
//     element cannot hold it.
//
// The one op that moves it is "scroll" {y: a finite number >= 0}, and only on
// the port: a page's script posting one to the shell is ignored, as is one
// from any other window, and a y that is not such a number.
// TestTheShellHidesItsHeaderOnlyByTheRules and e2e pages.spec.ts.
//
// keeps are the gallery keys the relay keeps picks under (KeepKeys of the
// shown version): a keep or recall of any other key is refused.
//
// confirm (owner only; Shell passes owner && !OwnerChrome.ScriptFree) keeps
// the bar. 🔴 THE OPERATOR'S DECISION: in the owner's view of a version with
// NO html block — so no script in the frame but muster's own, and every send
// is the owner's own press of a built-in component — a send is posted at
// once, by the same route, with the same session, checks, normalisation and
// size cap, and no bar. The server decides it when it renders the shell; the
// frame cannot. A version with an html block keeps the bar and every
// guarantee above, and its keyboard: while it is open and the keyboard is IN
// THE BAR, a plain Enter (no modifier) sends — only a trusted, non-repeating
// keydown after the quiet window; any other keydown in the bar (a letter, a
// modified Enter, a repeat) starts the window again, so a held Enter or the
// burst that opened the bar never sends, and an Enter elsewhere in the shell
// (the chip, the switcher's search) never confirms — and Escape cancels. An Enter on
// Cancel is Cancel's own.
func ShellScript(base string, owner, confirm bool, keeps ...string) string {
	return shellScript(base, owner, confirm, false, keeps...)
}

// shellScript is ShellScript, minting a stream for a video or audio asset
// when stream (ShellView.MediaStream).
func shellScript(base string, owner, confirm, stream bool, keeps ...string) string {
	creds, refpol, gate, ask := `"omit"`, `"no-referrer"`, "false", "false"
	if owner {
		creds, refpol, gate = `"same-origin"`, `"same-origin"`, "true"
		if confirm {
			ask = "true"
		}
	}
	if keeps == nil {
		keeps = []string{}
	}
	keepJSON, _ := json.Marshal(keeps)
	return `(function(){"use strict";
var f=document.getElementById("page"),hdr=document.querySelector("header"),base=` + jsString(base) + `,OWNER=` + gate + `,CONFIRM=` + ask + `,port=null,KEEPS=` + string(keepJSON) + `;
var STREAM=` + strconv.FormatBool(stream) + `,MEDIA=` + jsString(MediaStreamPath) + `;
var H=hdr?(hdr.offsetHeight||` + shellHeaderPx + `):` + shellHeaderPx + `,lastY=0,floorY=0,quiet=0,cap=0,queue=Promise.resolve(),MAXBODY=` + strconv.Itoa(MaxReviewSubmitBytes+4<<10) + `;
` + pageOpenJS() + `
function hidden(){return !!hdr&&hdr.hasAttribute("data-hidden");}
function setHidden(h){
 if(!hdr||h===hidden())return;
 clearTimeout(cap);clearTimeout(quiet);
 if(h){hdr.setAttribute("data-hidden","");cap=setTimeout(reveal,` + hideCapMs + `);}
 else{hdr.removeAttribute("data-hidden");floorY=lastY;}
}
function reveal(){setHidden(false);}
window.__musterHeader=function(show){setHidden(!show);};
// The page's last reported scroll (liveJS keeps it across a reload).
window.__musterY=function(){return lastY;};
function popOpen(){return !!document.querySelector('header [aria-expanded="true"]');}
function onY(y){
 if(typeof y!=="number"||!isFinite(y)||y<0)return;
 var prev=lastY,down=y>prev;lastY=y;
 if(y<=H||y<prev||popOpen()){setHidden(false);return;}
 if(!down)return;
 if(!hidden()&&y>floorY+H)setHidden(true);
 if(hidden()){clearTimeout(quiet);quiet=setTimeout(reveal,` + revealMs + `);}
}
function only(o,keys){var ks=Object.keys(o);for(var i=0;i<ks.length;i++)if(keys.indexOf(ks[i])<0)return false;return true;}
// show is a value as the owner reads it: its JSON, with every control,
// invisible and direction-changing character written as an escape.
function show(v){
 return JSON.stringify(v).replace(/[\u007f-\u009f\u00ad\u034f\u061c\u115f-\u1160\u17b4-\u17b5\u180b-\u180f\u200b-\u200f\u2028-\u202e\u2060-\u206f\u3164\ufe00-\ufe0f\ufeff\ufff9-\ufffb]/g,
  function(c){return "\\u"+("000"+c.charCodeAt(0).toString(16)).slice(-4);});
}
// summarise is EVERY field of data, one per line, each as show() writes it.
function summarise(v){
 if(v&&typeof v==="object"&&!Array.isArray(v)){
  var src=v,ks=Object.keys(v);
  if(ks.length===1&&ks[0]==="fields"&&v.fields&&typeof v.fields==="object"&&!Array.isArray(v.fields)){src=v.fields;ks=Object.keys(src);}
  if(!ks.length)return "(nothing)";
  return ks.map(function(k){return show(k)+": "+show(src[k]);}).join("\n");
 }
 return show(v);
}
function bytes(s){return new TextEncoder().encode(s).length;}
function size(n){return n<1024?n+" B":n<1048576?Math.round(n/1024)+" KB":(n/1048576).toFixed(1)+" MB";}
` + shellFetchJS + `
function opts(body,headers){var o={method:"POST",credentials:` + creds + `,cache:"no-store",referrerPolicy:` + refpol + `,body:body};if(headers)o.headers=headers;return o;}
// The owner's confirm (owner only: its elements are in the owner's shell).
var box=document.querySelector("[data-send-confirm]"),asking=null,openAt=0,armed=false,giveUp=0;
// guard (re)starts the window in which a press of the bar does nothing: on
// opening, and on EVERY press inside it, so a burst of taps never reaches
// past it; Send then needs a press that STARTS on it after a quiet window.
function guard(){openAt=Date.now();armed=false;}
function settled(){return Date.now()-openAt>=` + confirmGuardMs + `;}
// The menu that covered the bar closing starts it too (shell_menu.go).
window.__musterGuard=guard;
function ask(what,summary,cb){
 if(asking)return false;
 asking=cb;
 box.querySelector("[data-send-what]").textContent=what;
 box.querySelector("[data-send-summary]").textContent=summary;
 box.hidden=false;guard();
 // The bar takes the keyboard — unless the owner is typing in a text field
 // of the shell's own (the page switcher's search): then the keyboard stays
 // there, and its keys never reach the bar (audit round 2, 🟡-B). Send and Tab
 // still reach it.
 var ae=document.querySelector(":focus");
 if(!(ae&&(ae.isContentEditable||ae.tagName==="TEXTAREA"||(ae.tagName==="INPUT"&&!/^(checkbox|radio|button|submit|reset|file|image|range|color)$/.test(ae.type)))))box.focus();
 giveUp=setTimeout(function(){decide(false);},` + confirmWaitMs + `);
 return true;
}
function decide(yes){
 var cb=asking;if(!cb)return;
 asking=null;armed=false;clearTimeout(giveUp);box.hidden=true;if(f)f.focus();cb(yes);
}
if(box){
 var go=box.querySelector("[data-send-go]");
 box.addEventListener("pointerdown",function(e){if(e.isTrusted&&asking&&!settled())guard();},true);
 go.addEventListener("pointerdown",function(e){if(e.isTrusted&&asking&&settled())armed=true;});
 go.addEventListener("keydown",function(e){
  if(!e.isTrusted||!asking||(e.key!=="Enter"&&e.key!==" "))return;
  if(settled())armed=true;else{guard();e.preventDefault();}
 });
 go.addEventListener("click",function(e){
  if(!e.isTrusted||!asking)return;
  if(armed&&settled())decide(true);else guard();
 });
 box.querySelector("[data-send-cancel]").addEventListener("click",function(e){if(e.isTrusted)decide(false);});
}
document.addEventListener("keydown",function(e){if(e.key==="Escape"&&asking){e.preventDefault();decide(false);}},true);
// The bar's keyboard (audit round 1, 🔴-1). ONLY A KEY WHOSE TARGET IS IN
// THE BAR counts (the bar takes focus on opening): an Enter in the switcher's
// search, on the version chip or anywhere else in the shell never confirms.
// In the bar, a plain Enter (no Shift, Ctrl, Meta or Alt), trusted, not a
// repeat, after the quiet window confirms; EVERY other keydown that reaches
// the bar starts the window again — so typing that lands in it, a modified
// Enter or a held one never confirms — except a plain Enter or Space on
// Cancel (Cancel's own click) and a plain Space on Send after the window (Send's
// own press, armed by its listener below).
document.addEventListener("keydown",function(e){
 if(!asking||!e.isTrusted||e.key==="Escape")return;
 var t=e.target;if(!t||!box.contains(t))return;
 var plain=!(e.shiftKey||e.ctrlKey||e.metaKey||e.altKey);
 if(plain&&!e.repeat&&(e.key==="Enter"||e.key===" ")&&t.closest&&t.closest("[data-send-cancel]"))return;
 if(plain&&!e.repeat&&e.key===" "&&t===go&&settled())return;
 if(plain&&!e.repeat&&e.key==="Enter"&&settled()){e.preventDefault();decide(true);return;}
 if(e.key==="Enter"||e.key===" ")e.preventDefault();
 guard();
},true);
// THE VIEWER'S HISTORY ENTRY (gallery.go): a gallery's full-size viewer is
// in the frame, Back is this window's. When the frame says it opened, the
// shell pushes ONE entry, its state marked musterViewer and carrying a token
// of this load's (vTok); a Back that leaves it tells the frame ("back") and
// the viewer closes; a close in the frame (×, Esc, a tap outside) pops it
// here.
// 🔴 EVERY DECISION IS BY history.state, NEVER BY A TIMER. A back() is
// queued, and its traversal's target is counted when it RUNS: a push made
// before a slow pop lands is popped instead, and the late popstate then reads
// as a Back that closes the reopened viewer, leaving the closed viewer's
// entry current (two Backs to leave). So an open while a pop is on its way
// waits for that pop's popstate, and a popstate closes the viewer only when
// the current entry is no longer the one this load pushed.
// A marked entry that is current while nothing is open — left by a reload
// while open, or reached by Forward — is taken over by the next open
// (replaceState, not a push), so it never costs an extra Back once used.
var vOpen=false,vClosing=false,vWant=false,vId=String(Math.random()).slice(2),vN=0,vTok="";
function vState(){try{return history.state;}catch(e){return null;}}
function vMarked(){var s=vState();return !!s&&s.musterViewer===1;}
function vMine(){var s=vState();return !!s&&s.musterViewer===1&&s.t===vTok&&vTok!=="";}
function viewer(open){
 if(open){
  if(vOpen)return;if(vClosing){vWant=true;return;}
  vTok=vId+":"+(++vN);var st={musterViewer:1,t:vTok};
  try{if(vMarked())history.replaceState(st,"");else history.pushState(st,"");vOpen=true;}catch(e){vTok="";}
  return;
 }
 vWant=false;if(!vOpen)return;vOpen=false;
 if(!vMine()){vTok="";return;}
 vClosing=true;history.back();
}
window.addEventListener("popstate",function(){
 if(vClosing){vClosing=false;vTok="";if(vWant){vWant=false;viewer(true);}return;}
 if(vOpen&&!vMine()){vOpen=false;vTok="";if(port)port.postMessage({muster:1,op:"back"});}
});
function relay(d){
 if(typeof d.id!=="string"||d.id.length>32)return;
 function reply(ok,x){port.postMessage(ok?{muster:1,id:d.id,ok:true,result:x}:{muster:1,id:d.id,ok:false,error:String(x)});}
 // A gallery's unsaved picks (gallery.go), kept in THIS window's
 // sessionStorage (the frame has none): under this page's own path and the
 // version and gallery (or review) the key names, at most ` + strconv.Itoa(MaxReviewSubmitBytes) + `
 // characters of JSON, and ` + maxKeepTotal + ` under the path. Nothing is sent.
 // 🔴 ONLY A KEY THE SERVER NAMED (KEEPS: the shown version's pick
 // galleries), so a page's script forging gallery sections cannot fill this
 // origin's sessionStorage; and a NEW key first drops this path's keys of
 // other versions, then is refused past ` + maxKeeps + ` under the path.
 if(d.op==="keep"||d.op==="recall"){
  if(!only(d,d.op==="keep"?["muster","id","op","key","value"]:["muster","id","op","key"])||typeof d.key!=="string"||KEEPS.indexOf(d.key)<0)
   return reply(false,"muster does not take that");
  var pre="muster-picks:"+location.pathname+"|",sk=pre+d.key;
  try{
   if(d.op==="recall"){var kept=sessionStorage.getItem(sk);return reply(true,kept?JSON.parse(kept):null);}
   var kv=JSON.stringify(d.value===undefined?null:d.value);
   if(kv.length>` + strconv.Itoa(MaxReviewSubmitBytes) + `)return reply(false,"too much to keep");
   var isNew=sessionStorage.getItem(sk)===null,held=0,total=kv.length;
   for(var ki=sessionStorage.length-1;ki>=0;ki--){var kk=sessionStorage.key(ki);if(kk&&kk.indexOf(pre)===0){
    if(isNew&&KEEPS.indexOf(kk.slice(pre.length))<0){sessionStorage.removeItem(kk);continue;}
    held++;if(kk!==sk)total+=(sessionStorage.getItem(kk)||"").length;}}
   if(isNew&&held>=` + maxKeeps + `)return reply(false,"too much to keep");
   if(total>` + maxKeepTotal + `)return reply(false,"too much to keep");
   sessionStorage.setItem(sk,kv);return reply(true,null);
  }catch(e){return reply(false,"it could not be kept");}
 }
 if(!base)return reply(false,"nothing can be sent from here");
 // An asset the version refers to (asset.go): a READ, fetched here — the
 // frame has no network — by the route under base (the link's token, or the
 // owner's session), and handed back as a Blob. No confirm: nothing is sent.
 // A video or audio asset asked for as a stream ({stream:true}) is answered
 // with a stream's URL instead (page_asset_stream.go) — only when the frame
 // may play one (STREAM), only a URL under the stream route (MEDIA), and
 // whole, as a Blob, when either is not so or the mint fails.
 if(d.op==="asset"){
  if(!only(d,["muster","id","op","asset","stream"])||typeof d.asset!=="string"||!/^[A-Za-z0-9_-]{22}$/.test(d.asset)||(d.stream!==undefined&&typeof d.stream!=="boolean"))return reply(false,"muster does not take that");
  var whole=function(){return fetch(base+"/assets/"+d.asset,{credentials:` + creds + `,referrerPolicy:` + refpol + `}).then(function(r){
   if(!r.ok)throw new Error("muster answered "+r.status);return r.blob();
  }).then(function(b){reply(true,b);},function(){reply(false,"the asset could not be loaded");});};
  if(d.stream!==true||!STREAM)return whole();
  return fetch(base+"/assets/"+d.asset+"/stream",{credentials:` + creds + `,referrerPolicy:` + refpol + `}).then(function(r){
   if(!r.ok)throw new Error("muster answered "+r.status);return r.json();
  }).then(function(j){
   if(!j||typeof j.url!=="string"||j.url.indexOf(MEDIA)!==0||j.url.length>400)throw new Error("not a stream");reply(true,{stream:j.url});
  }).catch(whole);
 }
 var comp=typeof d.component==="string"?d.component.slice(0,64):"",what,summary,run,i;
 if(d.op==="submit"){
  if(!only(d,["muster","id","op","component","data"]))return reply(false,"muster does not take that");
  // The data as JSON would carry it (undefined dropped, a Date as its ISO
  // string, NaN as null), for a link's viewer as before and for the owner:
  // what the owner is shown below IS this, and so is what is posted.
  var data,body;
  try{var js=JSON.stringify(d.data===undefined?null:d.data);data=js===undefined?null:JSON.parse(js);body=JSON.stringify({component:comp,data:data});}
  catch(e){return reply(false,"the data is not JSON");}
  if(bytes(body)>MAXBODY)return reply(false,"the data is too large");
  what="To “"+comp+"”";summary=summarise(data);
  run=function(done){fetchJSON(base+"/submit",opts(body,{"Content-Type":"application/json"}),done);};
 }else if(d.op==="upload"){
  if(!only(d,["muster","id","op","component","files"])||!Array.isArray(d.files)||d.files.length<1||d.files.length>20)return reply(false,"muster does not take that");
  var files=[];
  for(i=0;i<d.files.length;i++){
   var x=d.files[i];
   if(!x||typeof x!=="object"||!only(x,["file","name"])||!(x.file instanceof Blob)||typeof x.name!=="string")return reply(false,"not a file");
   files.push({file:x.file,name:x.name.slice(0,200)||"file"});
  }
  what=(files.length===1?"A file":files.length+" files")+" to “"+comp+"”";
  summary=files.map(function(x){return show(x.name)+" ("+size(x.file.size)+")";}).join("\n");
  run=function(done){
   var k=0,last=null;
   (function next(){
    if(k>=files.length)return done(true,last);
    var fd=new FormData();fd.append("component",comp);fd.append("file",files[k].file,files[k].name);k++;
    fetchJSON(base+"/upload",opts(fd),function(ok,x){if(!ok)return done(false,x);last=x;next();});
   })();
  };
 }else return reply(false,"unknown request");
 if(!OWNER)return run(reply);
 // A version with no html block (the server's word, CONFIRM): no script
 // but muster's own runs in the frame, so this is the owner's own press.
 if(!CONFIRM)return run(reply);
 if(!box)return reply(false,"nothing can be sent from here");
 // Everything, or nothing: a summary too long to show whole is refused,
 // never shown in part.
 if(summary.length>` + confirmMaxChars + `)return reply(false,"This is too much to show you before sending; nothing was sent.");
 if(!ask(what,summary,function(yes){if(!yes)return reply(false,"Not sent");run(reply);}))
  return reply(false,"Another send is waiting for your answer.");
}
window.addEventListener("message",function(ev){
 if(!f||port||ev.source!==f.contentWindow)return;
 var d=ev.data;if(!d||d.muster!==1||d.op!=="hello")return;
 var ch=new MessageChannel();port=ch.port1;
 // "dictate" is the field microphone's (field_dictate.go): taken only where
 // the shell drew it (window.__musterFieldMic), ignored everywhere else.
 var fm=window.__musterFieldMic;
 port.onmessage=function(e){var m=e.data;if(!m||typeof m!=="object"||m.muster!==1)return;if(m.op==="scroll")onY(m.y);else if(m.op==="viewer")viewer(m.open===true);else if(m.op==="open")pageOpen(m.href);else if(m.op==="dictate"){if(fm)fm.on(m);}else if(m.op==="dirty"){window.__musterDirty=true;}else relay(m);};
 f.contentWindow.postMessage({muster:1,op:"port"},"*",[ch.port2]);
 // The live stream's half (liveJS): it hands the page its data, and the
 // scroll a reload for a new version kept, on this port.
 if(window.__musterLive)window.__musterLive(port);
 if(fm)fm.attach(port);
 // The page switcher's shortcut from the frame (sdkScript): wanted, and
 // taken, only where the owner's script drew a switcher.
 if(window.__musterSwitcher){
  port.postMessage({muster:1,op:"keys",switcher:true});
  port.addEventListener("message",function(e){var m=e.data;if(m&&typeof m==="object"&&m.muster===1&&m.op==="switcher"&&window.__musterSwitcher)window.__musterSwitcher();});
 }
});
})();`
}

// pageOpenJS is the shell's half of a link's click in the page (the SDK's
// linkOpen sends {op:"open", href} on the frame's private port): pageOpen
// opens href in a new tab, noopener and noreferrer, when it is
//   - an absolute http: or https: URL (as the URL parser reads it), or
//   - a path naming one of muster's routes — siteroutes.IsPath, spelled here
//     over the same set (ROUTES, siteroutes.Segments, which the server derives
//     from its own route registration): exactly one "/", then neither "/" nor
//     "\", no control character or space, and a first segment in ROUTES —
//     resolved against THIS origin, and opened only if it stays on it;
//
// and drops anything else (javascript:, data:, //host, /\host, a path muster
// serves no route for). The browser opens a tab only from the viewer's click
// (its popup blocking), so a message page script forges opens nothing.
// TestTheShellOpensOnlyHTTPAndMustersRoutes pins its text; pageHref is on
// window.__musterPageHref (it only reads its argument) so the browser suite
// (e2e pages.spec.ts) runs its table in a real browser.
func pageOpenJS() string {
	routes, _ := json.Marshal(siteroutes.Segments())
	if string(routes) == "null" {
		routes = []byte("[]")
	}
	return `var ROUTES=` + string(routes) + `;
function pageHref(h){
 if(typeof h!=="string"||h.length>4096||/[\u0000-\u0020\u007f]/.test(h))return null;
 if(/^https?:\/\//i.test(h)){var u;try{u=new URL(h);}catch(e){return null;}return u.protocol==="http:"||u.protocol==="https:"?u.href:null;}
 if(h.charAt(0)!=="/"||h.length<2||h.charAt(1)==="/"||h.charAt(1)==="\\")return null;
 if(ROUTES.indexOf(h.slice(1).split(/[\/?#]/)[0])<0)return null;
 var v;try{v=new URL(h,location.origin);}catch(e){return null;}
 return v.origin===location.origin?v.href:null;
}
function pageOpen(h){var u=pageHref(h);if(u)window.open(u,"_blank","noopener,noreferrer");}
window.__musterPageHref=pageHref;`
}

// ownerScript is the owner's header's two popovers — the version chip's and
// the title's — each a real button (aria-expanded) opening a dialog; on open
// the header shows, any other popover closes (one is open at a time), and
// focus goes into it (the version shown; Copy ID); Escape, a tap outside
// (its scrim) or its button again closes it, and focus returns to the
// button. Copy ID puts the page's id on the clipboard (cgCopyText, from
// ShareScript) and says so in a toast.
//
// THE PAGE SWITCHER (OwnerChrome.Switcher), the third popover, opens the same
// way — the "Pages" crumb, or its shortcut (SwitcherShortcut: here, or handed on from
// the frame through the shell's port, window.__musterSwitcher) — and on open
// fetches its cards (the route's one answer: the whole Pages list), scrolls
// the current page to the middle of the list and puts
// focus in its search box: a combobox whose ↑/↓ move the highlighted card
// (aria-activedescendant), Enter opens it, and Escape closes the switcher
// and returns focus to the crumb. A search is the route's own (?q=, the Pages
// list's), asked for after the list form's debounce; only the newest answer
// is drawn; Enter before the first answer is drawn does nothing. "All pages"
// is a plain link after the search box, none of the combobox's.
const ownerScript = `(function(){"use strict";
var pairs=[];
function set(p,open,back){
 if(open)pairs.forEach(function(q){if(q!==p&&!q.pop.hidden)set(q,false,false);});
 p.btn.setAttribute("aria-expanded",open?"true":"false");p.pop.hidden=!open;p.scrim.hidden=!open;
 if(open){window.__musterHeader&&window.__musterHeader(true);if(p.onOpen){p.onOpen();return;}var c=p.pop.querySelector("a[aria-current]")||p.pop.querySelector("a,button");if(c)c.focus();}
 else if(back)p.btn.focus();
}
function wire(btn,pop,scrim,onOpen){
 if(!btn||!pop||!scrim)return null;
 var p={btn:btn,pop:pop,scrim:scrim,onOpen:onOpen};pairs.push(p);
 btn.addEventListener("click",function(){set(p,pop.hidden,true);});
 scrim.addEventListener("click",function(){set(p,false,false);});
 return p;
}
// Every popover shut, for the menu that opens over them (shell_menu.go).
window.__musterPopsClose=function(){pairs.forEach(function(p){if(!p.pop.hidden)set(p,false,false);});};
wire(document.querySelector("[data-version-chip]"),document.getElementById("page-versions"),document.querySelector("[data-versions-scrim]"));
wire(document.querySelector("button[data-page-title]"),document.getElementById("page-about"),document.querySelector("[data-about-scrim]"));
document.addEventListener("keydown",function(e){if(e.key!=="Escape")return;pairs.forEach(function(p){if(!p.pop.hidden){e.preventDefault();set(p,false,true);}});});
var sw=document.getElementById("page-switcher");
if(sw)(function(){
 var q=sw.querySelector("[data-page-switcher-search]"),box=sw.querySelector("[data-page-switcher-list]"),SRC=sw.getAttribute("data-src")||"",
  WAIT=parseInt(sw.getAttribute("data-debounce"),10)||300,seq=0,timer=0,busy=false,go=false,act=null,asked="",
  MAC=/Mac|iPhone|iPad|iPod/.test(navigator.platform||"");
 var p=wire(document.querySelector("[data-page-switcher-open]"),sw,document.querySelector("[data-page-switcher-scrim]"),function(){
  q.value="";clearTimeout(timer);timer=0;go=false;pick(null);load("");q.focus();
 });
 if(!p||!q||!box)return;
 function get(u){return fetch(u,{credentials:"same-origin",cache:"no-store",headers:{"Accept":"text/html"}}).then(function(r){if(!r.ok)throw new Error(String(r.status));return r.text();});}
 function opts(){return box.querySelectorAll('[role="option"]');}
 function into(o,center){
  var top=o.offsetTop,h=o.offsetHeight,v=box.clientHeight;
  if(center)box.scrollTop=Math.max(0,top-(v-h)/2);
  else if(top<box.scrollTop)box.scrollTop=top;else if(top+h>box.scrollTop+v)box.scrollTop=top+h-v;
 }
 function pick(o,scroll){
  if(act)act.setAttribute("aria-selected","false");act=o||null;
  if(!act){q.removeAttribute("aria-activedescendant");return;}
  act.setAttribute("aria-selected","true");q.setAttribute("aria-activedescendant",act.id);if(scroll)into(act,false);
 }
 function load(text){
  var n=++seq;busy=true;asked=text;box.setAttribute("aria-busy","true");
  get(SRC+(SRC.indexOf("?")<0?"?":"&")+"q="+encodeURIComponent(text)).then(function(h){
   if(n!==seq)return;busy=false;box.removeAttribute("aria-busy");box.innerHTML=h;
   var cur=text===""?box.querySelector('[role="option"][aria-current]'):null;
   pick(cur||opts()[0]||null,false);
   if(cur)into(cur,true);else box.scrollTop=0;
   if(window.__musterRelWhen)window.__musterRelWhen();
   if(go){go=false;if(act)act.click();}
  },function(){
   if(n!==seq)return;busy=false;go=false;box.removeAttribute("aria-busy");pick(null);
   box.innerHTML='<p class="psw-empty" role="status" data-page-switcher-error>The pages could not be loaded. Close this and try again.</p>';
  });
 }
 q.addEventListener("input",function(){clearTimeout(timer);timer=setTimeout(function(){timer=0;load(q.value.trim());},WAIT);});
 q.addEventListener("keydown",function(e){
  if(e.isComposing)return;
  if(e.key==="ArrowDown"||e.key==="ArrowUp"){
   e.preventDefault();var l=opts();if(!l.length)return;
   var i=Array.prototype.indexOf.call(l,act);
   i=e.key==="ArrowDown"?Math.min(l.length-1,i+1):Math.max(0,i-1);
   pick(l[i],true);
  }else if(e.key==="Enter"){
   e.preventDefault();
   // A search still on its way: open its first card once it comes. The
   // first load (no search) is not one: Enter does nothing until it is drawn.
   if(timer||busy){
    var text=timer?q.value.trim():asked;if(text==="")return;
    go=true;if(timer){clearTimeout(timer);timer=0;load(text);}return;
   }
   if(act)act.click();
  }
 });
 box.addEventListener("mousemove",function(e){var o=e.target.closest&&e.target.closest('[role="option"]');if(o&&o!==act)pick(o,false);});
 // A card, or All pages, that opens a new tab (the panel's frame) leaves the
 // switcher shut.
 sw.addEventListener("click",function(e){var o=e.target.closest&&e.target.closest('[role="option"],[data-page-switcher-all]');if(o&&o.target==="_blank")set(p,false,false);});
 function openSw(){if(document.querySelector("[data-send-confirm]:not([hidden])"))return;if(sw.hidden)set(p,true,false);else q.focus();}
 window.__musterSwitcher=openSw;
 document.addEventListener("keydown",function(e){
  if((e.key!=="k"&&e.key!=="K")||!(e.ctrlKey||e.metaKey)||e.altKey||e.shiftKey||e.repeat||!e.isTrusted||e.defaultPrevented)return;
  // On a Mac, Ctrl+K in a text field is "delete to the end of the line": there
  // only ⌘K opens the switcher.
  var t=e.target;
  if(MAC&&!e.metaKey&&t&&(t.isContentEditable||t.tagName==="TEXTAREA"||(t.tagName==="INPUT"&&!/^(checkbox|radio|button|submit|reset|file|image|range|color)$/.test(t.type))))return;
  e.preventDefault();openSw();
 });
})();
function toast(msg){
 var host=document.getElementById("action-toasts");if(!host)return;
 var t=document.createElement("div");t.setAttribute("role","status");t.setAttribute("data-page-toast","");t.textContent=msg;host.appendChild(t);
 setTimeout(function(){t.remove();},5000);
}
window.__musterToast=toast;
var copy=document.querySelector("[data-copy-page-id]");
if(copy)copy.addEventListener("click",function(){
 var id=copy.getAttribute("data-copy-page-id");
 if(!window.cgCopyText)return toast("Page ID: "+id);
 window.cgCopyText(id).then(function(){toast("ID copied");},function(){toast("Page ID: "+id);});
});
})();`

// LiveChrome is the shell's live stream (liveJS).
type LiveChrome struct {
	// Src is the stream's route, with ?since= the version the shell shows
	// (/s/{token}/live, or /pages/{id}/live for the owner's view).
	Src string
	// Pinned: the owner is looking at an older version on purpose (?v=N),
	// so a new version does not move them; the data still arrives.
	Pinned bool
}

// LiveSrc is a live stream's address: path with the version the shell shows.
func LiveSrc(path string, since int) string { return path + "?since=" + strconv.Itoa(since) }

// liveCSS is the "Updated" notice: small, at the top, out of the way.
const liveCSS = `.live-note{position:fixed;z-index:5;top:` + shellHeaderPx + `px;right:8px;margin-top:6px;padding:6px 10px;border-radius:8px;background:var(--s1);color:var(--fg);` +
	`border:1px solid var(--line);font-size:13px;box-shadow:0 2px 10px rgb(0 0 0/.15)}.live-note[hidden]{display:none}` +
	`.live-note button{margin-left:6px;min-height:32px;padding:0 10px;border-radius:8px;border:1px solid var(--accent);background:var(--accent);color:var(--on-accent);font:inherit;font-weight:600;cursor:pointer}`

// liveJS is the shell's live stream (internal/api page_live.go): one
// EventSource on muster's own origin — the page's frame still has no network
// to muster. "version": a new current version: the shell keeps the reader's
// scroll (sessionStorage, muster's origin) and reloads, which re-renders
// everything the server decides per version (the confirm, the kept keys,
// the policy) — unless the reader typed into the page (the SDK's "dirty"),
// when it shows "This page was updated." with Reload instead, and never for
// an owner pinned to a version on purpose. At most one such reload per
// liveReloadGapMs: a version arriving sooner waits for the rest of the gap,
// and every version meanwhile is that one reload. "data": handed to the
// page's script over the SDK's port (muster.data), held until the port
// exists. After a reload it tells the page where to scroll and shows
// "Updated".
//
// The stream is open only while the tab is visible (closed when hidden,
// reopened when shown: a hidden tab holds no connection, and the reopened
// stream's since still catches a version it missed), and a stream the
// browser gave up on is reopened after a backoff (5 s doubling to 5 min,
// jittered); a "busy" answer carries its own retry.
func liveJS(l LiveChrome) string {
	pinned := "false"
	if l.Pinned {
		pinned = "true"
	}
	return `(function(){"use strict";
var SRC=` + jsString(l.Src) + `,PINNED=` + pinned + `,KEY="muster-live-y:"+location.pathname+location.search,AT=KEY+":at",GAP=` + liveReloadGapMs + `,port=null,pend=[],note=document.querySelector("[data-live-note]"),noteT=0,es=null,tries=0,retryT=0,reloadT=0;
function say(t,btn){
 if(!note)return;note.textContent=t;clearTimeout(noteT);
 if(btn){var b=document.createElement("button");b.type="button";b.textContent="Reload";b.setAttribute("data-live-reload","");b.addEventListener("click",reload);note.appendChild(b);}
 else noteT=setTimeout(function(){note.hidden=true;},4000);
 note.hidden=false;
}
function reload(){try{sessionStorage.setItem(KEY,String(window.__musterY?window.__musterY():0));sessionStorage.setItem(AT,String(Date.now()));}catch(e){}location.reload();}
function reloadSoon(){
 if(reloadT)return;var last=0;try{last=Number(sessionStorage.getItem(AT))||0;}catch(e){}
 var wait=last+GAP-Date.now();if(wait<=0)return reload();
 reloadT=setTimeout(function(){reloadT=0;reload();},wait);
}
function toFrame(m){if(port)port.postMessage(m);else pend.push(m);}
var kept=null;try{kept=sessionStorage.getItem(KEY);sessionStorage.removeItem(KEY);}catch(e){}
if(kept!==null)say("Updated");
window.__musterLive=function(p){
 port=p;var y=Number(kept);
 if(kept!==null&&isFinite(y)&&y>0)p.postMessage({muster:1,op:"scrollTo",y:y});
 for(var i=0;i<pend.length;i++)p.postMessage(pend[i]);pend=[];
};
if(typeof EventSource!=="function")return;
function open(){
 if(es||document.visibilityState==="hidden")return;
 clearTimeout(retryT);retryT=0;es=new EventSource(SRC);
 es.addEventListener("open",function(){tries=0;});
 es.addEventListener("version",function(){
  if(PINNED)return;
  if(window.__musterDirty){say("This page was updated.",true);return;}
  reloadSoon();
 });
 es.addEventListener("data",function(e){
  var d=null;try{d=JSON.parse(e.data);}catch(x){return;}
  if(!d||typeof d!=="object"||typeof d.key!=="string")return;
  toFrame({muster:1,op:"data",key:d.key,value:d.value===undefined?null:d.value});
 });
 es.addEventListener("error",function(){
  if(!es||es.readyState!==2)return;
  es=null;var d=Math.min(300000,5000*Math.pow(2,tries++));
  retryT=setTimeout(open,d/2+Math.random()*d/2);
 });
}
function shut(){clearTimeout(retryT);retryT=0;if(es){es.close();es=null;}}
document.addEventListener("visibilitychange",function(){if(document.visibilityState==="hidden")shut();else open();});
open();
})();`
}

// liveReloadGapMs is the least time between two reloads the live stream
// forces (liveJS).
const liveReloadGapMs = "30000"
