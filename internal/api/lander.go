package api

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/auth"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/github"
	"github.com/ZacxDev/muster/internal/githubapp"
	"github.com/ZacxDev/muster/internal/lander"
	"github.com/ZacxDev/muster/internal/landverdict"
	"github.com/ZacxDev/muster/internal/officership"
	"github.com/ZacxDev/muster/internal/pages"
	"github.com/ZacxDev/muster/internal/sessionwake"
)

// ---------------------------------------------------------------------------
// THE LANDER, BOUND TO muster (docs/lander.md, docs/design/lander.md): the one
// merge queue that changes a repository's main version. The queue is
// internal/lander's; this file gives it its GitHub App, its owner, its voice
// and its doors.
//
//	GET  /api/lander                        the queue
//	GET  /api/lander/changes/{pr}           one pull request's newest request
//	POST /api/lander/changes                ask for one to be landed
//	POST /api/lander/changes/{pr}/hold      hold it
//	POST /api/lander/stop                   stop everything
//	POST /api/lander/reviews/claim          a review run takes the next review
//	POST /api/lander/reviews/{id}/verdict   and answers it
//	GET  /lander, POST /lander/do           the owner's page (lander_page.go)
//	POST /lander/allow                      its buttons that let something through
//
// 🔴 IT BELONGS TO THE OPERATOR (user 1), whose repository it lands on; anyone
// else gets 404 on every route.
//
// 🔴 A TOKEN CAN ONLY SLOW IT DOWN. Asking, holding and stopping are open to
// the operator's own tokens, which agents hold too, and a stop made with one is
// told to the owner at once. Starting it, letting a held change go, overruling
// a reviewer, allowing a change to the checks and confirming the protecting
// rule are the browser's alone, after a fresh sign-in (POST /lander/allow,
// landerAllowGate): an agent that drives the signed-in browser has none.
//
// 🔴 A REVIEW NEEDS ITS OWN KEY besides the token (MUSTER_LANDER_REVIEW_KEY), so
// a session holding the operator's token cannot answer a review of its own
// change.
// ---------------------------------------------------------------------------

// LanderInterval is how often the queue takes a pass.
const LanderInterval = time.Minute

// landerPassLimit bounds one pass: less than the lease it holds.
const landerPassLimit = lander.LeaseTTL - 30*time.Second

// LanderConfig is what EnableLander needs.
type LanderConfig struct {
	lander.Config
	// AppKey is the Lander's own GitHub App's private key, and OwnerID the
	// numeric id of the account that owns the repository.
	AppKey  *rsa.PrivateKey
	OwnerID int64
	// ReviewKey is what a review run presents.
	ReviewKey string
	// GitHub replaces the App (tests).
	GitHub lander.GitHub
}

type landerRuntime struct {
	cfg    LanderConfig
	gh     lander.GitHub
	store  *lander.PG
	engine *lander.Engine
	now    func() time.Time
	// kick asks RunLander for a pass now, for news that is not to wait.
	kick chan struct{}
}

// kickNow asks for a pass now, so that its owner is told at once.
func (l *landerRuntime) kickNow() {
	select {
	case l.kick <- struct{}{}:
	default: // one is asked for already
	}
}

// EnableLander turns the Lander on over store.
func (s *Server) EnableLander(cfg LanderConfig, store *lander.PG) error {
	if len(cfg.ReviewKey) < 32 {
		return errors.New("the review key is at least 32 characters")
	}
	gh := cfg.GitHub
	if gh == nil {
		account, _, _ := strings.Cut(cfg.Repo, "/")
		app, err := githubapp.New(githubapp.Config{AppID: cfg.AppID, PrivateKey: cfg.AppKey, Logger: s.logger,
			Accounts: []githubapp.Account{{Login: account, ID: cfg.OwnerID}}})
		if err != nil {
			return err
		}
		gh = &officership.REST{Base: strings.TrimRight(github.APIBaseURL(), "/"), Repo: cfg.Repo,
			Token: func(ctx context.Context) (string, error) { return app.OwnToken(ctx, cfg.Repo) }, Slug: app.Slug, Created: app.CreatedAt, Thrift: &officership.Thrift{}, Owners: cfg.Owners()}
	}
	// An organization's repository without owner_logins does not start. When
	// GitHub cannot be asked now, the engine sees it in its first pass.
	actx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if o, err := gh.Access(actx); err != nil {
		s.logger.Printf("lander: the repository could not be read at start: %v", err)
	} else if o.Organization && len(cfg.OwnerLogins) == 0 {
		return lander.ErrNobody
	}
	rt := &landerRuntime{cfg: cfg, gh: gh, store: store, now: time.Now, kick: make(chan struct{}, 1)}
	rt.engine = &lander.Engine{Cfg: cfg.Config, GH: gh, Store: store, Tell: landerVoice{s}, Holder: landerHolder(), Now: func() time.Time { return rt.now() },
		Logf: s.logger.Printf, Publish: s.publishScoreboard}
	s.lander = rt
	return nil
}

// landerHolder names this process: a restart is another holder, which waits
// for the lease of the one before it.
func landerHolder() string {
	host, _ := os.Hostname()
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return fmt.Sprintf("%.100s/%d/%s", host, os.Getpid(), hex.EncodeToString(b))
}

func (s *Server) landerOn() bool { return s.lander != nil }

// landerPrincipal acts as the operator, whose rows the Lander's are.
func (s *Server) landerPrincipal(ctx context.Context) context.Context { return authz.Operator(ctx) }

// RunLander takes a pass every interval until ctx ends. Returns at once while
// the Lander is off. Every replica runs it; one leads (lander.Store.Lead).
func (s *Server) RunLander(ctx context.Context, interval time.Duration) {
	if !s.landerOn() {
		return
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		s.landerPass(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-s.lander.kick:
		}
	}
}

func (s *Server) landerPass(ctx context.Context) {
	pctx, cancel := context.WithTimeout(s.landerPrincipal(ctx), landerPassLimit)
	defer cancel()
	if err := s.lander.engine.Tick(pctx); err != nil && ctx.Err() == nil {
		s.logger.Printf("lander: this pass stopped: %v", err)
	}
}

// landerVoice is how the queue tells people.
type landerVoice struct{ s *Server }

// TellOwner files a notice on the owner's Asks page. It is pushed when
// something is wrong or needs them, a reviewer's refused sign-in too; a slow
// reviewer is only listed. A question about a change has no deadline: it stays
// until SettleOwner takes it back, or a newer one about the change replaces it.
func (v landerVoice) TellOwner(ctx context.Context, e lander.Event) error {
	s := v.s
	if s.ext.Attention == nil {
		s.logger.Printf("lander: its owner should know, and this server has no attention store: %s", e.Text)
		return nil
	}
	n := attention.New{Asker: attention.Asker{System: true, Label: landerNoticeLabel}, Question: e.Text, Notice: true}
	if id := e.Change(); id > 0 {
		n.SubjectKey, n.StaysOpen = landerAbout(id), true
		if err := v.takeBack(ctx, func(about string) bool { return about == n.SubjectKey }); err != nil {
			return err
		}
	} else if e.Kind == lander.EventLet {
		n.SubjectKey = landerAboutLet
	}
	a, err := s.ext.Attention.Create(s.attentionPrincipal(ctx, authz.OperatorUserID), n)
	if err != nil {
		return err
	}
	if e.Kind == lander.EventReview && e.Detail != landverdict.SignIn {
		s.attentionChanged(a.Owner, attentionAskKey(a.ID))
		return nil
	}
	s.askFiled(a)
	return nil
}

// What a Lander's notice is about (attention.New.SubjectKey).
const (
	landerAboutChange = "lander:change:" // and the change's id: it waits for the owner
	landerAboutLet    = "lander:let"     // what was let through: a report
)

func landerAbout(change int64) string { return landerAboutChange + strconv.FormatInt(change, 10) }

// SettleOwner closes the questions about changes that no longer need the owner.
func (v landerVoice) SettleOwner(ctx context.Context, needs []int64) error {
	if v.s.ext.Attention == nil {
		return nil
	}
	return v.takeBack(ctx, func(about string) bool {
		return !slices.ContainsFunc(needs, func(id int64) bool { return about == landerAbout(id) })
	})
}

// takeBack closes the Lander's open questions whose SubjectKey over picks. Its
// other notices, and one from before questions named their change, are left.
func (v landerVoice) takeBack(ctx context.Context, over func(about string) bool) error {
	octx := v.s.attentionPrincipal(ctx, authz.OperatorUserID)
	open, err := v.s.ext.Attention.Open(octx)
	if err != nil {
		return err
	}
	var errs []error
	for _, a := range open {
		if a.Owner != authz.OperatorUserID || a.Kind != attention.KindNotice || !a.Asker.System || a.Asker.Label != landerNoticeLabel ||
			!strings.HasPrefix(a.SubjectKey, landerAboutChange) || !over(a.SubjectKey) {
			continue
		}
		if _, err := v.s.cancelAsk(attention.WithCancelActor(octx, attention.CancelledBySystem), a.ID); err != nil && !errors.Is(err, attention.ErrNotOpen) {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// TellAsker tells the session that asked how its change ended. A change asked
// for from a command line, or by a session no machine shows any more, has
// nobody to tell: its state is on the page and in land_status.
func (v landerVoice) TellAsker(ctx context.Context, c lander.Change) error {
	if c.AskHost != "" && c.AskSession != "" {
		v.s.fileWake(ctx, authz.OperatorUserID, sessionwake.New{Kind: sessionwake.KindChangeOutcome, Component: landerWord(c.Outcome(), c.HeadSHA), Count: c.PR, Host: c.AskHost, Session: c.AskSession})
	}
	return nil
}

// TellWait tells the session that asked that its change waits.
func (v landerVoice) TellWait(ctx context.Context, c lander.Change, what string) error {
	if c.AskHost != "" && c.AskSession != "" {
		v.s.fileWake(ctx, authz.OperatorUserID, sessionwake.New{Kind: sessionwake.KindChangeOutcome, Component: landerWord(what, c.HeadSHA), Count: c.PR, Host: c.AskHost, Session: c.AskSession})
	}
	return nil
}

// landerWord is a change_outcome wake's component: the outcome's word and the
// commit the request was for. landerWordOf takes it apart; one filed before the
// commit was in it has none.
func landerWord(outcome, sha string) string { return outcome + "_" + sha }

func landerWordOf(component string) (outcome, sha string) {
	outcome, sha, _ = strings.Cut(component, "_")
	return outcome, sha
}

// landerNoticeOld is why w, a line about a change, may not be sent any more: a
// newer request for the pull request, or this one in another state (Current). ""
// when it may. 🔴 ASKED WHEN IT IS SENT, not only when it is queued: a session is
// told once it is idle, which may be long after.
func (s *Server) landerNoticeOld(ctx context.Context, w sessionwake.Wake) (string, error) {
	if w.Kind != sessionwake.KindChangeOutcome || !s.landerOn() {
		return "", nil
	}
	c, err := s.lander.store.Latest(ctx, w.Count)
	if errors.Is(err, lander.ErrNotFound) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if word, sha := landerWordOf(w.Component); !c.Current(word, sha, s.lander.now()) {
		return SendQueueWakeOld, nil
	}
	return "", nil
}

// landerOutcomeLine is what a session reads about pull request pr, asked to be
// landed at commit sha (renderWake). Muster's words only: the reason may hold a reviewer's,
// so it is read with land_status.
func landerOutcomeLine(outcome string, pr int, sha string) string {
	n := "#" + strconv.Itoa(pr)
	if sha != "" {
		n += fmt.Sprintf(" (commit %.12s)", sha)
	}
	why := " Read why with land_status{pr: " + strconv.Itoa(pr) + "}"
	again := ", fix it, push, and call land_request again."
	switch outcome {
	case lander.WaitHeld:
		return n + ", which this session asked the Lander to land, is on hold until its owner lets it go on." + why + ". Do not push to get around that: a new commit is held too."
	case lander.WaitsLong:
		return n + ", which this session asked the Lander to land, has waited a day for the same thing." + why + ", and see whether it is yours to fix."
	case "landed":
		return "the Lander landed " + n + ", which this session asked for."
	case "would-land":
		return "the Lander is only practising: " + n + ", which this session asked for, passed everything and would have landed. Nothing was merged."
	case "moved":
		return n + " has a new commit, so the request this session made to land it has ended. Call land_request again for the commit it is at now."
	case "gone":
		return n + " was merged or closed another way, or taken back, so the request this session made to land it has ended."
	case "needs-owner":
		return n + ", which this session asked the Lander to land, needs its owner's decision now. They were told." + why + "."
	case "rejected-" + lander.KindChecks:
		return "the Lander did not land " + n + ": a test failed." + why + again
	case "rejected-" + lander.KindReview:
		return "the Lander did not land " + n + ": a reviewer found a problem." + why + again
	case "rejected-" + lander.KindConflict:
		return "the Lander did not land " + n + ": it conflicts with the main branch. Merge that into it, push, and call land_request again."
	case "rejected-" + lander.KindSize:
		return "the Lander did not land " + n + ": it is too large to be reviewed. Split it into smaller pull requests and ask for each."
	case "rejected-" + lander.KindOwner:
		return "you turned " + n + " down, which this session asked the Lander to land."
	}
	return "the request this session made to land " + n + " has ended." + why + "."
}

// landerScoreboardCreator makes the scoreboard's page. Its host is no name a
// machine can have (mirror.ValidHost), so no session's page tools reach it.
var landerScoreboardCreator = pages.Creator{MirrorHost: "(the Lander)", Label: "the Lander", RollingVersions: true}

const landerScoreboardTitle = "How the code factory did"

// landerWeeksShown is how many earlier weeks the scoreboard lists.
const landerWeeksShown = 8

// publishScoreboard is lander.Engine.Publish: one private page of the
// operator's, rewritten from the tables. No model is involved.
func (s *Server) publishScoreboard(ctx context.Context, st lander.State, from, to time.Time) (int64, error) {
	if !s.pagesOn() {
		return 0, errors.New("shareable pages are not on for this server (MUSTER_PAGES)")
	}
	cs, es, bs, err := s.lander.store.Report(ctx, s.lander.now())
	if err != nil {
		return 0, err
	}
	var earlier []lander.Score
	for i := 1; i <= landerWeeksShown; i++ {
		f := from.AddDate(0, 0, -7*i)
		if !st.WatchedAt.Before(f.AddDate(0, 0, 7)) {
			break
		}
		earlier = append(earlier, lander.Tally(f, f.AddDate(0, 0, 7), st.WatchedAt, cs, es, bs))
	}
	text := lander.Tally(from, to, st.WatchedAt, cs, es, bs).Markdown(earlier)
	blocks, size, err := pages.Validate([]pages.Block{{Type: pages.BlockMarkdown, Text: text}})
	if err != nil {
		return 0, err
	}
	if st.PageID > 0 {
		_, _, err := s.ext.Pages.AddVersion(ctx, landerScoreboardCreator, st.PageID, landerScoreboardTitle, blocks, size)
		if err == nil {
			s.pageLiveWake(st.PageID)
			return st.PageID, nil
		}
		if !errors.Is(err, pages.ErrNotFound) {
			return 0, err
		}
		// Its owner deleted it: make another.
	}
	p, _, err := s.ext.Pages.Create(ctx, landerScoreboardCreator, landerScoreboardTitle, blocks, size)
	return p.ID, err
}

// --- what everyone reads --------------------------------------------------------

// landerReview is a review as the API and land_status show it.
type landerReview struct {
	Reviewer string           `json:"reviewer"`
	Verdict  string           `json:"verdict"` // approve, block, or waiting
	Summary  string           `json:"summary,omitempty"`
	Findings []lander.Finding `json:"findings,omitempty"`
	Tries    int              `json:"tries_without_a_verdict,omitempty"`
	Error    string           `json:"last_error,omitempty"`
	// NoAnswer is why it gave none, in plain words.
	NoAnswer string `json:"no_answer_because,omitempty"`
	// risk is what it called a change to the checks, for the owner's page alone:
	// 🔴 a session that read "sensitive" here could push until nobody says so.
	risk *landverdict.Risk
}

type landerChange struct {
	PR        int            `json:"pr"`
	SHA       string         `json:"sha"`
	Title     string         `json:"title"`
	State     string         `json:"state"`
	WaitingOn string         `json:"waiting_on,omitempty"`
	Reason    string         `json:"reason,omitempty"`
	Check     string         `json:"failed_check,omitempty"`
	CheckURL  string         `json:"failed_check_url,omitempty"`
	Held      bool           `json:"held"`
	HeldFor   []string       `json:"held_because,omitempty"`
	Alone     bool           `json:"lands_alone"`
	Checks    []string       `json:"changes_the_checks,omitempty"`
	Round     int            `json:"review_round"`
	AskedBy   string         `json:"asked_by"`
	AskedAt   time.Time      `json:"asked_at"`
	EndedAt   *time.Time     `json:"ended_at,omitempty"`
	Reviews   []landerReview `json:"reviews"`
}

func landerChangeOf(c lander.Change, rs []lander.Review, held []lander.Record) landerChange {
	out := landerChange{PR: c.PR, SHA: c.HeadSHA, Title: c.Title, State: string(c.State), WaitingOn: c.WaitingOn, Reason: c.Reason, Check: c.CheckName, CheckURL: c.CheckURL,
		Held: c.Held, Alone: c.Core, Checks: slices.Concat(c.GateFiles, c.WatchedFiles), Round: c.Round, AskedBy: c.AskedBy, AskedAt: c.AskedAt, Reviews: []landerReview{}}
	if !c.EndedAt.IsZero() {
		out.EndedAt = &c.EndedAt
	}
	if c.Held {
		for _, r := range held {
			if r.Blocks(c.PR) {
				out.HeldFor = append(out.HeldFor, r.Why(c.PR))
			}
		}
	}
	for _, r := range rs {
		if r.ChangeID != c.ID {
			continue
		}
		x := landerReview{Reviewer: r.Vendor, Verdict: "waiting", Tries: r.Attempts, Error: r.Error, NoAnswer: r.NoAnswer()}
		if r.Decided() {
			x.Verdict, x.Summary, x.Findings, x.Error = r.Verdict.Verdict, r.Verdict.Summary, r.Verdict.Findings, ""
			x.risk = r.Verdict.Risk
		}
		out.Reviews = append(out.Reviews, x)
	}
	return out
}

// landerView is the queue: the live changes in order, and the last ones that
// ended.
type landerView struct {
	Mode lander.Mode `json:"mode"`
	Repo string      `json:"repo"`
	// Reviewers are the two that must approve.
	Reviewers []string       `json:"reviewers"`
	Queue     []landerChange `json:"queue"`
	Ended     []landerChange `json:"ended"`
	Rule      string         `json:"rule_problem,omitempty"`
	Blind     string         `json:"cannot_read,omitempty"`
	state     lander.State
	live      []lander.Change
	recent    []lander.Change
	batch     *lander.Batch
	// held is every open hold and refusal of the owner's.
	held []lander.Record
}

func (s *Server) landerView(ctx context.Context) (landerView, error) {
	rt := s.lander
	st, err := rt.store.State(ctx)
	if err != nil {
		return landerView{}, err
	}
	live, err := rt.store.Changes(ctx)
	if err != nil {
		return landerView{}, err
	}
	recent, err := rt.store.Ended(ctx, 20)
	if err != nil {
		return landerView{}, err
	}
	batch, err := rt.store.ActiveBatch(ctx)
	if err != nil {
		return landerView{}, err
	}
	var ids []int64
	for _, c := range append(append([]lander.Change{}, live...), recent...) {
		ids = append(ids, c.ID)
	}
	rs, err := rt.store.Reviews(ctx, ids)
	if err != nil {
		return landerView{}, err
	}
	held, err := rt.store.Records(ctx)
	if err != nil {
		return landerView{}, err
	}
	v := landerView{held: held, Mode: st.Mode(rt.cfg.Mode), Repo: rt.cfg.Repo, Reviewers: rt.cfg.Pair(), Rule: st.RuleWhy, Blind: st.Blind(rt.now()), Queue: []landerChange{}, Ended: []landerChange{}, state: st, live: live, recent: recent, batch: batch}
	for _, c := range live {
		v.Queue = append(v.Queue, landerChangeOf(c, rt.cfg.Counted(rs), held))
	}
	for _, c := range recent {
		v.Ended = append(v.Ended, landerChangeOf(c, rs, held))
	}
	return v, nil
}

// askLander queues a request and answers it as queued.
func (s *Server) askLander(ctx context.Context, r lander.Request) (landerChange, bool, error) {
	rt := s.lander
	c, err := lander.Prepare(ctx, rt.cfg.Config, rt.gh, r, rt.now())
	if err != nil {
		return landerChange{}, false, err
	}
	c, created, err := rt.store.Ask(ctx, c)
	if err != nil {
		return landerChange{}, false, err
	}
	if created {
		s.logger.Printf("lander: #%d at %.12s asked for by %s", c.PR, c.HeadSHA, c.AskedBy)
	}
	held, err := rt.store.Records(ctx)
	return landerChangeOf(c, nil, held), created, err
}

// landerErr is an error as a caller reads it, and its status.
func (s *Server) landerErr(what string, err error) (int, string) {
	var no *lander.Refusal
	switch {
	case errors.As(err, &no):
		return http.StatusUnprocessableEntity, no.Why
	case errors.Is(err, lander.ErrNotFound):
		return http.StatusNotFound, "the Lander has no such change"
	case errors.Is(err, lander.ErrTooLate):
		return http.StatusConflict, "it is too late: that change is being landed at this moment"
	case errors.Is(err, lander.ErrStale):
		return http.StatusConflict, "that review is not this run's any more"
	case errors.Is(err, lander.ErrQuestion):
		return http.StatusConflict, "this question has changed: read it again"
	case errors.Is(err, lander.ErrDecision):
		return http.StatusConflict, "that is not a choice for it now: look at the page again"
	}
	s.logger.Printf("lander: %s: %v", what, err)
	return http.StatusBadGateway, "the Lander could not do that; try again"
}

// --- the routes -----------------------------------------------------------------

func (s *Server) registerLanderRoutes(mux Mux) {
	h := func(f http.HandlerFunc) http.HandlerFunc { return s.requireArmedHookToken(s.requireLander(f)) }
	mux.HandleFunc("GET /api/lander", h(s.handleLander))
	mux.HandleFunc("GET /api/lander/changes/{pr}", h(s.handleLanderChange))
	mux.HandleFunc("POST /api/lander/changes", h(s.handleLanderAsk))
	mux.HandleFunc("POST /api/lander/changes/{pr}/hold", h(s.handleLanderHold))
	mux.HandleFunc("POST /api/lander/stop", h(s.handleLanderStop))
	mux.HandleFunc("POST /api/lander/reviews/claim", h(s.handleLanderClaim))
	mux.HandleFunc("POST /api/lander/reviews/{id}/verdict", h(s.handleLanderVerdict))
	mux.HandleFunc("GET "+landerPath, s.requireSession(s.handleLanderPage))
	mux.HandleFunc("POST "+landerPath+"/do", s.requireOperatorWrite(s.handleLanderDo))
	mux.HandleFunc(landerAllowGate.route, s.requireOperatorWrite(s.requireFreshSignIn(s.handleLanderAllow, landerAllowGate)))
}

// requireLander answers 404 while the Lander is off, and to everyone but the
// operator.
func (s *Server) requireLander(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.landerOn() || adminOwner(r) != authz.OperatorUserID {
			s.writeJSON(w, http.StatusNotFound, map[string]any{"error": "the Lander is not set up on this server (MUSTER_LANDER), or it is not yours"})
			return
		}
		next(w, r)
	}
}

func (s *Server) handleLander(w http.ResponseWriter, r *http.Request) {
	v, err := s.landerView(r.Context())
	if err != nil {
		s.answerLanderErr(w, "read the queue", err)
		return
	}
	s.writeJSON(w, http.StatusOK, v)
}

func (s *Server) answerLanderErr(w http.ResponseWriter, what string, err error) {
	code, text := s.landerErr(what, err)
	s.writeJSON(w, code, map[string]any{"error": text})
}

// landerLatest is pull request pr's newest request with its reviews.
func (s *Server) landerLatest(ctx context.Context, pr int) (lander.Change, landerChange, error) {
	c, err := s.lander.store.Latest(ctx, pr)
	if err != nil {
		return c, landerChange{}, err
	}
	rs, err := s.lander.store.Reviews(ctx, []int64{c.ID})
	if err != nil {
		return c, landerChange{}, err
	}
	if c.State.Live() { // one that ended shows who judged it then
		rs = s.lander.cfg.Counted(rs)
	}
	held, err := s.lander.store.Records(ctx)
	return c, landerChangeOf(c, rs, held), err
}

func landerPR(r *http.Request) int {
	n, err := strconv.Atoi(r.PathValue("pr"))
	if err != nil || n <= 0 {
		return 0
	}
	return n
}

func (s *Server) handleLanderChange(w http.ResponseWriter, r *http.Request) {
	_, c, err := s.landerLatest(r.Context(), landerPR(r))
	if err != nil {
		s.answerLanderErr(w, "read a change", err)
		return
	}
	s.writeJSON(w, http.StatusOK, c)
}

func (s *Server) handleLanderAsk(w http.ResponseWriter, r *http.Request) {
	var in struct {
		PR  int    `json:"pr"`
		SHA string `json:"sha"`
	}
	if !s.decodeAdmin(w, r, &in) {
		return
	}
	c, created, err := s.askLander(r.Context(), lander.Request{PR: in.PR, SHA: in.SHA, AskedBy: "the command line"})
	if err != nil {
		s.answerLanderErr(w, "queue a change", err)
		return
	}
	code := http.StatusOK
	if created {
		code = http.StatusCreated
	}
	s.writeJSON(w, code, map[string]any{"created": created, "change": c})
}

func (s *Server) handleLanderHold(w http.ResponseWriter, r *http.Request) {
	c, _, err := s.landerLatest(r.Context(), landerPR(r))
	if err == nil {
		err = s.lander.store.Hold(r.Context(), c.ID, lander.ByToken, s.lander.now())
	}
	if err != nil {
		s.answerLanderErr(w, "hold a change", err)
		return
	}
	s.logger.Printf("lander: #%d put on hold through the API", c.PR)
	s.lander.kickNow() // its asker is told at once
	s.writeJSON(w, http.StatusOK, map[string]any{"pr": c.PR, "held": true})
}

func (s *Server) handleLanderStop(w http.ResponseWriter, r *http.Request) {
	if err := s.lander.store.SetMode(r.Context(), lander.ModeOff, s.lander.cfg.Mode, "with an access key", s.lander.now()); err != nil {
		s.answerLanderErr(w, "stop", err)
		return
	}
	s.logger.Printf("lander: STOPPED through the API")
	s.lander.kickNow()
	s.writeJSON(w, http.StatusOK, map[string]any{"mode": lander.ModeOff})
}

// landerReviewKey refuses a review call without the reviewers' own key.
func (s *Server) landerReviewKey(w http.ResponseWriter, key string) bool {
	if auth.ConstantTimeEqual(key, s.lander.cfg.ReviewKey) {
		return true
	}
	s.logger.Printf("lander: a review call with a wrong key was refused")
	s.writeJSON(w, http.StatusForbidden, map[string]any{"error": "the reviewers' key is wrong (MUSTER_LANDER_REVIEW_KEY)"})
	return false
}

func (s *Server) handleLanderClaim(w http.ResponseWriter, r *http.Request) {
	// Vendor is the reviewer it is asked for; "" asks only which there are.
	var in struct {
		Key    string `json:"key"`
		Vendor string `json:"vendor"`
	}
	if !s.decodeAdmin(w, r, &in) || !s.landerReviewKey(w, in.Key) {
		return
	}
	c, ok, err := s.lander.store.ClaimReview(r.Context(), s.lander.cfg.Pair(), in.Vendor, s.lander.now())
	if err != nil {
		s.answerLanderErr(w, "hand out a review", err)
		return
	}
	if !ok {
		s.writeJSON(w, http.StatusOK, map[string]any{"review": nil, "reviewers": s.lander.cfg.Pair()})
		return
	}
	c.Repo, c.Base = s.lander.cfg.Repo, s.lander.cfg.Base
	s.writeJSON(w, http.StatusOK, map[string]any{"review": c, "reviewers": s.lander.cfg.Pair()})
}

func (s *Server) handleLanderVerdict(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		s.writeJSON(w, http.StatusNotFound, map[string]any{"error": "no such review"})
		return
	}
	var in struct {
		Key   string `json:"key"`
		Lease string `json:"lease"`
		// Verdict is the reviewer's answer as JSON text; "" when there is
		// none, and Why says why.
		Verdict string `json:"verdict"`
		Why     string `json:"why"`
		// Trouble is what kind of reason that is (landverdict.SignIn,
		// Allowance), and Stopped that the run was ended from outside.
		Trouble string `json:"trouble"`
		Stopped bool   `json:"stopped"`
		// Cannot is why no reviewer can judge the change.
		Cannot *lander.Cannot `json:"cannot"`
	}
	if !s.decodeAdmin(w, r, &in) || !s.landerReviewKey(w, in.Key) {
		return
	}
	var v *lander.Verdict
	if in.Cannot != nil {
		if in.Verdict != "" || !in.Cannot.Valid() {
			s.writeJSON(w, http.StatusUnprocessableEntity, map[string]any{"error": "that is no reason a change cannot be reviewed"})
			return
		}
	} else if in.Verdict != "" {
		// 🔴 READ AGAIN HERE: the host's reading is not taken on its word, and
		// one that is no verdict is recorded as that.
		if got, err := lander.ParseVerdict([]byte(in.Verdict)); err == nil {
			v = &got
		} else {
			in.Why, in.Trouble, in.Stopped = err.Error(), "", false
		}
	} else if in.Why == "" {
		in.Why = "it gave no verdict and no reason"
	}
	if err := s.lander.store.FinishReview(r.Context(), s.lander.cfg.Pair(), id, in.Lease, lander.Answer{Verdict: v, Cannot: in.Cannot, Why: in.Why, Trouble: in.Trouble, Stopped: in.Stopped}, s.lander.now()); err != nil {
		s.answerLanderErr(w, "record a review", err)
		return
	}
	s.writeJSON(w, http.StatusOK, map[string]any{"recorded": v != nil})
}

// landerNoticeLabel is who the Lander's notices are from.
const landerNoticeLabel = "the Lander"
