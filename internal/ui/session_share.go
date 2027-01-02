package ui

import (
	"html"
	"strconv"
	"time"

	g "maragu.dev/gomponents"
	. "maragu.dev/gomponents/html"

	"github.com/ZacxDev/muster/internal/textplain"
	"github.com/ZacxDev/muster/web"
)

// ---------------------------------------------------------------------------
// SHARING ONE MIRRORED SESSION (internal/api session_share.go): the owner's
// Share page, and the page a link's holder opens.
//
// 🔴 THE HOLDER'S PAGE CARRIES NOTHING OF THE OWNER'S ESTATE: no navigation,
// no session switcher, no composer, no asks, no tags, no other session's name.
// It is its own document (SessionLinkPage), not the owner's view with parts
// hidden, so nothing added to the owner's view later reaches it by default.
//
// Its words are for someone who has never used muster: no address, no token,
// no host or tmux name in the top layer.
// ---------------------------------------------------------------------------

// SessionLinkView is the holder's page.
type SessionLinkView struct {
	Brand Brand
	// Title is the session's display title.
	Title string
	// Until is when the link stops working.
	Until time.Time
	// Self is the page's own path: polled to learn that the link has ended.
	Self string
	// ViewWS and SubagentSrc are the Rendered stream's socket and an opened
	// subagent card's steps, for a window with a rendered view; TerminalWS
	// the read-only screen's socket for one without. Exactly one of ViewWS
	// and TerminalWS is set.
	ViewWS, SubagentSrc, TerminalWS string
	// Offline: the session's computer is not connected right now.
	Offline bool

	// --- a full-access grant's page (internal/api session_guest.go) ---

	// Full: the page of a full-access grant, to the account it is bound to.
	Full bool
	// Composer is the message box (nil: the host takes no typing, or a
	// read-only link); StepUp its "Confirm it's you".
	Composer *ComposerView
	StepUp   *StepUpView
	// LiveKeys: the screen forwards keys (a fresh sign-in, an -interactive
	// host); the socket path then asks for them.
	LiveKeys bool
	// AsksSrc is the session's own open questions (a fragment, polled).
	AsksSrc string
	// Note is a plain line under the header ("" for none).
	Note string
	// Previews is the owner's Preview button and panel, for this window
	// only (nil: no viewer plugin).
	Previews *PluginChips
	// JoinPath, on a full-access link watched without an account that nobody
	// has claimed yet, is its join page: the way to make an account and type.
	JoinPath string
}

// The holder's words.
const (
	// SessionLinkReadNote is the read-only link's line, before its time.
	SessionLinkReadNote = "You can watch this session"
	// SessionLinkOfflineNote is shown while the session's computer is not
	// connected.
	SessionLinkOfflineNote = "The computer this session runs on is not connected right now. The page will catch up when it is."
	// SessionLinkEndedNote replaces the page once the link stops working.
	SessionLinkEndedNote = "This link no longer works. Ask the person who shared it for a new one."
	// SharedFullNote is a full-access grant's line, before its time.
	SharedFullNote = "You can watch and type in this session"
	// SharedReadOnlyHostNote: the session's computer does not take typing
	// from muster (its host runs without -interactive).
	SharedReadOnlyHostNote = "This session's computer doesn't accept typing from here, so you can't type into it. You can still watch it and answer the questions it asks."
	// SharedFullWords is what a full-access link lets its first holder do.
	SharedFullWords = "Only the first person to open this link can watch and type in this session."
	// SessionLinkWatchOnlyNote is the line on a full-access link watched
	// without an account, while nobody has claimed it.
	SessionLinkWatchOnlyNote = "You're watching without an account, so you can't type here."
	// SessionLinkJoinWords is its way to the join page.
	SessionLinkJoinWords = "Make an account to type"
)

// SessionLinkPage is the holder's page: the session's transcript (or, for a
// session with no rendered view, its screen), live, and nothing else.
func SessionLinkPage(v SessionLinkView) g.Node {
	now := time.Now()
	title := textplain.Title(v.Title)
	if title == "" {
		title = "Shared session"
	}
	return Doctype(
		HTML(Class("dark"), Lang("en"),
			Head(
				Meta(Charset("utf-8")),
				Meta(Name("viewport"), Content("width=device-width, initial-scale=1, viewport-fit=cover, interactive-widget=resizes-content")),
				Meta(Name("color-scheme"), Content("dark light")),
				// A link's path carries its token: no Referer anywhere. A full-access
				// grant's page (/shared/{id}) carries none, and under no-referrer its
				// native form POSTs (answering a question) send `Origin: null`, which
				// their routes' requireSameOrigin refuses whatever Sec-Fetch-Site
				// says: it keeps the app-wide same-origin (the meta tag would
				// override it).
				g.If(!v.Full, Meta(Name("referrer"), Content("no-referrer"))),
				ThemeHead(),
				docHead(v.Brand),
				TitleEl(g.Text(title)),
				Link(Rel("stylesheet"), Href(web.Asset("/static/app.css"))),
				g.If(v.TerminalWS != "", g.Group{
					Link(Rel("stylesheet"), Href(xtermCSS)),
					Script(Src(xtermJS)),
					Script(Src(xtermFitJS)),
				}),
			),
			Body(
				Class("flex h-dvh flex-col overflow-hidden bg-bg text-fg antialiased"),
				g.Attr("data-session-link", v.Self),
				Header(
					Class("flex flex-nowrap items-center gap-2 border-b border-line px-3 py-1.5"),
					Div(
						Class("relative min-w-0 flex-1"),
						P(Class("truncate text-xs text-muted"), g.Text(sessionLinkBrandLine(v.Brand))),
						H1(Class("truncate text-sm font-semibold"), g.Text(title)),
						Div(
							Class("relative flex min-w-0 items-center gap-2"),
							P(ID("mv-status"), Class("truncate text-xs text-muted"), g.Attr("aria-live", "polite"), g.Text("Connecting…")),
							g.If(v.ViewWS != "", mirrorContextChip()),
							g.If(v.ViewWS != "", mirrorUpdatingChip()),
						),
					),
					previewButtonSlot(v.Previews),
				),
				previewPanel(v.Previews),
				P(
					ID("share-note"),
					Class("border-b border-line px-3 py-2 text-xs text-muted"),
					g.Text(sessionLinkNoteWords(v.Full)+" "), g.Raw(PlainUntilHTML(v.Until, now)), g.Text("."),
				),
				g.If(v.Note != "", P(ID("share-host-note"), Class("border-b border-line px-3 py-2 text-xs text-fg"), g.Text(v.Note))),
				g.If(v.JoinPath != "", P(ID("share-join"), Class("border-b border-line px-3 py-2 text-xs text-muted"),
					g.Text(SessionLinkWatchOnlyNote+" "), A(Href(v.JoinPath), Class("font-semibold text-accent underline"), g.Text(SessionLinkJoinWords)))),
				g.If(v.AsksSrc != "", Div(ID("shared-asks"), g.Attr("data-src", v.AsksSrc), Class("border-b border-line px-3 empty:hidden"))),
				g.If(v.Offline, P(Class("border-b border-line bg-danger/15 px-3 py-2 text-xs text-fg"), g.Text(SessionLinkOfflineNote))),
				Div(
					ID("mv-error"),
					g.Attr("role", "alert"),
					g.Attr("hidden", ""),
					Class("border-b border-line bg-danger/15 px-3 py-2 text-xs text-fg break-words"),
					Span(ID("mv-error-text")),
				),
				g.If(v.ViewWS != "", g.Group{
					Main(
						ID("mv-log"),
						g.Attr("data-ws", v.ViewWS),
						g.Attr("data-subagent-src", v.SubagentSrc),
						g.Attr("aria-label", "Conversation"),
						Class("flex min-h-0 flex-1 flex-col gap-3 overflow-y-auto overflow-x-hidden px-3 py-3"),
					),
					CCQueued(nil),
					RunningCalls(nil),
					Div(
						ID("mv-working"),
						g.Attr("hidden", ""),
						g.Attr("role", "status"),
						Class("px-3 pb-1 text-xs text-muted"),
						Span(Class("animate-pulse"), g.Text("Working…")),
					),
				}),
				g.If(v.TerminalWS != "", Main(
					Class("relative min-h-0 flex-1 overflow-hidden bg-black"),
					Div(ID("share-term"), g.Attr("data-ws", v.TerminalWS), g.If(v.LiveKeys, g.Attr("data-keys", "")), g.Attr("aria-label", "Screen"), Class("h-full w-full")),
				)),
				sharedComposer(v.Composer),
				g.If(v.StepUp != nil, confirmDialog(v.StepUp)),
				g.If(v.StepUp != nil, stepUpScript()),
				Script(g.Raw(plainWhenJS)),
				g.If(v.ViewWS != "", g.Group{
					mirrorViewScript(),
					floatingMenuScript(),
					toolGroupScript(),
					bubbleClampScript(),
					// The messages' time labels, kept current (chat_time.go).
					chatTimeScript(),
					subagentCardScript(),
				}),
				g.If(v.TerminalWS != "", Script(g.Raw(sessionLinkTerminalJS))),
				g.If(v.Composer != nil, mirrorComposerScript()),
				g.If(v.AsksSrc != "", Script(g.Raw(sharedAsksJS))),
				Script(g.Raw(sessionLinkEndJS)),
				// Every document's: the worker and its update toast.
				pwaChrome(),
			),
		),
	)
}

// sessionLinkNoteWords is the page's line about what the link lets the
// reader do, before its time.
func sessionLinkNoteWords(full bool) string {
	if full {
		return SharedFullNote
	}
	return SessionLinkReadNote
}

// sharedComposer is a full-access grant's message box, nil for none.
func sharedComposer(c *ComposerView) g.Node {
	if c == nil {
		return nil
	}
	return mirrorComposer(*c)
}

// SharedAsk is one of a shared session's own open questions.
type SharedAsk struct {
	ID       int64
	Question string
	Options  []string
	Action   string
}

// SharedAsksFragment is a shared session's own open questions, each with its
// options as buttons (or a box to type an answer when it offers none).
func SharedAsksFragment(asks []SharedAsk) g.Node {
	var items []g.Node
	for _, a := range asks {
		var answer g.Node
		if len(a.Options) > 0 {
			var bs []g.Node
			for _, o := range a.Options {
				bs = append(bs, Button(Type("submit"), Name("answer"), Value(o),
					Class("press min-h-[44px] rounded-lg bg-s2 px-3 text-sm font-semibold text-fg ring-1 ring-inset ring-line"), g.Text(o)))
			}
			answer = Div(Class("flex flex-wrap gap-2"), g.Group(bs))
		} else {
			answer = Div(Class("flex gap-2"),
				Input(Type("text"), Name("answer"), Required(), g.Attr("aria-label", "Your answer"), Class("min-h-[44px] min-w-0 flex-1 rounded-md bg-bg px-3 text-sm text-fg ring-1 ring-inset ring-edge")),
				Button(Type("submit"), Class("press min-h-[44px] rounded-lg bg-accent px-3 text-sm font-semibold text-on-accent"), g.Text("Answer")))
		}
		items = append(items, Form(Method("post"), Action(a.Action), g.Attr("data-shared-ask", strconv.FormatInt(a.ID, 10)),
			Class("flex flex-col gap-2 py-2"),
			P(Class("text-sm font-semibold"), g.Text(a.Question)), answer))
	}
	return g.Group(items)
}

// sharedAsksJS fills #shared-asks from its source, every 10 seconds.
const sharedAsksJS = `
(function () {
  var box = document.getElementById('shared-asks');
  if (!box || !window.fetch) return;
  function load() {
    fetch(box.getAttribute('data-src'), { credentials: 'same-origin', cache: 'no-store' }).then(function (r) {
      return r.ok ? r.text() : '';
    }).then(function (h) { if (typeof h === 'string') box.innerHTML = h; }).catch(function () {});
  }
  load();
  setInterval(load, 10000);
})();
`

// sessionLinkBrandLine is the line above the title: whose muster shared it.
func sessionLinkBrandLine(b Brand) string {
	if b.Name != "" {
		return "Shared with you from " + b.Name
	}
	return "Shared with you"
}

// sessionLinkEndJS asks the page's own address every 15 seconds whether the
// link still works; once it answers 404, the page says so in place of the
// session (the server has ended its streams already).
const sessionLinkEndJS = `
(function () {
  var self = document.body.getAttribute('data-session-link');
  if (!self || !window.fetch) return;
  var ended = false;
  function end() {
    if (ended) return;
    ended = true;
    var main = document.createElement('main');
    main.className = 'flex min-h-0 flex-1 items-center justify-center px-6 text-center text-sm text-muted';
    main.textContent = '` + SessionLinkEndedNote + `';
    var olds = document.querySelectorAll('main, #share-note, #mv-working, #mv-error');
    for (var i = 0; i < olds.length; i++) olds[i].remove();
    document.body.appendChild(main);
    var st = document.getElementById('mv-status'); if (st) st.textContent = 'Ended';
  }
  setInterval(function () {
    fetch(self, { method: 'HEAD', cache: 'no-store', credentials: 'omit' }).then(function (r) {
      if (r.status === 404) end();
    }).catch(function () {});
  }, 15000);
})();
`

// sessionLinkTerminalJS draws the read-only screen: the terminal's socket
// (internal/api handleMirrorTerminalWS, attached read-only), its output into
// an xterm, and nothing typed is sent.
const sessionLinkTerminalJS = `
(function () {
  var host = document.getElementById('share-term');
  var status = document.getElementById('mv-status');
  if (!host || !window.Terminal) return;
  var keys = host.hasAttribute('data-keys');
  var term = new window.Terminal({ convertEol: false, disableStdin: !keys, cursorBlink: keys, scrollback: 5000 });
  var fit = window.FitAddon ? new window.FitAddon.FitAddon() : null;
  if (fit) term.loadAddon(fit);
  term.open(host);
  if (fit) { try { fit.fit(); } catch (e) {} }
  var delay = 1000, ws = null;
  if (keys) term.onData(function (d) { if (ws && ws.readyState === 1) ws.send(new TextEncoder().encode(d)); });
  function connect() {
    var base = host.getAttribute('data-ws');
    var url = (location.protocol === 'https:' ? 'wss:' : 'ws:') + '//' + location.host + base +
      (base.indexOf('?') >= 0 ? '&' : '?') + 'cols=' + term.cols + '&rows=' + term.rows + (keys ? '&mode=rw' : '');
    ws = new WebSocket(url);
    ws.binaryType = 'arraybuffer';
    ws.onopen = function () { delay = 1000; if (status) status.textContent = 'Watching'; };
    ws.onmessage = function (ev) {
      if (typeof ev.data !== 'string') term.write(new Uint8Array(ev.data));
    };
    ws.onclose = function () {
      if (status) status.textContent = 'Reconnecting…';
      setTimeout(connect, delay);
      delay = Math.min(delay * 2, 30000);
    };
  }
  connect();
})();
`

// SessionShareChoice is one lifetime on the Share page's form.
type SessionShareChoice struct {
	// Value is the form's value; Words what the choice says ("8 hours").
	Value, Words string
	D            time.Duration
}

// SessionShareRow is one link on the Share page.
type SessionShareRow struct {
	ID    int64
	Kind  string
	Until time.Time
	// Opened: a read link was opened at least once.
	Opened bool
	// Watching is how many views are open now: a read link's (all anonymous),
	// or a full link's bound account's.
	Watching int
	// Anonymous is how many views a FULL link has open now WITHOUT AN ACCOUNT
	// (read-only), and AnonOpened whether it was ever watched that way.
	Anonymous  int
	AnonOpened bool
	Revoke     string
	// Repoint is the "Point at this window" form's action, on an ended link
	// (SessionSharesView.Ended).
	Repoint string
	// Guest is the name of the account a full-access link bound to, "" for
	// none yet (or a read-only link).
	Guest string
}

// SessionShareMade is the link just made, shown once.
type SessionShareMade struct {
	Kind  string
	Until time.Time
	URL   string
}

// SessionSharesView is the owner's Share page of one window.
type SessionSharesView struct {
	Title                 string
	Back                  string
	Host, Session, Window string
	// Interactive: the session's host takes typing (-interactive).
	Interactive bool
	Choices     []SessionShareChoice
	Default     string
	Action      string
	Notice      string
	Made        *SessionShareMade
	Links       []SessionShareRow
	// Ended is the session's links that stopped when their window went away
	// (a tmux restart, a reboot) and can still be pointed at this window.
	Ended []SessionShareRow
	// Gone is the owner's other stopped links whose session is not there now
	// (closed for good, or its computer gone): offered to Revoke only.
	Gone []SessionShareRow
	// FullOffered: full-access links can be made here (GoTrue accounts).
	FullOffered bool
	// HostTooOld: the window's host does not report its tmux server (an
	// older muster-mirror), so no link can be made; the page says so in place
	// of the form.
	HostTooOld bool
	// TmuxServer is the window's host's tmux server as this page was drawn:
	// the form carries it back, and a link is made only if it still matches.
	TmuxServer string
}

// The owner's words.
const (
	// SessionShareReadWords is what a read-only link lets its holder do,
	// before its time.
	SessionShareReadWords = "Anyone with this link can watch this session"
	// SessionShareFullWords is what a full-access link lets its first holder
	// do.
	SessionShareFullWords = "Only the first person to open this link can watch and type in this session."
	// SessionShareFullTypes is what typing means, before its time: anything,
	// into the owner's own window, on their own computer.
	SessionShareFullTypes = "Whoever opens this link can type anything into this window on your computer, like you can,"
	// SessionShareFullWarning is the Share page's warning beside the
	// full-access choice, before a link (and so its time) exists.
	SessionShareFullWarning = SessionShareFullTypes + " until the link stops working."
	// SessionShareIntro heads the Share page.
	SessionShareIntro = "Make a link that lets someone outside your team watch this session: what's on its screen and everything it has said so far. They don't need an account."
	// SessionShareHostTooOld is what the Share page says, in place of its
	// form, for a window whose computer runs an older muster-mirror.
	SessionShareHostTooOld = "This computer's muster-mirror is too old to share a session from. Update muster-mirror on it, then come back here to make a link."
	// SessionShareWindowChanged is the Share page's answer to a form drawn
	// before the window's tmux server changed (a tmux restart).
	SessionShareWindowChanged = "This window changed since you opened this page. Open Share again."
	// SessionShareEndedHeading heads the links whose window went away.
	SessionShareEndedHeading = "Links that stopped when their window went away"
	// SessionShareEndedIntro says what re-pointing one does.
	SessionShareEndedIntro = "The window these links showed is gone (its computer or tmux restarted). Point one at this window and the same link works again, for the same person, until the same time."
	// SessionShareRepointWords is the button.
	SessionShareRepointWords = "Point at this window"
	// SessionShareGoneHeading heads the owner's stopped links on sessions
	// that are not there now.
	SessionShareGoneHeading = "Stopped links on sessions that aren't there now"
	// SessionShareGoneIntro says why they are here.
	SessionShareGoneIntro = "Their session is gone, so they can't be pointed at it again from its own page. Revoke one you won't use again; the account of whoever joined through it is then removed about an hour later."
)

// sessionShareState is a live link's line on the Share page: who is there.
// A full link's bound account and the people watching it without one are
// told apart.
func sessionShareState(l SessionShareRow) string {
	state := "Not opened yet"
	switch {
	case l.Guest != "" && l.Watching > 0:
		state = l.Guest + " is here now"
	case l.Guest != "":
		state = l.Guest + " joined"
	case l.Kind == "full":
		// Nobody has claimed it: Watching counts the bound account's views,
		// so it is 0 here.
	case l.Watching == 1:
		state = "Someone is watching now"
	case l.Watching > 1:
		state = strconv.Itoa(l.Watching) + " people are watching now"
	case l.Opened:
		state = "Opened, nobody watching now"
	}
	if l.Kind != "full" {
		return state
	}
	switch {
	case l.Anonymous == 1:
		state += " · 1 person is watching without an account"
	case l.Anonymous > 1:
		state += " · " + strconv.Itoa(l.Anonymous) + " people are watching without an account"
	case l.AnonOpened:
		state += " · watched without an account before"
	}
	return state
}

// SessionShareWords is the plain sentence for a link of kind until until, as
// HTML (the time is drawn in the reader's zone).
func SessionShareWords(kind string, until, now time.Time) string {
	if kind == "full" {
		return html.EscapeString(SessionShareFullWords+" "+SessionShareFullTypes) + " " + PlainUntilHTML(until, now) + "."
	}
	return html.EscapeString(SessionShareReadWords) + " " + PlainUntilHTML(until, now) + "."
}

// SessionSharesMain is the owner's Share page's content (internal/api draws it
// inside the navigation, writeNavDocument).
func SessionSharesMain(v SessionSharesView) g.Node {
	now := time.Now()
	hidden := func(name, value string) g.Node {
		return Input(Type("hidden"), Name(name), Value(value))
	}
	target := g.Group{hidden("host", v.Host), hidden("session", v.Session), g.If(v.Window != "", hidden("window", v.Window))}
	var rows []g.Node
	for _, l := range v.Links {
		state := sessionShareState(l)
		rows = append(rows, Li(
			g.Attr("data-share-link", strconv.FormatInt(l.ID, 10)),
			Class("flex items-center gap-3 rounded-lg border border-line bg-s1 px-3 py-2"),
			Div(Class("min-w-0 flex-1"),
				P(Class("text-sm"), g.Raw(SessionShareWords(l.Kind, l.Until, now))),
				P(Class("text-xs text-muted"), g.Text(state)),
			),
			Form(Method("post"), Action(l.Revoke), Class("contents"),
				target,
				Button(Type("submit"), Class("press min-h-[44px] shrink-0 rounded-lg bg-s2 px-3 text-xs font-semibold text-fg ring-1 ring-inset ring-line"), g.Text("Revoke")),
			),
		))
	}
	var ended []g.Node
	for _, l := range v.Ended {
		who := "Nobody had joined it"
		if l.Kind != "full" {
			who = "Anyone with it could watch"
		} else if l.Guest != "" {
			who = l.Guest + " had joined it"
		}
		ended = append(ended, Li(
			g.Attr("data-share-ended", strconv.FormatInt(l.ID, 10)),
			Class("flex flex-wrap items-center gap-3 rounded-lg border border-line bg-s1 px-3 py-2"),
			Div(Class("min-w-0 flex-1"),
				P(Class("text-sm"), g.Raw(SessionShareWords(l.Kind, l.Until, now))),
				P(Class("text-xs text-muted"), g.Text(who+".")),
			),
			g.If(!v.HostTooOld, Form(Method("post"), Action(l.Repoint), Class("contents"), g.Attr("data-step-up-form", ""),
				target,
				hidden("tmux_server", v.TmuxServer),
				Button(Type("submit"), Class("press min-h-[44px] shrink-0 rounded-lg bg-accent px-3 text-xs font-semibold text-on-accent"), g.Text(SessionShareRepointWords)),
			)),
			Form(Method("post"), Action(l.Revoke), Class("contents"),
				target,
				Button(Type("submit"), Class("press min-h-[44px] shrink-0 rounded-lg bg-s2 px-3 text-xs font-semibold text-fg ring-1 ring-inset ring-line"), g.Text("Revoke")),
			),
		))
	}
	var gone []g.Node
	for _, l := range v.Gone {
		who := "Nobody had joined it"
		if l.Kind != "full" {
			who = "Anyone with it could watch"
		} else if l.Guest != "" {
			who = l.Guest + " had joined it"
		}
		gone = append(gone, Li(
			g.Attr("data-share-gone", strconv.FormatInt(l.ID, 10)),
			Class("flex flex-wrap items-center gap-3 rounded-lg border border-line bg-s1 px-3 py-2"),
			Div(Class("min-w-0 flex-1"),
				P(Class("text-sm"), g.Raw(SessionShareWords(l.Kind, l.Until, now))),
				P(Class("text-xs text-muted"), g.Text(who+".")),
			),
			Form(Method("post"), Action(l.Revoke), Class("contents"),
				target,
				Button(Type("submit"), Class("press min-h-[44px] shrink-0 rounded-lg bg-s2 px-3 text-xs font-semibold text-fg ring-1 ring-inset ring-line"), g.Text("Revoke")),
			),
		))
	}
	var choices []g.Node
	for _, c := range v.Choices {
		choices = append(choices, Label(Class("flex items-center gap-2 text-sm"),
			Input(Type("radio"), Name("lifetime"), Value(c.Value), g.If(c.Value == v.Default, Checked())),
			g.Text(c.Words)))
	}
	// 🔴 ONE COLUMN, AT A READABLE WIDTH: the page is a sentence, one form and
	// a list of links, so each is capped at the prose measure (proseWidth) —
	// on the wide column (every nav page is wide) a form box and its rows at
	// full width put the Revoke button a screen away from its sentence.
	pw := " " + proseWidth()
	return Div(
		ID("session-shares"),
		Class("flex flex-col gap-4"),
		A(Href(v.Back), Class("text-xs text-muted"), g.Text("← Back to the session")),
		H1(Class("text-lg font-semibold"), g.Text("Share “"+textplain.Title(v.Title)+"”")),
		P(Class("text-sm text-muted"+pw), g.Text(SessionShareIntro)),
		g.If(v.Notice != "", P(g.Attr("role", "status"), Class("rounded-lg bg-danger/15 px-3 py-2 text-sm"+pw), g.Text(v.Notice))),
		sessionShareMadeCard(v.Made, now),
		g.If(v.HostTooOld, P(ID("session-share-host-too-old"), g.Attr("role", "status"), Class("rounded-lg bg-s2 px-3 py-2 text-sm"+pw), g.Text(SessionShareHostTooOld))),
		g.If(!v.HostTooOld, Form(
			Method("post"), Action(v.Action), ID("session-share-new"),
			Class("flex flex-col gap-3 rounded-lg border border-line bg-s1 px-3 py-3"+pw),
			target,
			g.If(!v.FullOffered, Input(Type("hidden"), Name("kind"), Value("read"))),
			g.If(v.FullOffered, FieldSet(Class("flex flex-col gap-2"),
				Legend(Class("text-sm font-semibold"), g.Text("They can")),
				Label(Class("flex items-center gap-2 text-sm"), Input(Type("radio"), Name("kind"), Value("read"), Checked()), g.Text("Watch")),
				Label(Class("flex items-center gap-2 text-sm"), Input(Type("radio"), Name("kind"), Value("full"), g.Attr("aria-describedby", "session-share-full-warning")), g.Text("Watch and type (one person, with an account)")),
				P(ID("session-share-full-warning"), Class("ml-6 rounded-md bg-danger/15 px-2 py-1 text-xs text-fg"), g.Text(SessionShareFullWarning)),
			)),
			hidden("tmux_server", v.TmuxServer),
			FieldSet(Class("flex flex-col gap-2"),
				Legend(Class("text-sm font-semibold"), g.Text("The link works for")),
				g.Group(choices),
			),
			Button(Type("submit"), Class("press min-h-[44px] rounded-lg bg-accent px-3 text-sm font-semibold text-on-accent"), g.Text("Make a link")),
		)),
		H2(Class("text-sm font-semibold"), g.Text("Links that work now")),
		g.If(len(rows) == 0, P(Class("text-sm text-muted"+pw), g.Text("None. A link you make shows here until it stops working."))),
		g.If(len(rows) > 0, Ul(ID("session-share-links"), Class("flex flex-col gap-2"+pw), g.Group(rows))),
		g.If(len(ended) > 0, g.Group{
			H2(Class("text-sm font-semibold"), g.Text(SessionShareEndedHeading)),
			P(Class("text-sm text-muted"+pw), g.Text(SessionShareEndedIntro)),
			Ul(ID("session-share-ended"), Class("flex flex-col gap-2"+pw), g.Group(ended)),
		}),
		g.If(len(gone) > 0, g.Group{
			H2(Class("text-sm font-semibold"), g.Text(SessionShareGoneHeading)),
			P(Class("text-sm text-muted"+pw), g.Text(SessionShareGoneIntro)),
			Ul(ID("session-share-gone"), Class("flex flex-col gap-2"+pw), g.Group(gone)),
		}),
	)
}

// sessionShareMadeCard is the link just made: its sentence, a Copy button,
// and the address itself folded away (it is shown on this answer only).
func sessionShareMadeCard(m *SessionShareMade, now time.Time) g.Node {
	if m == nil {
		return nil
	}
	return Div(
		ID("session-share-made"),
		g.Attr("role", "status"),
		Class("flex flex-col gap-2 rounded-lg border border-line bg-s1 px-3 py-3 "+proseWidth()),
		P(Class("text-sm font-semibold"), g.Text("Your link is ready")),
		P(Class("text-sm"), g.Raw(SessionShareWords(m.Kind, m.Until, now))),
		P(Class("text-xs text-muted"), g.Text("Copy it now: it is shown only once. You can revoke it below.")),
		Button(Type("button"), g.Attr("data-copy", m.URL),
			Class("press min-h-[44px] rounded-lg bg-accent px-3 text-sm font-semibold text-on-accent"),
			g.Text("Copy link")),
		Details(Class("text-xs text-muted"),
			Summary(g.Text("Show the link")),
			Input(Type("text"), ReadOnly(), Value(m.URL), g.Attr("aria-label", "The link"), Class("mt-1 w-full rounded-md bg-s2 px-2 py-1 text-xs text-fg")),
		),
		Script(g.Raw(`(function () {
  var b = document.querySelector('#session-share-made [data-copy]');
  if (!b) return;
  b.addEventListener('click', function () {
    var v = b.getAttribute('data-copy');
    var done = function () { b.textContent = 'Link copied'; };
    if (navigator.clipboard && navigator.clipboard.writeText) navigator.clipboard.writeText(v).then(done, function () {});
  });
})();`)),
	)
}
