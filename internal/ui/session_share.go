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
				Meta(Name("referrer"), Content("no-referrer")),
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
				),
				P(
					ID("share-note"),
					Class("border-b border-line px-3 py-2 text-xs text-muted"),
					g.Text(SessionLinkReadNote+" "), g.Raw(PlainWhenHTML("until ", v.Until, now)), g.Text("."),
				),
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
					Div(ID("share-term"), g.Attr("data-ws", v.TerminalWS), g.Attr("aria-label", "Screen"), Class("h-full w-full")),
				)),
				Script(g.Raw(plainWhenJS)),
				g.If(v.ViewWS != "", g.Group{
					mirrorViewScript(),
					floatingMenuScript(),
					toolGroupScript(),
					bubbleClampScript(),
					subagentCardScript(),
				}),
				g.If(v.TerminalWS != "", Script(g.Raw(sessionLinkTerminalJS))),
				Script(g.Raw(sessionLinkEndJS)),
				// Every document's: the worker and its update toast.
				pwaChrome(),
			),
		),
	)
}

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
  var term = new window.Terminal({ convertEol: false, disableStdin: true, cursorBlink: false, scrollback: 5000 });
  var fit = window.FitAddon ? new window.FitAddon.FitAddon() : null;
  if (fit) term.loadAddon(fit);
  term.open(host);
  if (fit) { try { fit.fit(); } catch (e) {} }
  var delay = 1000;
  function connect() {
    var url = (location.protocol === 'https:' ? 'wss:' : 'ws:') + '//' + location.host + host.getAttribute('data-ws') +
      '?cols=' + term.cols + '&rows=' + term.rows;
    var ws = new WebSocket(url);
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

// SessionShareRow is one live link on the Share page.
type SessionShareRow struct {
	ID       int64
	Kind     string
	Until    time.Time
	Opened   bool
	Watching int
	Revoke   string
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
	// SessionShareIntro heads the Share page.
	SessionShareIntro = "Make a link that lets someone outside your team watch this session: what's on its screen and everything it has said so far. They don't need an account."
	// SessionShareHostTooOld is what the Share page says, in place of its
	// form, for a window whose computer runs an older muster-mirror.
	SessionShareHostTooOld = "This computer's muster-mirror is too old to share a session from. Update muster-mirror on it, then come back here to make a link."
	// SessionShareWindowChanged is the Share page's answer to a form drawn
	// before the window's tmux server changed (a tmux restart).
	SessionShareWindowChanged = "This window changed since you opened this page. Open Share again."
)

// SessionShareWords is the plain sentence for a link of kind until until, as
// HTML (the time is drawn in the reader's zone).
func SessionShareWords(kind string, until, now time.Time) string {
	return html.EscapeString(SessionShareReadWords) + " " + PlainWhenHTML("until ", until, now) + "."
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
		state := "Not opened yet"
		switch {
		case l.Watching == 1:
			state = "Someone is watching now"
		case l.Watching > 1:
			state = strconv.Itoa(l.Watching) + " people are watching now"
		case l.Opened:
			state = "Opened, nobody watching now"
		}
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
	var choices []g.Node
	for _, c := range v.Choices {
		choices = append(choices, Label(Class("flex items-center gap-2 text-sm"),
			Input(Type("radio"), Name("lifetime"), Value(c.Value), g.If(c.Value == v.Default, Checked())),
			g.Text(c.Words)))
	}
	return Div(
		ID("session-shares"),
		Class("flex flex-col gap-4"),
		A(Href(v.Back), Class("text-xs text-muted"), g.Text("← Back to the session")),
		H1(Class("text-lg font-semibold"), g.Text("Share “"+textplain.Title(v.Title)+"”")),
		P(Class("text-sm text-muted"), g.Text(SessionShareIntro)),
		g.If(v.Notice != "", P(g.Attr("role", "status"), Class("rounded-lg bg-danger/15 px-3 py-2 text-sm"), g.Text(v.Notice))),
		sessionShareMadeCard(v.Made, now),
		g.If(v.HostTooOld, P(ID("session-share-host-too-old"), g.Attr("role", "status"), Class("rounded-lg bg-s2 px-3 py-2 text-sm"), g.Text(SessionShareHostTooOld))),
		g.If(!v.HostTooOld, Form(
			Method("post"), Action(v.Action), ID("session-share-new"),
			Class("flex flex-col gap-3 rounded-lg border border-line bg-s1 px-3 py-3"),
			target,
			Input(Type("hidden"), Name("kind"), Value("read")),
			hidden("tmux_server", v.TmuxServer),
			FieldSet(Class("flex flex-col gap-2"),
				Legend(Class("text-sm font-semibold"), g.Text("The link works for")),
				g.Group(choices),
			),
			Button(Type("submit"), Class("press min-h-[44px] rounded-lg bg-accent px-3 text-sm font-semibold text-on-accent"), g.Text("Make a link")),
		)),
		H2(Class("text-sm font-semibold"), g.Text("Links that work now")),
		g.If(len(rows) == 0, P(Class("text-sm text-muted"), g.Text("None. A link you make shows here until it stops working."))),
		g.If(len(rows) > 0, Ul(ID("session-share-links"), Class("flex flex-col gap-2"), g.Group(rows))),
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
		Class("flex flex-col gap-2 rounded-lg border border-line bg-s1 px-3 py-3"),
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
