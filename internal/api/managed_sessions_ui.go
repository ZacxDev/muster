package api

import (
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/managed"
	"github.com/ZacxDev/muster/internal/mirror"
	"github.com/ZacxDev/muster/internal/stepup"
	"github.com/ZacxDev/muster/internal/ui"
)

// ---------------------------------------------------------------------------
// MANAGED SESSIONS' PAGES (docs/managed-sessions.md): the owner's settings page
// for one of their own sessions, the list, and the presses on them.
//
// 🔴 WHO MAY TURN IT ON: a person signed in in a browser, on their OWN session
// (managedTarget: never a team's, another user's or one a host does not list),
// from muster's own origin, with a recent sign-in (managedSaveGate,
// managedResumeGate: requireFreshSignIn, the rule for typing into that
// session). There is no other door: no tool, token or phone credential reaches
// Store.Save or Store.Resume (TestOnlyTheOwnersPagesTurnManagingOn).
//
// Pause and Turn off need the session cookie alone: they only ever send less.
//
// 🔴 A LINK MAY FILL THE FORM IN, NEVER SUBMIT IT. prompt, gap and daily in the
// query are drawn in the form under a line that says someone else filled them
// in; a GET changes nothing.
// ---------------------------------------------------------------------------

// The refusals of a stale sign-in, and the dialog's sentence.
const (
	ManagedStepUp       = "Keeping a session going needs a recent sign-in. Confirm it's you, then press it again."
	ManagedKeyChanged   = "This window holds another conversation than when you opened the page. Check it, then turn it on again."
	managedBodyMax      = 64 << 10
	managedHistoryShown = 20
)

// ManagedStepUpWhy is the confirm dialog's sentence.
func ManagedStepUpWhy() string {
	return "Keeping a session going lets muster type into it, so it needs a sign-in from the last " + stepup.WindowText() + "."
}

var (
	managedSaveGate = freshGate{route: "POST " + ui.ManagedPath, refusal: ManagedStepUp, why: ManagedStepUpWhy,
		page: func(s *Server, w http.ResponseWriter, r *http.Request, msg string) {
			r.Body = http.MaxBytesReader(w, r.Body, managedBodyMax)
			_ = r.ParseForm()
			s.renderManaged(w, r, http.StatusForbidden, managedForm{posted: true, problem: msg})
		}}
	managedResumeGate = freshGate{route: "POST " + ui.ManagedPath + "/{id}/resume", refusal: ManagedStepUp, why: ManagedStepUpWhy,
		page: func(s *Server, w http.ResponseWriter, r *http.Request, msg string) {
			s.renderManagedList(w, r, http.StatusForbidden, msg)
		}}
)

func (s *Server) registerManagedRoutes(mux Mux) {
	mux.HandleFunc("GET "+ui.ManagedPath, s.requireSession(s.handleManagedPage))
	mux.HandleFunc("GET "+ui.ManagedLinePath, s.requireSession(s.handleManagedLine))
	mux.HandleFunc(managedSaveGate.route, s.requireOperatorWrite(s.requireFreshSignIn(s.handleManagedSave, managedSaveGate)))
	mux.HandleFunc(managedResumeGate.route, s.requireOperatorWrite(s.requireFreshSignIn(s.handleManagedResume, managedResumeGate)))
	mux.HandleFunc("POST "+ui.ManagedPath+"/{id}/pause", s.requireOperatorWrite(s.handleManagedPause))
	mux.HandleFunc("POST "+ui.ManagedPath+"/{id}/off", s.requireOperatorWrite(s.handleManagedOff))
}

// managedGaps is what the page offers between two prompts.
var managedGaps = []ui.ManagedChoice{{Minutes: 30, Words: "30 minutes"}, {Minutes: 60, Words: "1 hour"}, {Minutes: 120, Words: "2 hours"},
	{Minutes: 240, Words: "4 hours"}, {Minutes: 480, Words: "8 hours"}, {Minutes: 720, Words: "12 hours"}, {Minutes: 1440, Words: "1 day"}}

// managedTarget is the owner's window a request names (host, session, window)
// and the conversation in it. Only the principal's OWN window (owner= is
// refused), and only one its host lists.
func (s *Server) managedTarget(r *http.Request) (h mirror.HostView, w mirror.Window, e mirror.SessionView, ok bool) {
	if p, in := authz.From(r.Context()); !s.managedOn() || !in || p.Team || p.Guest || mirrorOwnerParam(r) != "" {
		return h, w, e, false
	}
	window := r.FormValue("window")
	h, e, listed, _, found := s.mirrorEntry(r, r.FormValue("host"), r.FormValue("session"), window)
	if !found || !listed || (window != "" && e.Window != window) || e.Owner != 0 {
		return h, w, e, false
	}
	for _, x := range h.Windows {
		if x.Session == e.Session && x.ID == e.Window {
			return h, x, e, true
		}
	}
	return h, w, e, false
}

// managedStateNow is where managed session m stands, as its owner reads it.
func (s *Server) managedStateNow(r *http.Request, read managedRead, m managed.Session) (*ui.ManagedState, bool) {
	n, err := s.managedNow(r.Context(), read, m)
	if err != nil {
		s.logger.Printf("managed sessions: %d: %v", m.ID, err)
		return &ui.ManagedState{ID: m.ID, Paused: m.Status == managed.Paused, Line: "Its state could not be read just now"}, false
	}
	v, _ := s.managedNote.Load(m.ID)
	note, _ := v.(string)
	return &ui.ManagedState{ID: m.ID, Paused: m.Status == managed.Paused, Line: m.Line(n.hold, n.until, read.now, note)}, n.found
}

// managedForView is the line on window e's own page, nil when it is not
// managed, and the ⋯ entry's page, "" where managing is not offered.
func (s *Server) managedForView(r *http.Request, e mirror.SessionView) (*ui.ManagedState, string) {
	key := e.SessionKey()
	if !s.managedOn() || key == "" || e.Owner != 0 {
		return nil, ""
	}
	href := ui.ManagedHref(mirrorRef(e))
	m, ok, err := s.ext.Managed.Current(r.Context(), key)
	if err != nil {
		s.logger.Printf("managed sessions: read %s's: %v", key, err)
	}
	if !ok {
		return nil, href
	}
	st, _ := s.managedStateNow(r, s.managedReadNow(r.Context()), m)
	return st, href
}

// handleManagedPage is GET /managed-sessions: one session's page, or with no
// session named the list.
func (s *Server) handleManagedPage(w http.ResponseWriter, r *http.Request) {
	if r.URL.Query().Get("host") == "" {
		s.renderManagedList(w, r, http.StatusOK, s.managedFlash(r))
		return
	}
	s.renderManaged(w, r, http.StatusOK, managedForm{done: s.managedFlash(r)})
}

// managedFlash is what the caller's last press did, said once.
func (s *Server) managedFlash(r *http.Request) string {
	v, _ := s.managedSaid.LoadAndDelete(requestOwner(r.Context()))
	said, _ := v.(string)
	return said
}

// What a press did (managedFlash).
const (
	managedSaved     = "Saved."
	managedTurnedOff = "Turned off. Nothing more is sent to that session."
)

// managedForm is how the settings page is drawn again.
type managedForm struct {
	// posted: the form's own values are kept as they were typed.
	posted        bool
	problem, done string
}

func (s *Server) renderManaged(w http.ResponseWriter, r *http.Request, status int, f managedForm) {
	h, win, e, ok := s.managedTarget(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	ctx, key := r.Context(), e.SessionKey()
	ref := mirrorRef(e)
	v := ui.ManagedPage{Title: s.mirrorWindowName(ctx, e), Back: ref.ViewPath(), Host: e.Host, Session: e.Session, Window: e.Window, Key: key,
		Refusal: s.managedRefusal(ctx, h, win), Gap: int(managed.DefaultGap / time.Minute), Daily: managed.DefaultDaily, Gaps: managedGaps,
		DailyMax: managed.MaxDaily, PromptMax: managed.MaxPromptRunes, Problem: f.problem, Done: f.done, Now: s.now()}
	if !e.HasRenderedView() {
		v.Back = ref.TerminalPath()
	}
	m, on, err := s.ext.Managed.Current(ctx, key)
	if err == nil && !on {
		// What was saved for the conversation this window held before.
		var old managed.Session
		var had bool
		if old, had, err = s.ext.Managed.PromptAt(ctx, managed.Place{Host: e.Host, TmuxSession: e.Session, Window: e.Window}); err == nil && had {
			v.Prompt, v.Gap, v.Daily, v.Offered = old.Prompt, int(old.Gap/time.Minute), old.Daily, old.Key != key
		}
	}
	if err == nil && on {
		v.Prompt, v.Gap, v.Daily = m.Prompt, int(m.Gap/time.Minute), m.Daily
		v.State, _ = s.managedStateNow(r, s.managedReadNow(ctx), m)
		var rounds []managed.Round
		rounds, err = s.ext.Managed.Rounds(ctx, m.ID, managedHistoryShown)
		for _, x := range rounds {
			row := ui.ManagedRound{At: x.DecidedAt, Words: x.Words(), Line: firstNonBlank(x.Line, x.Detail)}
			if !x.SentAt.IsZero() {
				row.At = x.SentAt
			}
			v.Rounds = append(v.Rounds, row)
		}
	}
	if err != nil {
		s.logger.Printf("managed sessions: page: %v", err)
		http.Error(w, "this page could not be read just now; retry shortly", http.StatusServiceUnavailable)
		return
	}
	src := r.URL.Query()
	if f.posted {
		src = r.PostForm
	}
	if src.Has("prompt") || src.Has("gap") || src.Has("daily") {
		if src.Has("prompt") {
			v.Prompt = src.Get("prompt")
		}
		if n, err := strconv.Atoi(src.Get("gap")); err == nil && n > 0 {
			v.Gap = n
		}
		if n, err := strconv.Atoi(src.Get("daily")); err == nil && n > 0 {
			v.Daily = n
		}
		v.Offered, v.Prefilled = false, !f.posted
		if v.Prefilled && on {
			// 🔴 A LINK NEVER STANDS IN FOR WHAT IS ON: the page shows the prompt
			// that is sent today beside the one the link proposes.
			v.Current = &ui.ManagedCurrent{Prompt: m.Prompt, Gap: int(m.Gap / time.Minute), Daily: m.Daily}
		}
		if managed.HasHidden(v.Prompt) && v.Problem == "" {
			v.Problem = managed.ErrHidden.Error()
		}
	}
	s.writeManaged(w, r, status, ui.ManagedLabel, func(b *strings.Builder) error { return ui.ManagedMain(v).Render(b) })
}

func (s *Server) writeManaged(w http.ResponseWriter, r *http.Request, status int, title string, draw func(*strings.Builder) error) {
	var inner strings.Builder
	if err := draw(&inner); err != nil {
		s.logger.Printf("managed sessions: render: %v", err)
		http.Error(w, "the page could not be drawn", http.StatusInternalServerError)
		return
	}
	inner.WriteString(s.stepUpFormsHTML(r, ManagedStepUpWhy()))
	s.writeNavDocument(w, r, status, title, "", true, inner.String())
}

func (s *Server) renderManagedList(w http.ResponseWriter, r *http.Request, status int, said string) {
	if p, in := authz.From(r.Context()); !s.managedOn() || !in || p.Team || p.Guest {
		http.NotFound(w, r)
		return
	}
	list, err := s.ext.Managed.List(r.Context())
	if err != nil {
		s.logger.Printf("managed sessions: list: %v", err)
		http.Error(w, "your managed sessions could not be read just now; retry shortly", http.StatusServiceUnavailable)
		return
	}
	read := s.managedReadNow(r.Context())
	names := s.focusIndex(r.Context())
	var rows []ui.ManagedListRow
	for _, m := range list {
		st, _ := s.managedStateNow(r, read, m)
		row := ui.ManagedListRow{State: *st, Title: names.humanMirrorName(m.Key)}
		if h, win, ok := managedWindow(read.hosts, m.Key); ok {
			row.Href = ui.ManagedHref(ui.MirrorRef{Host: h.Host, Session: win.Session, Window: win.ID})
			if row.Title == "" {
				if e, found := h.Find(win.Session, win.ID); found {
					row.Title = e.DisplayTitle()
				}
			}
		}
		if row.Title == "" {
			row.Title = "A closed session"
		}
		rows = append(rows, row)
	}
	s.writeManaged(w, r, status, "Managed sessions", func(b *strings.Builder) error {
		return ui.ManagedListMain(rows, said).Render(b)
	})
}

// handleManagedLine is GET /managed-sessions/line: the session page's line,
// redrawn; empty once it is no longer managed.
func (s *Server) handleManagedLine(w http.ResponseWriter, r *http.Request) {
	_, _, e, ok := s.managedTarget(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	st, _ := s.managedForView(r, e)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	if st == nil {
		return
	}
	if err := ui.ManagedStrip(mirrorRef(e), st).Render(w); err != nil {
		s.logger.Printf("managed sessions: render the line: %v", err)
	}
}

// managedStreakNow is the idle stretch of the conversation key now, "" when it
// is not idle: what the owner saw when they pressed Save or Resume.
func (s *Server) managedStreakNow(r *http.Request, key string) string {
	h, w, ok := managedWindow(s.ext.Mirror.Hosts(r.Context()), key)
	if !ok {
		return ""
	}
	k, runtime := stateWindowKey(w)
	c, _ := s.windowStallFact(r.Context(), h, w, k, runtime, s.now())
	if c.Status != mirror.StatusIdle {
		return ""
	}
	return c.StreakKey
}

// handleManagedSave is POST /managed-sessions: turn it on, or change it. Behind
// requireFreshSignIn.
func (s *Server) handleManagedSave(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, managedBodyMax)
	if err := r.ParseForm(); err != nil {
		stepup.Abandon(r.Context())
		http.Error(w, "the request is too large", http.StatusRequestEntityTooLarge)
		return
	}
	h, win, e, ok := s.managedTarget(r)
	if !ok {
		stepup.Abandon(r.Context())
		http.NotFound(w, r)
		return
	}
	refuse := func(status int, why string) {
		stepup.Abandon(r.Context())
		s.renderManaged(w, r, status, managedForm{posted: true, problem: why})
	}
	key := e.SessionKey()
	if why := s.managedRefusal(r.Context(), h, win); why != "" {
		refuse(http.StatusConflict, "") // the page says why in place of the form
		return
	}
	// 🔴 THE CONVERSATION THE OWNER SAW: the form carries the one its page was
	// drawn for, so a /clear in between never gets the old one's prompt.
	if r.PostFormValue("key") != key {
		refuse(http.StatusConflict, ManagedKeyChanged)
		return
	}
	gap, _ := strconv.Atoi(r.PostFormValue("gap"))
	daily, _ := strconv.Atoi(r.PostFormValue("daily"))
	set, err := managed.Settings{Prompt: r.PostFormValue("prompt"), Gap: time.Duration(min(max(gap, 0), 1<<20)) * time.Minute, Daily: daily,
		Zone: r.PostFormValue("tz")}.Check(s.ext.ManagedZone)
	if err != nil {
		refuse(http.StatusBadRequest, err.Error())
		return
	}
	if _, err := mirror.SanitizePaste(managed.PasteText(set.Prompt)); err != nil {
		refuse(http.StatusBadRequest, "This prompt holds characters that can't be typed into a session.")
		return
	}
	at, fresh := stepup.GateStamp(r.Context(), s.stepUpNow())
	if !fresh {
		refuse(http.StatusForbidden, ManagedStepUp)
		return
	}
	old, had, _ := s.ext.Managed.Current(r.Context(), key)
	m, err := s.ext.Managed.Save(r.Context(), key, managed.Place{Host: e.Host, TmuxSession: e.Session, Window: e.Window}, set, at, s.managedStreakNow(r, key))
	if err != nil {
		s.logger.Printf("managed sessions: save %s: %v", key, err)
		stepup.Abandon(r.Context())
		http.Error(w, "that could not be saved just now; retry shortly", http.StatusServiceUnavailable)
		return
	}
	if had {
		s.dropManagedNotice(r.Context(), old)
	}
	s.logger.Printf("managed sessions: %d: saved by its owner", m.ID)
	s.managedSaid.Store(requestOwner(r.Context()), managedSaved)
	http.Redirect(w, r, ui.ManagedHref(mirrorRef(e)), http.StatusSeeOther)
}

// managedNamed is the caller's managed session a press names ({id}); it has
// answered when ok is false. Another user's is not found (row-level security).
func (s *Server) managedNamed(w http.ResponseWriter, r *http.Request) (managed.Session, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if p, in := authz.From(r.Context()); err != nil || id <= 0 || !s.managedOn() || !in || p.Team || p.Guest {
		http.NotFound(w, r)
		return managed.Session{}, false
	}
	r.Body = http.MaxBytesReader(w, r.Body, managedBodyMax)
	m, err := s.ext.Managed.Get(r.Context(), id)
	if errors.Is(err, managed.ErrNotFound) || (err == nil && (m.Owner != requestOwner(r.Context()) || !m.EndedAt.IsZero())) {
		http.NotFound(w, r)
		return managed.Session{}, false
	}
	if err != nil {
		s.logger.Printf("managed sessions: read %d: %v", id, err)
		http.Error(w, "that could not be read just now; retry shortly", http.StatusServiceUnavailable)
		return managed.Session{}, false
	}
	return m, true
}

// managedBack sends the press back to where it was made (the form's "from").
func (s *Server) managedBack(w http.ResponseWriter, r *http.Request, m managed.Session, said string) {
	ref := ui.MirrorRef{Host: m.Host, Session: m.TmuxSession, Window: m.Window}
	to := ui.ManagedPath
	_, _, open := managedWindow(s.ext.Mirror.Hosts(r.Context()), m.Key)
	switch from := r.PostFormValue("from"); {
	case !open:
		// No window holds it now: the list, which still names it.
	case from == ui.ManagedFromSession:
		to, said = ref.ViewPath(), "" // the session's own line says it
	case from == ui.ManagedFromPage:
		to = ui.ManagedHref(ref)
	}
	if said != "" {
		s.managedSaid.Store(requestOwner(r.Context()), said)
	}
	http.Redirect(w, r, to, http.StatusSeeOther)
}

// managedAct is one press on managed session m: act, its notice withdrawn, and
// back.
func (s *Server) managedAct(w http.ResponseWriter, r *http.Request, said string, act func(managed.Session) error) {
	m, ok := s.managedNamed(w, r)
	if !ok {
		stepup.Abandon(r.Context())
		return
	}
	if err := act(m); err != nil && !errors.Is(err, managed.ErrNotFound) {
		s.logger.Printf("managed sessions: %d: %v", m.ID, err)
		stepup.Abandon(r.Context())
		http.Error(w, "that could not be done just now; retry shortly", http.StatusServiceUnavailable)
		return
	}
	s.dropManagedNotice(r.Context(), m)
	s.managedBack(w, r, m, said)
}

// handleManagedResume is POST /managed-sessions/{id}/resume. Behind
// requireFreshSignIn.
func (s *Server) handleManagedResume(w http.ResponseWriter, r *http.Request) {
	at, fresh := stepup.GateStamp(r.Context(), s.stepUpNow())
	if !fresh {
		s.renderManagedList(w, r, http.StatusForbidden, ManagedStepUp)
		return
	}
	s.managedAct(w, r, "", func(m managed.Session) error {
		_, err := s.ext.Managed.Resume(r.Context(), m.ID, at, s.managedStreakNow(r, m.Key))
		return err
	})
}

// handleManagedPause is POST /managed-sessions/{id}/pause.
func (s *Server) handleManagedPause(w http.ResponseWriter, r *http.Request) {
	s.managedAct(w, r, "", func(m managed.Session) error {
		_, err := s.ext.Managed.Pause(r.Context(), m.ID, managed.PauseOwner, "")
		return err
	})
}

// handleManagedOff is POST /managed-sessions/{id}/off.
func (s *Server) handleManagedOff(w http.ResponseWriter, r *http.Request) {
	s.managedAct(w, r, managedTurnedOff, func(m managed.Session) error {
		_, err := s.ext.Managed.End(r.Context(), m.ID)
		return err
	})
}
