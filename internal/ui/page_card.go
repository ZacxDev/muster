package ui

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"net/url"
	"strconv"
	"strings"

	"github.com/ZacxDev/muster/internal/textplain"

	g "maragu.dev/gomponents"
	. "maragu.dev/gomponents/html"
)

// THE PAGE CARD — a shareable page an agent published, drawn in the chat
// (docs/pages.md#in-the-chat).
//
// When an agent calls page_create, page_update or page_share_request, the
// chat draws a card under its tool row: the page's title, what happened (a new
// page, a new version, shared, waiting for you), an Open button and a Share
// button, and a ⋯ menu with the page's own screen, and Revoke link and New link
// while the page has a live link.
//
// 🔴 ONE RENDERER FOR EVERY PATH. A dispatched agent's stored transcript
// (chatLogInner, from AgentDetailView.PageCards), its live stream
// (agentChatScript fetches PageCardPath for the result it just streamed) and a
// mirrored session's view (MirrorTranscript draws a placeholder pageShareJS
// fills from PageCardPath) all draw PageCard.
//
// 🔴 A TRANSCRIPT IS A REFERENCE, NEVER THE CARD'S CONTENT. A tool result is
// the agent's (or, in a mirrored session, any MCP server's) words, so only
// muster's own page tools are read (bare, or mcp__muster__…), and only for
// WHICH page: the card's title, its share state and that the page exists and
// is the VIEWER's are read from the page itself, under the viewer's row-level
// security (internal/api pageCardView). A page id that is not theirs draws no
// card at all. TestAForgedTitleInToolOutputIsNotRendered.
//
// 🔴 THE CARD NEVER CARRIES A LINK'S ADDRESS. It is drawn from the tool's
// result, which outlives the link (a revoke, a New link): an address in it
// would be copied after it stopped working. Share asks the server each time
// (POST PageSharePath), which answers with the page's CURRENT reusable link,
// making one when it has none.
//
// Open goes to the owner's VIEW of the page (/pages/{id}/view), not its
// settings screen: "bring it up" is the page itself, as a viewer sees it, one
// tap away, and what the owner sends from it is recorded as theirs; the
// settings screen (links, versions, responses) is in the ⋯ menu.

// The page tools a card is drawn for.
const (
	PageCreateTool       = "page_create"
	PageUpdateTool       = "page_update"
	PageShareRequestTool = "page_share_request"
)

// The card's kinds (data-page-card-kind).
const (
	PageCardPublished = "published"
	PageCardUpdated   = "updated"
	PageCardShared    = "shared"
	PageCardAsked     = "asked"
)

// The owner's page paths (internal/api pages.go serves them).
func pageBase(id int64) string { return "/pages/" + strconv.FormatInt(id, 10) }

// PageViewPath is the owner's own view of page id (what Open opens). Its
// former address, /pages/{id}/preview, redirects here.
func PageViewPath(id int64) string { return pageBase(id) + "/view" }

// PageDetailPath is page id's own screen.
func PageDetailPath(id int64) string { return pageBase(id) }

// PageSharePath answers the page's reusable link (POST).
func PageSharePath(id int64) string { return pageBase(id) + "/share" }

// PageShareRotatePath revokes the page's link and makes a new one (POST).
func PageShareRotatePath(id int64) string { return pageBase(id) + "/share/rotate" }

// PageShareRevokePath revokes the page's link (POST).
func PageShareRevokePath(id int64) string { return pageBase(id) + "/share/revoke" }

// PageCardPath serves one card (GET ?tool=<name>): the streamed chat's.
func PageCardPath(id int64) string { return pageBase(id) + "/card" }

// PagesPath is the owner's Pages screen.
const PagesPath = "/pages"

// OfficersPath is the Officers page (internal/api officers_pages.go).
const OfficersPath = "/officers"

// PageCardView is one page card.
type PageCardView struct {
	ID      int64
	Title   string
	Version int
	// Kind is PageCardPublished, …Updated, …Shared or …Asked.
	Kind string
	// SharedBy names who made the page's reusable link (PageCardShared).
	SharedBy string
	// Live: the page has a live link now (its note then never says it is
	// private).
	Live bool
	// Reusable: the server keeps one reusable link per page (a link key), so
	// the Share button may fetch it before the click (pageShareJS); without
	// one every fetch would mint a new link, so it waits for the tap.
	Reusable bool
	// NoRevoke: the reader may not revoke the page's link (a team's page,
	// read by a member who may not: pages.MayRevoke), so the card's ⋯ menu
	// has no Revoke link and no New link. Share stays: any member shares.
	NoRevoke bool
	// ChatShows is what someone sees of the page when its link is posted in a
	// chat, in plain words ("" draws no line): it goes out as soon as the page
	// is shared, so it is said beside Share.
	ChatShows string
}

// pageToolBase is a tool name's page tool — MUSTER's own only: bare (a
// dispatched agent's) or as an MCP client names muster's server
// (mcp__muster__page_create, musterToolIs). Another MCP server's tool of the
// same name is "", and draws nothing.
func pageToolBase(name string) string {
	for _, b := range []string{PageCreateTool, PageUpdateTool, PageShareRequestTool} {
		if musterToolIs(name, b) {
			return b
		}
	}
	return ""
}

// PageCardKind is the card kind of a page tool's result: tool is the tool's
// base name, status the share request's ("live" or "pending").
func PageCardKind(tool, status string) string {
	switch tool {
	case PageUpdateTool:
		return PageCardUpdated
	case PageShareRequestTool:
		if status == "live" {
			return PageCardShared
		}
		return PageCardAsked
	}
	return PageCardPublished
}

// PageToolRef is what a page tool's result says about WHICH page a card is
// for — never what the card shows (see the file header).
type PageToolRef struct {
	PageID  int64
	Tool    string // the base name: PageCreateTool, …
	Status  string // page_share_request's ("live" or "pending")
	Version int
}

// ReadPageToolResult reads a page tool's result as a reference: false for a
// tool that is not muster's own page tool, a refusal ({"error"}), or a result
// without a page. Its title and maker are deliberately not read.
func ReadPageToolResult(toolName, output string) (PageToolRef, bool) {
	base := pageToolBase(toolName)
	if base == "" {
		return PageToolRef{}, false
	}
	var r struct {
		PageID  int64  `json:"page_id"`
		Version int    `json:"version"`
		Status  string `json:"status"`
		Error   string `json:"error"`
	}
	if json.Unmarshal([]byte(strings.TrimSpace(output)), &r) != nil || r.Error != "" || r.PageID <= 0 {
		return PageToolRef{}, false
	}
	return PageToolRef{PageID: r.PageID, Tool: base, Status: r.Status, Version: r.Version}, true
}

// CardPath is the reference's card, as PageCardPath serves it.
func (r PageToolRef) CardPath() string {
	q := url.Values{"tool": {r.Tool}}
	if r.Status != "" {
		q.Set("status", r.Status)
	}
	if r.Version > 0 {
		q.Set("version", strconv.Itoa(r.Version))
	}
	return PageCardPath(r.PageID) + "?" + q.Encode()
}

// PageCardPlaceholder is a card the page fills from the server
// (PageCardPath, under the viewer's own row-level security): what a view with
// no database at hand — the mirrored view — draws for a reference. Nothing of
// the transcript is drawn; a page that is not the viewer's leaves nothing.
func PageCardPlaceholder(r PageToolRef, id string) g.Node {
	return Div(ID(id), g.Attr("data-page-card-src", r.CardPath()), Class("hidden"))
}

// PageCardID is the element id of the card drawn for tool call toolID.
func PageCardID(toolID string) string { return "page-card-" + toolRowID(toolID) }

const (
	pageButtonPrimary = "press inline-flex min-h-[44px] items-center justify-center gap-1.5 rounded-lg bg-accent px-3 text-sm font-semibold text-on-accent"
	pageButtonQuiet   = "press inline-flex min-h-[44px] items-center justify-center gap-1.5 rounded-lg bg-bg px-3 text-sm font-semibold text-fg ring-1 ring-inset ring-edge"
)

// pageCardTitle is a page title as muster draws it, never empty.
//
// 🔴 IT IS THE ONE PLACE A PAGE'S TITLE IS PLAINED ON ITS WAY TO THE CARD AND
// THE SHARE CONTROLS (a plaining helper in textplain's sink ledger), so every
// caller passes the RAW title: plaining it first would apply Title twice.
func pageCardTitle(raw string) string {
	if t := textplain.Title(raw); t != "" {
		return t
	}
	return "Untitled page"
}

// PageShareButton is THE Share button of page id: a form POST to
// PageSharePath, which the page script turns into the native share sheet or a
// copy (pageShareJS). shareURL, when not "", is the page's current address
// (the owner's own screens know it); "" asks the server — before the click
// when reusable (the server keeps one link per page, so asking makes at most
// that one), on the tap itself when not (every ask mints a new link).
func PageShareButton(id int64, title, shareURL string, reusable bool) g.Node {
	return pageShareForm(id, pageCardTitle(title), shareURL, reusable, pageButtonPrimary)
}

// PageShareQuietButton is PageShareButton drawn quiet, beside a screen's own
// primary button (the page screen's Open).
func PageShareQuietButton(id int64, title, shareURL string, reusable bool) g.Node {
	return pageShareForm(id, pageCardTitle(title), shareURL, reusable, pageButtonQuiet)
}

// PageShareIconButton is PageShareButton drawn as its icon alone, for the
// owner's page view's header (internal/pages Shell, whose stylesheet draws it:
// it loads none of the app's). Its name is every Share button's, and its
// tooltip says Share; what a Share did is pageShareJS's toast, as everywhere.
// chatShows (PageCardView.ChatShows, "" for none) is in both: this header has
// no room for a line of its own.
func PageShareIconButton(id int64, title, shareURL string, reusable bool, chatShows string) g.Node {
	tip := "Share"
	if chatShows != "" {
		tip += ". " + chatShows
	}
	return pageShareForm(id, pageCardTitle(title), shareURL, reusable, "", g.Attr("title", tip),
		g.If(chatShows != "", g.Attr("data-share-shows", chatShows)), g.Raw(pageShareIcon))
}

// pageShareIcon is an arrow out of a box, drawn as the header's other icon is
// (pages.sessionIcon's grid and stroke).
const pageShareIcon = `<svg viewBox="0 0 16 16" aria-hidden="true" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round">` +
	`<path d="M8 10V1.8M5.2 4.4 8 1.6l2.8 2.8M4.8 7H3.5v7h9V7h-1.3"/></svg>`

// PageShareMenuItem is PageShareButton drawn as an item of a ⋯ menu (a Pages
// row's, pageRowMenu): the same form and data, so pageShareJS shares it.
func PageShareMenuItem(id int64, title, shareURL string, reusable bool) g.Node {
	return pageShareForm(id, pageCardTitle(title), shareURL, reusable, pageMenuItem)
}

// pageShareForm is every Share control: t is the title ALREADY PLAINED by its
// caller (pageCardTitle), class how it is drawn, face what is in it (none: ↗
// and the word Share).
func pageShareForm(id int64, t, shareURL string, reusable bool, class string, face ...g.Node) g.Node {
	if len(face) == 0 {
		face = []g.Node{Span(g.Attr("aria-hidden", "true"), g.Text("↗")), Span(g.Text("Share"))}
	}
	pid := strconv.FormatInt(id, 10)
	return Form(Method("POST"), Action(PageSharePath(id)), Class("contents"),
		Button(Type("submit"), g.Attr("data-page-share", ""), g.Attr("data-page-id", pid), g.Attr("data-share-title", t),
			g.If(shareURL != "", g.Attr("data-share-url", shareURL)),
			g.If(reusable, g.Attr("data-share-reusable", "")),
			g.Attr("aria-label", "Share “"+t+"”"), g.If(class != "", Class(class)),
			g.Group(face)))
}

// pageMenuItem is one item of a page's ⋯ menu: a full-width row, 44px tall.
const pageMenuItem = "press flex min-h-[44px] w-full items-center gap-1.5 rounded-md px-3 text-left text-sm text-fg hover:bg-s2"

// pageLinkActions are the ⋯ menu's link items: Revoke link and New link (the
// old one stops working), each a form pageShareJS posts — for a server WITH a
// link key only (their callers draw none without one). They are drawn
// hidden while the page has no live link (live false) and pageShareJS shows
// them once a Share makes the reusable link, and hides them again on Revoke — so a menu
// drawn before the first Share offers them after it, with no redraw. (A plain
// wrapper carries hidden: a display utility on it would win over the
// attribute.)
func pageLinkActions(id int64, live bool) g.Node {
	pid := strconv.FormatInt(id, 10)
	action := func(act, path, label string) g.Node {
		return Form(Method("POST"), Action(path), g.Attr("data-page-share-action", act), g.Attr("data-page-id", pid),
			Button(Type("submit"), Class(pageMenuItem), g.Text(label)))
	}
	return Div(g.Attr("data-page-link-actions", ""), g.Attr("data-page-id", pid), g.If(!live, g.Attr("hidden", "")),
		action("revoke", PageShareRevokePath(id), "Revoke link"),
		action("rotate", PageShareRotatePath(id), "New link"))
}

// PageShareMenu is a page card's ⋯ (MoreMenu, menuID its element id): Revoke
// link and New link (the old one stops working) only while the page has a
// live link (live) — there is nothing to revoke or replace before — and the
// page's own screen. On a server with no link key (reusable false) they are
// not drawn at all: both act on the page's reusable link, which it never has
// (a one-off link is revoked on the page's screen). Nor are they for a reader
// who may not revoke the page's link (revoke false, pages.MayRevoke: a team's
// page, read by a member who is neither its creator nor, while the creator is
// on the team, a manager; New link is a revoke and a Share, so it goes with
// Revoke). Page settings is every reader's.
func PageShareMenu(id int64, title string, live, reusable, revoke bool, menuID string) g.Node {
	return MoreMenu(menuID, "More for “"+pageCardTitle(title)+"”",
		g.If(reusable && revoke, pageLinkActions(id, live)),
		A(Href(PageDetailPath(id)), hx("hx-boost", "false"), Class(pageMenuItem), g.Text("Page settings")))
}

// pageCardMenuID is the element id of a card's ⋯ menu: its card's id's, or,
// for a card drawn without one (the card route's, whose placeholder takes
// the id later), one of its own, so two cards of a page never share it.
func pageCardMenuID(v PageCardView, id string) string {
	if id != "" {
		return id + "-menu"
	}
	var b [6]byte
	_, _ = rand.Read(b[:])
	return "page-card-menu-" + strconv.FormatInt(v.ID, 10) + "-" + hex.EncodeToString(b[:])
}

// PageCard draws one card; id is its element id ("" for none).
func PageCard(v PageCardView, id string) g.Node {
	t := pageCardTitle(v.Title)
	// noteLive is the note once the page has a live link: drawn when it has
	// one, and put in by pageShareJS when the Share button makes one.
	const noteLive = "New page — it has a live link: anyone with it can open it."
	note := "New page — only you can see it until you share it."
	if v.Live {
		note = noteLive
	}
	live := ""
	switch v.Kind {
	case PageCardUpdated:
		note = "Updated"
		if v.Version > 0 {
			note += " to version " + strconv.Itoa(v.Version)
		}
		note += " — its link shows this version."
	case PageCardShared:
		note = "Shared — anyone with its link can open it."
		if v.SharedBy != "" {
			note = "Shared by " + v.SharedBy + " — anyone with its link can open it. Revoke it from ⋯."
		}
	case PageCardAsked:
		note = "Asked to share it — waiting for you on Asks. Or share it yourself."
	default:
		live = noteLive
	}
	return Div(g.If(id != "", ID(id)),
		g.Attr("data-page-card", ""), g.Attr("data-page-id", strconv.FormatInt(v.ID, 10)), g.Attr("data-page-card-kind", v.Kind),
		Class("flex w-full max-w-[92%] min-w-0 flex-col gap-2 self-start rounded-xl bg-bg/50 px-3 py-2 ring-1 ring-inset ring-line"),
		Div(Class("flex min-w-0 items-center gap-2"),
			Span(Class("shrink-0"), g.Attr("aria-hidden", "true"), g.Text("📄")),
			Span(g.Attr("data-page-card-title", ""), Class("min-w-0 truncate text-sm font-semibold text-fg"), g.Text(t))),
		P(g.Attr("data-page-card-note", ""), g.If(live != "", g.Attr("data-note-live", live)), Class("break-words text-xs text-muted"), g.Text(note)),
		g.If(v.ChatShows != "", P(g.Attr("data-page-card-chat", ""), Class("break-words text-xs text-muted"), g.Text(v.ChatShows))),
		Div(Class("flex flex-wrap items-center gap-2"),
			A(Href(PageViewPath(v.ID)), hx("hx-boost", "false"), g.Attr("data-page-open", ""), g.Attr("aria-label", "Open “"+t+"”"),
				Class(pageButtonQuiet), g.Text("Open")),
			PageShareButton(v.ID, v.Title, "", v.Reusable),
			PageShareMenu(v.ID, v.Title, v.Live, v.Reusable, !v.NoRevoke, pageCardMenuID(v, id))),
	)
}

// cgCopyTextJS defines window.cgCopyText(text): a Promise that resolves once
// text is on the clipboard (the async Clipboard API, else a hidden textarea's
// execCommand). appScript's cgCopy and the page Share button (pageShareJS)
// use it.
const cgCopyTextJS = `  window.cgCopyText = function (text) {
    return new Promise(function (resolve, reject) {
      function fallback() {
        try {
          var ta = document.createElement('textarea');
          ta.value = text; ta.style.position = 'fixed'; ta.style.opacity = '0';
          document.body.appendChild(ta); ta.select();
          var ok = document.execCommand('copy'); document.body.removeChild(ta);
          if (ok) resolve(); else reject(new Error('copy refused'));
        } catch (e) { reject(e); }
      }
      if (navigator.clipboard && navigator.clipboard.writeText) {
        navigator.clipboard.writeText(text).then(resolve, fallback);
      } else { fallback(); }
    });
  };
`

// PageShareScript is the page Share button's behaviour with what it needs,
// for a document without appScript: the owner's own view of a page (its
// shell, internal/pages Shell), whose header carries the same button
// (PageShareIconButton) — and draws its popovers' times in the reader's own zone
// (plainWhenJS). A toast needs an #action-toasts element on the page.
func PageShareScript() string { return cgCopyTextJS + pageShareJS + plainWhenJS }

// pageShareJS is the Share button's and the ⋯ menu's behaviour, in appScript
// (every document with the nav: the chat, the mirrored view, the Pages
// screens). Delegated from document, so a card the stream inserts later works
// too; installed once per window however often appScript runs.
//
// Share: the address (the button's own, or POST PageSharePath's answer) goes
// to navigator.share when the browser has one — a cancelled sheet
// (AbortError) is silence — and otherwise, or when the sheet fails, to the
// clipboard with a "Link copied" toast. A copy the browser refuses shows the
// address in the toast instead, and the button keeps it, so the next tap
// shares at once.
//
// 🔴 THE SHARE SHEET NEEDS THE TAP'S OWN USER ACTIVATION (iOS Safari refuses
// navigator.share once a tap's handler has awaited a fetch), SO WITH A LINK KEY
// THE ADDRESS IS FETCHED BEFORE THE CLICK: on a data-share-reusable button's
// pointerdown (and keyboard focus),
// ensure() asks the server for the page's link, and the click — a few hundred
// milliseconds later — finds it on the button and calls navigator.share
// SYNCHRONOUSLY, inside the click's own dispatch. The Pages screens draw the
// address on the button already. Only a click that beats its own pointerdown's
// fetch takes the slow path: the address is put on the clipboard in the same
// click (a ClipboardItem whose content is the pending fetch — what Safari
// allows), the sheet is tried when the fetch lands, and if the browser
// refuses it the toast says the link is copied; the next tap shares at once.
// A pointerdown that turns into a scroll has made (or found) the page's ONE
// link and given it to nobody: it is still only the owner's, until it is sent.
//
// 🔴 WITHOUT A LINK KEY THERE IS NO PREFETCH: every ask mints a new one-off
// live link, so a press or a tab-through would leave links nobody holds,
// counted against the page's open-link cap (which also refuses an agent's
// page_share_request). There the tap alone mints, and takes the slow path.
//
// It also fills the mirrored view's card placeholders (PageCardPlaceholder:
// data-page-card-src), from the server, as they are drawn.
const pageShareJS = `
  if (!window.__musterPageShare) {
    window.__musterPageShare = true;
    var pageToast = function (msg) {
      var host = document.getElementById('action-toasts');
      if (!host) return;
      var t = document.createElement('div');
      t.className = 'pointer-events-auto break-all rounded-lg bg-s2 px-3 py-2 text-sm font-medium text-fg shadow-lg shadow-black/30 ring-1 ring-line';
      t.setAttribute('role', 'status');
      t.setAttribute('data-page-toast', '');
      t.textContent = msg;
      host.appendChild(t);
      setTimeout(function () { t.remove(); }, 5000);
    };
    var setShareURL = function (id, url) {
      document.querySelectorAll('[data-page-share][data-page-id="' + id + '"]').forEach(function (b) {
        b._ensure = null;
        if (url) b.setAttribute('data-share-url', url); else b.removeAttribute('data-share-url');
      });
      setLive(id, !!url);
    };
    // setLive shows a page's Revoke link / New link (pageLinkActions) while it
    // has a live link, and hides them once it has none.
    var setLive = function (id, live) {
      document.querySelectorAll('[data-page-link-actions][data-page-id="' + id + '"]').forEach(function (a) { a.hidden = !live; });
    };
    var postJSON = function (src) {
      return fetch(src, { method: 'POST', credentials: 'same-origin', headers: { Accept: 'application/json' } }).then(function (r) {
        return r.json().catch(function () { return {}; }).then(function (j) {
          if (!r.ok || j.error) throw new Error(j.error || 'That did not work. Try again.');
          return j;
        });
      });
    };
    // ensure is the button's address: its own, else ONE fetch per button
    // (kept while it is in flight, and its answer kept on the button).
    var ensure = function (btn) {
      var have = btn.getAttribute('data-share-url');
      if (have) return Promise.resolve(have);
      if (!btn._ensure) {
        btn._ensure = postJSON(btn.closest('form').action).then(function (j) {
          if (j.reusable) setShareURL(btn.getAttribute('data-page-id'), j.url);
          // A one-off link (no link key): Revoke link and New link act on
          // the page's reusable link only, so they stay away.
          else btn.setAttribute('data-share-url', j.url);
          // The page has a live link now: its card no longer says private.
          document.querySelectorAll('[data-page-card][data-page-id="' + btn.getAttribute('data-page-id') + '"] [data-note-live]').forEach(function (n) {
            n.textContent = n.getAttribute('data-note-live');
          });
          return j.url;
        }, function (e) { btn._ensure = null; throw e; });
      }
      return btn._ensure;
    };
    // copied says so, and what a chat will show of the link (data-share-shows)
    // where the button's own screen has no line for it.
    var copiedToast = function (btn) {
      var shows = btn.getAttribute('data-share-shows');
      pageToast('Link copied' + (shows ? '. ' + shows : ''));
    };
    var copyShare = function (btn, url) {
      return window.cgCopyText(url).then(function () { copiedToast(btn); }, function () {
        btn.setAttribute('data-share-url', url);
        pageToast('Copy this link: ' + url);
      });
    };
    // closeMenu closes the ⋯ menu (a popover, MoreMenu) el is in.
    var closeMenu = function (el) {
      var p = el.closest('[popover]');
      if (p && p.hidePopover) { try { p.hidePopover(); } catch (x) {} }
    };
    var canSheet = function (data) { return !!navigator.share && (!navigator.canShare || navigator.canShare(data)); };
    // sheet calls navigator.share NOW (the caller is still inside the tap,
    // or has nothing better), falling back to fallback() on any failure but a
    // cancel.
    var sheet = function (data, fallback) {
      var p;
      try { p = navigator.share(data); } catch (e) { p = Promise.reject(e); }
      return p.catch(function (e) {
        if (e && e.name === 'AbortError') return;
        return fallback();
      });
    };
    var sharePage = function (btn) {
      var title = btn.getAttribute('data-share-title') || document.title;
      var have = btn.getAttribute('data-share-url');
      if (have) {
        // The fast path: synchronous, inside the click's own dispatch.
        var data = { title: title, url: have };
        if (canSheet(data)) sheet(data, function () { return copyShare(btn, have); });
        else copyShare(btn, have);
        return;
      }
      if (btn.getAttribute('aria-busy') === 'true') return;
      btn.setAttribute('aria-busy', 'true');
      var got = ensure(btn);
      // The slow path: the address goes on the clipboard in THIS click, as a
      // ClipboardItem whose content is the pending fetch.
      var copied = null;
      if (window.ClipboardItem && navigator.clipboard && navigator.clipboard.write) {
        try {
          copied = navigator.clipboard.write([new ClipboardItem({ 'text/plain': got.then(function (u) { return new Blob([u], { type: 'text/plain' }); }) })]);
          copied.catch(function () {});
        } catch (e) { copied = null; }
      }
      var copiedOr = function (url) {
        if (!copied) return copyShare(btn, url);
        return copied.then(function () { copiedToast(btn); }, function () { return copyShare(btn, url); });
      };
      got.then(function (url) {
        var data = { title: title, url: url };
        if (canSheet(data)) return sheet(data, function () { return copiedOr(url); });
        return copiedOr(url);
      }).catch(function (e) { pageToast(e.message || 'The link could not be made.'); })
        .then(function () { btn.removeAttribute('aria-busy'); });
    };
    var early = function (e) {
      var btn = e.target.closest && e.target.closest('[data-page-share]');
      if (btn && btn.hasAttribute('data-share-reusable') && !btn.getAttribute('data-share-url')) ensure(btn).catch(function () {});
    };
    // The mirrored view's placeholders: each filled once from the server, or
    // removed when it has no card for this viewer.
    var fillCards = function () {
      document.querySelectorAll('[data-page-card-src]:not([data-page-card-loading])').forEach(function (ph) {
        ph.setAttribute('data-page-card-loading', '');
        fetch(ph.getAttribute('data-page-card-src'), { credentials: 'same-origin' }).then(function (r) { return r.ok ? r.text() : ''; }).then(function (html) {
          if (!ph.parentNode) return;
          var t = document.createElement('template'); t.innerHTML = html.trim();
          var card = t.content.firstElementChild;
          if (!card) { ph.remove(); return; }
          card.id = ph.id;
          ph.replaceWith(card);
        }).catch(function () { ph.remove(); });
      });
    };
    // The page screen's Delete asks in place: "Delete this page" becomes the
    // question with Delete and Cancel (focus on Cancel); Cancel, or Escape
    // inside it, puts the button back. Only Delete posts.
    var deleteBox = function (box, asking) {
      var ask = box.querySelector('[data-page-delete-ask]'), q = box.querySelector('[data-page-delete-confirm]');
      if (!ask || !q) return;
      ask.hidden = asking;
      q.hidden = !asking;
      var f = asking ? q.querySelector('[data-page-delete-cancel]') : ask.querySelector('button');
      if (f) f.focus();
    };
    document.addEventListener('click', function (e) {
      var t = e.target.closest && e.target.closest('[data-page-delete-ask], [data-page-delete-cancel]');
      if (!t) return;
      var box = t.closest('[data-page-delete-box]');
      if (box) deleteBox(box, t.hasAttribute('data-page-delete-ask'));
    });
    document.addEventListener('keydown', function (e) {
      if (e.key !== 'Escape') return;
      var a = document.activeElement, box = a && a.closest && a.closest('[data-page-delete-box]');
      if (!box || box.querySelector('[data-page-delete-confirm]').hidden) return;
      e.preventDefault();
      deleteBox(box, false);
    });
    fillCards();
    new MutationObserver(function () { fillCards(); }).observe(document.documentElement, { childList: true, subtree: true });
    document.addEventListener('pointerdown', early, true);
    document.addEventListener('focusin', early, true);
    document.addEventListener('click', function (e) {
      var btn = e.target.closest && e.target.closest('[data-page-share]');
      if (!btn) return;
      e.preventDefault();
      sharePage(btn);
      // Shared from a ⋯ menu (a Pages row's): the menu closes.
      closeMenu(btn);
    });
    document.addEventListener('submit', function (e) {
      var f = e.target.closest && e.target.closest('form[data-page-share-action]');
      if (!f) return;
      e.preventDefault();
      var act = f.getAttribute('data-page-share-action'), id = f.getAttribute('data-page-id');
      postJSON(f.action).then(function (j) {
        closeMenu(f);
        if (act === 'rotate') {
          setShareURL(id, j.url);
          pageToast('New link made. The old one no longer works. Tap Share to send it.');
        } else {
          setShareURL(id, '');
          pageToast(j.revoked ? 'Link revoked. It no longer works.' : 'This page has no link to revoke.');
        }
        if (document.querySelector('[data-testid="page-detail"]')) setTimeout(function () { location.reload(); }, 600);
      }).catch(function (e) { pageToast(e.message); });
    });
  }
`
