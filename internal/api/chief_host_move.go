package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/chiefpref"
	"github.com/ZacxDev/muster/internal/mirror"
	"github.com/ZacxDev/muster/internal/officers"
)

// ---------------------------------------------------------------------------
// MOVING THE CHIEF BETWEEN A POD AND A MACHINE (docs/design/three-components.md,
// "As built: PR 5c").
//
// POD (or Compose container) → MACHINE: the owner's explicit choice on
// Account → Chief → Runs on, posted with move=1 to the same route, behind the
// same fresh sign-in (chiefHostGate), as choosing a machine. moveChiefToHost:
//
//  1. quiesces the chief: its session claim and its turn gate, exactly as
//     replaceChief does (quiesceChief), so no turn is in flight while it moves;
//  2. retires its instance through the provisioner (RetireInstance: the pod
//     and its namespace are removed, the row is KEPT, stopped). A failure here
//     changes nothing a retry cannot finish: the row is still the pod chief;
//  3. swaps the row in ONE transaction (agents.PGStore.SwapForHostRow): the
//     pod chief's row is deleted and the host chief's row, same reserved name,
//     inserted — there is never a moment with two chief rows or none;
//  4. and the caller then starts the chief on the machine, as choosing one
//     does (startHostChief).
//
// 🔴 NEVER TWO CHIEFS: the pod is gone (2) before the machine's chief is sent
// (4), and the identity is the row: the old row's credentials (its hooks
// token, its secrets) are deleted with it (3), so an instance a provisioner
// could not reach — a Compose container whose install no longer runs the
// compose runtime — can no longer act as the chief.
//
// 🔴 RETRY-SAFE BY READING STATE: a retry finds the row still provisioned
// (back to 1: a retired instance's teardown answers not-found, which is done)
// or already the host row (choosing the machine, which starts nothing while
// the chief is up there: hostChiefRunning).
//
// WHAT HAPPENS TO THE POD CHIEF'S CONVERSATION, plainly (the Account page
// says it before the owner confirms): it ends. The pod and its Claude
// conversation are removed, and its chat history in muster is deleted with its
// row, as replacing the chief deletes it. The chief on the machine starts a
// new conversation, whose first message says who it is.
//
// MACHINE → POD is replaceChief (POST /api/chief/replace, `muster chief
// replace`): it deletes a host chief's row through retireHostChiefRow (the
// provisioner refuses a host row) and creates the pod chief.
// ---------------------------------------------------------------------------

// ChiefHostOffState is Account → Chief's sentence for a chief whose row runs
// on host when this install no longer offers the chief on a host
// (MUSTER_CHIEF_RUNTIME unset or none beside an agent provisioner): what it is
// now, and the way back to a chief here.
func ChiefHostOffState(host string) string {
	return "Your chief was set up to run on " + host + ", and this install no longer runs the chief on a machine " +
		"(MUSTER_CHIEF_RUNTIME). It is not your chief now: nothing is sent to it, and its window there, if still open, " +
		"has no chief tools; close it. To have a chief here again, replace it (`muster chief replace`), which removes " +
		"this one and creates one in a pod; or set MUSTER_CHIEF_RUNTIME=host again to keep it on " + host + "."
}

// chiefInstanceRetirer is the provisioner's teardown of an instance that
// keeps its row (agentprovision.Adapter.RetireInstance), asserted rather than
// added to Provisioner: only the move uses it.
type chiefInstanceRetirer interface {
	RetireInstance(ctx context.Context, agentID int64) error
}

// hostRowSwapper is the agents store's one-transaction swap of a provisioned
// row for a host row of the same name (agents.PGStore.SwapForHostRow).
type hostRowSwapper interface {
	SwapForHostRow(ctx context.Context, id int64, a agents.Agent) (agents.Agent, error)
}

// hostRowDeleter is the agents store's delete of a HOST row only
// (agents.PGStore.DeleteHostRow): the one way a host chief's row is removed.
type hostRowDeleter interface {
	DeleteHostRow(ctx context.Context, id int64) (bool, error)
}

var (
	// errHostChiefNoMove: this install cannot move a container chief (its
	// provisioner cannot retire an instance, or its store cannot swap rows).
	errHostChiefNoMove = errors.New("this install cannot move a chief out of its container")
	// errHostChiefBusy: a turn is in flight to the chief, or another
	// operation holds it; nothing was changed.
	errHostChiefBusy = errors.New("the chief is busy")
)

// hostChiefMoveOffered reports whether this install can move a container
// chief to a machine: a store that swaps rows, and either a provisioner that
// retires an instance or none at all (then no instance muster can reach is
// left: the row, and with it the old chief's credentials, is what goes).
func (s *Server) hostChiefMoveOffered() bool {
	if _, ok := s.ext.Agents.(hostRowSwapper); !ok {
		return false
	}
	if s.ext.Provisioner == nil {
		return true
	}
	_, ok := s.ext.Provisioner.(chiefInstanceRetirer)
	return ok
}

// ownersContainerChief is owner's chief row when it is PROVISIONED (a pod, or
// the Compose container), else the zero Agent. ctx acts as the owner.
func (s *Server) ownersContainerChief(ctx context.Context, owner int64) (agents.Agent, error) {
	list, err := s.ext.Agents.List(ctx)
	if err != nil {
		return agents.Agent{}, err
	}
	name := agents.ChiefNameFor(owner)
	for _, a := range list {
		if a.Name == name && a.OwnerID == owner && a.Provisioned() {
			return a, nil
		}
	}
	return agents.Agent{}, nil
}

// quiesced is the hold quiesceChief takes on a chief: release gives its
// session claim back, reopen opens its turn gate. err (with its HTTP code)
// says why nothing was taken.
type quiesced struct {
	release, reopen func()
	recovered       []int64
	code            int
	err             error
	// busy: refused because a turn is in flight or another operation holds
	// the chief (a retry later can succeed), not because something failed.
	busy bool
}

// quiesceChief takes chief old's SESSION CLAIM and closes its TURN GATE, so no
// turn reaches it until the caller is done (replaceChief, moveChiefToHost),
// and settles plugin deliveries a dead process left `delivering` to it.
//
// 🔴 A ROW STILL `delivering` TO THE CHIEF NOW WAS LEFT BY A DEAD PROCESS.
// Every live delivery holds this chief's session claim for its whole turn and
// settles its row before releasing it (plugins.Deliverer.Deliver), and WE hold
// the claim — so no delivery is in progress, and a `delivering` row can only
// be a crashed one's. It is settled exactly as the next delivery's crash
// recovery would settle it (unconfirmed, audited, never resent), and reported.
// Refusing instead would block the change until a delivery to the OLD chief
// recovered it — possibly forever.
func (s *Server) quiesceChief(ctx context.Context, old agents.Agent) quiesced {
	claimOwner := chiefReplaceClaimPrefix + randomHex(6)
	won, err := s.ext.Agents.ClaimKickoff(ctx, old.ID, claimOwner, chiefReplaceClaimTTL)
	if err != nil {
		return quiesced{code: http.StatusInternalServerError, err: fmt.Errorf("could not take the chief's session claim; nothing was changed: %v", err)}
	}
	if !won {
		// ClaimKickoff also answers false for a row that is GONE: a second
		// change arriving after the first already removed it. Say which.
		if _, gerr := s.ext.Agents.Get(ctx, old.ID); gerr != nil {
			return quiesced{code: http.StatusConflict, err: fmt.Errorf("the chief %s (id %d) was removed after this call read it — another "+
				"replacement is running or just finished; nothing was changed here. Re-run to see the current plan.", old.Name, old.ID)}
		}
		return quiesced{busy: true, code: http.StatusConflict, err: errors.New("a turn is being delivered to the chief right now (a plugin message, its " +
			"kickoff or a memo); nothing was changed — retry when it finishes")}
	}
	release := func() {
		rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		_ = s.ext.Agents.ReleaseKickoffClaim(rctx, old.ID, claimOwner)
	}
	// 🔴 AND NO CHAT TURN: an operator's chat does not take the session claim,
	// so the turn gate (turn_gate.go) is closed too — refused while a chat turn
	// is running, and no new one starts until the change is over. Reopened on
	// every exit; after a delete the id is gone and reopening is harmless.
	if ok, why := s.turns.closeFor(old.ID); !ok {
		release()
		if why == gateClosed {
			// Another operation holds the gate (closeFor: one owner): a
			// chief_restart forced past a delivery's claim, which then ended.
			return quiesced{busy: true, code: http.StatusConflict, err: errors.New("the chief is being restarted or replaced right now; nothing was " +
				"changed — retry when it finishes")}
		}
		return quiesced{busy: true, code: http.StatusConflict, err: errors.New("a chat turn to the chief is running right now; nothing was changed — " +
			"retry when it finishes")}
	}
	reopen := func() { s.turns.reopen(old.ID) }
	var recovered []int64
	if s.ext.Plugins != nil {
		ids, err := s.ext.Plugins.DeliveringTo(ctx, old.ID)
		if err == nil && len(ids) > 0 {
			_, err = s.ext.Plugins.RecoverDeliveries(ctx, old.ID)
		}
		if err != nil {
			release()
			reopen()
			return quiesced{code: http.StatusInternalServerError, err: fmt.Errorf("could not settle the chief's interrupted plugin deliveries; "+
				"nothing was changed: %v", err)}
		}
		recovered = ids
	}
	if len(recovered) > 0 {
		s.logger.Printf("chief: %s: settled %d delivery(ies) a dead process left mid-turn as unconfirmed: %v", old.Name, len(recovered), recovered)
	}
	return quiesced{release: release, reopen: reopen, recovered: recovered}
}

// moveChiefToHost moves owner's container chief to host (see the header): the
// caller holds the owner's switch lock and has checked the host can start the
// chief and the owner's step-up. It answers the host chief's row; the caller
// starts the chief. errHostChiefContainer is never returned: a row that is no
// longer provisioned (a retry after the swap) is handed back to choosing the
// machine (ensureHostChiefRow).
func (s *Server) moveChiefToHost(ctx context.Context, owner int64, host string) (agents.Agent, error) {
	swapper, ok := s.ext.Agents.(hostRowSwapper)
	if !ok || !s.hostChiefMoveOffered() {
		return agents.Agent{}, errHostChiefNoMove
	}
	name := agents.ChiefNameFor(owner)
	list, err := s.ext.Agents.List(ctx)
	if err != nil {
		return agents.Agent{}, fmt.Errorf("read the agent table: %w", err)
	}
	if why := shadowingChiefRefusal(list, owner, "choosing a machine"); why != "" {
		return agents.Agent{}, hostChiefShadowed{why: why}
	}
	var old agents.Agent
	found := false
	for _, a := range list {
		if a.Name == name {
			old, found = a, true
		}
	}
	switch {
	case !found || !old.Provisioned():
		// Nothing in a container (any more): choosing the machine.
		return s.ensureHostChiefRow(ctx, owner, host)
	case old.OwnerID != owner:
		return agents.Agent{}, errHostChiefNotOwn
	}
	q := s.quiesceChief(ctx, old)
	if q.busy {
		return agents.Agent{}, fmt.Errorf("%w: %v", errHostChiefBusy, q.err)
	}
	if q.err != nil {
		return agents.Agent{}, q.err
	}
	defer q.reopen()
	// 2. The instance, row kept. With no provisioner there is none muster can
	// reach: the row, and the old chief's credentials with it, is what goes.
	if s.ext.Provisioner != nil {
		if err := s.ext.Provisioner.(chiefInstanceRetirer).RetireInstance(ctx, old.ID); err != nil {
			q.release()
			return agents.Agent{}, fmt.Errorf("retire the chief's pod (its row is kept; nothing else was changed): %w", err)
		}
		s.logger.Printf("chief: owner %d: the chief's pod (%s, id %d) is removed; its row moves to %s", owner, old.Name, old.ID, host)
	}
	// 3. The row, in one transaction.
	a, err := swapper.SwapForHostRow(ctx, old.ID, agents.Agent{Name: name, DisplayName: ChiefDisplayName, DisplayNameSource: agents.NameSystem,
		Status: agents.StatusStopped, Kind: agents.KindGateway, RunsOnHost: host, OwnerID: owner})
	if err != nil {
		q.release()
		return agents.Agent{}, fmt.Errorf("swap the chief's row for one on %s (the old row is kept): %w", host, err)
	}
	s.logger.Printf("chief: owner %d: the chief moved from its container (id %d) to %s (id %d); its chat history went with the old row",
		owner, old.ID, host, a.ID)
	// 4. A spawn record now is an EARLIER host row's (a pod chief has none):
	// forgotten, so the caller's "already running there" check never reads
	// it as this row's chief and starts nothing (round 1's F1).
	s.clearSupersededHostChief(ctx, owner)
	s.agentChangedFor(owner, name)
	return a, nil
}

// retireHostChiefRow deletes owner's host chief row old (replaceChief's path
// back to a pod), forgets its spawn record (clearSupersededHostChief) and,
// when the chief on a host is still offered and its machine is connected,
// closes the recorded window, which is no chief's from then on. The row goes
// first: a window left open (its machine offline, or a close refused) is bound
// to nothing, so it has no chief tools; and with the record forgotten, a later
// move back to that machine never reads it as the chief already running there
// (round 1's F1), and a late reply to a spawn still awaited is a replaced
// spawn's, whose window is closed (closeReplacedChiefWindow).
func (s *Server) retireHostChiefRow(ctx context.Context, owner int64, old agents.Agent) error {
	d, ok := s.ext.Agents.(hostRowDeleter)
	if !ok {
		return errors.New("this install's agent store cannot remove a host row")
	}
	gone, err := d.DeleteHostRow(ctx, old.ID)
	if err != nil {
		return err
	}
	if !gone {
		return fmt.Errorf("agent %d is no longer a host row", old.ID)
	}
	s.logger.Printf("chief: owner %d: the chief on %s (id %d) is removed", owner, old.RunsOnHost, old.ID)
	rec, ok := s.clearSupersededHostChief(ctx, owner)
	if !ok || !s.hostChiefOn() || rec.Host != old.RunsOnHost || rec.Window == "" || rec.Refusal != "" {
		return nil
	}
	pctx := s.hostDispatchPrincipal(ctx, owner)
	v, online := s.officerHostView(pctx, rec.Host)
	w, listed := hostSpawnWindow(officers.HostSpawn{ID: rec.SpawnID, Host: rec.Host, Window: rec.Window, AgentSession: rec.Session}, v.Windows)
	closer, ok := s.ext.Mirror.(agentCloser)
	if !online || !listed || !ok || !v.AgentClose {
		s.logger.Printf("chief: owner %d: the old chief's window %s on %s was not closed (it is no chief's now: close it by hand)", owner, rec.Window, rec.Host)
		return nil
	}
	cctx, cancel := context.WithTimeout(context.WithoutCancel(pctx), 15*time.Second)
	defer cancel()
	if _, err := closer.CloseAgent(cctx, rec.Host, mirror.AgentCloseReq{Session: mirror.AgentSpawnSession, Window: w.ID, Key: rec.Session}); err != nil {
		s.logger.Printf("chief: owner %d: close the old chief's window %s on %s: %v (it is no chief's now)", owner, rec.Window, rec.Host, err)
	}
	return nil
}

// clearSupersededHostChief forgets owner's host chief spawn record, returning
// what it was (ok false: none, or it could not be read). Called once the row
// that record belonged to is gone: deleted (retireHostChiefRow) or swapped for
// a new host row (moveChiefToHost). Only that record is cleared: a spawn begun
// since is kept (ClearHostChief's rule). A failure is logged, never fatal:
// the row is already gone, so the record binds no window (hostChiefOf needs
// the row on that host); only the Runs on form's "already running there"
// check could still read it, until the next spawn replaces it.
func (s *Server) clearSupersededHostChief(ctx context.Context, owner int64) (chiefpref.HostChief, bool) {
	if s.ext.ChiefHost == nil {
		return chiefpref.HostChief{}, false
	}
	pctx := s.hostDispatchPrincipal(ctx, owner)
	rec, err := s.ext.ChiefHost.HostChief(pctx, owner)
	if err != nil {
		s.logger.Printf("chief: owner %d: read the chief's spawn record to forget it: %v", owner, err)
		return chiefpref.HostChief{}, false
	}
	if rec.SpawnID <= 0 {
		return rec, rec.Host != ""
	}
	if _, err := s.ext.ChiefHost.ClearHostChief(pctx, owner, rec.SpawnID); err != nil {
		s.logger.Printf("chief: owner %d: forget spawn %d on %s: %v", owner, rec.SpawnID, rec.Host, err)
	} else {
		s.logger.Printf("chief: owner %d: spawn %d on %s is no chief's now (its row is gone): forgotten", owner, rec.SpawnID, rec.Host)
	}
	return rec, true
}
