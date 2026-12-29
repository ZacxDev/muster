package api

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/coder/websocket"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/mirror"
	"github.com/ZacxDev/muster/internal/sessiontags"
	"github.com/ZacxDev/muster/internal/stepup"
	"github.com/ZacxDev/muster/internal/telemetry"
	"github.com/ZacxDev/muster/internal/ui"
)

// ---------------------------------------------------------------------------
// THE RENDERED VIEW of a mirrored session whose pane runs Claude Code (tunnel
// v2): the page, its transcript socket, and its composer — and the ONE send
// handler behind that composer and the Terminal view's (mirrorSend).
//
// 🔴 NOTHING HERE IS PERSISTED. The socket relays the host's batches, rendered
// to HTML with the agent chat's own components, to the one browser that opened
// it; there is no table and no cache. A reload asks the host again.
//
// 🔴 OWNER-SCOPED EXACTLY LIKE THE TERMINAL: every route resolves the host
// through mirrorEntry (the request principal's hosts only), so another user's
// host 404s, and the plugin keys its own lookup on the same principal.
//
// 🔴 SENDING IS A WRITE INTO THE OPERATOR'S SESSION, AND IT IS GATED THREE
// TIMES HERE BEFORE THE PLUGIN AND THE HOST GATE IT AGAIN: a same-origin
// request (requireOperatorWrite), a host that advertised -interactive, and a
// FRESH SIGN-IN — internal/stepup, the SAME gate on the same clock as an
// interactive terminal attach (mirror.go), not a second notion of "fresh".
// Both send routes run those three in mirrorSend; they differ only in WHICH
// pane the host may paste into (mirror.PasteTarget).
//
// A leading `/` or `!` is pasted as typed (an operator decision): the sender is
// the operator, on a host that opted into -interactive, which is already a
// shell there. Only control characters are refused (mirror.SanitizePaste).
// ---------------------------------------------------------------------------

func (s *Server) registerMirrorViewRoutes(mux Mux) {
	mux.HandleFunc("GET /mirror/view", s.requireSession(s.handleMirrorViewPage))
	mux.HandleFunc("GET /mirror/view/ws", s.requireSession(s.handleMirrorViewWS))
	// An opened subagent card's steps (mirror_subagents.go).
	mux.HandleFunc("GET "+ui.MirrorSubagentPath, s.requireSession(s.handleMirrorSubagent))
	mux.HandleFunc("POST "+ui.MirrorSendPath, s.requireOperatorWrite(s.handleMirrorViewSend))
	// A send that came back from a sign-in as a GET (handleMirrorSendAgain).
	mux.HandleFunc("GET "+ui.MirrorSendPath, s.requireSession(s.handleMirrorViewSendAgain))
	mux.HandleFunc("GET "+ui.MirrorTerminalSendPath, s.requireSession(s.handleMirrorTerminalSendAgain))
	// The plain confirm page's form: a stale send the BROWSER submitted.
	mux.HandleFunc("POST "+mirrorConfirmSendPath, s.requireOperatorWrite(s.handleMirrorConfirmSend))
}

// handleMirrorViewPage is GET /mirror/view?host=…&session=…[&window=…]. An
// entry with no rendered view (a v1 host, an offline one, a pane not running
// Claude Code) goes to its terminal instead, which says why it cannot attach if
// it cannot.
func (s *Server) handleMirrorViewPage(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	// The open's document, phase by phase (open_trace.go).
	op := s.openPhases(r, openViewMirror, openPartDocument, "host", q.Get("host"), "session", q.Get("session"), "window", q.Get("window"))
	outcome := telemetry.ReasonOK
	defer func() { op.finish(outcome) }()
	// The stream's mark, read BEFORE the header's asks badge and the nav's
	// counts are: the badge's live script skips its first re-read when the
	// stream's hello matches it (ui.AttentionLiveScript).
	asksMark := s.streamMark(r.Context())
	h, e, _, redirect, ok := s.mirrorEntry(r.WithContext(op.begin("entry")), q.Get("host"), q.Get("session"), q.Get("window"))
	if !ok {
		outcome = "not_found"
		http.NotFound(w, r)
		return
	}
	if !e.HasRenderedView() {
		outcome = "redirect"
		http.Redirect(w, r, keepNotice(r, mirrorRef(e).TerminalPath()), http.StatusSeeOther)
		return
	}
	if redirect {
		outcome = "redirect"
		http.Redirect(w, r, keepNotice(r, mirrorRef(e).ViewPath()), http.StatusSeeOther)
		return
	}
	// The viewer opened this window (best-effort): its "recently viewed"
	// entry, and its open stop ends (session_viewed.go). Neither on a TEAM
	// host's (team sharing 2b.3; the terminal page says why).
	team := onTeamHost(r)
	vctx := op.begin("visit")
	if !team {
		s.recordMirrorVisit(vctx, h.Host, e.Session, e.Window)
		s.episodeViewedMirror(vctx, r, h, e)
	}
	ctx := op.begin("view")
	v := ui.MirrorViewView{Owner: e.Owner, Host: h.Host, Session: e.Session, Window: e.Window, Title: mirrorTitle(e), Label: e.Label, Qualifier: e.Qualifier, Interactive: h.Interactive,
		SessionName: s.mirrorNameUnlessTeam(r.WithContext(ctx), e), StepUp: s.stepUpView(r), Nonce: newSendNonce(), Dictate: s.dictatePath(), Upload: s.uploadPath(),
		DictateOff: s.dictatePath() == "", UploadOff: s.uploadPath() == "",
		FocusHistory: s.mirrorFocusHistoryPath(e.SessionKey()), DraftUser: draftUser(ctx),
		LiveCopy: e.LiveCopyWarning(),
		// What the retired list's card said: "offline", and the host's note.
		Offline: !h.Online, Note: e.AgentNote}
	// The header's ⓘ: the window's exact tmux target and its codename, its
	// owner's (none on a team host's session, as no name is).
	v.PlaceAddress, v.PlaceAt = placeUnlessTeam(team, e)
	// 🔴 A WINDOW OF A RUNTIME MUSTER ONLY VIEWS (Caps.Send off) has its
	// composer drawn disabled, with no queue; every send is refused again at
	// the hub (lookupAgent) and on the host (the paste guard).
	if rt, ok := e.Spec(); ok && e.AgentView() {
		switch why := mirror.SendBlocked(h, e); {
		case !rt.Caps.Send:
			v.ViewOnly = rt.Kind
			if rt.NoSend != nil {
				v.ViewOnlyWhy = CodexReadOnlyNote
			}
		case why != "":
			// 🔴 A GATED SEND THAT CANNOT GO (opencode: the host did not opt in,
			// or the pane is not launcher-bound) is drawn disabled, saying why,
			// with no queue; the hub and the host refuse it again.
			v.ViewOnly, v.ViewOnlyWhy, v.ViewOnlySetting = rt.Kind, why, mirror.SendOffSetting(h, e)
		default:
			v.Agent = rt.Kind
		}
		// The session the view shows rides every message written on it
		// (ui.AgentSessionField): a gated send goes only while the window
		// still shows it.
		if rt.GatedSend {
			v.AgentSession = e.AgentSession
		}
	}
	// 🔴 A TEAM HOST'S SESSION (team sharing 2b.3) IS WATCHED, AND EVERY
	// EXTRA THAT IS THE VIEWER'S OWN IS LEFT OUT: its composer is drawn
	// disabled to a viewer, and to an operator or a manager it types into
	// the team's window with the team's queue (2b.4); no rename offer or focus
	// history (G4: no focus titles); no chief mode, succession or suggested
	// replies (each would send the transcript to the viewer's own model or
	// chief — G4, D-1113 #10; their routes answer 403 there,
	// mirrorTeamRoutes); no tags or asks block (the viewer's own, keyed by
	// host name). Its preview runs on the TEAM's plugins (2b.3b). Its
	// Attention asks are on the Attention page.
	if team {
		v.FocusHistory = ""
		if teamOperatorOn(r) {
			// An OPERATOR (or a manager) types here (team sharing 2b.4): the
			// composer and the TEAM window's queue, every form naming the
			// team (owner=). No paperclip: an upload is the uploader's own
			// file, and a link to it in a team's session is not the team's.
			if v.ViewOnly == "" {
				v.Queue = s.mirrorComposerQueue(op.begin("queue"), h, e, sendQueueEditing(r))
			}
			v.Upload, v.UploadOff = "", false
			v.Notice, v.NoticeOK = composerNotice(r)
		} else {
			v.TeamNote = MirrorTeamComposerNote
		}
		v.Switcher = s.switcher(op.begin("switcher"), ui.SwitcherCurrent{Mirror: mirrorRef(e)})
		v.HostIcon = s.mirrorHostIcon(op.begin("host_icon"), h.Host)
		v.Nav = ui.NavChrome{Feat: s.shellFeatures(op.begin("nav"))}
		// The TEAM's viewer plugins (team sharing 2b.3b), never the viewer's.
		vp, _ := s.teamViewerPlugins(op.begin("plugins"), e.Owner, e.Window)
		v.Plugins = s.sessionOpenChips(op.begin("pages"), vp, h, e)
		allowSameOriginFrame(w, viewerFrameSrc(vp))
		viewDocument(w)
		op.serverTiming(w)
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		op.begin("render")
		if err := ui.MirrorViewPage(v).Render(w); err != nil {
			outcome = telemetry.ReasonError
			s.logger.Printf("mirror: render team view page: %v", err)
		}
		return
	}
	// The rename offer, when the conversation has moved on from its name.
	v.Drift = s.mirrorDrift(r, e, v.SessionName)
	// The ⋯'s Share entry: the owner's own session only (session_share.go).
	if s.sessionSharesOn() {
		v.Share = sessionSharesPageQuery(e)
	}
	// The composer's chief mode (view_chief.go): a window whose conversation
	// muster can name, for an owner whose chief is on.
	v.Chief = e.SessionKey() != "" && s.viewChiefOffered(op.begin("chief"))
	// Its succession, and the one it continues (succession.go).
	sctx := op.begin("succession")
	v.Succession, v.End = s.proposalsForView(sctx, e)
	if p, ok := s.predecessorForView(sctx, e); ok {
		v.Predecessor = &p
	}

	if v.ViewOnly == "" {
		v.Queue = s.mirrorComposerQueue(op.begin("queue"), h, e, sendQueueEditing(r))
	}
	v.Notice, v.NoticeOK = composerNotice(r)
	// The suggested replies' row (suggest.go): a Claude Code window on an
	// interactive host, while the server has suggestions wired at all.
	ctx = op.begin("suggest")
	v.Suggest = s.suggestPath(ctx, h, e)
	v.SuggestPaused = v.Suggest == "" && s.suggestPaused(ctx, h, e)
	v.HostIcon = s.mirrorHostIcon(op.begin("host_icon"), h.Host)
	// The header's badge of the window's sessions' open attention asks,
	// opening the Asks page filtered to them (attention_asker.go).
	v.Asks, v.AsksSrc = s.askerAsksBadge(op.begin("asks"), askerRef{mirror: ui.MirrorRef{Host: h.Host, Session: e.Session, Window: e.Window}})
	v.AsksMark = asksMark
	v.Nav = ui.NavChrome{Feat: s.shellFeatures(op.begin("nav"))}
	// The session switcher below the composer (ui/switcher.go).
	v.Switcher = s.switcher(op.begin("switcher"), ui.SwitcherCurrent{Mirror: ui.MirrorRef{Host: h.Host, Session: e.Session, Window: e.Window}})
	// The viewer's tags on the tmux session, in the header (ui/session_tags.go).
	v.Tags = s.sessionTagsFor(op.begin("tags"), sessiontags.Target{Host: h.Host, Session: e.Session})
	// The window's Preview button and panel, and the frame-src the panel
	// needs (plugin_chip.go); none and "" while the seam is off.
	vp := s.viewerPlugins(op.begin("plugins"), e.Window)
	v.Plugins = s.sessionOpenChips(op.begin("pages"), vp, h, e)
	allowSameOriginFrame(w, viewerFrameSrc(vp))
	viewDocument(w)
	op.serverTiming(w)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	op.begin("render")
	if err := ui.MirrorViewPage(v).Render(w); err != nil {
		outcome = telemetry.ReasonError
		s.logger.Printf("mirror: render view page: %v", err)
	}
}

// mirrorViewBatch is one socket message: a host batch, rendered.
type mirrorViewBatch struct {
	Type   string        `json:"type"` // "batch"
	Reset  bool          `json:"reset,omitempty"`
	Gen    string        `json:"gen,omitempty"`
	Offset int64         `json:"offset"`
	Busy   bool          `json:"busy"`
	Ops    []ui.MirrorOp `json:"ops"`
	// Index is the transcript's prompt index (mirror.Msg.PromptIndex), bounded
	// again here; absent from a host that predates it.
	Index *ui.MirrorIndex `json:"index,omitempty"`
	// Context is the header's context-usage readout, present only when this
	// batch changed it (ui.MirrorTranscript.TakeContext).
	Context *ui.ContextView `json:"context,omitempty"`
}

// handleMirrorViewWS is the view's socket: ?gen=&offset= resume.
//
// Its open is measured phase by phase up to the first batch written to the
// browser (open_trace.go), and its end is counted by reason
// (metrics.ViewDisconnects) and told to the page as a closed `reason` beside
// the human `message`, so the page can report why it disconnected.
func (s *Server) handleMirrorViewWS(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	s.serveMirrorViewStream(w, r, q.Get("host"), q.Get("session"), q.Get("window"), true)
}

// serveMirrorViewStream is the Rendered view's socket on one window: the
// owner's own (and a team member's) page through handleMirrorViewWS, and a
// session share link's holder (session_share.go) with owned false.
//
// 🔴 owned FALSE LEAVES OUT EVERYTHING THAT IS THE OWNER'S OWN ESTATE: the
// mentions index (it links the names of the owner's OTHER sessions and
// agents), a routed paste's "From …" card (it reads the owner's routes), the
// question cards' nudge, the tool-context ledger the owner's own sockets
// resume from, and the suggested replies (a model call on the owner's key).
// What is left is the window's own transcript, as the host sends it.
func (s *Server) serveMirrorViewStream(w http.ResponseWriter, r *http.Request, host, session, window string, owned bool) {
	if s.ext.Mirror == nil {
		http.NotFound(w, r)
		return
	}
	q := r.URL.Query()
	gen := q.Get("gen")
	offset, _ := strconv.ParseInt(q.Get("offset"), 10, 64)
	op := s.openPhases(r, openViewMirror, openPartStream, "host", host, "session", session, "window", window,
		"resume", strconv.FormatBool(gen != "" && offset > 0))
	since := time.Now()
	if _, _, _, _, ok := s.mirrorEntry(r.WithContext(op.begin("entry")), host, session, window); !ok {
		op.finish("not_found")
		viewEnded(r, openViewMirror, "not_found", since)
		http.NotFound(w, r)
		return
	}

	op.begin("accept")
	c, err := websocket.Accept(w, r, &websocket.AcceptOptions{OriginPatterns: s.wsAllowedOrigins(r)})
	if err != nil {
		op.finish("refused")
		viewEnded(r, openViewMirror, "refused", since)
		s.logger.Printf("mirror: view ws accept: %v", err)
		return
	}
	defer c.CloseNow()
	defer forgetPage(c)
	// The browser sends nothing; CloseRead ends its context when it goes away.
	// 🔴 IT WRAPS THE REQUEST'S CONTEXT, AND THE SHUTDOWN'S IS A CHILD OF IT:
	// CloseRead's reader closes the socket when ITS context ends, so a
	// shutdown that ended that context would close the socket before the page
	// could be told why (shutdownFrame).
	ctx, done, ok := s.terminals.add(socketSettingsOf(r.Context()).viewCloseRead(c, r.Context()))
	if !ok {
		op.finish(telemetry.ReasonShutdown)
		viewEnded(r, openViewMirror, telemetry.ReasonShutdown, since)
		shutdownFrame(c)
		return
	}
	defer done()
	// 🔴 EVERYTHING AFTER THE OPEN RUNS DETACHED from the open's trace: the
	// asks relay, the suggested replies' turn work (database reads, a model
	// call) and every later batch's write. Only the watch itself runs under
	// the open's span, and its spans end at the first batch.
	live := telemetry.Detached(ctx)
	// The page judges the socket alive by hearing from it (ui/live.go): a
	// conversation with nothing new says nothing for minutes, so it beats.
	defer socketHeartbeat(live, s.logger, c)()

	var drawn ui.MirrorTranscript
	// The mentions an assistant's text names are linked (ui/mentions.go),
	// against the sessions and agents that exist as the socket opens.
	if owned {
		drawn.Mentions = s.mentionIndex(live)
	}
	// A reconnect that resumes (gen + offset) draws onto a page that already
	// holds the conversation so far; see ui.MirrorTranscript.Resumed.
	drawn.Resumed = gen != "" && offset > 0
	// A routed paste is drawn as its "From …" card only when muster has it on
	// record for this very window's session (route_answer_cards.go).
	if owned {
		drawn.RoutedPasteOnRecord = func(routeID, text string, at time.Time) bool {
			return s.routedPasteOnRecord(r.WithContext(live), host, session, window, routeID, text, at)
		}
	}
	// Each ask the window's session raised is drawn under its attention_ask
	// call (ask_cards.go): for a session link's holder, read-only
	// (askCardOf). The session's caller keys are read when a card is drawn,
	// so a session restarted in the window still names its asks.
	drawn.AskCard = s.mirrorAskCards(live, func() string {
		if h, _, _, _, ok := s.mirrorEntry(r.WithContext(live), host, session, window); ok {
			return h.Host
		}
		return ""
	}, func() []string {
		if h, e, _, _, ok := s.mirrorEntry(r.WithContext(live), host, session, window); ok {
			return windowAsksQuery(h, e).MirrorSessions
		}
		return nil
	})
	// The tool-context ledger resumes from the checkpoint the socket before
	// this one left at this very place (mirror_ledger.go), so a call still
	// running across the reconnect is attributed when its next turn arrives.
	lkey := ledgerKey{windowOwner(r.Context()), host, session, window}
	if owned && drawn.Resumed {
		if l, routed, ok := s.ledgers.take(lkey, gen, offset); ok {
			drawn.RestoreLedger(l)
			drawn.RestoreRoutedSeen(routed)
		}
	}
	curGen := gen
	// The window's questions changed (mirror_ask.go): tell the page at once,
	// so a question shows here the moment its hook registers it. The page's
	// own poll is the fallback.
	sctx := op.begin("subscribe")
	if h, e, _, _, ok := s.mirrorEntry(r.WithContext(sctx), host, session, window); owned && ok && e.ClaudeSession != "" {
		changed, stop := s.askSubscribe(askWatchKey{windowOwner(r.Context()), h.Host, e.ClaudeSession})
		defer stop()
		safeGo(s.logger, "mirror: tell a rendered view its questions changed", func() {
			for {
				select {
				case <-ctx.Done():
					return
				case <-changed:
					_ = terminalWriteJSON(live, c, map[string]string{"type": "asks"})
				}
			}
		})
	}
	// Suggested replies (suggest.go): this socket's tracker — nil when the
	// window cannot have any — fed every batch, and the page told what its
	// turn ends make of them.
	// None on a team host's session (G4: suggested replies run on the viewer's
	// own key; mirrorTeamRoutes refuses their routes there).
	var sg *suggestSocket
	if owned && !onTeamHost(r) {
		sg = s.suggestSocket(live, r.WithContext(telemetry.Detached(r.Context())), c, host, session, window, drawn.Resumed)
	}
	// What the hub measures of the open (the round trip to the host, the
	// host's own phases) lands here before the first batch is handed on.
	var stats mirror.OpenStats
	// "watch" is the open's phase from here to the first batch: the hub's
	// own spans (mirror.watch and its first_batch child) say where inside it
	// the time went.
	op.begin("watch")
	wctx := mirror.WithOpenStats(ctx, &stats)
	first := true
	err = s.ext.Mirror.WatchWindow(wctx, host, session, window, gen, offset, func(m mirror.Msg) error {
		if m.Reset {
			drawn.Reset()
		}
		// After the batch is written: the page has drawn the reply its
		// suggestions answer before it hears of them.
		defer sg.observe(m)
		if first {
			op.begin("render")
		}
		// A host that reports subagents says so before it draws an Agent call
		// (the Reset batch, a resume's marker): those calls are then cards.
		if m.SubagentList {
			drawn.Subagents = true
		}
		b := mirrorViewBatch{Type: "batch", Reset: m.Reset, Gen: m.Gen, Offset: m.Offset, Busy: m.Busy, Ops: drawn.Ops(m.Events)}
		if m.SubagentList && len(m.Subagents) > 0 {
			b.Ops = append(b.Ops, drawn.SubagentOps(m.Subagents)...)
		}
		// What Claude Code has queued itself (ui/cc_queued.go): the whole list,
		// redrawn when it changed.
		if m.QueuedList {
			b.Ops = append(b.Ops, drawn.QueuedOps(m.Queued)...)
		}
		// The calls a Codex session is running now (ui/running_calls.go).
		if m.RunningList {
			b.Ops = append(b.Ops, drawn.RunningOps(m.Running)...)
		}
		// After Ops: Ops is what records the usage TakeContext reports — and
		// a runtime's own report (opencode's, beside its events) after it.
		drawn.SetAgentContext(m.Context)
		b.Context = drawn.TakeContext()
		if m.Gen != "" {
			curGen = m.Gen
		}
		if owned {
			s.ledgers.put(lkey, curGen, m.Offset, drawn.Ledger(), drawn.RoutedSeen())
		}
		if m.PromptIndex {
			refs, dropped := mirror.BoundPrompts(m.Prompts)
			b.Index = ui.NewMirrorIndex(refs, m.PromptsMore+dropped)
		}
		if !first {
			return writeToPage(live, c, b)
		}
		first = false
		op.begin("write")
		werr := writeToPage(live, c, b)
		outcome := map[bool]string{true: telemetry.ReasonOK, false: telemetry.ReasonClientLeft}[werr == nil]
		op.finish(outcome, append(hubFields(&stats), "ops", strconv.Itoa(len(b.Ops)), "reset", strconv.FormatBool(m.Reset))...)
		// The open is over: its span ends here, whatever the socket does next.
		telemetry.OpenDone(r, outcome)
		return werr
	})
	reason := streamEndReason(ctx, c, err)
	viewEnded(r, openViewMirror, reason, since)
	op.finish(reason, hubFields(&stats)...)
	switch reason {
	case telemetry.ReasonShutdown:
		shutdownFrame(c)
		return
	case telemetry.ReasonTimeout:
		// A page alive and not reading: the connection is closed already
		// (the timed-out write closed it), so it is told nothing — but the
		// log says so, whatever the context says by now.
		s.logger.Printf("mirror: view %s/%s: the page stopped reading (a write to it timed out): %v", host, session, err)
		return
	case telemetry.ReasonClientLeft:
		// The page left (its own close, or a write that found it gone): no
		// frame to a page that is not there, and no error line for a browser
		// leaving.
		return
	}
	if ctx.Err() != nil {
		return
	}
	if err != nil && !mirror.IsAttachRefusal(err) {
		s.logger.Printf("mirror: view %s/%s: %v", host, session, err)
	}
	// The exact error is an admin's (setup); anyone else's frame carries none.
	msg, detail := viewErrorWords(err, wordsHost(r.Context(), host), authz.IsAdmin(r.Context()))
	_ = terminalWriteJSON(ctx, c, map[string]string{"type": "error", "message": msg, "detail": detail, "reason": reason})
	_ = c.Close(websocket.StatusNormalClosure, "view ended")
}

// wordsHost is the computer's name a plain error line may say: host, or ""
// ("this computer") for a session link's holder, who is never told the
// owner's host names.
func wordsHost(ctx context.Context, host string) string {
	if p, _ := authz.From(ctx); p.Via == authz.ViaSessionLink {
		return ""
	}
	return host
}

// viewErrorWords is a Rendered view's error frame's two texts: the plain line
// the page shows (mirror.PlainWords, host the window's computer) and the exact
// error behind its ⓘ — only when setup (the viewer is an admin:
// ui.Features.Setup), "" otherwise. The page never shows err's own text.
func viewErrorWords(err error, host string, setup bool) (msg, detail string) {
	switch {
	case err == nil:
		return "The view ended.", ""
	case mirror.IsAttachRefusal(err):
		msg = mirror.PlainWords(err, host)
	default:
		msg = MirrorViewEndedPlain
	}
	if setup {
		detail = err.Error()
	}
	return msg, detail
}

// MirrorViewEndedPlain is what a Rendered view that ended on an error it has
// no words for says; the error itself is its ⓘ.
const MirrorViewEndedPlain = "The view stopped unexpectedly. Reconnect to carry on."

// refuseStale answers a send whose sign-in is not fresh: 403, the gate's own
// text, and a header the page reads to ask "Confirm it's you" and retry.
func refuseStale(w http.ResponseWriter) {
	w.Header().Set("X-Muster-Step-Up", "required")
	http.Error(w, stepup.ErrStale.Error(), http.StatusForbidden)
}

// mirrorSendTimeout bounds one send end to end (the host confirms the paste).
const mirrorSendTimeout = 50 * time.Second

// handleMirrorViewSend is POST /mirror/view/send (host, session, window,
// text): paste the text into the window's CLAUDE pane, the way ccd hands an
// agent a prompt — and only into a pane that runs Claude Code.
func (s *Server) handleMirrorViewSend(w http.ResponseWriter, r *http.Request) {
	s.mirrorSend(w, r, mirror.PasteClaude)
}

// handleMirrorTerminalSend is POST /mirror/terminal/send (host, session,
// window, text): paste the text into the window's ACTIVE pane, whatever runs in
// it — the Terminal view's composer, for a session with no rendered view (a
// shell, another TUI) as much as for one with.
func (s *Server) handleMirrorTerminalSend(w http.ResponseWriter, r *http.Request) {
	s.mirrorSend(w, r, mirror.PasteActivePane)
}

// SendAgainHeader is ui.SendAgainHeader: one spelling, which the composer's
// script reads.
const SendAgainHeader = ui.SendAgainHeader

// MirrorSendUnconfirmedRepeat answers a send whose nonce was already handed
// to the host and never confirmed: it may be in the conversation already.
const MirrorSendUnconfirmedRepeat = "Not sent again: the first try may already have been submitted, and muster never repeats it on its own. Check the conversation; to send it anyway, use Send again."

// MirrorSendUnconfirmed answers a send the host never confirmed.
const MirrorSendUnconfirmed = "May have been sent: muster handed it to the host, which did not confirm it. Check the conversation before sending again; to send it anyway, use Send again."

// errUnconfirmedRepeat: the same message, by its nonce, after a delivery the
// host never confirmed (MirrorSendUnconfirmedRepeat). Nothing was sent.
var errUnconfirmedRepeat = errors.New(MirrorSendUnconfirmedRepeat)

// MirrorSendEmpty answers a send with no text: 400, said rather than dropped.
const MirrorSendEmpty = "nothing to send: type a message first"

// The plain confirm page's route, and the values of its `kind` field: which of
// the two sends is waiting.
const (
	mirrorConfirmSendPath = "/mirror/confirm-send"
	mirrorSendKindView    = "view"
	mirrorSendKindTerm    = "terminal"
)

// mirrorSendKind is target as the confirm page's `kind` field.
func mirrorSendKind(target mirror.PasteTarget) string {
	if target == mirror.PasteClaude {
		return mirrorSendKindView
	}
	return mirrorSendKindTerm
}

// mirrorSendPage is where the browser is sent back to after a send to e at
// target (window as the request named it, "" for the session's active one),
// carrying notice ("" for none): the view the send came from.
//
// 🔴 NOT FOR A GUEST: a guest reaches none of the mirror's pages (guestRoutes;
// refuseGuestElsewhere answers them 404), so theirs is the page of the shared
// session they typed from (sharedSessionPath of the grant on that window), or
// their shared sessions when no such grant is found. That page shows no
// notice, so a guest's carries none. EVERY back link and redirect of a send
// goes through here.
func (s *Server) mirrorSendPage(ctx context.Context, e mirror.SessionView, window string, target mirror.PasteTarget, notice string) string {
	if p, _ := authz.From(ctx); p.Guest {
		return s.guestSendPage(ctx, e, window)
	}
	path := mirrorRef(e).TerminalPath()
	if target == mirror.PasteClaude {
		path = mirrorRef(e).ViewPath()
	}
	if notice == "" {
		return path
	}
	return withNotice(path, notice)
}

// guestSendPage is a guest's mirrorSendPage: the shared session page of their
// grant on e's owner's host, session and window (matched as mirrorGrantGate
// matches it), else their shared sessions.
func (s *Server) guestSendPage(ctx context.Context, e mirror.SessionView, window string) string {
	if s.ext.SessionShares == nil {
		return sharedPath
	}
	grants, err := s.ext.SessionShares.MyGrantsOn(ctx, e.Owner)
	if err != nil {
		s.logger.Printf("session share: read a guest's grants for a send's way back: %v", err)
		return sharedPath
	}
	for _, g := range grants {
		if g.Host == e.Host && g.Session == e.Session && g.Window == window {
			return sharedSessionPath(g.ID)
		}
	}
	return sharedPath
}

// mirrorPending is one send as it arrived.
type mirrorPending struct {
	e      mirror.SessionView // the address the request named (mirrorEntry)
	window string             // as the request named it; "" = the session's active window
	text   string
	nonce  string
	target mirror.PasteTarget
	// nav: the BROWSER submitted the form (see composer.go).
	nav bool
	// again: the person's explicit "Send again" (form field again=1) of a
	// message that may have landed (sendNonces.hold).
	again bool
	// agentSession is the agent session the page's view showed when the
	// message was written (form field agent_session, ui.AgentSessionField):
	// a gated send goes only while the window still shows it
	// (mirror.ShownSession). "" for none (an older page, a Claude window).
	agentSession string
}

// refuse answers a send that is not delivered: to the composer's script the
// status and the reason, to the browser a redirect back to the view with the
// notice code.
func (s *Server) mirrorRefuse(w http.ResponseWriter, r *http.Request, p mirrorPending, status int, msg, notice string) {
	stepup.Abandon(r.Context()) // a refusal slides nothing, even as a redirect
	if p.nav {
		http.Redirect(w, r, s.mirrorSendPage(r.Context(), p.e, p.window, p.target, notice), http.StatusSeeOther)
		return
	}
	http.Error(w, msg, status)
}

// mirrorStepUpPage answers a browser-submitted send whose sign-in is stale: the
// plain confirm page, carrying the send in hidden fields.
func (s *Server) mirrorStepUpPage(ctx context.Context, w http.ResponseWriter, p mirrorPending, problem string) {
	fields := append([]ui.ComposerField{{Name: "kind", Value: mirrorSendKind(p.target)}}, mirrorSendFields(p, p.nonce)...)
	if p.again {
		fields = append(fields, ui.ComposerField{Name: ui.SendAgainField, Value: "1"})
	}
	formDocument(w)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	// The team (owner=) rides the action's query: only the query aims a
	// request at a team window (mirrorTeamGate).
	if err := ui.StepUpFormPage(ui.StepUpFormView{Action: ownerQuery(mirrorConfirmSendPath, p.e.Owner), Fields: fields,
		BackHref: s.mirrorSendPage(ctx, p.e, p.window, p.target, ""), Window: stepup.WindowText(), Error: problem, Brand: s.uiBrand(ctx)}).Render(w); err != nil {
		s.logger.Printf("mirror: render confirm page: %v", err)
	}
}

// mirrorSendFields is a send's address, text and nonce, as a form carries them.
func mirrorSendFields(p mirrorPending, nonce string) []ui.ComposerField {
	fields := []ui.ComposerField{{Name: "host", Value: p.e.Host}, {Name: "session", Value: p.e.Session}}
	if p.window != "" {
		fields = append(fields, ui.ComposerField{Name: "window", Value: p.window})
	}
	fields = append(fields, ui.ComposerField{Name: "text", Value: p.text}, ui.ComposerField{Name: "nonce", Value: nonce})
	if p.agentSession != "" {
		fields = append(fields, ui.ComposerField{Name: ui.AgentSessionField, Value: p.agentSession})
	}
	return fields
}

// shownSessionField is the request's agent_session field (ui.AgentSessionField)
// when it is a session id the wire carries, else "".
func shownSessionField(r *http.Request) string {
	if v := r.PostFormValue(ui.AgentSessionField); mirror.ValidAgentSession(v) {
		return v
	}
	return ""
}

// mirrorSendPath is the send route of a target's composer.
func mirrorSendPath(target mirror.PasteTarget) string {
	if target == mirror.PasteActivePane {
		return ui.MirrorTerminalSendPath
	}
	return ui.MirrorSendPath
}

// mirrorSendForm reads a send's form: its address, resolved against the
// principal's hosts, and its text. ok is false when it answered already (the
// plugin off, a body too large, or an address that is not the principal's —
// 404, never a 403 that would say "this exists").
func (s *Server) mirrorSendForm(w http.ResponseWriter, r *http.Request, target mirror.PasteTarget) (h mirror.HostView, p mirrorPending, ok bool) {
	if s.ext.Mirror == nil {
		http.NotFound(w, r)
		return h, p, false
	}
	r.Body = http.MaxBytesReader(w, r.Body, mirror.MaxPaste*4)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "the message is too large", http.StatusRequestEntityTooLarge)
		return h, p, false
	}
	window := r.PostFormValue("window")
	h, e, _, _, found := s.mirrorEntry(r, r.PostFormValue("host"), r.PostFormValue("session"), window)
	if !found {
		http.NotFound(w, r)
		return h, p, false
	}
	return h, mirrorPending{e: e, window: window, text: r.PostFormValue("text"), nonce: r.PostFormValue("nonce"),
		target: target, nav: isDocumentNavigation(r), again: r.PostFormValue(ui.SendAgainField) == "1",
		agentSession: shownSessionField(r)}, true
}

// mirrorSend is BOTH send routes: paste the text into a pane of the window and
// press Enter. To the composer's script: 204 on success, otherwise a status
// and the reason as plain text, which it shows inline. To a form the browser
// submitted: a redirect back to the view (composer.go).
//
// 🔴 THE GATES ARE HERE ONCE, FOR BOTH ROUTES, IN THIS ORDER: the plugin on;
// the host is the request principal's (else 404 — never a 403 that would say
// "this exists"); the host advertised -interactive (409); the sign-in is fresh
// (403 + X-Muster-Step-Up, which the page answers with "Confirm it's you" and a
// retry of the same text — or, for a browser-submitted form, the plain confirm
// page). Only then is the text looked at. The plugin checks the last two again
// on its own.
func (s *Server) mirrorSend(w http.ResponseWriter, r *http.Request, target mirror.PasteTarget) {
	h, p, ok := s.mirrorSendForm(w, r, target)
	if !ok {
		return
	}
	if !h.Interactive {
		s.mirrorRefuse(w, r, p, http.StatusConflict, noticeText(noticeReadOnly, h.Host), noticeReadOnly)
		return
	}
	if !stepup.Admit(r.Context(), s.stepUpNow()) {
		if p.nav {
			s.mirrorStepUpPage(r.Context(), w, p, "")
			return
		}
		refuseStale(w)
		return
	}
	s.mirrorDeliver(r.Context(), w, r, p)
}

// handleMirrorConfirmSend is POST /mirror/confirm-send: the plain confirm
// page's form — the password again, and the send that was waiting. A right
// password replaces the session with a freshly signed-in one (the SAME check
// and throttle as the dialog's route: stepUpWithPassword) and the send is then
// delivered, in this request; a wrong one shows the page again, saying so.
//
// 🔴 THE SEND IS FRESH BECAUSE THIS REQUEST JUST CONFIRMED, AND ONLY THEN. The
// request arrived with a stale session, so the gate is given the sign-in time
// of the session the confirm minted — whose cookies are on this very response —
// and nothing else: a wrong password delivers nothing, and every other gate
// (the host is the principal's, -interactive, the plugin's own) runs as for any
// send.
func (s *Server) handleMirrorConfirmSend(w http.ResponseWriter, r *http.Request) {
	if s.ext.Mirror == nil {
		http.NotFound(w, r)
		return
	}
	// The kind is read before the form is otherwise looked at: it decides the
	// target mirrorSendForm resolves for.
	r.Body = http.MaxBytesReader(w, r.Body, mirror.MaxPaste*4)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "the message is too large", http.StatusRequestEntityTooLarge)
		return
	}
	var target mirror.PasteTarget
	switch r.PostFormValue("kind") {
	case mirrorSendKindView:
		target = mirror.PasteClaude
	case mirrorSendKindTerm:
		target = mirror.PasteActivePane
	default:
		http.Error(w, "unknown kind of send", http.StatusBadRequest)
		return
	}
	h, p, ok := s.mirrorSendForm(w, r, target)
	if !ok {
		return
	}
	// The page is only ever the browser's: its result is a page or a redirect.
	p.nav = true
	if !h.Interactive {
		s.mirrorRefuse(w, r, p, http.StatusConflict, noticeText(noticeReadOnly, h.Host), noticeReadOnly)
		return
	}
	// PostForm, never Form: a password in the URL would be in the access log.
	o := s.stepUpWithPassword(w, r, r.PostForm.Get("password"))
	if o.Error != "" {
		s.mirrorStepUpPage(r.Context(), w, p, o.Error)
		return
	}
	s.mirrorDeliver(stepup.WithAuthTime(r.Context(), o.At), w, r, p)
}

// handleMirrorViewSendAgain and handleMirrorTerminalSendAgain are GET on the
// two send routes. Nothing in this app links there: it is where a POST lands
// that was sent through a sign-in at a forward-auth edge and came back as a GET
// with no body (ui.ComposerView's action carries the address in its query for
// exactly this). The browser is sent back to the view, told the message was not
// sent.
func (s *Server) handleMirrorViewSendAgain(w http.ResponseWriter, r *http.Request) {
	s.mirrorSendAgain(w, r, mirror.PasteClaude)
}

func (s *Server) handleMirrorTerminalSendAgain(w http.ResponseWriter, r *http.Request) {
	s.mirrorSendAgain(w, r, mirror.PasteActivePane)
}

func (s *Server) mirrorSendAgain(w http.ResponseWriter, r *http.Request, target mirror.PasteTarget) {
	q := r.URL.Query()
	_, e, _, _, ok := s.mirrorEntry(r, q.Get("host"), q.Get("session"), q.Get("window"))
	if !ok {
		// Not the principal's host: not found, like its pages.
		http.NotFound(w, r)
		return
	}
	http.Redirect(w, r, s.mirrorSendPage(r.Context(), e, q.Get("window"), target, noticeAgain), http.StatusSeeOther)
}

// mirrorDeliver pastes p's text and answers. ctx carries the sign-in time the
// plugin's own freshness gate reads: the request's, or a just-confirmed one.
func (s *Server) mirrorDeliver(ctx context.Context, w http.ResponseWriter, r *http.Request, p mirrorPending) {
	host, session := p.e.Host, p.e.Session
	if strings.TrimSpace(p.text) == "" {
		s.mirrorRefuse(w, r, p, http.StatusBadRequest, MirrorSendEmpty, noticeEmpty)
		return
	}
	sent := func() {
		if p.nav {
			http.Redirect(w, r, s.mirrorSendPage(r.Context(), p.e, p.window, p.target, noticeSent), http.StatusSeeOther)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
	repeat, err := s.mirrorSendHeld(ctx, p)
	if repeat {
		s.logger.Printf("mirror: a repeat of a message to %s/%s%s was not sent again", host, session, p.window)
		sent()
		return
	}
	if err != nil {
		if errors.Is(err, mirror.ErrStepUpRequired) {
			// The plugin's own check of the same gate (it does not rely on the
			// one above): the same answer.
			if p.nav {
				s.mirrorStepUpPage(r.Context(), w, p, "")
				return
			}
			refuseStale(w)
			return
		}
		if errors.Is(err, errUnconfirmedRepeat) && p.nav {
			s.heldRefusal(r.Context(), w, true, ownerQuery(mirrorSendPath(p.target), p.e.Owner), mirrorSendFields(p, newSendNonce()), p.text, "Send again", s.mirrorSendPage(r.Context(), p.e, p.window, p.target, ""))
			return
		}
		// msg is what the composer's script shows inline: a case's own words,
		// else its notice's (plain: the operator rule; the exact error is in
		// the log line below, never on the page).
		status, notice, msg := http.StatusBadGateway, noticeFailed, ""
		var pr *mirror.PasteRefusedError
		// 🔴 A send that MAY have landed offers "Send again" (a new nonce): the
		// same nonce is never delivered again (claim's nonceUnconfirmed).
		if errors.Is(err, errUnconfirmedRepeat) || errors.Is(err, mirror.ErrPasteUnconfirmed) {
			w.Header().Set(SendAgainHeader, "1")
		}
		switch {
		case errors.Is(err, errUnconfirmedRepeat):
			status, notice, msg = http.StatusConflict, noticeUnconfirmedRepeat, MirrorSendUnconfirmedRepeat
		case errors.Is(err, mirror.ErrPasteUnconfirmed):
			status, notice, msg = http.StatusBadGateway, noticeUnconfirmed, MirrorSendUnconfirmed
		case errors.As(err, &pr) && claudeGuardNotices[pr.Refusal] != "":
			// The Claude prompt guard (the hub's or the host's): its own words.
			// Waiting is "nothing was typed"; pasted-not-submitted is said as
			// such, never as "not sent".
			status, notice, msg = http.StatusConflict, claudeGuardNotices[pr.Refusal], pr.Why
		case mirror.PasteGuardRefusal(err) != "":
			// The host's paste guard: its own words, without this
			// side's "the host refused the message:" in front, and a notice
			// code that says the same when the browser posted the form.
			var pr *mirror.PasteRefusedError
			errors.As(err, &pr)
			status, notice, msg = http.StatusConflict, pasteGuardNotices[pr.Refusal], pr.Why
		case errors.Is(err, mirror.ErrOpenCodeNotIdle):
			// The hub's idle gate for opencode: its own words.
			// Its own words (busy, or waiting on the person) when it is the
			// hub's *OpenCodeNotIdleError — plain text, never the wrapped
			// error's; else the notice's.
			status, notice = http.StatusConflict, noticeOpenCodeNotIdle
			var ni *mirror.OpenCodeNotIdleError
			if errors.As(err, &ni) {
				msg = ni.Error()
			}
		case errors.Is(err, mirror.ErrBadPaste):
			status, notice = http.StatusBadRequest, noticeBadText
		case errors.Is(err, mirror.ErrInteractiveRefused):
			status, notice = http.StatusConflict, noticeReadOnly
		case errors.Is(err, mirror.ErrNotClaude), errors.Is(err, mirror.ErrNoRenderedView):
			status, notice = http.StatusConflict, noticeNotClaude
		case errors.Is(err, mirror.ErrSessionGone):
			status, notice = http.StatusConflict, noticeGone
		case errors.Is(err, mirror.ErrWindowGone):
			status, notice = http.StatusConflict, noticeWindowGone
		case errors.Is(err, mirror.ErrPanePasteUnsupported):
			status, notice = http.StatusConflict, noticeUpgrade
		case errors.Is(err, mirror.ErrHostOffline):
			status, notice = http.StatusServiceUnavailable, noticeOffline
		}
		if msg == "" && notice == noticeFailed && errors.As(err, &pr) && pr.Why != "" {
			// A host's refusal muster has no code for: the host's own words
			// for the person, without this side's "mirror: the host refused
			// the message:" in front.
			msg = pr.Why
		}
		if msg == "" {
			msg = noticeText(notice, host)
		}
		s.logger.Printf("mirror: send to %s/%s%s refused: %v", host, session, p.window, err)
		s.mirrorRefuse(w, r, p, status, msg, notice)
		return
	}
	s.logger.Printf("mirror: sent a message to %s/%s%s", host, session, p.window)
	// The operator wrote to the session: its open asks are answered here.
	s.mirrorAddressed(ctx, host, p.e, p.target, p.text, 0)
	sent()
}

// heldDestKey names where a message goes, for sendNonces.hold: the host, the
// session, the window (as resolved: a queued message's Target.Window, a
// Send's entry) and the pane it is pasted into.
func heldDestKey(host, session, window string, target mirror.PasteTarget) string {
	return strconv.Quote(host) + "|" + strconv.Quote(session) + "|" + strconv.Quote(window) + "|" + strconv.Itoa(int(target))
}

// isHeldFor reports whether text to that destination, by ctx's owner, may
// already have landed and is not this request's explicit "Send again" (again).
// 🔴 EVERY WAY A PERSON SENDS ASKS THIS: Send (mirrorSendHeld), Queue
// (sendQueueAdd) and a queued row's Send now (sendQueueSendNow). Any one of
// them left out is a second delivery from a copy of the page that never saw
// the offer (audit #275 round 1, Y1: Queue and Send now).
func (s *Server) isHeldFor(ctx context.Context, host, session, window string, target mirror.PasteTarget, text string, again bool) bool {
	return !again && s.sends.isHeld(windowOwner(ctx), heldDestKey(host, session, window, target), text)
}

// settleHeld records how a delivery of text ended for the hold: one that may
// have landed is held, a confirmed one releases it. Every delivery passes
// here — a Send's, a Send now's and the dispatcher's (sendQueueDeliver) — so a
// may-have-landed queued message is held like a Send's.
func (s *Server) settleHeld(ctx context.Context, host, session, window string, target mirror.PasteTarget, text, key string, err error) {
	owner, dest := windowOwner(ctx), heldDestKey(host, session, window, target)
	switch {
	case err == nil:
		s.sends.release(owner, dest, text)
	case errors.Is(err, mirror.ErrPasteUnconfirmed):
		s.sends.hold(owner, dest, text, key)
	case mirror.PasteGuardRefusal(err) == mirror.PasteRefusalOpenCodeConflict:
		// opencode holds the key's message id in ANOTHER session (the pane was
		// started on another session since): that first try did not land
		// here, and a Send again under the same key would be refused the same
		// way until the hold expired. Released: the next send is a new message.
		s.sends.release(owner, dest, text)
	}
}

// messageKey is the key a Send of text to that destination is sent under
// (mirror.MessageKey: a gated send's message id is derived from it). 🔴 ONLY
// THE PERSON'S EXPLICIT "Send again" (again) of a message that MAY have
// landed (held) reuses its first try's key — so it posts the same opencode
// message id and lands at most once. Any other send, a queued message's above
// all, is its own message under its own nonce: reusing the held key there
// would make opencode answer it with the earlier message's record, and a
// distinct message would be reported Sent and never delivered.
func (s *Server) messageKey(ctx context.Context, host, session, window string, target mirror.PasteTarget, text, nonce string, again bool) string {
	if !again {
		return nonce
	}
	if k := s.sends.heldKey(windowOwner(ctx), heldDestKey(host, session, window, target), text); k != "" {
		return k
	}
	return nonce
}

// sendAgainPage answers a browser-submitted send (no script ran) that was
// refused because the same message may already have been delivered: 409 and
// a page whose one form is the "Send again" the composer's script would have
// drawn (ui.SendAgainPage). no-store: it carries the message.
func (s *Server) sendAgainPage(ctx context.Context, w http.ResponseWriter, v ui.SendAgainView) {
	v.Brand = s.uiBrand(ctx)
	formDocument(w)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusConflict)
	if err := ui.SendAgainPage(v).Render(w); err != nil {
		s.logger.Printf("send again: render page: %v", err)
	}
}

// heldRefusal answers a send refused by the hold (isHeldFor): to the script
// 409, the reason and SendAgainHeader (it offers Send again); to a form the
// browser submitted, sendAgainPage posting the same to action with fields.
func (s *Server) heldRefusal(ctx context.Context, w http.ResponseWriter, nav bool, action string, fields []ui.ComposerField, text, button, back string) {
	if nav {
		s.sendAgainPage(ctx, w, ui.SendAgainView{Action: action, Fields: fields, Why: MirrorSendUnconfirmedRepeat, Text: text, Button: button, BackHref: back})
		return
	}
	w.Header().Set(SendAgainHeader, "1")
	http.Error(w, MirrorSendUnconfirmedRepeat, http.StatusConflict)
}

// mirrorSendHeld is a person's send (mirrorDeliver) through mirrorPaste, with
// the hold on a message that may have landed (sendNonces.hold): a plain send
// of the SAME text to the same place is refused like a repeat of its nonce
// (errUnconfirmedRepeat, which offers "Send again"), under any nonce, until
// the person sends it again explicitly or a send of it is confirmed.
func (s *Server) mirrorSendHeld(ctx context.Context, p mirrorPending) (repeat bool, err error) {
	if s.isHeldFor(ctx, p.e.Host, p.e.Session, p.e.Window, p.target, p.text, p.again) {
		return false, errUnconfirmedRepeat
	}
	key := s.messageKey(ctx, p.e.Host, p.e.Session, p.e.Window, p.target, p.text, p.nonce, p.again)
	repeat, err = s.mirrorPaste(ctx, p.e.Host, p.e.Session, p.window, p.text, p.nonce, p.target, mirror.MessageKey(key), mirror.ShownSession(p.agentSession))
	if !repeat {
		s.settleHeld(ctx, p.e.Host, p.e.Session, p.e.Window, p.target, p.text, key, err)
	}
	return repeat, err
}

// mirrorPaste is the DELIVERY itself — what a person's Send (mirrorDeliver) and
// a queued message (sendQueueToMirror) both run once their gates have passed:
// the nonce claim, the bounded paste, and the claim's settlement. repeat is a
// nonce already delivered, which is not pasted again. ctx carries the principal
// whose host it is and the sign-in time the plugin's own freshness gate reads.
//
// 🔴 THE SAME MESSAGE TWICE IS DELIVERED ONCE (sendNonces): the composer's
// script hands a send whose answer was lost to the browser's own submit, and
// the first may have been pasted.
//
// 🔴 EVERY PASTE THAT MAY HAVE LANDED HOLDS THE SEND QUEUE FOR ITS TURN. The
// hub records the window's status time at the paste (mirror's turns.go), and
// this records it on the window's open queue rows too (sendQueueNotePaste), so
// a queued message waits for the turn a person's own Send started — across a
// restart as well.
//
// opts go to the plugin's PasteWindow (a queued message's mirror.ExpectTurn).
// The window id the plugin resolved is what the queue rows are stamped for, so
// a Send to the session's ACTIVE window (window "") holds that window's queue
// too.
func (s *Server) mirrorPaste(ctx context.Context, host, session, window, text, nonce string, target mirror.PasteTarget, opts ...mirror.PasteOption) (repeat bool, err error) {
	resolved := window
	opts = append(opts, mirror.ReportWindow(&resolved))
	repeat, err = s.mirrorPasteOnce(ctx, host, session, window, text, nonce, target, opts...)
	if !repeat && (err == nil || errors.Is(err, mirror.ErrPasteUnconfirmed) || mirror.ClaudePastedRefusal(err)) {
		s.sendQueueNotePaste(ctx, host, session, resolved)
	}
	return repeat, err
}

func (s *Server) mirrorPasteOnce(ctx context.Context, host, session, window, text, nonce string, target mirror.PasteTarget, opts ...mirror.PasteOption) (repeat bool, err error) {
	st, finish := s.sends.claim(windowOwner(ctx), nonce, text)
	switch st {
	case nonceRepeat:
		return true, nil
	case nonceUnconfirmed:
		return false, errUnconfirmedRepeat
	}
	pctx, cancel := context.WithTimeout(ctx, mirrorSendTimeout)
	defer cancel()
	// window == "" is the session's active window (mirror.Hub.PasteWindow).
	err = s.ext.Mirror.PasteWindow(pctx, host, session, window, text, target, opts...)
	switch {
	case err == nil:
		finish(nonceDelivered)
	case errors.Is(err, mirror.ErrPasteUnconfirmed):
		// 🔴 KEPT, NOT RELEASED: it may be in the conversation already, and
		// the composer keeps this nonce until the person asks to Send again.
		finish(nonceMaybe)
	default:
		finish(nonceFailed)
	}
	return false, err
}

// placeUnlessTeam is what the Rendered view header's ⓘ holds: the tmux target
// (mirror.WhereTarget: "tmux fern:1 @ atlas") and the window's place, whose
// codename leads its sheet (ui.SessionPlaceSheet) — neither on a team host's
// session. Withheld TOGETHER, in one place: an unlabelled window's codename
// IS its tmux address ("fern:1@atlas"), so a sheet given one but not the
// other would show the team's address after all.
func placeUnlessTeam(team bool, e mirror.SessionView) (string, mirror.Place) {
	if team {
		return "", mirror.Place{}
	}
	return e.WhereTarget(), e.Place()
}
