package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/mirror"
	"github.com/ZacxDev/muster/internal/officers"
	"github.com/ZacxDev/muster/internal/plugins"
	"github.com/ZacxDev/muster/internal/sessionwake"
)

// ---------------------------------------------------------------------------
// THE STEP-UP GATE ON A HOST OFFICER'S MACHINE (operator decision, 2026-11-13;
// docs/design/officers-on-hosts.md, "The step-up gate").
//
// The mirror door names its caller by a header the caller sets: the host's
// loopback MCP endpoint maps X-Muster-Pane to a session, and any process of
// the machine's user can send any pane. On a machine that runs a host
// officer, that process may be the officer itself — so an owner-authority
// tool reached through that machine's door (approving a draft, deciding a
// connector request, answering an ask …) proves nothing about WHO decided.
//
// 🔴 SO ON SUCH A MACHINE EVERY OWNER-AUTHORITY TOOL IS A REQUEST, NOT A
// DECISION. hostStepUpGate files a CONFIRMATION CARD to the owner — one card
// per decision: what it does and why on its face (for a draft, the post
// itself), the tool and its exact arguments in its Details
// (host_stepup_card.go) — and runs nothing.
// The decision runs only when the owner answers that card "Confirm" through
// one of two doors, each a fresh proof made for that one decision: their
// paired phone's SIGNED ACTION (device_actions.go), whose challenge is single
// use, lives two minutes and is bound to that card's id and the sha256 of the
// exact answer; or, on the card in muster, a PASSKEY CEREMONY bound to that
// card (stepup_web_confirm.go). An ordinary browser answer (a fresh sign-in
// included), an MCP answer (attention_answer from any machine) and an answer
// after a restart lost the pending decision are refused, and the card stays
// open (or is withdrawn). The decision runs
// once: it is taken out of the pending set, and the card is answered (the
// store's own open-only update, which a dismissal racing it cannot pass), before
// it runs. A card that is no longer open (dismissed, withdrawn, expired) runs
// nothing: a later Confirm drops its decision and is refused
// (hostDecisionForAnswer).
//
// 🔴 A REMOTE CALLER IS ALWAYS GATED (mirror_mcp.go, "A remote caller"): a
// session mirrored to ANOTHER muster, calling this one's admin tools. Its host
// officers are declared on the muster it is mirrored to, not here, so this
// registry cannot say whether its machine runs one — an officer there could
// name the owner's pane and decide as them. So every owner-authority tool from
// a remote caller files the card, whatever this registry says.
//
// 🔴 SO IS A MACHINE THAT STARTS AGENTS FOR THE CHIEF (hostSpawnStepUp): a
// call whose host token is marked as one whose host has started agents
// (mirror_tokens.spawned_at — set by the host's first hello advertising
// -agent-spawn, or a host dispatch reserved on it, and cleared only by
// rotating the token), or whose host advertises -agent-spawn now. A spawned
// agent runs as the machine's user too, so it can name the owner's pane,
// clear its own window's dispatch tag, or read the host's token and call this
// door directly — from anywhere, with a connection of its own: whichever
// window a call names, with such a token it proves nothing about who decided.
// The route_reply carve-outs (routeReplySpared), each for a reply to a route
// sent to the calling session itself: a reply to a route one of the owner's
// own sessions sent (session_route) files no card on ANY covered machine
// (operator decision on #1429, "exempt both": its answer only reaches that
// session); a reply to a route the chief sent files none on such a machine
// while no agent muster started there runs (operator decision) — and, by the
// owner's own switch (on by default, never for a team), on ANY covered
// machine when its answer stays inside muster (the chief's chat, a local
// task's comment), each such skip audited.
//
// What is NOT gated: the owner deciding in muster's own web UI (the Reply
// drafts tab, Connectors, Attention), which is the owner's signed-in browser;
// any machine mirrored HERE with no host officer declared on it that does not
// start agents for the chief; the read tools; chief_restart, on every
// machine, force included (operator decision "fully ungated"; its accepted
// risk is stated at its entry in hostStepUpExempt); and session_route, on
// every machine, with the reply to a session's route above (operator decision
// "exempt both"; its accepted risk is at its entry in hostStepUpExempt); and
// an attention_answer that DECLINES a chief's "start this agent?" card with
// its own refusal option (operator decision: declining starts nothing; its
// accepted risk is at startCardDecline).
// ---------------------------------------------------------------------------

// hostStepUpTools is THE LEDGER of the mirror door's owner-authority tools, by
// name, with what a confirmation card says it asks to do. Every other mirror
// door tool is classified in hostStepUpExempt (TestEveryMirrorToolIsClassifiedForTheStepUp
// fails when a new one is neither).
var hostStepUpTools = map[string]string{
	attentionAnswerTool:           "answer one of your open asks as you",
	connectorRequestDecideTool:    "decide an agent's connector request as you",
	pluginDraftDecideTool:         "approve or reject a reply or outbound draft as you",
	agentDestroyTool:              "destroy one of your agents",
	dispatchApproveTool:           "approve a held agent start as you",
	routeReplyToolName:            "answer a routed message (which may be relayed to its sender) as you",
	pluginMessageRouteTool:        "route a plugin message as you",
	pluginRequestDecideTool:       "decide a plugin's pairing request (which mints it a token) as you",
	pluginOutboundBatchDecideTool: "approve the ticked follows and likes of an outreach batch, and reject the rest, as you",
	officerItemEnqueueTool:        "queue an item for one of your officers as you (an owner item, which a spent daily budget does not hold back)",
	pluginContentSetDecideTool:    "approve or reject a content set — a standing approval of its scheduled posts — as you",
}

// taskBoardStepUpExempt is the four task tools' exemption: the owner's whole
// board (read, comment, a status; never complete, never a delete), never a
// phone card — a card per comment would stop the owner's own sessions working
// tasks with the chief off (operator decision). 🔴 THE NARROW SCOPE OF A
// SESSION MUSTER STARTED IS A MITIGATION, NOT A BOUNDARY (owner_session.go):
// the pane is the caller's claim, so an agent on the same host that names the
// owner's pane reaches the board too. An accepted risk, and with it every
// task linked to an outside tracker: task_comment and task_set_status on one
// post upstream through its plugin's identity with no approval step
// (docs/auth.md).
const taskBoardStepUpExempt = "the owner's board, never complete or delete; a session muster started gets its own tasks only, " +
	"a mitigation, not a boundary: a same-host agent claiming the owner's pane reaches the board (an accepted risk)"

// hostStepUpExempt is every other mirror door tool, with why it is not an
// owner-authority tool.
var hostStepUpExempt = map[string]string{
	attentionAskTool:           "the session's own question to the owner",
	attentionWaitTool:          "waits on the session's own ask",
	attentionCancelTool:        "withdraws the session's own ask",
	tasksListTool:              taskBoardStepUpExempt,
	taskGetTool:                taskBoardStepUpExempt,
	taskCommentTool:            taskBoardStepUpExempt,
	taskSetStatusTool:          taskBoardStepUpExempt,
	chiefAskTool:               "a question to the chief, never the owner's turn",
	agentsListTool:             "a read",
	connectorRequestsListTool:  "a read",
	pluginDraftsListTool:       "a read",
	pluginDraftRetryTool:       "re-sends only the bytes the owner already approved, after an attempt its plugin said sent nothing, one attempt at a time (no step-up: the retry contract derived from the operator's ask to approve once and have it retry on its own, with a manual retry via MCP)",
	pluginOutboundBatchGetTool: "a read",
	pluginContentSetsGetTool:   "a read",
	// The two stop switches only STOP posts (an entry is never posted; a
	// set approves no more): the worst a header-named caller can do with
	// them is hold back the owner's own scheduled posts, which the owner
	// sees on the officer's page. Nothing is sent and nothing is approved.
	pluginContentEntryVetoTool:       "a stop switch: an entry it vetoes is never posted, and nothing is approved or sent",
	pluginContentSetSuspendTool:      "a stop switch: a set it suspends approves no more posts, and nothing is approved or sent",
	pluginContentTemplateSuspendTool: "a stop switch: a template it suspends approves no more DMs, and nothing is approved or sent (resuming is the browser's only)",
	pluginMessagesListTool:           "a read",
	dispatchRequestTool:              "files a held start that starts nothing; dispatch_approve is the decision",
	sessionRouteAnswersTool:          "a read of the answers to the session's own routed request",
	fleetViewTool:                    "a read",
	fleetSearchTool:                  "a read",
	fleetFocusHistoryTool:            "a read",
	pageCreateTool:                   "the session's own page; a link needs the owner's tap",
	pageUpdateTool:                   "the session's own page",
	pageGetTool:                      "a read",
	pageListTool:                     "a read",
	agentReportDoneTool:              "the session's own dispatch",
	// session_route is exempt BY DECISION (operator, #1429 Q1: "exempt
	// both"): it pastes a fenced request labelled as another session's words
	// into the owner's own sessions, and starts, spends and sends nothing. The
	// accepted risk: on a covered machine a header-named caller (an agent
	// muster started there) can put such a request in front of the owner's
	// other sessions with no card; each call and route is audited, naming it.
	// What bounds the chain that follows (a routed session told to start an
	// agent, then to approve it, with no tap): a session that a session's
	// route waits on is refused dispatch_request and dispatch_approve until it
	// has answered (sessionMidRoute, operator decision, round 1), and one
	// sending session has at most sessionRouteWaitingCap routes waiting.
	sessionRouteTool: "an owner decision: a labelled, fenced request into the owner's own sessions that starts, spends and sends nothing; audited per call and per route",
	// chief_restart is exempt BY DECISION (operator decision "fully
	// ungated"): the owner wants a mirrored session to restart their chief
	// without a phone confirmation. 🔴 THE ACCEPTED RISK: on a machine this
	// gate covers, any process of the machine's user — an agent muster started
	// there for the chief included, by naming the owner's pane — can now
	// restart the owner's chief, and force cuts off a turn the chief is in. The
	// worst outcome is an interrupted chief turn: no data is lost, no other
	// agent is touched (the tool resolves only the owner's own chief), and it
	// is what the web Stop/Start already allows with a session alone. A
	// session the server recorded as a host dispatch is still refused by the
	// tool itself (ownersOwnSession).
	chiefRestartTool: "restarts only the owner's own chief (Stop then Start); the worst outcome is an interrupted chief turn, as the web Stop/Start, which is not step-up gated either",
	// track_task is exempt BY DECISION, not by default: it is no owner
	// authority. It writes only the declaration of the session the call is
	// bound to (no subject argument), which every reader treats as untrusted
	// data; on a host-officer machine a header-named caller can therefore only
	// mislabel that one session's tasks, never act as the owner.
	// land_request is exempt BY DECISION (operator: checks and reviews decide
	// what lands, with no tap per change). The worst a header-named caller does
	// with it is have a pull request that is already open tested and reviewed;
	// it cannot start the Lander, lift a hold or overrule a reviewer.
	landRequestTool:               "asks for an open pull request to be tested and reviewed; the tests and two reviewers decide, and the owner can hold it",
	landStatusTool:                "a read",
	trackTaskTool:                 "the session's own declared tasks (untrusted data; no owner authority)",
	pageShareRequestTool:          "on a machine this gate covers, and from opencode or Codex on any, a new link always asks the owner, whatever their pages setting says (pageShareGoesLive), so their tap decides",
	pageDataPutTool:               "it writes only the caller's own page's live data, as page_update writes its version; it grants nothing",
	pageCapsRequestTool:           "it only asks: every capability request files an owner card (or waits on a team page's screen), and only the owner's own door grants it (pageCapsForAnswer)",
	pageResponsesTool:             "a read of the session's own page",
	pageLinkRevokeTool:            "revokes a link of the session's own page",
	pageAssetUploadTool:           "an image or video for the session's own page (shown once a version of it uses it)",
	pageAssetDeleteTool:           "deletes an asset of the session's own page that no version uses",
	notifyOwnerTool:               "tells the owner something, labelled as the session; it decides nothing",
	"connectors_list":             "a host instance's own (hostOfficerMirrorTool)",
	"connector_request":           "a host instance's own (hostOfficerMirrorTool)",
	"connector_status":            "a host instance's own (hostOfficerMirrorTool)",
	postgresQueryToolName:         "a host instance's own (hostOfficerMirrorTool)",
	internalHTTPToolName:          "a host instance's own (hostOfficerMirrorTool)",
	pluginRequestsListTool:        "a read",
	officers.ToolBrief:            "a host instance's own (hostOfficerMirrorTool)",
	officers.ToolItems:            "a host instance's own (hostOfficerMirrorTool)",
	officers.ToolClaim:            "a host instance's own (hostOfficerMirrorTool)",
	officers.ToolHeartbeat:        "a host instance's own (hostOfficerMirrorTool)",
	officers.ToolComplete:         "a host instance's own (hostOfficerMirrorTool)",
	officers.ToolRelease:          "a host instance's own (hostOfficerMirrorTool)",
	officers.ToolAskPerson:        "a host instance's own (hostOfficerMirrorTool)",
	officers.ToolPostDraft:        "a host instance's own (hostOfficerMirrorTool); the draft itself waits for the owner",
	officers.ToolContentDue:       "a host instance's own (hostOfficerMirrorTool); a read",
	officers.ToolPostReadback:     "a host instance's own (hostOfficerMirrorTool); asks its bound plugin to read a post back, which sends nothing",
	officers.ToolPostMetrics:      "a host instance's own (hostOfficerMirrorTool); a read of its own posts' engagement counters",
	officers.ToolScoreboard:       "a host instance's own (hostOfficerMirrorTool); a read of its own progress scoreboard",
	officers.ToolContactGet:       "a host instance's own (hostOfficerMirrorTool)",
	officers.ToolContactsList:     "a host instance's own (hostOfficerMirrorTool)",
	officers.ToolContactNote:      "a host instance's own (hostOfficerMirrorTool); it can only set a mark",
	officers.ToolEngagementByPost: "a host instance's own (hostOfficerMirrorTool); a read of counts",
	officers.ToolPagePublish:      "a host instance's own (hostOfficerMirrorTool); its officer's own page, which notifies nobody and shares nothing",
	officers.ToolTaskCreate:       "a host instance's own (hostOfficerMirrorTool); a task on its owner's board, which only the owner finishes",
	taskAttachTool:                "files onto the session's own running dispatch's task (taskAttachScope); it decides nothing",
	officers.ToolTaskHandoff:      "a host instance's own (hostOfficerMirrorTool); hands its own task to the chief, which starts nothing without the owner's tap",
}

// hostDecisionLabel is the confirmation card's asker label: how a card whose
// pending decision a restart lost is still recognised (and refused).
const hostDecisionLabel = "step-up"

// hostDecision is one pending owner-authority call, waiting for its card.
type hostDecision struct {
	owner      int64
	host       string
	caller     toolCaller
	tool, args string
	// question is the card's own text, exactly as filed: what a paired phone's
	// challenge for this card hands back (stepUpCardConfirms), so the step-up
	// prompt shows what the signature confirms.
	question string
	// confirm, when set, is what a Confirm runs in place of a mirror door
	// tool: muster's own decision (adding a passkey, passkey_enrol.go). Its
	// answer is the outcome's words.
	confirm func(context.Context) string
	// refuse, when set, is what a Refuse runs: muster's own bookkeeping of a
	// decision it owns (a key request marked refused, token_request.go). It
	// runs nothing of the caller's.
	refuse func(context.Context)
	// noWebUI: the card has no request of its own in muster's web UI to
	// decide instead (a key request, token_request.go), so a refused door is
	// not told to go there.
	noWebUI bool
	// phoneOnly: only the paired phone decides this card, never a passkey in
	// the browser (adding a passkey must not be approved by a passkey a
	// password could have added).
	phoneOnly bool
}

// hostDecisions is the pending set, by card (ask) id. In memory: muster runs
// one replica, and a restart can only LOSE a pending decision (its card is
// then refused and withdrawn), never run one.
type hostDecisions struct {
	mu      sync.Mutex
	pending map[int64]hostDecision
	// deciding is every card whose decision a door has CLAIMED (claim) and
	// not yet settled: taken out of pending, its answer not yet recorded. A
	// second door reaching the card then finds no pending decision, and this
	// tells it the card is being decided, never that a restart lost it.
	deciding map[int64]bool
}

func (h *hostDecisions) put(id int64, d hostDecision) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.pending == nil {
		h.pending = map[int64]hostDecision{}
	}
	h.pending[id] = d
}

// take removes and returns card id's decision: single use.
func (h *hostDecisions) take(id int64) (hostDecision, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	d, ok := h.pending[id]
	delete(h.pending, id)
	return d, ok
}

// claim is take for the door that DECIDES card id: the decision is removed
// (single use) and the card marked as being decided until settled.
func (h *hostDecisions) claim(id int64) (hostDecision, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	d, ok := h.pending[id]
	if !ok {
		return d, false
	}
	delete(h.pending, id)
	if h.deciding == nil {
		h.deciding = map[int64]bool{}
	}
	h.deciding[id] = true
	return d, true
}

// settled ends claim's mark on card id: its answer was recorded, or was not
// and its decision is pending again (put).
func (h *hostDecisions) settled(id int64) {
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(h.deciding, id)
}

// isDeciding reports whether a door has claimed card id and not settled it.
func (h *hostDecisions) isDeciding(id int64) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.deciding[id]
}

func (h *hostDecisions) peek(id int64) (hostDecision, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	d, ok := h.pending[id]
	return d, ok
}

// pendingOf is a copy of every pending decision of tool, by card id.
func (h *hostDecisions) pendingOf(tool string) map[int64]hostDecision {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := map[int64]hostDecision{}
	for id, d := range h.pending {
		if d.tool == tool {
			out[id] = d
		}
	}
	return out
}

// answering is the confirmation cards (ids, sorted) whose pending decision is
// owner's attention_answer naming ask id by its id. A call that named the ask
// by task_id is not matched: which ask it answers is resolved only when it runs.
func (h *hostDecisions) answering(owner, id int64) []int64 {
	h.mu.Lock()
	defer h.mu.Unlock()
	var out []int64
	for card, d := range h.pending {
		if d.owner != owner || d.tool != attentionAnswerTool || d.confirm != nil {
			continue
		}
		var in struct {
			ID *int64 `json:"id"`
		}
		if json.Unmarshal([]byte(orEmptyJSON(d.args)), &in) == nil && in.ID != nil && *in.ID == id {
			out = append(out, card)
		}
	}
	slices.Sort(out)
	return out
}

// closeAnswerStepUps withdraws every open confirmation card whose pending
// decision would answer ask a — an attention_answer naming it — now that a is
// settled (askSettled: answered on any door, withdrawn, expired). Such a card
// could only be refused if confirmed (the ask is no longer open), so it is not
// left pending in front of the owner: it is withdrawn by the store's open-only
// update and its decision dropped. The same claim as a Confirm
// (hostDecisionForAnswer): a card another door is deciding right now is that
// door's, and is left as it is.
func (s *Server) closeAnswerStepUps(a attention.Ask) {
	if s.ext.Attention == nil || a.ID <= 0 || a.Status == attention.Open {
		return
	}
	cards := s.hostDecisions.answering(a.Owner, a.ID)
	if len(cards) == 0 {
		return
	}
	// askSettled carries no context (its callers' may already be done): a
	// bounded one of its own, as the ask's owner.
	bg, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	ctx := s.attentionPrincipal(bg, a.Owner)
	for _, id := range cards {
		if _, claimed := s.hostDecisions.claim(id); !claimed {
			continue
		}
		card, err := func() (attention.Ask, error) {
			defer s.hostDecisions.settled(id)
			return s.ext.Attention.Cancel(ctx, id)
		}()
		switch {
		case errors.Is(err, attention.ErrNotOpen), errors.Is(err, attention.ErrNotFound):
			continue
		case err != nil:
			s.logger.Printf("step-up: ask %d settled: withdraw its confirmation card %d: %v", a.ID, id, err)
			continue
		}
		s.logger.Printf("step-up: card %d withdrawn: the ask it would answer, %d, is %s", id, a.ID, a.Status)
		s.askSettled(card)
	}
}

// hostOfficersOnMachine is what gates owner's machine host: the host officers
// of owner declared on it, and every officer one of whose windows is still
// open there (hostOfficerWindowsOpen). A non-empty answer gates the door.
//
// 🔴 THE ROSTER IS NOT ENOUGH (round 0's F4). Deleting a host officer takes
// it out of the roster at once, but its teardown closes only an IDLE window
// (agent-close at once would cut a mid-turn one off): a window still working
// its last turn stays open, running as the machine user, and with the roster
// alone the gate dropped while it did. So an officer-spawned window muster
// recorded and the host still lists gates the machine too, whether its
// officer is paused, deleted or moved, until the window is gone.
func (s *Server) hostOfficersOnMachine(ctx context.Context, owner int64, host string) []string {
	if s.officerRT == nil {
		return nil
	}
	var out []string
	for _, o := range s.officerRT.reg.All() {
		if o.OnHost() && o.Host == host && o.Owner == owner {
			out = append(out, o.ID)
		}
	}
	for _, id := range s.hostOfficerWindowsOpen(ctx, owner, host) {
		if !slices.Contains(out, id) {
			out = append(out, id)
		}
	}
	return out
}

// hostOfficerWindowsOpen is the officers (ids, sorted) with a window open on
// owner's host now: a spawn muster recorded whose window — the id the host's
// own reply named, never a tag a window can set — the host lists. A host this
// muster cannot see answers none (no call reaches the door from it).
// ⚠ An unreadable spawn store answers one entry, "unknown", so the gate holds
// rather than drop on a read error.
func (s *Server) hostOfficerWindowsOpen(ctx context.Context, owner int64, host string) []string {
	st := s.officerHostSpawns()
	if st == nil {
		return nil
	}
	octx := s.officerPrincipal(ctx, owner)
	v, _ := s.officerHostView(octx, host)
	var windows []string
	for _, w := range v.Windows {
		if w.ID != "" {
			windows = append(windows, w.ID)
		}
	}
	if len(windows) == 0 {
		return nil
	}
	rows, err := st.HostSpawnsInWindows(octx, host, windows)
	if err != nil {
		s.logger.Printf("officers: read host %s's officer windows: %v; its door stays gated", host, err)
		return []string{"unknown: its officer windows could not be read"}
	}
	var out []string
	for _, r := range rows {
		if !slices.Contains(out, r.Officer) {
			out = append(out, r.Officer)
		}
	}
	sort.Strings(out)
	return out
}

// officerSpawnsListing applies one listing of owner's host to the officer
// spawn windows muster recorded there (officers.HostSpawnStore.
// ObserveHostListing): a window the host has stopped listing, two listings in
// a row, is gone for good, and hostOfficerWindowsOpen never matches its row
// again.
//
// 🔴 WHY BY OBSERVATION, AND NOT BY A TAG (round 2's second finding). The gate
// matched a recorded window by host and window id alone, and the rows were
// never closed — so once a deleted officer's window had ended, a tmux window
// id the host later reissued (a restarted tmux server numbers from the start
// again) to any other window re-gated the machine for an officer that is
// gone. The window's @muster-dispatch tag would tell the two apart, but the
// tag is the window's own option, which anything running IN the window can
// set or clear: the very officer window the gate holds for could then
// un-gate its machine. The window id is the tmux server's, never reused while
// that server lives, and the host's listing is what the hub was told — so a
// window id absent from two listings in a row (one transient miss frees
// nothing, as the host-dispatch reconciler's hostMissingToEnd) is the old
// window gone, and its row closes. A row younger than hostPendingCountdown is
// not counted: its window may not be listed yet.
//
// ⚠ What it cannot see: a window that ends, a tmux server restart, and the
// reissue of that very id, all while the host is DISCONNECTED (no listing in
// between). The mirror reports no tmux server identity to tell them apart.
func (s *Server) officerSpawnsListing(ctx context.Context, owner int64, host string, windows []mirror.Window) {
	st := s.officerHostSpawns()
	if st == nil {
		return
	}
	ids := make([]string, 0, len(windows))
	for _, w := range windows {
		if w.ID != "" {
			ids = append(ids, w.ID)
		}
	}
	if err := st.ObserveHostListing(s.officerPrincipal(ctx, owner), host, ids, s.officerRT.now().Add(-hostPendingCountdown)); err != nil {
		s.logger.Printf("officers: apply host %s's listing to its officer windows: %v", host, err)
	}
}

// The card's two answers.
const (
	hostDecisionConfirm = "Confirm"
	hostDecisionRefuse  = "Refuse"
)

// stepUpCoverage is THE ONE PREDICATE for whether the step-up gate covers a
// call from c on host: the machine runs a host officer (ids), c is a remote
// caller, or the machine starts agents for the chief (spawn, why). The gate
// and page_share_request (pageShareGoesLive) both read it.
func (s *Server) stepUpCoverage(ctx context.Context, host string, c toolCaller) (ids []string, spawn string, covered bool) {
	p, _ := authz.From(ctx)
	ids = s.hostOfficersOnMachine(ctx, p.UserID, host)
	if len(ids) > 0 || c.remote {
		return ids, "", true
	}
	spawn = s.hostSpawnStepUp(ctx, host)
	return ids, spawn, spawn != ""
}

// hostStepUpGate is the mirror door's gate, run on every call after the host
// instance rule: an owner-authority tool from a machine that runs a host
// officer, from a machine that starts agents for the chief (hostSpawnStepUp),
// from a remote caller, or from a session that asks before it acts on every
// machine (session_tap.go, with its wider set of tools), files a confirmation card and runs nothing (ok
// true, the tool's answer is the card); any other call is not the gate's (ok
// false). Which window the call names plays no part.
func (s *Server) hostStepUpGate(ctx context.Context, host string, c toolCaller, name, args string) (string, bool) {
	// A chief-only tool's door asks for itself, once it knows the caller is the chief
	// (hostChiefMirrorTool); to anybody else it refuses.
	if chiefOnly, _ := s.toolAxis(name); chiefOnly {
		return "", false
	}
	asks := c.asksBeforeActing()
	what, gated := stepUpAsks(name, asks)
	if !gated {
		return "", false
	}
	_, taskWrite := upstreamTaskTools[name]
	if taskWrite {
		if text, ok := s.tapOnTaskWrite(ctx, c, name, args); ok {
			return text, true
		}
	}
	// A call the tool itself refuses as a session muster started for the
	// chief files no card: the owner is never asked to confirm a call that
	// could only be refused (ownersOwnSession runs again inside the tool).
	own := s.ownersOwnSession(ctx, c)
	if own == ownerAuthoritySpawned && !taskWrite {
		return toolErr("%s", own), true
	}
	// Nor for an officer_item_enqueue whose expect_session is not the bound
	// caller: refused at once, so its CLI falls back as on an uncovered machine.
	if name == officerItemEnqueueTool {
		var in struct {
			Expect string `json:"expect_session"`
		}
		if json.Unmarshal([]byte(orEmptyJSON(args)), &in) == nil {
			if why := expectSessionRefusal(c, in.Expect); why != "" {
				return why, true
			}
		}
	}
	ids, spawn, covered := s.stepUpCoverage(ctx, host, c)
	if !covered && !asks {
		return "", false
	}
	// The one carve-out, and its one predicate (routeReplySpared): a
	// route_reply to a route the chief sent to THIS session, on a machine
	// that only starts agents and runs none now, or — the owner's switch —
	// whose answer stays inside muster. 🔴 A reply the SWITCH spares runs here,
	// under WithAnswerUnconfirmed, so the answer it records is marked as one no
	// card confirmed (Route.AnsweredUnconfirmed): a task route's relay never
	// queues such an answer upstream (relayTaskRoute).
	// Before anybody is looked for to confirm it: a spared one needs nobody.
	if name == routeReplyToolName {
		switch s.routeReplySpared(ctx, c, args, len(ids) > 0 || asks) {
		case routeSparedNoAgentRunning, routeSparedSessionRoute:
			return "", false
		case routeSparedBySwitch:
			return s.toolRouteReply(plugins.WithAnswerUnconfirmed(ctx), c, args), true
		}
	}
	if asks {
		// 🔴 NOBODY TO CONFIRM IS A REFUSAL, never a card nobody can answer and
		// never a call that runs.
		if why := s.tapNobodyCanGive(ctx, c, name); why != "" {
			return toolErr("%s", why), true
		}
	}
	// Nor, on a machine the step-up covers, for an attention_answer to an open
	// owner card from a caller the tool would otherwise take: the store refuses
	// every MCP answer to one (attention.ErrNotOwnerDoor), so a confirmed card
	// could only run into that refusal — and a card whose hold lapsed gets the
	// answer path's own lapse rule (attentionAnswerOwnerCard). An uncovered
	// machine's call is not the gate's at all: the tool answers it.
	if name == attentionAnswerTool && own == "" {
		// 🔴 THE ONE CARVE-OUT FOR AN OWNER CARD: the refusal option of a
		// chief's "start this agent?" card (startCardDecline, structural: its
		// dispatch hold's option values). Declining starts nothing, so it files
		// no confirmation card — the tool records it, or refuses it when the
		// card is no longer open. Approving, and any other answer, is unchanged.
		//
		// 🔴 ONLY A CALL THAT NAMES THE CARD BY id, AND RUN HERE AS A DECLINE
		// ONLY (withDeclineOnly). A task_id names "the task's one open ask",
		// which the tool resolves again and can be another ask by then; and
		// the tool, told it was let through as a decline, records nothing but
		// a start card's refusal (attentionDeclineOnlyRefusal).
		if id, answer, ok := s.attentionAnswerByID(args); ok && s.startCardDecline(ctx, id, answer) {
			return s.toolAttentionAnswer(withDeclineOnly(ctx), c, args), true
		}
		if why := s.attentionAnswerOwnerCard(ctx, c, args); why != "" {
			return why, true
		}
	}
	// A retry's card says the owner approved the draft and nothing of it was sent:
	// checked here, or no card (the retry itself checks again, under its locks).
	if name == pluginDraftRetryTool {
		if why := s.draftRetryRefused(ctx, args); why != "" {
			return toolErr("%s", why), true
		}
	}
	// A dispatch_approve card names what it starts, not only the hold's id.
	held := ""
	if name == dispatchApproveTool {
		sum, ok := s.stepUpHoldSummary(ctx, args)
		if !ok {
			return toolErr("%s: the held dispatch could not be read, so nothing was asked of your owner; check the hold_id dispatch_request returned", name), true
		}
		held = sum
	}
	// why is the reason the card gives: this machine's officers, that it
	// starts agents for the chief, or — a remote caller — that this muster
	// cannot see its machine at all.
	why := "This machine runs host officer " + strings.Join(ids, ", ")
	switch {
	case len(ids) > 0:
	case spawn != "":
		why = "This machine " + spawn + "; such an agent runs as the machine's user"
		ids = []string{"none; it starts agents for the chief"}
	case !c.remote && c.unproven:
		why = "This call names a " + sessionRuntimeWord(c.asker.MirrorSession) + " session, and muster could not confirm it came from there: another program on that machine may have made it"
		ids = []string{"none"}
	case !c.remote:
		why = "muster asks you before " + aRuntimesSession(c.asker.MirrorSession) + " does this, on every machine"
		ids = []string{"none"}
	default:
		why = "This call came from a host that is mirrored to another muster, so this one cannot tell whether that machine runs a host officer"
		ids = []string{"unknown: mirrored elsewhere"}
	}
	say := stepUpDetailsWhy
	if covered {
		say = stepUpDetails
	}
	return s.fileStepUp(ctx, host, c, stepUpCall{name: name, args: args, what: what, why: why, held: held, say: say,
		log: "host officer " + strings.Join(ids, ", ") + " on the machine; " + firstNonBlank(spawn, "no agent spawn")}), true
}

// stepUpCall is a call a confirmation card is filed for: what the card says it asks to
// do and why it needs the owner, how its Details say so, a held start's summary, and
// what the log adds.
type stepUpCall struct {
	name, args, what, why, held, log string
	say                              func(host, label, what, name, args, why string) string
	// confirm runs a call that is no mirror door tool's (hostDecision.confirm).
	confirm func(context.Context) string
}

// fileStepUp files the confirmation card for c's call and keeps the call until it is
// answered, running nothing: THE one way a card of a mirror door call is filed. The
// answer tells the session so.
func (s *Server) fileStepUp(ctx context.Context, host string, c toolCaller, call stepUpCall) string {
	p, _ := authz.From(ctx)
	name, args, why := call.name, call.args, call.why
	if s.ext.Attention == nil {
		return toolErr("%s from %s needs your owner's confirmation on their phone (%s), and this server has no "+
			"attention store to ask through; decide it in muster's web UI", name, host, strings.ToLower(why[:1])+why[1:])
	}
	// The card's parts (host_stepup_card.go): its title, why and preview on
	// its face, the boilerplate in its Details. Its question is built from
	// them (attention.Clean), the one text the push, the page and the
	// phone's prompt read.
	label := firstNonBlank(c.asker.Label, c.asker.MirrorSession)
	if c.unproven {
		label = "not confirmed; it names " + label
	}
	card := s.stepUpCardFor(ctx, host, c, name, args, call.what, call.held, call.say(host, label, call.what, name, args, why))
	// The session the call came from, as muster bound it (never the call's
	// arguments): it is told how the owner settles the card
	// (session_wake_requests.go).
	// A bound session only: not a dispatched agent, not muster itself, not a
	// remote caller, and not a caller that is not the session it names (that
	// session asked for nothing).
	if host, sess, ok := mirrorCallerRef(c.asker.MirrorHost, c.asker.MirrorSession); ok && card != nil && c.agent == nil &&
		c.asker.AgentID == 0 && !c.asker.System && !c.remote && !c.unproven {
		card.RaisedByHost, card.RaisedBySession = host, sess
	}
	ask, err := s.ext.Attention.Create(s.attentionPrincipal(ctx, p.UserID), attention.New{
		Asker:   attention.Asker{System: true, Label: hostDecisionLabel},
		StepUp:  card,
		Options: []string{hostDecisionConfirm, hostDecisionRefuse},
	})
	if err != nil {
		s.logger.Printf("step-up: file a card for %s from %s/%s: %v", name, host, c.asker.MirrorSession, err)
		return toolErr("%s needs your owner's confirmation on their phone, and the confirmation could not be filed; try again", name)
	}
	s.hostDecisions.put(ask.ID, hostDecision{owner: p.UserID, host: host, caller: c, tool: name, args: args, question: ask.Question, confirm: call.confirm})
	s.askFiled(ask)
	s.logger.Printf("step-up: %s from %s/%s waits for card %d (%s)", name, host, c.asker.MirrorSession, ask.ID, call.log)
	where := "on their phone"
	if s.passkeysServed(ctx) {
		// Only where a passkey can decide a card at all.
		where += ", or in muster with their passkey"
	}
	return toolJSON(map[string]any{"status": "awaiting_owner_confirmation", "card": ask.ID,
		"next": "Nothing was done yet. Your owner confirms or refuses this " + where + "; it then runs once, exactly as asked. " +
			"Do not call it again; " + s.stepUpOutcomeWhere(name, card)})
}

// stepUpOutcomeWhere is where the "next" line of a card's tool answer says
// the session learns how the card was settled: the line muster pastes into
// the session whose call raised it (session_wake_requests.go), when the card
// names one and session wakes are on.
//
// 🔴 THAT LINE IS NOT FILED FOR EVERY ENDING, so the answer never promises
// it is. A card that EXPIRES (expireAsks: ExpireDue files no wake), one whose
// pending decision a RESTART lost (hostDecisionForAnswer withdraws it as
// errHostDecisionLost, filing no wake; a lost route_reply card is not in the
// pending set the route sweep reads, so its route's ending closes nothing
// either), and an attention_answer card WITHDRAWN because its ask was settled
// first (closeAnswerStepUps), lapse unannounced. Every other tool is pointed at the list tools
// for that case; route_reply has no list tool that shows a route's outcome,
// so it is told so rather than sent looking for one.
func (s *Server) stepUpOutcomeWhere(name string, card *attention.StepUpCard) string {
	route := name == routeReplyToolName
	if card != nil && card.RaisedBySession != "" && s.wakesOn() {
		if route {
			return "muster pastes the outcome into this session when your owner decides it, or when muster closes it " +
				"because its route stopped waiting for an answer. A card can also lapse unannounced, if it expires undecided " +
				"or muster restarts before it is decided; no list tool shows a route's outcome."
		}
		return "muster pastes the outcome into this session when your owner decides it. A card can also lapse unannounced, " +
			"if it expires undecided, muster restarts before it is decided, or the ask it would answer is settled first; if no line comes, read the outcome with the list tools."
	}
	if route {
		return "no list tool shows a route's outcome, so this session is not told how it was settled."
	}
	return "read the outcome with the list tools later."
}

// errHostDecisionNeedsPhone refuses a confirmation card's answer from any door
// but the owner's paired phone and a passkey ceremony made for that card.
var errHostDecisionNeedsPhone = fmt.Errorf("%w: this confirmation is answered only from your paired phone (a signed action) "+
	"or with your passkey on its card in muster; or decide the request itself in muster's web UI", attention.ErrInvalid)

// errHostDecisionNeedsPhoneOnly is errHostDecisionNeedsPhone for a card with
// no request of its own in muster's web UI (hostDecision.noWebUI).
var errHostDecisionNeedsPhoneOnly = fmt.Errorf("%w: this confirmation is answered only from your paired phone (a signed action) "+
	"or with your passkey on its card in muster", attention.ErrInvalid)

// errHostDecisionLost refuses a card whose pending decision is gone (a restart).
var errHostDecisionLost = fmt.Errorf("%w: this confirmation's request was lost when muster restarted; the session must ask again", attention.ErrInvalid)

// errHostDecisionClosed refuses an answer to a card that is no longer open
// (dismissed, withdrawn or expired): its decision is dropped, nothing runs.
var errHostDecisionClosed = fmt.Errorf("%w: this confirmation was closed, so its request was dropped and nothing ran", attention.ErrNotOpen)

// errHostDecisionDecided refuses an answer to a card another door has
// already decided (answered, or being answered right now): nothing more runs.
var errHostDecisionDecided = fmt.Errorf("%w: this confirmation was already decided, so nothing more was run", attention.ErrNotOpen)

// errHostDecisionBusy answers a door that reaches a card another door is
// deciding at this moment: retry. Not ErrNotOpen — the other door's write may
// fail and put the decision back, and then this card is open again.
var errHostDecisionBusy = errors.New("step-up: this confirmation is being decided right now; try again in a moment")

// stepUpCardDecided reports whether card a was DECIDED — answered with one of
// its own two options, by the phone or the browser's passkey — as opposed to
// closed some other way (dismissed, expired, settled by its draft's decision
// on another door, whose answer says so: stepUpDraftAnswer).
func stepUpCardDecided(a attention.Ask) bool {
	return a.Status == attention.Answered && (a.Answer == hostDecisionConfirm || a.Answer == hostDecisionRefuse)
}

// hostDecisionForAnswer is answerAskFrom's hook for a confirmation card:
// handled false for any other ask. For a card: a door that is neither the
// owner's paired phone nor a passkey ceremony made for this card (stepUpDoor)
// is refused (the card stays open); an answer that is
// neither option is refused; otherwise the card is answered HERE — rec is the
// recorded answer, and answerAskFrom records nothing more — and then
// "Confirm" runs the decision once, as the session that asked, while
// "Refuse" runs nothing. A Confirm of a route_reply whose route is no longer
// waiting runs nothing either: the card is closed, saying why
// (stepup_route_cards.go).
//
// 🔴 THE CARD IS CLAIMED BEFORE ITS DECISION RUNS. The answer is recorded by
// the store's update of an OPEN ask only (attention.Store.Answer), and only
// then does the call run: a dismissal racing the Confirm either lands first
// (the answer is refused as not open, nothing runs) or is itself refused as
// not open (the call runs, the card says Confirm). It used to run the call and
// record the answer after it, so a dismissal in between left the phone a 409
// for a call that HAD run.
//
// A read or a write of the card that fails for any other reason (the database,
// a timeout) is returned as it is, the decision left pending: the card may
// well be open, and the owner's next Confirm runs it.
func (s *Server) hostDecisionForAnswer(ctx context.Context, id int64, answer string) (handled bool, rec attention.Ask, err error) {
	pending, ok := s.hostDecisions.peek(id)
	if !ok {
		if s.ext.Attention == nil {
			return false, rec, nil
		}
		a, err := s.ext.Attention.Get(ctx, id)
		if err != nil || !a.Asker.System || a.Asker.Label != hostDecisionLabel {
			return false, rec, nil
		}
		switch {
		case stepUpCardDecided(a):
			// Decided on another door (the phone, the browser's passkey): the
			// loser of a race, or a retry, is told so, and nothing more runs.
			return true, rec, errHostDecisionDecided
		case a.Status != attention.Open:
			// Closed (and its decision dropped then): a retry of a refused
			// Confirm says so, never that a restart lost it.
			return true, rec, errHostDecisionClosed
		case s.hostDecisions.isDeciding(id):
			// 🔴 ANOTHER DOOR HAS CLAIMED IT AND IS RECORDING ITS ANSWER: the
			// card is still open for that moment, and withdrawing it as lost
			// (below) would make the winner's claim fail and run nothing. Not
			// "decided" either: the winner's write may yet fail and put the
			// decision back — so retry.
			return true, rec, errHostDecisionBusy
		}
		if _, err := s.cancelAsk(ctx, id); err != nil && !errors.Is(err, attention.ErrNotOpen) {
			s.logger.Printf("step-up: withdraw lost card %d: %v", id, err)
		}
		return true, rec, errHostDecisionLost
	}
	// Every check BEFORE the decision is taken: a refused answer leaves it
	// pending for the owner's phone.
	p, ok := authz.From(ctx)
	if !ok || p.UserID != pending.owner {
		return true, rec, errHostDecisionLost
	}
	// 🔴 TWO DOORS, BOTH A FRESH PROOF MADE FOR THIS DECISION: the paired
	// phone's signed action (its principal's door, set only after the
	// signature verified), or a passkey ceremony in the browser bound to THIS
	// card (stepup_web_confirm.go; its proof names the card it was made for).
	door := stepUpDoor(ctx, p, id)
	if door == "" || pending.phoneOnly && door != stepUpDoorPhone {
		if pending.noWebUI {
			return true, rec, errHostDecisionNeedsPhoneOnly
		}
		return true, rec, errHostDecisionNeedsPhone
	}
	if answer != hostDecisionConfirm && answer != hostDecisionRefuse {
		return true, rec, fmt.Errorf("%w: answer %q or %q", attention.ErrInvalid, hostDecisionConfirm, hostDecisionRefuse)
	}
	if s.ext.Attention == nil {
		// Never: a card is filed in the attention store.
		return true, rec, errHostDecisionLost
	}
	// 🔴 A CLOSED CARD RUNS NOTHING. Dismissing a card (the Asks dismiss, the
	// phone's dismiss, a withdrawal) or its expiry closes the ask but cannot
	// reach this in-memory set, so its decision is still pending. The card's
	// own state is read here, on every door: a card that is not open (or is
	// gone) drops its decision and is refused as not open. A read that FAILED
	// says nothing about the card, so it drops nothing.
	card, err := s.ext.Attention.Get(ctx, id)
	switch {
	case errors.Is(err, attention.ErrNotFound):
		s.hostDecisions.take(id)
		return true, rec, errHostDecisionClosed
	case err != nil:
		return true, rec, fmt.Errorf("step-up: read card %d: %w", id, err)
	case card.Status != attention.Open:
		s.hostDecisions.take(id)
		return true, rec, errHostDecisionClosed
	}
	// 🔴 A ROUTE_REPLY WHOSE ROUTE STOPPED WAITING RUNS NOTHING (the route
	// sweep's backstop, stepup_route_cards.go): its route is read again as the
	// call would read it, and one that is no longer routed closes the card,
	// saying why, instead of running a call route_reply can only refuse.
	if answer == hostDecisionConfirm && pending.tool == routeReplyToolName && pending.confirm == nil {
		if r, closed := s.routeReplyRouteClosed(s.stepUpPrincipal(ctx, pending.owner), pending.args); closed {
			// 🔴 THE PHONE IS TOLD WHAT HAPPENED TO THE CARD, not what was
			// meant to: closed here, or another door has it (deciding it now:
			// retry; decided or closed it first: say so), or the store failed
			// to record the close (returned as it is, the decision pending
			// again: the owner's next Confirm closes it).
			switch _, cerr := s.closeRouteReplyCard(ctx, pending.owner, id, r); {
			case cerr == nil:
				return true, rec, errStepUpRouteClosed(r)
			case errors.Is(cerr, errHostDecisionBusy):
				return true, rec, errHostDecisionBusy
			case errors.Is(cerr, attention.ErrNotOpen), errors.Is(cerr, attention.ErrNotFound):
				if cur, gerr := s.ext.Attention.Get(ctx, id); gerr == nil && stepUpCardDecided(cur) {
					return true, rec, errHostDecisionDecided
				}
				return true, rec, errHostDecisionClosed
			default:
				return true, rec, cerr
			}
		}
	}
	// 🔴 THE SINGLE-EXECUTION GUARD: one door claims the decision; any other
	// reaching the card now finds none (and isDeciding).
	d, ok := s.hostDecisions.claim(id)
	if !ok {
		// Another door claimed it between the read above and here: it is
		// being decided (retry: the winner's write may yet fail and put it
		// back), or was (the card answered), or was closed.
		if s.hostDecisions.isDeciding(id) {
			return true, rec, errHostDecisionBusy
		}
		switch cur, gerr := s.ext.Attention.Get(ctx, id); {
		case gerr == nil && stepUpCardDecided(cur):
			return true, rec, errHostDecisionDecided
		case gerr == nil && cur.Status != attention.Open:
			return true, rec, errHostDecisionClosed
		}
		return true, rec, errHostDecisionLost
	}
	// The claim: open → answered, or nothing (see above). The mark is cleared
	// however this ends — a panic in the store included — so a card is never
	// left "being decided" for good.
	rec, err = func() (attention.Ask, error) {
		defer s.hostDecisions.settled(id)
		rec, err := s.ext.Attention.Answer(ctx, id, answer)
		if err != nil && !errors.Is(err, attention.ErrNotOpen) && !errors.Is(err, attention.ErrNotFound) {
			// Not recorded, for a reason that is not the card's: pending
			// again, for the owner's next Confirm (put before the mark
			// clears, so no door sees the card as lost in between).
			s.hostDecisions.put(id, d)
		}
		return rec, err
	}()
	switch {
	case errors.Is(err, attention.ErrNotOpen), errors.Is(err, attention.ErrNotFound):
		// Closed between the read and this write: dropped (taken above).
		if cur, gerr := s.ext.Attention.Get(ctx, id); gerr == nil && stepUpCardDecided(cur) {
			return true, rec, errHostDecisionDecided
		}
		return true, rec, errHostDecisionClosed
	case err != nil:
		return true, rec, fmt.Errorf("step-up: record card %d's answer: %w", id, err)
	}
	s.auditStepUpDecision(ctx, p, id, d.tool, answer, door)
	if answer == hostDecisionRefuse {
		if d.refuse != nil {
			d.refuse(ctx)
		}
		s.logger.Printf("step-up: card %d refused %s: %s from %s/%s not run", id, stepUpDoorWords(door), d.tool, d.host, d.caller.asker.MirrorSession)
		s.wakeStepUpDecided(ctx, rec, sessionwake.DecisionRefused)
		return true, rec, nil
	}
	var out string
	if d.confirm != nil {
		// muster's own decision (passkey_enrol.go), not a mirror door tool.
		out = d.confirm(ctx)
	} else {
		out = s.runStepUpTool(s.stepUpPrincipal(ctx, d.owner), d.host, d.caller, d.tool, d.args)
	}
	outcome, woke, why := "ran", sessionwake.DecisionConfirmed, ""
	if isToolErr(out) {
		outcome, woke = "ran and was refused: "+mirror.OneLine(out, 200), sessionwake.DecisionConfirmedFailed
		why = stepUpToolRefusal(d.tool, out)
	}
	// The session whose call raised the card is told it ran, or was refused
	// by the tool. 🔴 A CALL THAT RAN carries the word only, NEVER the tool's
	// output (what it did is read with the list tools). A call THE TOOL
	// REFUSED carries the refusal's "error" text, one line, cut — and only
	// for a tool whose refusals are muster's own words (stepUpRefusalRelay);
	// the line fences it as untrusted (renderWake). Without it the session
	// could only retry blind, each retry another phone confirmation.
	s.wakeStepUpRan(ctx, rec, woke, why)
	s.logger.Printf("step-up: card %d confirmed %s: %s from %s/%s %s", id, stepUpDoorWords(door), d.tool, d.host, d.caller.asker.MirrorSession, outcome)
	return true, rec, nil
}

// stepUpPrincipal is the principal a CONFIRMED owner-authority call runs
// under: the SAME owner who just confirmed it, on the phone or with a passkey
// (hostDecisionForAnswer checked the principal's user is the card's owner), at the door the
// call was asked through — authz.ViaMirrorHost — so the tool runs exactly as
// the mirror door would have run it. Never another user id.
//
// 🔴 A TEAM OWNER PANICS HERE (stepUpTeamRefusal). ViaMirrorHost is
// team-acting since team sharing 2b.2 (a team host's MCP door), so
// WithPrincipal no longer refuses a team at this door; this does. A team has
// no phone, and a team host files no card — every tool in hostStepUpTools is
// refused for a team token first (teamHostTools) — so a team owner here is a
// bug, never a decision to run.
func (s *Server) stepUpPrincipal(ctx context.Context, owner int64) context.Context {
	p := s.principalFor(ctx, owner, authz.ViaMirrorHost)
	if p.Team {
		panic(stepUpTeamRefusal)
	}
	return authz.WithPrincipal(context.WithoutCancel(ctx), p)
}

// stepUpTeamRefusal is stepUpPrincipal's panic on a team owner.
const stepUpTeamRefusal = "step-up: a team has no phone, and a team host files no step-up card (teamHostTools refuses every owner-authority tool)"

// runStepUpTool runs a confirmed owner-authority tool exactly as the mirror
// door would have, for caller c of host. ONLY hostDecisionForAnswer calls it
// (TestTheStepUpGateIsALedger).
func (s *Server) runStepUpTool(ctx context.Context, host string, c toolCaller, name, args string) string {
	// The chief's own: through its door, which binds the caller again (a chief
	// replaced, moved on or turned off since runs nothing).
	if text, ok := s.hostChiefMirrorTool(context.WithValue(ctx, stepUpConfirmedKey{}, true), host, false, c, name, args); ok {
		return text
	}
	if name == routeReplyToolName {
		return s.toolRouteReply(ctx, c, args)
	}
	if name == officerItemEnqueueTool {
		return s.toolOfficerItemEnqueue(ctx, c, args)
	}
	if name == chiefRestartTool {
		return s.toolChiefRestart(ctx, c, args)
	}
	if text, ok := s.sessionRouteToolCall(ctx, c, name, args); ok {
		return text
	}
	if text, ok := s.dispatchPluginMessageRouteTool(ctx, c, name, args); ok {
		return text
	}
	if text, ok := s.dispatchHoldTool(ctx, c, name, args); ok {
		return text
	}
	if text, ok := s.dispatchCallerTool(ctx, c, name, args); ok {
		return text
	}
	return toolErr("unknown tool %q", name)
}

// hostStepUpToolNames is the gated set, sorted (for the docs and the tests).
func hostStepUpToolNames() []string {
	var out []string
	for n := range hostStepUpTools {
		out = append(out, n)
	}
	slices.Sort(out)
	return out
}

// spawnedTokenWhy is hostSpawnStepUp's reason for a host token marked as
// one whose host has started agents (mirror.Token.SpawnedAt).
const spawnedTokenWhy = "has started agents for the chief with this host token (it stays marked until the token is rotated)"

// hostSpawnStepUp is why the call's host is gated as a machine that starts
// agents for the chief — a clause for the card — or "" when it is not one.
// Every read is the SERVER's, and none is anything a window can set:
//
//   - the token the call came with is marked (mirror_tokens.spawned_at,
//     0150): its host advertised -agent-spawn in a hello, or had a host
//     dispatch reserved on it, at any time. 🔴 NOTHING BUT ROTATING THE
//     TOKEN CLEARS IT. A spawned agent runs as the machine's user and can
//     read the token, so neither a restart of muster, nor the host no longer
//     advertising -agent-spawn, nor another connection with the same token
//     says anything about who holds it;
//   - an agent muster started there for the chief may still be running: a
//     host dispatch of the owner's on host that is not ended. 🔴 THIS IS WHAT
//     A ROTATION CANNOT CLEAR: a new token is unmarked, but the agent still
//     running there can read it, so the host stays gated until its spawned
//     agents have ended (docs: rotate only after that). An unreadable record
//     gates (the closed direction);
//   - the host's hello says it starts agents now (HostView.AgentSpawn).
func (s *Server) hostSpawnStepUp(ctx context.Context, host string) string {
	if t, ok := ctx.Value(mirrorHostCtxKey{}).(mirror.Token); ok && t.Host == host && t.SpawnedAt != nil {
		return spawnedTokenWhy
	}
	if st := s.hostDispatches(); st != nil {
		rows, err := st.OpenHostDispatchesOnHost(ctx, host)
		switch {
		case err != nil:
			s.logger.Printf("step-up: read host %s's open dispatches: %v; its door stays gated", host, err)
			return "could not be checked for agents muster started there that are still running"
		case len(rows) > 0:
			return "has an agent muster started there for the chief that has not ended"
		}
	}
	if s.ext.Mirror != nil {
		for _, v := range s.ext.Mirror.Hosts(ctx) {
			if v.Host == host && len(v.AgentSpawn) > 0 {
				return "starts agents for the chief (-agent-spawn)"
			}
		}
	}
	return ""
}

// routeReplySpare is what the owner's switch let through without a card
// (routeReplySpared's rule 2), for its audit row: the route and its
// destination kind.
type routeReplySpare struct {
	route plugins.Route
	// dest is the destination kind the switch allowed: routeDestRequest,
	// routeDestOneWay, routeDestTask, routeDestDecline or routeDestNoAnswer.
	dest string
}

// The internal destinations of a route's answer (routeReplyInternalDest).
const (
	routeDestRequest = "request" // the owner's own request: the chief's chat
	routeDestOneWay  = "one_way" // a one-way route: the chief's chat only
	routeDestTask    = "task"    // a comment on a task that is not a reference
	routeDestDecline = "decline" // a task or message handed back: the owner's own card or the chief, nothing on the task or to the sender
	// routeDestNoAnswer: a message its session says needs no answer: settled, nothing sent.
	routeDestNoAnswer = "no_answer"
)

// routeSpared is routeReplySpared's answer: carded, or which rule spares it.
type routeSpared int

const (
	// routeCarded: the gate files its card, as for every other call.
	routeCarded routeSpared = iota
	// routeSparedNoAgentRunning: rule 1 — the call runs as any uncovered call.
	routeSparedNoAgentRunning
	// routeSparedBySwitch: rule 2 — the gate runs the call itself, its answer
	// marked as one no card confirmed (plugins.WithAnswerUnconfirmed).
	routeSparedBySwitch
	// routeSparedSessionRoute: rule 0 — a reply to a session's own route
	// (session_route); the call runs as any uncovered call.
	routeSparedSessionRoute
)

// routeReplySpared is THE ONE PREDICATE for a route_reply that files no card
// on a machine the step-up gate covers (hostOfficers: the machine runs a host
// officer). Both rules need the same binding first: args name a route still
// known to this owner that was routed to c's own session ON c's own host (the
// route records both: plugins.Route.SentToMirrorSessionOn; route_reply checks
// the binding again), and c is not a remote caller (its machine is not
// mirrored here, so nothing about it can be read). Then either:
//
//  0. A REPLY TO A SESSION'S ROUTE (operator decision on #1429, Q1: "exempt
//     both"): a route one of the owner's own sessions sent with session_route
//     (plugins.Route.IsSessionRequest), still waiting. Its answer stays on the
//     route for that session to read — it reaches no chief, no task and no
//     one outside muster — so it runs on ANY covered machine, whatever the
//     switch says. Only that kind of route: a plugin message's, a task's and
//     a chief's request route keep rules 1 and 2.
//  1. THE MACHINE ONLY STARTS AGENTS AND RUNS NONE NOW (operator decision):
//     no host officer on it, and no agent muster started there is still
//     running. Any destination.
//  2. THE OWNER'S SWITCH, "Let sessions answer routed requests without
//     confirming" (route_reply_pref.go; on by default, never for a team), and
//     the answer stays INSIDE muster (routeReplyInternalDest): the chief's
//     chat, a comment on a task that is not a reference, or a task handed back
//     (decline), which reaches the owner's own card only. On ANY covered
//     machine — a host officer's, or one with spawned agents running — which
//     is the deliberate exception to "a covered caller always asks"
//     (docs/decisions.md). Each such skip writes an audit_log row first, and a
//     skip whose row cannot be written is not made.
//
// 🔴 NEVER SPARED BY RULE 2: a reply to an outside sender's plugin message
// (its answer leaves muster; where it goes is still answerRoute's allowlist
// rule), and a comment on a reference task (it is sent to the task's
// upstream). NEVER SPARED BY EITHER: a remote caller, a route sent to another
// session or another host, and every other gated tool (only route_reply
// reaches here).
func (s *Server) routeReplySpared(ctx context.Context, c toolCaller, args string, hostOfficers bool) routeSpared {
	// 🔴 NOR A CALLER THAT IS NOT THE SESSION IT NAMES, by any rule: every one below
	// rests on the route having been sent to that session.
	if c.remote || c.unproven || !routesOn(s.ext) {
		return routeCarded
	}
	var in struct {
		RouteID  string `json:"route_id"`
		Decline  bool   `json:"decline"`
		NoAnswer bool   `json:"no_answer"`
	}
	if err := json.Unmarshal([]byte(orEmptyJSON(args)), &in); err != nil || !plugins.ValidRouteID(in.RouteID) {
		return routeCarded
	}
	r, err := s.ext.Routes.Route(ctx, in.RouteID)
	if err != nil || !r.SentToMirrorSessionOn(c.asker.MirrorHost, c.asker.MirrorSession) {
		return routeCarded
	}
	// Rule 0: a session's route, still waiting (one that is not is refused by
	// the tool itself).
	if r.IsSessionRequest() && r.State == plugins.RouteRouted {
		return routeSparedSessionRoute
	}
	// Rule 1. 🔴 NOT WHILE AN AGENT MUSTER STARTED MAY BE RUNNING THERE. The
	// session a caller names is its claim, and a spawned agent on this very
	// host can name the routed (owner's) pane: while any host dispatch on it
	// is open, rule 1 does not apply.
	if !hostOfficers {
		st := s.hostDispatches()
		if st == nil {
			return routeSparedNoAgentRunning
		}
		if open, err := st.OpenHostDispatchesOnHost(ctx, c.asker.MirrorHost); err == nil && len(open) == 0 {
			return routeSparedNoAgentRunning
		}
	}
	// Rule 2. 🔴 THE ACCEPTED RISK (operator decision): on a machine that also
	// runs host officers or other agents, one of them could answer in the
	// routed session's place (it can name the session's pane), and that answer
	// reaches the owner's chief as input, or a local task's comments, with no
	// card. Never anyone outside muster; audited. A task that becomes a
	// reference before the relay keeps the answer local (relayTaskRoute).
	//
	// Only a route still WAITING: one that is not would be refused by the tool,
	// and must leave no audit row of a card skipped.
	if r.State != plugins.RouteRouted {
		return routeCarded
	}
	dest := s.routeReplyInternalDest(ctx, r)
	if in.Decline && (r.IsTask() || r.MessageID > 0) {
		// A task handed back reaches only the owner, on their own card, whatever
		// the task is: no comment, nothing upstream. A message handed back reaches
		// only the chief, never its sender (declineRoute).
		dest = routeDestDecline
	}
	if in.NoAnswer && r.MessageID > 0 {
		// Nothing leaves muster: the message is settled with the session's words.
		dest = routeDestNoAnswer
	}
	if dest == "" {
		return routeCarded
	}
	p, _ := authz.From(ctx)
	if !s.routeReplyNoConfirmOn(ctx, p.UserID) {
		return routeCarded
	}
	sp := routeReplySpare{route: r, dest: dest}
	if !s.auditRouteReplyNoConfirm(ctx, c, sp) {
		return routeCarded
	}
	s.logger.Printf("step-up: route %s: route_reply from %s/%s files no card (%s; the owner's answer-without-confirming switch is on)",
		r.RouteID, c.asker.MirrorHost, c.asker.MirrorSession, dest)
	return routeSparedBySwitch
}

// routeReplyInternalDest is where r's answer goes when it stays inside muster
// — routeDestRequest or routeDestOneWay (Route.AnswersToChief: the chief's
// chat), routeDestTask (a comment on a task that is NOT a reference) — or ""
// when it may leave muster: a plugin message's reply to its sender, or a
// comment on a reference task (queued for the task's upstream: the plugin
// that synced it, queueIfReference). A task that cannot be read is "" (the
// card is filed).
func (s *Server) routeReplyInternalDest(ctx context.Context, r plugins.Route) string {
	switch {
	case r.IsTask():
		// First: a task route is internal only when its task is not a
		// reference, whatever else it is.
		if s.ext.Notes == nil {
			return ""
		}
		n, err := s.ext.Notes.Get(ctx, r.TaskID)
		if err != nil || n.IsReference() {
			return ""
		}
		return routeDestTask
	case r.IsRequest():
		return routeDestRequest
	case r.AnswersToChief():
		return routeDestOneWay
	}
	return ""
}

// stepUpHoldSummary is what a dispatch_approve card says it starts: the held
// request itself (holdSummary, and the Claude account), read from the hold
// args names — never only its id. "" and false when the hold cannot be read
// (no card is filed then: the tool would refuse it too).
func (s *Server) stepUpHoldSummary(ctx context.Context, args string) (string, bool) {
	if s.ext.ChiefDispatch == nil {
		return "", false
	}
	var in struct {
		HoldID string `json:"hold_id"`
	}
	if err := json.Unmarshal([]byte(orEmptyJSON(args)), &in); err != nil || strings.TrimSpace(in.HoldID) == "" {
		return "", false
	}
	hold, err := s.ext.ChiefDispatch.DispatchHold(ctx, strings.TrimSpace(in.HoldID))
	if err != nil {
		return "", false
	}
	var h heldDispatch
	if err := json.Unmarshal(hold.Detail, &h); err != nil || h.Target == "" {
		return "", false
	}
	sum := holdSummary(h)
	if h.CCAccount == "" {
		sum += " (muster chooses the Claude account)"
	}
	return sum + stepUpPromptBlock(h.Prompt), true
}

// stepUpPromptShown is how many characters of a held start's instructions a
// dispatch_approve card shows. They are its preview, with the hold's summary,
// which a card holds up to attention.MaxStepUpPreviewRunes (2,600) of;
// 1,500 here keeps the summary and the block under it. A held prompt may
// be up to chiefPromptMax (8 KiB), more than any card can carry, so a longer
// one is shown as an EXCERPT and the card says so.
const stepUpPromptShown = 1500

// stepUpPromptBlock is the card's instructions block: their length and the
// SHA-256 of the full text, then the text itself — in full when it fits, or
// labelled as an excerpt of its first stepUpPromptShown characters, with a
// plain warning that the rest is not on the card.
func stepUpPromptBlock(prompt string) string {
	if prompt == "" {
		return ""
	}
	r := []rune(prompt)
	head := fmt.Sprintf("%d characters, SHA-256 %s", len(r), promptDigest(prompt))
	if len(r) <= stepUpPromptShown {
		return "\n\nThe instructions in full (" + head + "):\n" + prompt
	}
	return fmt.Sprintf("\n\nAN EXCERPT of the instructions: the first %d of %s:\n%s…\n\n⚠ The other %d characters are NOT shown on this card. "+
		"Confirm only if you know what the rest says; otherwise refuse, and read the full text in the session that asked.",
		stepUpPromptShown, head, string(r[:stepUpPromptShown]), len(r)-stepUpPromptShown)
}

// stepUpCardConfirms is what a paired phone's challenge for an action on ask
// target says it confirms (the challenge's `confirms`): the confirmation
// card's own text, when target is a card whose decision is pending for the
// device's owner; "" for any other ask, a lost card, or another owner's.
//
// It is DISPLAY, never authority: the challenge it rides on is the same
// single-use, two-minute challenge bound to the card's id and the sha256 of
// the exact answer, and hostDecisionForAnswer still refuses every door but
// the paired phone. It is read from the pending decision itself — the text the
// card was filed with, in memory beside the decision it runs — so what the
// phone's prompt shows and what a Confirm runs cannot come from two places.
func (s *Server) stepUpCardConfirms(ctx context.Context, target string) string {
	id, err := strconv.ParseInt(target, 10, 64)
	if err != nil || id <= 0 {
		return ""
	}
	d, ok := s.hostDecisions.peek(id)
	if !ok {
		return ""
	}
	if p, ok := authz.From(ctx); !ok || p.UserID != d.owner {
		return ""
	}
	return d.question
}

// hostChiefStepUpExempt (a chief that is Claude Code; one that is not asks first:
// session_tap.go's chiefNoTapTools) is EVERY chief-only tool the mirror door can serve to
// the window muster started for the owner's chief on its chosen host
// (chief_host.go, MUSTER_CHIEF_RUNTIME=host), with why it files no step-up
// card there. 🔴 A RECORDED OPERATOR DECISION, NOT AN OMISSION (three
// components PR 5a, round 0's Q1): the chosen machine is the trust boundary,
// as a machine whose join the owner approved already is — choosing it takes
// a fresh sign-in (chiefHostGate), and the Account page says what it trusts
// (ChiefHostBoundary): any program of that machine's user, and anyone holding
// its muster token who learns the chief's Claude session id, can act as the
// chief with these. Each is served only to that one window
// (hostChiefCaller), as the chief's row, under the agent door's own checks.
// TestEveryHostChiefToolIsClassifiedForTheStepUp holds this map to agentTools'
// chief-only MCP tools in both directions: a new chief tool is classified
// here, or gated, before it reaches the mirror door.
var hostChiefStepUpExempt = map[string]string{
	askOwnerTool:                 hostChiefTrusted + "; it only files the chief's question card for the owner to answer",
	"task_create_gated":          hostChiefTrusted + "; the task it files waits for the owner's approval",
	"reply_draft":                hostChiefTrusted + "; the draft waits for the owner's approval before anything is sent",
	"plugin_message_settle":      hostChiefTrusted + "; marks a delivered message as needing nothing",
	"routing_rule_propose":       hostChiefTrusted + "; only the owner's tap on its card makes the rule run",
	"officer_spawn_share":        hostChiefTrusted + "; lends or takes back the owner's own host officer spawn rows to a team the owner operates",
	"fleet_list":                 hostChiefTrusted + "; a read of the owner's fleet",
	"focus_search":               hostChiefTrusted + "; a read of the owner's sessions' focus",
	"fleet_find":                 hostChiefTrusted + "; a read of which of the owner's sessions muster recorded on a repo, pull request, branch or task",
	"sessions_overview":          hostChiefTrusted + "; a read of the owner's live sessions, transcripts included",
	"session_context":            hostChiefTrusted + "; a read of one of the owner's sessions",
	"session_arc":                hostChiefTrusted + "; a read of one of the owner's sessions' Cairn arc, made by that session's own host, returned as fenced data",
	"session_cairn_search":       hostChiefTrusted + "; a search of one of the owner's sessions' Cairn entries, made by that session's own host, screened and returned as fenced data",
	"session_rename":             hostChiefTrusted + "; renames one of the owner's sessions through the owner's own rename, undone by renaming it back",
	"user_messages":              hostChiefTrusted + "; a read of the owner's own messages to sessions",
	"fleet_report":               hostChiefTrusted + "; a read of the owner's fleet",
	"route_to_session":           hostChiefTrusted + "; routes the owner's request or a message into one of the owner's sessions, as the chief does in a pod",
	"route_many":                 hostChiefTrusted + "; one owner request to several of the owner's sessions, as the chief does in a pod",
	"call_invite":                hostChiefTrusted + "; pastes muster's fixed call-invite prompt into one of the owner's sessions once HQ vouches for the invite (an ask HQ does not confirm as the owner's waits for the owner's card)",
	"agent_dispatch":             hostChiefTrusted + "; starts an agent within the chief's caps, or files the approval card the owner answers",
	"task_forward":               hostChiefTrusted + "; forwards a task to the agent working it",
	"task_route_attention":       hostChiefTrusted + "; puts a task in the owner's attention queue",
	"repos_list":                 hostChiefTrusted + "; a read of the owner's connected repositories",
	chiefSlotsCardTool:           hostChiefTrusted + "; it only raises the owner's slots card, whose Stops are the owner's taps",
	"succession_propose":         hostChiefTrusted + "; only the owner's tap on its card starts the successor",
	"end_session_propose":        hostChiefTrusted + "; only the owner's tap ends the session",
	attentionListTool:            hostChiefTrusted + "; a read of the owner's attention queue",
	"answer_session_question":    hostChiefTrusted + "; the chief's answer to a session's chief_ask",
	"chief_officers_list":        hostChiefTrusted + "; a read of the owner's officers",
	"chief_officer_read":         hostChiefTrusted + "; a read of one of the owner's officers",
	"chief_officer_message":      hostChiefTrusted + "; a message to one of the owner's officers",
	"chief_officer_control":      hostChiefTrusted + "; pause, resume or run now one of the owner's officers",
	"chief_officer_schedule":     hostChiefTrusted + "; one of the owner's officers' schedules",
	"chief_officer_confirm_card": hostChiefTrusted + "; files a confirm card; the approval stays the owner's",
}

// hostChiefTrusted is every hostChiefStepUpExempt entry's first clause.
const hostChiefTrusted = "the chief's own tool, on the machine the owner chose for it with a fresh sign-in (the trust boundary, by operator decision)"
