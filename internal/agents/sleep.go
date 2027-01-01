package agents

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

// AN IDLE AGENT SLEEPS (migration 0274; internal/api agent_sleep.go and
// agent_wake.go hold the rules, docs/provisioner.md "Sleeping agents" the
// words). This file is the row's half: the one conditional write that starts a
// sleep, the message fence that races it, the marks a wake reads, and the queue
// of what waits.
//
// 🔴 EVERY CLOCK HERE IS THE DATABASE'S, compared in the same statement, so two
// replicas with skewed clocks agree.

// TerminalHeld is how long one heartbeat of an open terminal (TouchTerminal)
// keeps its agent awake: several of the terminal's own beats.
const TerminalHeld = 2 * time.Minute

// Asleep reports whether muster put the agent to sleep and nothing started it
// since: `stopped`, by muster and not by a person.
func (a Agent) Asleep() bool { return a.Status == StatusStopped && a.AsleepAt != nil }

// Waking reports whether something wants the agent up and it is not yet known
// to run.
func (a Agent) Waking() bool { return a.WakeWantedAt != nil }

// AwaitsWake reports whether a message to the agent must wait for it: it
// sleeps, is being put to sleep, or is being woken.
func (a Agent) AwaitsWake() bool { return a.AsleepAt != nil || a.WakeWantedAt != nil }

// SleepStore is the agents store's sleep half; *PGStore is the one
// implementation. A store without it (a test fake) puts nothing to sleep.
type SleepStore interface {
	// BeginSleep marks seen's agent as going to sleep and takes its session
	// claim for owner, when — and only when — nothing moved since seen was read
	// (its status, its activity), no message was handed to it for quiet, no
	// terminal is open on it, no claim or owner's turn is in flight and nothing
	// waits for it. From then on a message waits (NoteMessage) and no delivery
	// starts (ClaimKickoffForDelivery).
	BeginSleep(ctx context.Context, seen Agent, owner string, quiet, ttl time.Duration) (bool, error)
	// AbortSleep undoes a BeginSleep whose stop did not happen: awake again.
	// wanted: something asked for it meanwhile, and waits for a wake to end.
	AbortSleep(ctx context.Context, id int64) (wanted bool, err error)
	// InterruptedSleeps is every agent whose sleep began and never ended: the
	// process died between the mark and the stop (its claim has lapsed).
	InterruptedSleeps(ctx context.Context) ([]Agent, error)
	// MarkStopped makes a sleeping, falling or waking agent an agent a PERSON
	// stopped: nothing but a person starts it again, and their start puts back
	// what the sleep kept (kept_at). Written around their Stop
	// (internal/api stopByPerson).
	MarkStopped(ctx context.Context, id int64) error
	// MarkKept: agent id's files outside its volume are in archive name on it
	// ("" when it had none), and its next start puts them back.
	MarkKept(ctx context.Context, id int64, name string) error
	// MarkMoved: agent id, awake, is about to get a new container, and its files
	// are in archive name: they are put back there before a message reaches it.
	MarkMoved(ctx context.Context, id int64, name string) error
	// NoteMessage is the message fence: it stamps a message in chat session of
	// agent id now and reports true, or — the agent sleeps, is going to sleep,
	// is being woken, or that chat has an older message still waiting — changes
	// nothing and reports false: the message must wait (EnqueueWake).
	NoteMessage(ctx context.Context, id, session int64) (bool, error)
	// TouchTerminal is an open terminal's heartbeat; false when the agent
	// sleeps or is going to sleep, and there is nothing to attach to.
	TouchTerminal(ctx context.Context, id int64) (bool, error)

	// WantWake asks for a sleeping agent to be started, for something that came
	// at since; false when it does not sleep, or a wake was given up later than
	// that (GiveUpWake): the same cause asks once.
	WantWake(ctx context.Context, id int64, since time.Time) (bool, error)
	// WakesWanted is every agent something wants awake, oldest first.
	WakesWanted(ctx context.Context) ([]Agent, error)
	// BeginWake moves a sleeping agent to `provisioning` just before its
	// start; false when it does not sleep. (An agent that counts against its
	// chief's slots goes through plugins.PGStore.ReserveWake, which makes the
	// same write under the slots' lock.)
	BeginWake(ctx context.Context, id int64) (bool, error)
	// SleepAgain puts seen, whose wake did not bring it up, back to asleep with
	// its wake still wanted, when the row has not moved since.
	SleepAgain(ctx context.Context, seen Agent) (bool, error)
	// NoteWakeTry counts one start attempted for a wake. EndWake ends the wake of
	// the start at (Restore.At, nil for none); false when the agent was started
	// again since, whose wake it is now.
	NoteWakeTry(ctx context.Context, id int64) error
	EndWake(ctx context.Context, id int64, at *time.Time) (bool, error)
	// NoteRestored: answer number seen of agent id's restore is said in its chat.
	NoteRestored(ctx context.Context, id int64, seen string) error
	// GiveUpWake ends a wake that would not come up; one caller wins.
	GiveUpWake(ctx context.Context, id int64) (bool, error)
	// NoteAwakeTold: agent id's chief has been told that a leftover process keeps
	// it awake. NoteUnkeptTold: that files which cannot be kept do. Each after
	// its note is written.
	NoteAwakeTold(ctx context.Context, id int64) error
	NoteUnkeptTold(ctx context.Context, id int64) error
	// BeginRestore is what agent id's start has to put back; false for nothing:
	// it was not started, or that is over.
	BeginRestore(ctx context.Context, id int64) (Restore, bool, error)
	// NoteKeep records a try to keep agent id's files: whether its container
	// answered. It returns how many in a row it did not.
	NoteKeep(ctx context.Context, id int64, answered bool) (fails int, err error)

	// EnqueueWake stores w as waiting; false when an open row already has its
	// dedupe key: a waiting start then counts as asked for again now. Inside
	// ChatTxStore.InChatTx it is part of that transaction.
	EnqueueWake(ctx context.Context, w Waiting) (bool, error)
	// WaitingWakes is every open row, oldest first.
	WaitingWakes(ctx context.Context) ([]Waiting, error)
	// ClaimWaiting moves a row from waiting to sending: one caller wins.
	ClaimWaiting(ctx context.Context, id int64) (bool, error)
	// ReturnWaiting moves a claimed row back: it provably was not sent.
	ReturnWaiting(ctx context.Context, id int64) error
	// WithdrawWaiting ends a row that still waits; false for one claimed or
	// settled.
	WithdrawWaiting(ctx context.Context, id int64, detail string) (bool, error)
	// FinishWaiting ends an open row; false when it was ended already.
	FinishWaiting(ctx context.Context, id int64, done bool, detail string) (bool, error)
}

var _ SleepStore = (*PGStore)(nil)

// Restore is what a start puts back.
type Restore struct {
	// Name is the archive for the real paths, "" for none; KeptOn is when it was
	// made. Stale: the agent worked after that, so it goes apart.
	Name   string
	KeptOn time.Time
	Stale  bool
	// At is the start; Seen the last restore's answer that was said.
	At   time.Time
	Seen string
	// Started is how long ago the start was, Trying how long ago the first try
	// to put it back; both by the database's clock.
	Started, Trying time.Duration
}

// The kinds of a Waiting row.
const (
	WaitingMessage   = "message"
	WaitingDispatch  = "dispatch"
	WaitingAutostart = "autostart"
	// WaitingBusy is no work: its owner was told that every slot is working.
	WaitingBusy = "busy"
)

// Waiting is one agent_wake_queue row.
type Waiting struct {
	ID      int64
	OwnerID int64
	Kind    string
	// AgentID is who a message is for, or the chief that asked for a start.
	AgentID int64
	// MessageID is a message's chat row, SenderID whose words it is.
	MessageID int64
	SenderID  int64
	SessionID int64
	// Payload is a start's call, as its door stored it.
	Payload json.RawMessage
	Dedupe  string
	// Sending: claimed, and not settled; ClaimedAt is the last claim, also of
	// one given back since.
	Sending   bool
	CreatedAt time.Time
	ClaimedAt *time.Time
	// AskedAt is when it was last asked for; Tries how often it was tried, the
	// first time at FirstTry.
	AskedAt  time.Time
	Tries    int
	FirstTry *time.Time
}

// claimFree is THE "no session claim is held" predicate (ClaimKickoff's).
const claimFree = `(kickoff_claim_expires_at IS NULL OR kickoff_claim_expires_at <= now())`

func (s *PGStore) BeginSleep(ctx context.Context, seen Agent, owner string, quiet, ttl time.Duration) (bool, error) {
	tag, err := s.pool.Exec(ctx, `
		UPDATE agents
		   SET asleep_at=now(), kickoff_claim_owner=$2, kickoff_claim_expires_at=now()+make_interval(secs => $3)
		 WHERE id=$1 AND status IN ('running', 'error') AND asleep_at IS NULL AND wake_wanted_at IS NULL
		   AND worker_pool='' AND runs_on_host='' AND (status='error' OR kicked_off OR pending_note='')
		   AND `+claimFree+` AND NOT (`+ownerTurnLive+`)
		   AND updated_at=$4 AND activity_at IS NOT DISTINCT FROM $5
		   AND (message_at IS NULL OR message_at <= now()-make_interval(secs => $6))
		   AND (terminal_at IS NULL OR terminal_at <= now()-make_interval(secs => $7))
		   AND NOT EXISTS (SELECT 1 FROM agent_wake_queue q
		                    WHERE q.agent_id=agents.id AND q.kind='message' AND q.state IN ('waiting', 'sending'))`,
		seen.ID, owner, ttl.Seconds(), seen.UpdatedAt, seen.ActivityAt, quiet.Seconds(), TerminalHeld.Seconds())
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

func (s *PGStore) AbortSleep(ctx context.Context, id int64) (wanted bool, err error) {
	err = s.pool.QueryRow(ctx, `UPDATE agents SET asleep_at=NULL, kept_off=true
		WHERE id=$1 AND asleep_at IS NOT NULL AND status <> 'stopped'
		RETURNING wake_wanted_at IS NOT NULL`, id).Scan(&wanted)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil // stopped, gone, or a person's Stop took the mark
	}
	return wanted, err
}

func (s *PGStore) InterruptedSleeps(ctx context.Context) ([]Agent, error) {
	return s.agentsWhere(ctx, `asleep_at IS NOT NULL AND status <> 'stopped' AND `+claimFree+` ORDER BY id`)
}

func (s *PGStore) WakesWanted(ctx context.Context) ([]Agent, error) {
	return s.agentsWhere(ctx, `wake_wanted_at IS NOT NULL ORDER BY wake_wanted_at, id`)
}

// agentsWhere is every visible agent matching a literal condition of this file.
func (s *PGStore) agentsWhere(ctx context.Context, cond string) ([]Agent, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+agentCols+` FROM agents WHERE `+cond)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Agent
	for rows.Next() {
		a, err := scanAgent(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func (s *PGStore) one(ctx context.Context, sql string, args ...any) (bool, error) {
	tag, err := s.pool.Exec(ctx, sql, args...)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

func (s *PGStore) MarkStopped(ctx context.Context, id int64) error {
	// Marked and still running, its sleep is called off, as by AbortSleep: this Stop
	// may fail. 🔴 NOT ONE THAT IS WAKING OR WAS MOVED (asleep_at NULL): its files
	// are not back yet, so nothing it did since made the archive old (kept_stale).
	_, err := s.pool.Exec(ctx, `UPDATE agents SET asleep_at=NULL, wake_wanted_at=NULL, wake_tried_at=NULL, wake_tries=0, kept_at=now(),
		kept_off=CASE WHEN asleep_at IS NOT NULL AND status <> 'stopped' THEN true WHEN restore_at IS NOT NULL THEN kept_stale ELSE kept_off END
		WHERE id=$1 AND (asleep_at IS NOT NULL OR wake_wanted_at IS NOT NULL)`, id)
	return err
}

func (s *PGStore) MarkKept(ctx context.Context, id int64, name string) error {
	_, err := s.pool.Exec(ctx, `UPDATE agents SET kept_at=now(), kept_on=now(), kept_off=false, kept_name=$2 WHERE id=$1`, id, name)
	return err
}

func (s *PGStore) MarkMoved(ctx context.Context, id int64, name string) error {
	_, err := s.pool.Exec(ctx, `UPDATE agents SET kept_at=now(), kept_on=now(), kept_off=false, kept_stale=false, kept_name=$2,
		restore_at=now(), restore_since=NULL, wake_wanted_at=now(), wake_tried_at=now(), wake_tries=0
		WHERE id=$1 AND restore_at IS NULL AND status IN ('provisioning', 'running')`, id, name)
	return err
}

func (s *PGStore) NoteMessage(ctx context.Context, id, session int64) (bool, error) {
	return s.one(ctx, `
		UPDATE agents SET message_at=now()
		 WHERE id=$1 AND asleep_at IS NULL AND wake_wanted_at IS NULL
		   AND NOT EXISTS (SELECT 1 FROM agent_wake_queue q
		                    WHERE q.agent_id=agents.id AND q.kind='message' AND q.state='waiting' AND q.session_id=$2)`, id, session)
}

func (s *PGStore) TouchTerminal(ctx context.Context, id int64) (bool, error) {
	return s.one(ctx, `UPDATE agents SET terminal_at=now() WHERE id=$1 AND asleep_at IS NULL`, id)
}

func (s *PGStore) WantWake(ctx context.Context, id int64, since time.Time) (bool, error) {
	return s.one(ctx, `
		UPDATE agents
		   SET wake_tries=CASE WHEN wake_wanted_at IS NULL THEN 0 ELSE wake_tries END,
		       wake_tried_at=CASE WHEN wake_wanted_at IS NULL THEN NULL ELSE wake_tried_at END,
		       wake_wanted_at=COALESCE(wake_wanted_at, now())
		 WHERE id=$1 AND asleep_at IS NOT NULL AND (wake_failed_at IS NULL OR wake_failed_at < $2)`, id, since)
}

func (s *PGStore) GiveUpWake(ctx context.Context, id int64) (bool, error) {
	return s.one(ctx, `UPDATE agents SET wake_failed_at=now(), wake_wanted_at=NULL, wake_tried_at=NULL, wake_tries=0
		WHERE id=$1 AND wake_wanted_at IS NOT NULL`, id)
}

func (s *PGStore) NoteAwakeTold(ctx context.Context, id int64) error {
	_, err := s.pool.Exec(ctx, `UPDATE agents SET awake_told_at=now() WHERE id=$1`, id)
	return err
}

func (s *PGStore) NoteUnkeptTold(ctx context.Context, id int64) error {
	_, err := s.pool.Exec(ctx, `UPDATE agents SET unkept_told_at=now() WHERE id=$1`, id)
	return err
}

func (s *PGStore) BeginRestore(ctx context.Context, id int64) (Restore, bool, error) {
	var r Restore
	var keptOn *time.Time
	var started, trying float64
	// Whether the archive is old was read as this start was made. Until its files
	// are back nothing makes it older: a start after this one reads the same.
	err := s.pool.QueryRow(ctx, `UPDATE agents SET restore_since=COALESCE(restore_since, now()), kept_off=kept_stale WHERE id=$1 AND restore_at IS NOT NULL
		RETURNING kept_name, kept_on, kept_stale, restore_at, restore_seen, extract(epoch FROM now()-restore_at)::float8, extract(epoch FROM now()-restore_since)::float8`, id).Scan(&r.Name, &keptOn, &r.Stale, &r.At, &r.Seen, &started, &trying)
	if errors.Is(err, pgx.ErrNoRows) {
		return Restore{}, false, nil
	}
	seconds := func(f float64) time.Duration { return time.Duration(f * float64(time.Second)) }
	r.Started, r.Trying = seconds(started), seconds(trying)
	if keptOn != nil {
		r.KeptOn = *keptOn
	}
	return r, err == nil, err
}

func (s *PGStore) NoteKeep(ctx context.Context, id int64, answered bool) (fails int, err error) {
	err = s.pool.QueryRow(ctx, `UPDATE agents SET keep_fails=CASE WHEN $2 THEN 0 ELSE keep_fails+1 END, keep_tried_at=now()
		WHERE id=$1 RETURNING keep_fails`, id, answered).Scan(&fails)
	return fails, err
}

func (s *PGStore) BeginWake(ctx context.Context, id int64) (bool, error) {
	return s.one(ctx, `UPDATE agents SET status='provisioning', updated_at=now()
		WHERE id=$1 AND status='stopped' AND asleep_at IS NOT NULL`, id)
}

func (s *PGStore) SleepAgain(ctx context.Context, seen Agent) (bool, error) {
	return s.one(ctx, `UPDATE agents SET asleep_at=now(), status='stopped', updated_at=now()
		WHERE id=$1 AND status=$2 AND updated_at=$3 AND asleep_at IS NULL AND wake_wanted_at IS NOT NULL`,
		seen.ID, seen.Status, seen.UpdatedAt)
}

func (s *PGStore) NoteWakeTry(ctx context.Context, id int64) error {
	_, err := s.pool.Exec(ctx, `UPDATE agents SET wake_tried_at=now(), wake_tries=wake_tries+1 WHERE id=$1`, id)
	return err
}

func (s *PGStore) NoteRestored(ctx context.Context, id int64, seen string) error {
	_, err := s.pool.Exec(ctx, `UPDATE agents SET restore_seen=$2 WHERE id=$1`, id, seen)
	return err
}

func (s *PGStore) EndWake(ctx context.Context, id int64, at *time.Time) (bool, error) {
	return s.one(ctx, `UPDATE agents SET wake_wanted_at=NULL, wake_tried_at=NULL, wake_tries=0, wake_failed_at=NULL,
		kept_at=CASE WHEN restore_at IS NULL THEN kept_at END, kept_name=CASE WHEN restore_at IS NULL THEN kept_name ELSE '' END,
		restore_at=NULL, restore_since=NULL WHERE id=$1 AND restore_at IS NOT DISTINCT FROM $2`, id, at)
}

func (s *PGStore) EnqueueWake(ctx context.Context, w Waiting) (bool, error) {
	payload := w.Payload
	if len(payload) == 0 {
		payload = json.RawMessage(`{}`)
	}
	var created bool
	err := s.chatQuerier(ctx).QueryRow(ctx, `
		INSERT INTO agent_wake_queue (owner_id, kind, agent_id, message_id, sender_id, session_id, payload, dedupe)
		VALUES ($1, $2, NULLIF($3::bigint, 0), NULLIF($4::bigint, 0), NULLIF($5::bigint, 0), NULLIF($8::bigint, 0), $6, $7)
		ON CONFLICT (owner_id, dedupe) WHERE state IN ('waiting', 'sending')
		DO UPDATE SET asked_at=now(), payload=EXCLUDED.payload
		RETURNING xmax = 0`, w.OwnerID, w.Kind, w.AgentID, w.MessageID, w.SenderID, payload, w.Dedupe, w.SessionID).Scan(&created)
	return created, err
}

func (s *PGStore) WaitingWakes(ctx context.Context) ([]Waiting, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id, owner_id, kind, COALESCE(agent_id, 0), COALESCE(message_id, 0), COALESCE(sender_id, 0), COALESCE(session_id, 0), payload, dedupe,
		       state='sending', created_at, claimed_at, asked_at, tries, first_try
		  FROM agent_wake_queue WHERE state IN ('waiting', 'sending')
		 ORDER BY COALESCE(message_id, 0), id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Waiting
	for rows.Next() {
		var w Waiting
		if err := rows.Scan(&w.ID, &w.OwnerID, &w.Kind, &w.AgentID, &w.MessageID, &w.SenderID, &w.SessionID, &w.Payload, &w.Dedupe,
			&w.Sending, &w.CreatedAt, &w.ClaimedAt, &w.AskedAt, &w.Tries, &w.FirstTry); err != nil {
			return nil, err
		}
		out = append(out, w)
	}
	return out, rows.Err()
}

func (s *PGStore) ClaimWaiting(ctx context.Context, id int64) (bool, error) {
	return s.one(ctx, `UPDATE agent_wake_queue SET state='sending', claimed_at=now(), tries=tries+1, first_try=COALESCE(first_try, now())
		WHERE id=$1 AND state='waiting'`, id)
}

func (s *PGStore) ReturnWaiting(ctx context.Context, id int64) error {
	_, err := s.pool.Exec(ctx, `UPDATE agent_wake_queue SET state='waiting' WHERE id=$1 AND state='sending'`, id)
	return err
}

func (s *PGStore) WithdrawWaiting(ctx context.Context, id int64, detail string) (bool, error) {
	return s.one(ctx, `UPDATE agent_wake_queue SET state='failed', detail=$2, finished_at=now()
		WHERE id=$1 AND state='waiting'`, id, detail)
}

func (s *PGStore) FinishWaiting(ctx context.Context, id int64, done bool, detail string) (bool, error) {
	state := "failed"
	if done {
		state = "done"
	}
	if r := []rune(detail); len(r) > 1000 {
		detail = string(r[:1000])
	}
	// A message that waited is handed to its agent now, as NoteMessage stamps one
	// that did not.
	return s.one(ctx, `WITH stamp AS (UPDATE agents a SET message_at=now() FROM agent_wake_queue q
			WHERE q.id=$1 AND q.kind='message' AND q.state='sending' AND $2='done' AND a.id=q.agent_id)
		UPDATE agent_wake_queue SET state=$2, detail=$3, finished_at=now()
		WHERE id=$1 AND state IN ('waiting', 'sending')`, id, state, detail)
}
