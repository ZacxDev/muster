package api

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/ccpool"
	"github.com/ZacxDev/muster/internal/chiefpref"
	"github.com/ZacxDev/muster/internal/mirror"
)

// ---------------------------------------------------------------------------
// THE CHIEF ON A MACHINE AT ITS CLAUDE ACCOUNT'S LIMIT (chief_limit.go is the
// pod chief's half; docs/chief.md "When the chief's Claude account reaches its
// limit").
//
// A chief on a machine runs `claude` in a tmux window there, on the machine's
// own Claude Code login, and its turns never pass through muster's gateway, so
// nothing ever moved it: it hit the limit and stayed there. Now:
//
//  1. THE LIMIT IS SEEN where the send queue sees it: the host reads the
//     window's transcript and reports a turn that ended in a usage limit
//     (mirror.TurnError, kind usage_limit, with the reset it states). The host
//     chief's reconciler (reconcileHostChief, on every listing and sweep) asks
//     checkHostChiefLimit, once per limit record (its time): a second listing
//     of the same record does nothing.
//
//  2. THE ACCOUNT IS MARKED AND ANOTHER CHOSEN by the account pool's own rules
//     (ChiefAccountSwitch: ccpool.MarkFailure and ChooseFailover over the
//     owner's accounts). The chief's current account is muster's record
//     (chiefpref.HostChief.Account, migration 0222): "" is the machine's own
//     login, which is no pool account and is not marked.
//
//  3. THE CHIEF IS RESTARTED IN PLACE ON THE NEW ACCOUNT (a Relaunch spawn,
//     mirror.AgentSpawnReq): the same window and scratch directory, `claude
//     --resume` of the same conversation, the account's token handed over in
//     a 0600 file (internal/mirrorhost chief_relaunch.go). Its first message
//     says it moved, naming the account by its place (chieflimit.Label), and
//     carries the owner's message the limit refused — the text muster pasted
//     into that window, matched by the transcript's prompt digest — ONCE: a
//     message already carried is never carried again (relaunched.sent).
//
//  4. NO ACCOUNT LEFT, or a machine whose muster-mirror cannot take an
//     account (no SpawnReadiness.ChiefAccount): the owner's notice says when
//     Claude is back (raiseChiefLimitNotice, which reaches the phone).
//
// 🔴 THE TOKEN IS READ ONLY TO BE SENT, AND NEVER LOGGED. ChiefAccountSwitch
// .ClaudeAccountToken is its one reader here; it goes into the spawn request
// and nowhere else (AgentSpawnReq.String hides it). Log lines name accounts,
// never tokens; the chat and the notice name neither.
// ---------------------------------------------------------------------------

// ChiefAccountSwitch is the account pool's half of the host chief's failover:
// an optional extension of [AgentKinds] (internal/cmd/server's kindSet).
type ChiefAccountSwitch interface {
	// MarkClaudeLimit records owner's account as at its usage limit, detail
	// stating the reset ("resets Dec 7, 9:45pm (UTC)"), as a turn's usage
	// limit marks it (ccpool.Pool.MarkFailure).
	MarkClaudeLimit(ctx context.Context, owner int64, account, detail string) error
	// ClaudeFailoverTarget is the account to move to from from (""
	// for none of the pool's): ccpool.Pool.FailoverTarget.
	ClaudeFailoverTarget(ctx context.Context, owner int64, from string) (string, bool, error)
	// ClaudeAccountToken is owner's account's token (ccpool.Pool.Token).
	ClaudeAccountToken(ctx context.Context, owner int64, account string) (string, error)
}

// hostLimitSeen is the limit record checkHostChiefLimit last acted on for an
// owner, and the prompt it last carried.
type hostLimitSeen struct {
	spawn int64
	at    int64
	// sent is the prompt digest last carried into a relaunch: the same
	// message is never carried twice.
	sent string
	// busy: a relaunch is in flight.
	busy bool
}

// hostChiefPasted is the last text muster pasted into an owner's chief window
// (a Send from its Rendered view, a plugin message, a question), by digest:
// what a relaunch carries when the transcript says the limit refused it.
type hostChiefPasted struct {
	spawn  int64
	digest string
	text   string
}

// noteHostChiefPaste remembers text as pasted into owner's chief window
// (host, window) when that window is the chief's recorded one.
func (s *Server) noteHostChiefPaste(ctx context.Context, owner int64, host, session, window, text string) {
	if !s.hostChiefOn() || owner <= 0 || session != mirror.AgentSpawnSession || window == "" {
		return
	}
	rec, err := s.ext.ChiefHost.HostChief(s.hostDispatchPrincipal(ctx, owner), owner)
	if err != nil || rec.Host != host || rec.Window != window {
		return
	}
	st := &s.chiefLimit
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.pasted == nil {
		st.pasted = map[int64]hostChiefPasted{}
	}
	st.pasted[owner] = hostChiefPasted{spawn: rec.SpawnID, digest: mirror.PromptDigest(text), text: text}
}

// hostChiefAccountReady reports whether v's muster-mirror starts the chief on
// an account muster sends and restarts it in place (SpawnReadiness.ChiefAccount).
func hostChiefAccountReady(v mirror.HostView) bool {
	return v.SpawnReady != nil && v.SpawnReady.ChiefAccount
}

// checkHostChiefLimit is step 1 onwards for owner's chief, recorded as rec and
// up: nothing unless the window's latest turn ended in a usage limit not yet
// acted on.
func (s *Server) checkHostChiefLimit(ctx context.Context, owner int64, rec chiefpref.HostChief) {
	if rec.Window == "" || rec.Session == "" {
		return
	}
	as := s.ext.Mirror.AgentState(ctx, rec.Host, mirror.AgentSpawnSession, rec.Window)
	e := as.TurnError
	if e == nil || e.Kind != mirror.TurnErrorLimit || as.Session != rec.Session {
		return
	}
	st := &s.chiefLimit
	st.mu.Lock()
	if st.host == nil {
		st.host = map[int64]hostLimitSeen{}
	}
	seen := st.host[owner]
	if seen.busy || (seen.spawn == rec.SpawnID && seen.at == e.At) {
		st.mu.Unlock()
		return
	}
	seen.spawn, seen.at = rec.SpawnID, e.At
	// The message to carry: the one this limit refused, when muster pasted it
	// and has not carried it before.
	carry := ""
	if p, ok := st.pasted[owner]; ok && e.Rejected && e.Prompt != "" && p.spawn == rec.SpawnID && p.digest == e.Prompt && seen.sent != e.Prompt {
		carry = p.text
	}
	st.host[owner] = seen
	st.mu.Unlock()

	now := s.chiefLimitNow()
	resets := time.Time{}
	if e.ResetsAt > 0 {
		resets = time.UnixMilli(e.ResetsAt)
	}
	sw, _ := s.ext.Kinds.(ChiefAccountSwitch)
	if sw == nil {
		s.logger.Printf("chief: owner %d: the chief on %s hit its Claude usage limit; no account pool to move it to", owner, rec.Host)
		s.raiseChiefLimitNotice(ctx, owner, chiefLimitNoticeText(resets, now, false))
		return
	}
	if rec.Account != "" {
		detail := "Claude usage limit reached in the chief's window"
		if !resets.IsZero() {
			detail += " · " + ccpool.ResetPhraseAt(resets)
		}
		if err := sw.MarkClaudeLimit(ctx, owner, rec.Account, detail); err != nil {
			s.logger.Printf("chief: owner %d: mark account %s at its limit: %v", owner, rec.Account, err)
		}
	}
	to, ok, err := sw.ClaudeFailoverTarget(ctx, owner, rec.Account)
	if err != nil || !ok {
		if err != nil {
			s.logger.Printf("chief: owner %d: read the Claude accounts for the chief's failover: %v", owner, err)
		}
		s.logger.Printf("chief: owner %d: the chief on %s hit its Claude usage limit (account %q) and no other account is usable",
			owner, rec.Host, rec.Account)
		at := s.hostChiefEarliestReset(ctx, owner, resets)
		s.raiseChiefLimitNotice(ctx, owner, chiefLimitNoticeText(at, now, false))
		return
	}
	v, online := s.officerHostView(ctx, rec.Host)
	if !online || !hostChiefAccountReady(v) {
		s.logger.Printf("chief: owner %d: the chief on %s hit its Claude usage limit; account %s is usable, but that machine's "+
			"muster-mirror cannot move the chief to it (update muster there)", owner, rec.Host, to)
		s.raiseChiefLimitNotice(ctx, owner, chiefLimitNoticeText(resets, now, false)+
			" Another Claude account is free, but muster on "+rec.Host+" is too old to move the chief to it: update it there.")
		return
	}
	token, err := sw.ClaudeAccountToken(ctx, owner, to)
	if err != nil || token == "" {
		s.logger.Printf("chief: owner %d: read account %s for the chief's failover: %v", owner, to, err)
		return
	}
	sp, ok := s.ext.Mirror.(mirrorSpawner)
	if !ok {
		return
	}
	req := mirror.AgentSpawnReq{Runtime: mirror.SpawnRuntimeClaude, Prompt: hostChiefRelaunchPrompt(s.accountLabel(ctx, owner, to), carry),
		Name: agents.ChiefNameFor(owner), Scratch: true, Credential: token, Relaunch: true, Resume: rec.Session}
	st.mu.Lock()
	seen = st.host[owner]
	seen.busy = true
	if carry != "" {
		seen.sent = e.Prompt
	}
	st.host[owner] = seen
	st.mu.Unlock()
	rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Minute)
	run := func() {
		defer cancel()
		defer func() {
			st.mu.Lock()
			seen := st.host[owner]
			seen.busy = false
			st.host[owner] = seen
			st.mu.Unlock()
		}()
		w, err := sp.SpawnAgent(rctx, rec.Host, rec.SpawnID, req)
		if err != nil {
			var refused *mirror.SpawnRefusedError
			why := err.Error()
			if errors.As(err, &refused) {
				why = refused.Code + ": " + refused.Detail
			}
			s.logger.Printf("chief: owner %d: restart the chief on %s on account %s: %s", owner, rec.Host, to, why)
			return
		}
		if _, err := s.ext.ChiefHost.RecordChiefAccount(rctx, owner, rec.SpawnID, rec.Host, to); err != nil {
			s.logger.Printf("chief: owner %d: record the chief's account %s: %v", owner, to, err)
		}
		if w.AgentSession != "" && w.AgentSession != rec.Session && mirror.ValidClaudeSession(w.AgentSession) {
			_, _ = s.ext.ChiefHost.RecordChiefSpawnSession(rctx, owner, rec.SpawnID, rec.Host, rec.Window, w.AgentSession)
		}
		carried := "no message to send again"
		if carry != "" {
			carried = "its refused message sent again, once"
		}
		s.logger.Printf("chief: owner %d: the chief on %s hit its Claude usage limit on account %q; restarted in place on account %s (%s)",
			owner, rec.Host, rec.Account, to, carried)
		s.settleChiefLimitNotice(rctx, owner)
	}
	safeGo(s.logger, "host chief account failover", run)
}

// hostChiefEarliestReset is when owner's chief can run on Claude again: the
// pool's earliest stated reset, else the one its own limit stated.
func (s *Server) hostChiefEarliestReset(ctx context.Context, owner int64, stated time.Time) time.Time {
	if s.ext.Kinds != nil {
		if states, err := s.ext.Kinds.ClaudeAccountStates(ctx, owner); err == nil {
			if at, ok := ccpool.EarliestReset(states, s.chiefLimitNow()); ok {
				return at
			}
		}
	}
	return stated
}

// hostChiefRelaunchCarryMax bounds the carried message inside the relaunch's
// prompt (mirror.MaxSpawnPrompt is the whole prompt's).
const hostChiefRelaunchCarryMax = mirror.MaxSpawnPrompt - 1024

// hostChiefRelaunchPrompt is the relaunched chief's next message: the chief
// preface (the host's guard: never a subcommand name), that it moved and to
// which account by its place, and the owner's refused message when there is
// one. The owner's own words are not fenced: they are what the owner typed to
// the chief, sent again.
func hostChiefRelaunchPrompt(label, carry string) string {
	p := mirror.ChiefSpawnPreface + ". Your Claude account reached its usage limit, so muster restarted you on " + label +
		", in the same conversation."
	if carry == "" {
		return p + " If your owner's last message got no answer, tell them in one line and ask them to send it again."
	}
	if len(carry) > hostChiefRelaunchCarryMax {
		carry = strings.ToValidUTF8(carry[:hostChiefRelaunchCarryMax], "") + "… [cut: ask your owner for the rest]"
	}
	return p + " Your owner's last message did not reach you; here it is again:\n\n" + carry
}

// hostChiefCredential is the token owner's chief on host starts on: the
// recorded account's, when host's muster-mirror takes one; "" for the
// machine's own login (no account recorded, an older muster-mirror, or an
// account gone from the pool, which is then forgotten).
func (s *Server) hostChiefCredential(ctx context.Context, owner int64, rec chiefpref.HostChief) string {
	if rec.Account == "" {
		return ""
	}
	sw, _ := s.ext.Kinds.(ChiefAccountSwitch)
	v, online := s.officerHostView(ctx, rec.Host)
	if sw == nil || !online || !hostChiefAccountReady(v) {
		return ""
	}
	tok, err := sw.ClaudeAccountToken(ctx, owner, rec.Account)
	if err != nil || tok == "" {
		s.logger.Printf("chief: owner %d: the chief's account %s is not in the pool any more; it starts on the machine's own login",
			owner, rec.Account)
		if _, err := s.ext.ChiefHost.RecordChiefAccount(ctx, owner, rec.SpawnID, rec.Host, ""); err != nil {
			s.logger.Printf("chief: owner %d: forget the chief's account: %v", owner, err)
		}
		return ""
	}
	return tok
}
