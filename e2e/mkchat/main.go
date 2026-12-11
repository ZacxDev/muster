// Command mkchat gives a browser spec an agent of its OWN with a persisted
// chat, so the spec can drive real server-rendered bubbles (chatBubble's
// data-md-rendered and data-msg-id) without adding rows to the seeded agents other
// specs count. With MUSTER_E2E_DELETE=1 it deletes that agent (and, by the
// foreign keys, its sessions and messages) instead.
//
//	DATABASE_URL=…_e2e MUSTER_E2E_AGENT=<name> go run ./e2e/mkchat < messages.json
//	DATABASE_URL=…_e2e MUSTER_E2E_AGENT=<name> MUSTER_E2E_DELETE=1 go run ./e2e/mkchat
//
// messages.json is a JSON array of {"role":"user"|"assistant","content":"…"},
// persisted in order into the agent's chat session. Every value a spec sends
// is invented fixture data.
//
// With MUSTER_E2E_FOCUS set to a JSON array of {"subject","title","description"}
// (or {"subject","error"}: a failed refresh's reason, and no focus)
// it also writes session FOCUS (internal/focus) after the agent is committed:
// subject "self" is the agent it made, "mirror:<claude session id>" a mirrored
// session. Deleting deletes the agent (its focus goes with it) and every
// mirror focus named there.
//
// THREADS. With MUSTER_E2E_THREADS=1 stdin is instead a JSON array of
// {"title":"…","hoursAgo":N,"messages":[…]}: one chat session per entry, its
// title and its last-activity time set as given (so a spec can draw a thread
// list whose recency it knows). MUSTER_E2E_DISPLAY_NAME sets the agent's
// display name — "chief" makes it the chief panel's agent.
//
//	DATABASE_URL=…_e2e MUSTER_E2E_AGENT=<name> MUSTER_E2E_DISPLAY_NAME=chief MUSTER_E2E_THREADS=1 go run ./e2e/mkchat < threads.json
//
// MUSTER_E2E_ACTIVE_MINUTES_AGO=<n> backdates the agent's whole activity — its
// row's created_at and updated_at and every message it was given — to n
// minutes ago, so a spec can place it in the Agents list's activity order
// (agents.LastActivity) at a time it knows.
//
// MUSTER_E2E_TASK=<title> also creates a task with that title, in
// ready_for_review, and makes it the agent's source task (agents.note_id), so
// the agent's page draws the completion banner's Mark complete. Deleting with
// MUSTER_E2E_TASK set deletes that task too.
//
// MUSTER_E2E_APPEND=1 instead APPENDS stdin's messages to the latest session of
// the EXISTING agent MUSTER_E2E_AGENT (a message stored while a page is open).
// An entry may carry "pluginMessageId": the stored plugin-relay link (0096).
//
// MUSTER_E2E_KIND=claude-code with MUSTER_E2E_CC_ACCOUNT=<name> makes the agent
// that kind (its account is only a name: nothing is provisioned).
//
// MUSTER_E2E_HOOKS_TOKEN=<token> gives the agent a hooks token (its muster
// identity), from which the gateway credential of its turns is derived: a spec
// whose fake runtime answers the agent's turns needs one, or every turn fails
// before it is sent. Unset, none, as before.
//
// MUSTER_E2E_SESSION_MODEL=<session id> instead PRINTS that chat session's
// stored model (one line; empty for the agent's own) — the session of the
// EXISTING agent MUSTER_E2E_AGENT, refused when it is another agent's. A spec
// reads a chat's model here, from the store: the chief's sessions list draws
// none.
//
// MUSTER_E2E_USAGE=<session id>:<context tokens>:<model> instead records one
// chief turn's usage row for that session of the EXISTING agent
// MUSTER_E2E_AGENT (chiefusage.RecordTurn, as the operator): what the chief
// chat's context chip reads, without a runtime to answer a turn.
//
// MUSTER_E2E_USAGE_CLEAR=<session id> instead deletes every chief turn usage
// row of that session of the EXISTING agent MUSTER_E2E_AGENT: a chat with no
// turn reported yet, for a spec that runs its case more than once.
//
// 🔴 IT REFUSES ANY DATABASE WHOSE NAME DOES NOT END IN "_e2e" (e2edb.Check).
//
// 🔴 THE AGENT, ITS SESSION AND EVERY MESSAGE ARE ONE TRANSACTION. A message
// Postgres refuses (a NUL byte, say) leaves NO agent behind, so a failed run
// cannot leak a fixture agent into the shared e2e database for later specs to
// count. Deleting is idempotent: an agent already gone is success.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ZacxDev/muster/e2e/internal/e2edb"
	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/chiefusage"
	"github.com/ZacxDev/muster/internal/db"
	"github.com/ZacxDev/muster/internal/focus"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "mkchat:", err)
		os.Exit(1)
	}
}

func run() error {
	dsn := os.Getenv("DATABASE_URL")
	if err := e2edb.Check(dsn); err != nil {
		return err
	}
	name := os.Getenv("MUSTER_E2E_AGENT")
	if name == "" {
		return fmt.Errorf("MUSTER_E2E_AGENT is required")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	pool, err := db.Connect(ctx, dsn)
	if err != nil {
		return err
	}
	defer pool.Close()
	// Every row is the operator's, as the seed's are (row-level security).
	ctx = authz.Operator(ctx)
	as := agents.NewPG(pool)

	if os.Getenv("MUSTER_E2E_DELETE") == "1" {
		a, err := as.GetByName(ctx, name)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil // already gone
		}
		if err != nil {
			return fmt.Errorf("find agent: %w", err)
		}
		if err := deleteMirrorFocus(ctx, pool); err != nil {
			return err
		}
		if err := as.Delete(ctx, a.ID); err != nil {
			return err
		}
		if title := os.Getenv("MUSTER_E2E_TASK"); title != "" {
			if _, err := pool.Exec(ctx, `DELETE FROM notes WHERE title = $1`, title); err != nil {
				return fmt.Errorf("delete task: %w", err)
			}
		}
		return nil
	}

	if v := os.Getenv("MUSTER_E2E_SESSION_MODEL"); v != "" {
		sess, err := agentSession(ctx, as, name, v)
		if err != nil {
			return err
		}
		fmt.Println(sess.Model)
		return nil
	}
	if v := os.Getenv("MUSTER_E2E_USAGE"); v != "" {
		parts := strings.SplitN(v, ":", 3)
		if len(parts) != 3 {
			return fmt.Errorf("MUSTER_E2E_USAGE is <session id>:<context tokens>:<model>, not %q", v)
		}
		sess, err := agentSession(ctx, as, name, parts[0])
		if err != nil {
			return err
		}
		tokens, err := strconv.ParseInt(parts[1], 10, 64)
		if err != nil || tokens < 0 {
			return fmt.Errorf("MUSTER_E2E_USAGE tokens %q", parts[1])
		}
		return chiefusage.NewPG(pool).RecordTurn(ctx, chiefusage.Turn{Chief: sess.AgentID, Trigger: chiefusage.Trigger{Kind: chiefusage.TriggerOwnerChat},
			Known: true, Tokens: chiefusage.Tokens{Input: tokens}, ContextTokens: tokens, SessionID: sess.ID, Model: parts[2]})
	}
	if v := os.Getenv("MUSTER_E2E_USAGE_CLEAR"); v != "" {
		sess, err := agentSession(ctx, as, name, v)
		if err != nil {
			return err
		}
		if _, err := pool.Exec(ctx, `DELETE FROM chief_turn_usage WHERE session_id = $1`, sess.ID); err != nil {
			return fmt.Errorf("clear usage: %w", err)
		}
		return nil
	}

	if os.Getenv("MUSTER_E2E_APPEND") == "1" {
		// "pluginMessageId" on an entry is the stored relay link
		// (agents.ChatMessage.PluginMessageID, migration 0096), which the
		// message's own JSON does not carry: what a plugin relay row the
		// Deliverer wrote looks like.
		var in []struct {
			agents.ChatMessage
			PluginMessageID int64 `json:"pluginMessageId"`
		}
		if err := json.NewDecoder(os.Stdin).Decode(&in); err != nil {
			return fmt.Errorf("messages on stdin: %w", err)
		}
		msgs := make([]agents.ChatMessage, 0, len(in))
		for _, m := range in {
			m.ChatMessage.PluginMessageID = m.PluginMessageID
			msgs = append(msgs, m.ChatMessage)
		}
		return appendMessages(ctx, pool, name, msgs)
	}

	// MUSTER_E2E_FOCUS_ONLY=1: write MUSTER_E2E_FOCUS for the existing agent
	// (and the mirrored sessions it names) and nothing else — a spec's later
	// refresh of a session it already set up.
	if os.Getenv("MUSTER_E2E_FOCUS_ONLY") == "1" {
		return writeFocus(ctx, pool, as, name)
	}

	display := os.Getenv("MUSTER_E2E_DISPLAY_NAME")
	if os.Getenv("MUSTER_E2E_THREADS") == "1" {
		var threads []thread
		if err := json.NewDecoder(os.Stdin).Decode(&threads); err != nil {
			return fmt.Errorf("threads on stdin: %w", err)
		}
		if err := createThreads(ctx, pool, name, display, threads); err != nil {
			return err
		}
		return writeFocus(ctx, pool, as, name)
	}
	var msgs []agents.ChatMessage
	if err := json.NewDecoder(os.Stdin).Decode(&msgs); err != nil {
		return fmt.Errorf("messages on stdin: %w", err)
	}
	if err := createThreads(ctx, pool, name, display, []thread{{Messages: msgs}}); err != nil {
		return err
	}
	return writeFocus(ctx, pool, as, name)
}

// appendMessages adds msgs, in order and in ONE transaction, to the latest
// session of the EXISTING agent name — a message stored while a page is open,
// for a spec that needs one to arrive server-side.
func appendMessages(ctx context.Context, pool *pgxpool.Pool, name string, msgs []agents.ChatMessage) error {
	return pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		as := agents.NewPGTx(tx)
		a, err := as.GetByName(ctx, name)
		if err != nil {
			return fmt.Errorf("find agent %q: %w", name, err)
		}
		sess, err := as.LatestOrCreateSession(ctx, a.ID, a.Name)
		if err != nil {
			return fmt.Errorf("latest session: %w", err)
		}
		for i, m := range msgs {
			m.AgentID, m.SessionID = a.ID, sess.ID
			if _, err := as.AddChatMessage(ctx, m); err != nil {
				return fmt.Errorf("append message %d: %w", i, err)
			}
		}
		return nil
	})
}

// focusSpec is one MUSTER_E2E_FOCUS entry.
type focusSpec struct {
	Subject     string `json:"subject"`
	Title       string `json:"title"`
	Description string `json:"description"`
	// Error, when set, records a failed refresh with this reason instead of
	// writing a focus (what the card shows as why there is none).
	Error string `json:"error"`
	// History, when > 0, writes that many EARLIER focuses first ("Earlier
	// focus 01" … oldest first), each a change, so the session's focus history
	// (migration 0022) holds History+1 rows, the focus itself newest.
	History int `json:"history"`
	// HistoryTitles, when set, are written BEFORE the History ones, oldest
	// first, each a change: earlier focuses with titles a spec can search by.
	HistoryTitles []string `json:"historyTitles"`
	// TitleSteps, when set, are written AFTER the History ones and before the
	// focus itself, oldest first: earlier steps of the focus's OWN title, each
	// with its own description (a change, so each is a history row), so the
	// history holds a run of one title (the "What it worked on" grouping,
	// focus.spec.ts's agent dialog).
	TitleSteps []string `json:"titleSteps"`
	// AgeHours, when > 0, backdates the focus that many hours (its
	// agent_focus.updated_at; its history is left as written), so a spec can
	// see a title's age ("· 2d") and a stale one.
	AgeHours float64 `json:"ageHours"`
	// Tail, when set, is the conversation the focus was computed from: the
	// focus is written as the refresh writes it, its name bar judged by
	// focus.Nameable over this tail (the same call internal/focus's Refresher
	// makes), so the session's auto name freezes exactly when a refresh's
	// would.
	Tail []focus.Entry `json:"tail"`
	// HistoryAgeMinutes, when > 0, backdates EVERY history row of the
	// subject — and the moment its name took effect — that many minutes
	// after this entry is written (a session whose focus has been elsewhere
	// for a while: focus.DriftOffer's age).
	HistoryAgeMinutes int `json:"historyAgeMinutes"`
}

func focusSpecs() ([]focusSpec, error) {
	raw := os.Getenv("MUSTER_E2E_FOCUS")
	if raw == "" {
		return nil, nil
	}
	var specs []focusSpec
	if err := json.Unmarshal([]byte(raw), &specs); err != nil {
		return nil, fmt.Errorf("MUSTER_E2E_FOCUS: %w", err)
	}
	return specs, nil
}

// writeFocus writes MUSTER_E2E_FOCUS's entries as the operator.
func writeFocus(ctx context.Context, pool *pgxpool.Pool, as *agents.PGStore, name string) error {
	specs, err := focusSpecs()
	if err != nil || len(specs) == 0 {
		return err
	}
	a, err := as.GetByName(ctx, name)
	if err != nil {
		return fmt.Errorf("find agent: %w", err)
	}
	fs := focus.NewPG(pool)
	for _, sp := range specs {
		sub := focus.AgentSubject(a.ID)
		if sp.Subject != "self" {
			if sub, err = focus.ParseSubject(sp.Subject); err != nil {
				return err
			}
		}
		if sp.Error != "" {
			if err := fs.RecordError(ctx, sub, sp.Error); err != nil {
				return fmt.Errorf("focus error %s: %w", sub, err)
			}
			continue
		}
		for _, ti := range sp.HistoryTitles {
			if _, err := fs.Upsert(ctx, sub, focus.Write{Title: ti, Description: "An earlier focus.", Source: focus.SourceSummarizer}); err != nil {
				return fmt.Errorf("focus history %s: %w", sub, err)
			}
		}
		for i := 1; i <= sp.History; i++ {
			if _, err := fs.Upsert(ctx, sub, focus.Write{Title: fmt.Sprintf("Earlier focus %02d", i),
				Description: fmt.Sprintf("What the session was doing at step %d.", i), Source: focus.SourceSummarizer}); err != nil {
				return fmt.Errorf("focus history %s: %w", sub, err)
			}
		}
		for _, d := range sp.TitleSteps {
			if _, err := fs.Upsert(ctx, sub, focus.Write{Title: sp.Title, Description: d, Source: focus.SourceSummarizer}); err != nil {
				return fmt.Errorf("focus step %s: %w", sub, err)
			}
		}
		if _, err := fs.Upsert(ctx, sub, focus.Write{Title: sp.Title, Description: sp.Description, Source: focus.SourceSummarizer,
			Nameable: len(sp.Tail) > 0 && focus.Nameable(sp.Title, sp.Tail)}); err != nil {
			return fmt.Errorf("focus %s: %w", sub, err)
		}
		if sp.HistoryAgeMinutes > 0 {
			if _, err := pool.Exec(ctx, `UPDATE agent_focus_history SET created_at = created_at - make_interval(mins => $1)
				WHERE subject_kind = $2 AND subject_key = $3`, sp.HistoryAgeMinutes, string(sub.Kind), sub.Key); err != nil {
				return fmt.Errorf("backdate history %s: %w", sub, err)
			}
			// The session's name moves back with its history: it took effect
			// before the changes it is measured against (focus.DriftOffer
			// counts only changes after it).
			if _, err := pool.Exec(ctx, `UPDATE agent_focus SET name_auto_at = name_auto_at - make_interval(mins => $1),
				name_manual_at = name_manual_at - make_interval(mins => $1)
				WHERE subject_kind = $2 AND subject_key = $3`, sp.HistoryAgeMinutes, string(sub.Kind), sub.Key); err != nil {
				return fmt.Errorf("backdate name %s: %w", sub, err)
			}
		}
		if sp.AgeHours > 0 {
			// Exactly one row moves, or the spec would test a fresh focus and
			// pass for the wrong reason.
			tag, err := pool.Exec(ctx, `UPDATE agent_focus SET updated_at = now() - make_interval(secs => $1)
				WHERE subject_kind = $2 AND subject_key = $3`, sp.AgeHours*3600, string(sub.Kind), sub.Key)
			if err != nil || tag.RowsAffected() != 1 {
				return fmt.Errorf("backdate focus %s: %d rows, %v", sub, tag.RowsAffected(), err)
			}
		}
	}
	return nil
}

// deleteMirrorFocus deletes the mirror focus rows MUSTER_E2E_FOCUS names (their
// history goes with them, by migration 0022's foreign key).
func deleteMirrorFocus(ctx context.Context, pool *pgxpool.Pool) error {
	specs, err := focusSpecs()
	if err != nil {
		return err
	}
	for _, sp := range specs {
		sub, err := focus.ParseSubject(sp.Subject)
		if err != nil || sub.Kind != focus.KindMirror {
			continue
		}
		if _, err := pool.Exec(ctx, `DELETE FROM agent_focus WHERE subject_kind = 'mirror' AND subject_key = $1`, sub.Key); err != nil {
			return fmt.Errorf("delete focus %s: %w", sub, err)
		}
	}
	return nil
}

// thread is one chat session to write: its title ("" keeps the one the first
// user message gives it), how long ago it was last active (0 leaves it now),
// and its messages in order.
type thread struct {
	Title    string               `json:"title"`
	HoursAgo int                  `json:"hoursAgo"`
	Messages []agents.ChatMessage `json:"messages"`
}

// create writes the agent named name, its chat session and msgs in ONE
// transaction (see the package doc): any error rolls all of it back.
func create(ctx context.Context, pool *pgxpool.Pool, name string, msgs []agents.ChatMessage) error {
	return createThreads(ctx, pool, name, "", []thread{{Messages: msgs}})
}

// createThreads is create with a display name and any number of sessions, still
// ONE transaction.
func createThreads(ctx context.Context, pool *pgxpool.Pool, name, display string, threads []thread) error {
	return pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		as := agents.NewPGTx(tx)
		var noteID *int64
		if title := os.Getenv("MUSTER_E2E_TASK"); title != "" {
			var id int64
			if err := tx.QueryRow(ctx, `INSERT INTO notes (directory, title, body, status) VALUES ('', $1, $1, 'ready_for_review') RETURNING id`,
				title).Scan(&id); err != nil {
				return fmt.Errorf("create task: %w", err)
			}
			noteID = &id
		}
		// MUSTER_E2E_KIND / MUSTER_E2E_CC_ACCOUNT make it a claude-code agent (the
		// chief-runtimes spec's chief); unset, the default kind as before.
		// MUSTER_E2E_REPO gives it a repository ("owner/name"; unset, none).
		// A display name given here is a person's (the chief's "chief"):
		// manual, as migration 0090 classifies such a name.
		src := agents.NameDefault
		if display != "" && display != name {
			src = agents.NameManual
		}
		a, err := as.Create(ctx, agents.Agent{Name: name, DisplayName: display, DisplayNameSource: src, Namespace: "agents", Status: "running", KickedOff: true,
			Kind: os.Getenv("MUSTER_E2E_KIND"), CCAccount: os.Getenv("MUSTER_E2E_CC_ACCOUNT"), Repo: os.Getenv("MUSTER_E2E_REPO"), NoteID: noteID,
			HooksToken: os.Getenv("MUSTER_E2E_HOOKS_TOKEN")})
		if err != nil {
			return fmt.Errorf("create agent: %w", err)
		}
		for ti, th := range threads {
			var sess agents.ChatSession
			if ti == 0 {
				sess, err = as.LatestOrCreateSession(ctx, a.ID, a.Name)
			} else {
				sess, err = as.CreateSession(ctx, a.ID, a.Name)
			}
			if err != nil {
				return fmt.Errorf("chat session %d: %w", ti, err)
			}
			for i, m := range th.Messages {
				m.AgentID, m.SessionID = a.ID, sess.ID
				if _, err := as.AddChatMessage(ctx, m); err != nil {
					return fmt.Errorf("add message %d (%d bytes): %w", i, len(m.Content), err)
				}
			}
			if th.Title != "" {
				if _, err := tx.Exec(ctx, `UPDATE chat_sessions SET title=$1 WHERE id=$2`, th.Title, sess.ID); err != nil {
					return fmt.Errorf("title thread %d: %w", ti, err)
				}
			}
			if mins := os.Getenv("MUSTER_E2E_ACTIVE_MINUTES_AGO"); mins != "" {
				if _, err := tx.Exec(ctx, `UPDATE chat_messages SET created_at = now() - make_interval(mins => $1::int) WHERE agent_id = $2`,
					mins, a.ID); err != nil {
					return fmt.Errorf("backdate messages: %w", err)
				}
			}
			if th.HoursAgo > 0 {
				if _, err := tx.Exec(ctx, `UPDATE chat_sessions SET updated_at = now() - make_interval(hours => $1) WHERE id=$2`,
					th.HoursAgo, sess.ID); err != nil {
					return fmt.Errorf("age thread %d: %w", ti, err)
				}
			}
		}
		if mins := os.Getenv("MUSTER_E2E_ACTIVE_MINUTES_AGO"); mins != "" {
			if _, err := tx.Exec(ctx, `UPDATE agents SET created_at = now() - make_interval(mins => $1::int), updated_at = now() - make_interval(mins => $1::int) WHERE id = $2`,
				mins, a.ID); err != nil {
				return fmt.Errorf("backdate agent: %w", err)
			}
		}
		return nil
	})
}

// agentSession is chat session id (decimal) of the existing agent name;
// refused when the session is another agent's.
func agentSession(ctx context.Context, as *agents.PGStore, name, id string) (agents.ChatSession, error) {
	sid, err := strconv.ParseInt(id, 10, 64)
	if err != nil || sid <= 0 {
		return agents.ChatSession{}, fmt.Errorf("session id %q", id)
	}
	a, err := as.GetByName(ctx, name)
	if err != nil {
		return agents.ChatSession{}, fmt.Errorf("find agent %s: %w", name, err)
	}
	sess, err := as.GetSession(ctx, sid)
	if err != nil {
		return agents.ChatSession{}, fmt.Errorf("session %d: %w", sid, err)
	}
	if sess.AgentID != a.ID {
		return agents.ChatSession{}, fmt.Errorf("session %d is not %s's", sid, name)
	}
	return sess, nil
}
