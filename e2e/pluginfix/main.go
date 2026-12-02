// Command pluginfix is the plugins browser spec's fixture (e2e/tests/plugins.spec.ts):
// the few rows that spec needs and the e2e harness cannot make through a real
// route, because the e2e harness runs no agent runtime.
//
//		DATABASE_URL=…_e2e go run ./e2e/pluginfix chief <owner-id> <name> <token>   → prints the agent id
//		DATABASE_URL=…_e2e go run ./e2e/pluginfix delivering <message-id> <agent-id>
//		DATABASE_URL=…_e2e go run ./e2e/pluginfix unconfirmed <message-id>
//		DATABASE_URL=…_e2e go run ./e2e/pluginfix lapse <draft-id>
//		DATABASE_URL=…_e2e go run ./e2e/pluginfix label <agent-id> <display-name>
//		DATABASE_URL=…_e2e go run ./e2e/pluginfix rmagent <owner-id> <name>
//		DATABASE_URL=…_e2e go run ./e2e/pluginfix cleanup <owner-id> <name>
//		DATABASE_URL=…_e2e go run ./e2e/pluginfix ask <owner-id> <agent-name> <question> [option…]   → prints the ask id
//		DATABASE_URL=…_e2e go run ./e2e/pluginfix ownercard <owner-id> <agent-name> <question> <option…>   → prints the ask id
//		DATABASE_URL=…_e2e go run ./e2e/pluginfix prsession <owner-id> <claude-session> <owner/repo> <pr>
//		DATABASE_URL=…_e2e go run ./e2e/pluginfix rmprsessions <owner-id> <claude-session-prefix>
//		DATABASE_URL=…_e2e go run ./e2e/pluginfix episode <owner-id> <session-key> <stalled|needs_you> <host> <window>
//		DATABASE_URL=…_e2e go run ./e2e/pluginfix rmepisodes <owner-id> <session-key-prefix>
//		DATABASE_URL=…_e2e go run ./e2e/pluginfix endepisode <owner-id> <session-key>
//		DATABASE_URL=…_e2e go run ./e2e/pluginfix episodestreak <owner-id> <session-key>   → prints its open stop's streak ("" before a pass observed it)
//		DATABASE_URL=…_e2e go run ./e2e/pluginfix rmfleetactions <owner-id> <session-key-prefix>
//		DATABASE_URL=…_e2e go run ./e2e/pluginfix rmask <owner-id> <ask-id>
//		DATABASE_URL=…_e2e go run ./e2e/pluginfix draft <owner-id> <agent-name> <plugin-name> [body] → prints the draft id
//		DATABASE_URL=…_e2e go run ./e2e/pluginfix rmplugin <owner-id> <plugin-name>
//		DATABASE_URL=…_e2e go run ./e2e/pluginfix contententry <owner-id> <officer> <plugin-name> <venue> <body>   → prints the entry id
//		DATABASE_URL=…_e2e go run ./e2e/pluginfix chiefpref <owner-id> clear
//		DATABASE_URL=…_e2e go run ./e2e/pluginfix notifypref <owner-id> clear
//		DATABASE_URL=…_e2e go run ./e2e/pluginfix branding clear
//		DATABASE_URL=…_e2e go run ./e2e/pluginfix rmchiefs <owner-id>   → prints the names removed
//		DATABASE_URL=…_e2e go run ./e2e/pluginfix agentinfo <owner-id> <agent-id> → prints {name,kind,model,note_id,note_text,pending_note} as JSON
//		DATABASE_URL=…_e2e go run ./e2e/pluginfix ccagent <owner-id> <name> <token>   → prints the agent id
//		DATABASE_URL=…_e2e go run ./e2e/pluginfix page <owner-id> <title> <agent-id|0> <mirror-host|-> <mirror-session|-> <versions> <live 0|1> <age-seconds>   → prints the page id
//		DATABASE_URL=…_e2e go run ./e2e/pluginfix rmpage <page-id>
//		DATABASE_URL=…_e2e go run ./e2e/pluginfix sessask <owner-id> <agent-id|0> <mirror-host|-> <mirror-session|-> <age-seconds> <question> [answer]   → prints the ask id
//
//	  - chief: an agent labelled "chief", running, holding token — the owner's
//	    chief, whose own token the spec then calls /mcp with. It REFUSES when the
//	    owner already has an agent labelled chief: the lowest id is the chief, so
//	    a leftover one would silently take the role and the spec would test it.
//	  - delivering: marks a queued plugin message as being delivered to that agent,
//	    which is what the delivery turn holds WHILE the chief acts on it
//	    (internal/plugins.BeginDelivery). 🔴 NOT `delivered`: the chief drafts its
//	    reply on the turn that delivers the message, and a fixture that pre-settled
//	    it as delivered would let the spec pass while that turn's state refused
//	    every draft (audit round 1). The turn itself — fenced, through the agent
//	    gateway — is the Go seam tests' (plugins_seam_pg_test.go,
//	    reply_draft_seam_pg_test.go), which run a fake runtime the browser suite
//	    has no place for.
//	  - unconfirmed: settles a message being delivered as unconfirmed — what a
//	    delivery turn cut off mid-way leaves, which the page's Retry is for.
//	  - lapse: moves a claimed draft's claim and lease ten minutes back, so its
//	    two-minute lease has lapsed without waiting for it.
//	  - label: sets an agent's display name — "retired" takes the chief role away
//	    (the chief IS the agent displayed "chief"), "chief" gives it back.
//	  - cleanup: removes the chief and the owner's plugins (their messages and
//	    drafts cascade), so later specs on the shared database see neither.
//	  - ask: an OPEN attention_ask from the named agent — the row its /mcp
//	    attention_ask call stores (internal/attention), with the options given
//	    after the question (none: a free-text ask) — for a spec about what
//	    the Agents list does with it, not about the door (agent-cards.spec.ts
//	    asks through the real /mcp door).
//	  - rmask: deletes ONE ask of the owner's by id — what a spec that made one
//	    with `ask` removes afterwards (or mid-test: an ask that left the queue
//	    elsewhere), so later specs on the shared database never see it.
//	  - draft: a PENDING reply draft by the named agent, to a delivered message
//	    of a plugin of that name made for it — the attention queue's "plugin"
//	    item on that agent's card. [body] replaces the draft's one-line text
//	    (draft-card.spec.ts: a long, multi-line reply).
//	  - rmplugin: removes one plugin of the owner's by name (its message and
//	    draft cascade), leaving the owner's other plugins alone.
//	  - rmchiefs: deletes every agent of the owner's that would be its chief
//	    (labelled chief, or the reserved slug), for a spec about having none.
//	  - agentinfo: one agent's kind, model, task and first message, read back
//	    for a spec that started it through a real door (mcp-dispatch.spec.ts):
//	    note_text is the first message as the agent was created with it.
//	  - chiefpref: clears the owner's chief on/off choice (chief_preferences),
//	    so a spec that used the Account page's switch leaves the default behind.
//	  - notifypref: clears the owner's notification preferences
//	    (notify_preferences), the same way: each switch's default is left
//	    behind (off, but "Let my agents share pages without asking" on).
//	  - ccagent: a running claude-code agent (the folded header's page).
//	  - page / rmpage: a page as a session's create_page writes it — its
//	    creator (an agent, or a mirrored session on its host), its versions
//	    and, optionally, a live link — and its removal (session-open.spec.ts:
//	    the session view's Pages tab).
//	  - sessask: an attention ask raised <age-seconds> ago by agent <agent-id>
//	    or by the mirrored session <mirror-session> on <mirror-host> — open,
//	    or answered by the owner with [answer] (its delivery waited: nothing
//	    is owed) — for session-open.spec.ts's Asks tab; rmask removes it.
//	  - branding: clears the instance's branding (instance_branding, 0105) —
//	    the server's, not an owner's, so it takes no owner: nothing set, the
//	    built-in mark, is left behind for every later spec on the shared
//	    database.
//
// 🔴 IT REFUSES ANY DATABASE WHOSE NAME DOES NOT END IN "_e2e" (e2edb.Check):
// it writes as the login role with row-level security's scope set to all, which
// nothing outside a fixture may do.
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/ZacxDev/muster/e2e/internal/e2edb"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "pluginfix:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	dsn := os.Getenv("DATABASE_URL")
	if err := e2edb.Check(dsn); err != nil {
		return err
	}
	if len(args) == 0 {
		return fmt.Errorf("usage: pluginfix chief|agent|agentinfo|delivering|unconfirmed|lapse|label|linknote|rmagent|rmchiefs|cleanup|ask|rmask|draft|rmplugin|chiefpref …")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		return err
	}
	defer conn.Close(ctx)
	if _, err := conn.Exec(ctx, `SELECT set_config('muster.scope', 'all', false)`); err != nil {
		return err
	}
	num := func(i int) (int64, error) {
		if len(args) <= i {
			return 0, fmt.Errorf("%s: missing argument %d", args[0], i)
		}
		return strconv.ParseInt(args[i], 10, 64)
	}
	switch args[0] {
	case "chief":
		owner, err := num(1)
		if err != nil || len(args) != 4 {
			return fmt.Errorf("usage: chief <owner-id> <name> <token>")
		}
		var other string
		err = conn.QueryRow(ctx, `SELECT name FROM agents WHERE owner_id = $1 AND lower(trim(display_name)) = 'chief' LIMIT 1`,
			owner).Scan(&other)
		if err == nil {
			return fmt.Errorf("owner %d already has an agent labelled chief (%s); it would be the chief instead", owner, other)
		}
		if err != pgx.ErrNoRows {
			return err
		}
		var id int64
		if err := conn.QueryRow(ctx, `INSERT INTO agents (owner_id, name, namespace, display_name, status, hooks_token, kicked_off)
			VALUES ($1, $2, $3, 'chief', 'running', $4, true) RETURNING id`, owner, args[2], "devpod-"+args[2], args[3]).Scan(&id); err != nil {
			return err
		}
		fmt.Println(id)
	case "chiefpref":
		// Clears the owner's chief switch (migration 0060), so the next reader
		// sees the default again: on exactly when the owner has a chief agent.
		owner, err := num(1)
		if err != nil || len(args) != 3 || args[2] != "clear" {
			return fmt.Errorf("usage: chiefpref <owner-id> clear")
		}
		if _, err := conn.Exec(ctx, `DELETE FROM chief_preferences WHERE owner_id = $1`, owner); err != nil {
			return err
		}
	case "notifypref":
		// Clears the owner's notification preferences (migration 0094): the
		// next reader sees each switch's default (pages_agent_share: on).
		owner, err := num(1)
		if err != nil || len(args) != 3 || args[2] != "clear" {
			return fmt.Errorf("usage: notifypref <owner-id> clear")
		}
		if _, err := conn.Exec(ctx, `DELETE FROM notify_preferences WHERE owner_id = $1`, owner); err != nil {
			return err
		}
	case "branding":
		// Clears the instance's branding (migration 0105): every server on this
		// database draws the built-in mark again once its cache (30 s) lapses.
		if len(args) != 2 || args[1] != "clear" {
			return fmt.Errorf("usage: branding clear")
		}
		if _, err := conn.Exec(ctx, `DELETE FROM instance_branding`); err != nil {
			return err
		}
	case "agent":
		// A running, NON-chief agent with its own token: the attention spec's asker.
		owner, err := num(1)
		if err != nil || len(args) != 4 {
			return fmt.Errorf("usage: agent <owner-id> <name> <token>")
		}
		var id int64
		if err := conn.QueryRow(ctx, `INSERT INTO agents (owner_id, name, namespace, display_name, status, hooks_token, kicked_off)
			VALUES ($1, $2, $3, $2, 'running', $4, true) RETURNING id`, owner, args[2], "devpod-"+args[2], args[3]).Scan(&id); err != nil {
			return err
		}
		fmt.Println(id)
	case "delivering":
		msg, err := num(1)
		if err != nil {
			return err
		}
		agent, err := num(2)
		if err != nil {
			return err
		}
		tag, err := conn.Exec(ctx, `UPDATE plugin_messages SET status = 'delivering', agent_id = $2,
			attempts = attempts + 1, last_attempt_at = now() WHERE id = $1 AND status = 'queued'`, msg, agent)
		if err != nil {
			return err
		}
		if tag.RowsAffected() != 1 {
			return fmt.Errorf("message %d is not queued", msg)
		}
	case "unconfirmed":
		// Settles a message being delivered as `unconfirmed`, as a delivery turn
		// cut off mid-way does (internal/plugins RecordDelivery).
		msg, err := num(1)
		if err != nil {
			return err
		}
		tag, err := conn.Exec(ctx, `UPDATE plugin_messages SET status = 'unconfirmed', delivered_at = now()
			WHERE id = $1 AND status = 'delivering'`, msg)
		if err != nil {
			return err
		}
		if tag.RowsAffected() != 1 {
			return fmt.Errorf("message %d is not being delivered", msg)
		}
	case "lapse":
		draft, err := num(1)
		if err != nil {
			return err
		}
		tag, err := conn.Exec(ctx, `UPDATE plugin_reply_drafts SET claimed_at = claimed_at - interval '10 minutes',
			lease_until = lease_until - interval '10 minutes' WHERE id = $1 AND claimed_at IS NOT NULL`, draft)
		if err != nil {
			return err
		}
		if tag.RowsAffected() != 1 {
			return fmt.Errorf("draft %d is not claimed", draft)
		}
	case "label":
		agent, err := num(1)
		if err != nil || len(args) != 3 {
			return fmt.Errorf("usage: label <agent-id> <display-name>")
		}
		tag, err := conn.Exec(ctx, `UPDATE agents SET display_name = $2 WHERE id = $1`, agent, args[2])
		if err != nil {
			return err
		}
		if tag.RowsAffected() != 1 {
			return fmt.Errorf("no agent %d", agent)
		}
	case "linknote":
		// Links an agent to a task, as a dispatch from that task does: the agent
		// page's title becomes the task-detail button.
		agent, err := num(1)
		if err != nil {
			return err
		}
		note, err := num(2)
		if err != nil {
			return err
		}
		tag, err := conn.Exec(ctx, `UPDATE agents SET note_id = $2 WHERE id = $1`, agent, note)
		if err != nil {
			return err
		}
		if tag.RowsAffected() != 1 {
			return fmt.Errorf("no agent %d", agent)
		}
	case "agentinfo":
		owner, err := num(1)
		if err != nil || len(args) != 3 {
			return fmt.Errorf("usage: agentinfo <owner-id> <agent-id>")
		}
		id, err := num(2)
		if err != nil {
			return err
		}
		var out struct {
			Name        string `json:"name"`
			Kind        string `json:"kind"`
			Model       string `json:"model"`
			NoteID      *int64 `json:"note_id"`
			NoteText    string `json:"note_text"`
			PendingNote string `json:"pending_note"`
		}
		if err := conn.QueryRow(ctx, `SELECT name, kind, coalesce(model, ''), note_id, coalesce(note_text, ''), coalesce(pending_note, '')
			FROM agents WHERE owner_id = $1 AND id = $2`, owner, id).Scan(&out.Name, &out.Kind, &out.Model, &out.NoteID, &out.NoteText,
			&out.PendingNote); err != nil {
			return err
		}
		b, err := json.Marshal(out)
		if err != nil {
			return err
		}
		fmt.Println(string(b))
	case "rmagent":
		// Deletes ONE agent and nothing else (cleanup also clears the owner's
		// plugins, which a spec on the shared server must not do).
		owner, err := num(1)
		if err != nil || len(args) != 3 {
			return fmt.Errorf("usage: rmagent <owner-id> <name>")
		}
		if _, err := conn.Exec(ctx, `DELETE FROM agents WHERE owner_id = $1 AND name = $2`, owner, args[2]); err != nil {
			return err
		}
	case "rmchiefs":
		// Deletes every agent of the owner's that would be its chief — labelled
		// chief, or holding the reserved slug — so a spec about having NO chief
		// cannot be decided by one another spec left behind. Prints the names.
		owner, err := num(1)
		if err != nil || len(args) != 2 {
			return fmt.Errorf("usage: rmchiefs <owner-id>")
		}
		rows, err := conn.Query(ctx, `DELETE FROM agents WHERE owner_id = $1
			AND (lower(trim(display_name)) = 'chief' OR name = 'chief' OR name = 'chief-' || $1::text) RETURNING name`, owner)
		if err != nil {
			return err
		}
		for rows.Next() {
			var n string
			if err := rows.Scan(&n); err != nil {
				return err
			}
			fmt.Println(n)
		}
		if err := rows.Err(); err != nil {
			return err
		}
	case "cleanup":
		owner, err := num(1)
		if err != nil || len(args) != 3 {
			return fmt.Errorf("usage: cleanup <owner-id> <name>")
		}
		if _, err := conn.Exec(ctx, `DELETE FROM plugins WHERE owner_id = $1`, owner); err != nil {
			return err
		}
		if _, err := conn.Exec(ctx, `DELETE FROM agents WHERE owner_id = $1 AND name = $2`, owner, args[2]); err != nil {
			return err
		}
	case "ask":
		owner, err := num(1)
		if err != nil || len(args) < 4 {
			return fmt.Errorf("usage: ask <owner-id> <agent-name> <question> [option…]")
		}
		opts, err := json.Marshal(append([]string{}, args[4:]...))
		if err != nil {
			return err
		}
		var id int64
		if err := conn.QueryRow(ctx, `INSERT INTO attention_asks (owner_id, agent_id, asker_label, question, options, expires_at)
			SELECT $1, id, name, $3, $4::jsonb, now() + interval '1 hour' FROM agents WHERE owner_id = $1 AND name = $2 RETURNING id`,
			owner, args[2], args[3], string(opts)).Scan(&id); err != nil {
			return fmt.Errorf("ask from %s: %w", args[2], err)
		}
		fmt.Println(id)
	case "ownercard":
		// An OPEN ask_owner card of the named agent's (owner_card, 0092): the
		// row its ask_owner call stores, for the fleet digest's Needs you
		// (chief-fleet-digest.spec.ts), which lists the chief's own open cards.
		owner, err := num(1)
		if err != nil || len(args) < 5 {
			return fmt.Errorf("usage: ownercard <owner-id> <agent-name> <question> <option…>")
		}
		opts, err := json.Marshal(append([]string{}, args[4:]...))
		if err != nil {
			return err
		}
		var id int64
		if err := conn.QueryRow(ctx, `INSERT INTO attention_asks (owner_id, agent_id, asker_label, question, options, expires_at, owner_card)
			SELECT $1, id, name, $3, $4::jsonb, now() + interval '1 hour', true FROM agents WHERE owner_id = $1 AND name = $2 RETURNING id`,
			owner, args[2], args[3], string(opts)).Scan(&id); err != nil {
			return fmt.Errorf("owner card from %s: %w", args[2], err)
		}
		fmt.Println(id)
	case "prsession":
		// A session_prs row (0055): Claude session <claude-session> created
		// pull request <repo>#<pr>, as its host's hook would report it.
		owner, err := num(1)
		if err != nil || len(args) != 5 {
			return fmt.Errorf("usage: prsession <owner-id> <claude-session> <owner/repo> <pr>")
		}
		pr, err := num(4)
		if err != nil {
			return err
		}
		if _, err := conn.Exec(ctx, `INSERT INTO session_prs (owner_id, kind, repo, pr, claude_session) VALUES ($1, 'gh-pr-create', $2, $3, $4)
			ON CONFLICT DO NOTHING`, owner, args[3], pr, args[2]); err != nil {
			return err
		}
	case "episode":
		// An OPEN stop (session_episodes, 0073) of a mirrored session, opened
		// an hour ago: what the session-state pass writes once a window has
		// been idle past MUSTER_CHIEF_NUDGE_IDLE — whose floor (10 minutes
		// with the chief's nudges off) a browser spec cannot wait out. The
		// pass then keeps it (it observes an open stop; it ends one only on
		// work, the owner's word, or the window gone).
		owner, err := num(1)
		if err != nil || len(args) != 6 {
			return fmt.Errorf("usage: episode <owner-id> <session-key> <stalled|needs_you> <host> <window>")
		}
		if _, err := conn.Exec(ctx, `INSERT INTO session_episodes (owner_id, session_kind, session_key, seq, state, mirror_host, mirror_session, mirror_window,
				opened_at, state_since)
			SELECT $1, 'mirror', $2, coalesce(max(seq), 0) + 1, $3, $4, 'work', $5, now() - interval '1 hour', now() - interval '1 hour'
			FROM session_episodes WHERE owner_id = $1 AND session_kind = 'mirror' AND session_key = $2`,
			owner, args[2], args[3], args[4], args[5]); err != nil {
			return err
		}
	case "plainask":
		// An OPEN plain-text question in the ask log (internal/asklog, 0089),
		// as the capture writes one for a Claude Code window's last turn, in
		// the session's open stop: what session_answer continue / composed
		// answers (fleet_answers.go fleetHeldQuestion).
		owner, err := num(1)
		if err != nil || len(args) != 6 {
			return fmt.Errorf("usage: plainask <owner-id> <session-key> <host> <window> <question>")
		}
		if _, err := conn.Exec(ctx, `INSERT INTO asks (owner_id, kind, runtime, mirror_host, mirror_session, mirror_window, claude_session,
				episode_id, question, question_norm, asked_at)
			SELECT $1, 'plain_text', 'claude-code', $3, 'work', $4, $2, e.id, $5, lower($5), now() - interval '30 minutes'
			FROM session_episodes e WHERE e.owner_id = $1 AND e.session_kind = 'mirror' AND e.session_key = $2 AND e.ended_at IS NULL`,
			owner, args[2], args[3], args[4], args[5]); err != nil {
			return err
		}
	case "rmasks":
		owner, err := num(1)
		if err != nil || len(args) != 3 {
			return fmt.Errorf("usage: rmasks <owner-id> <session-key-prefix>")
		}
		if _, err := conn.Exec(ctx, `DELETE FROM asks WHERE owner_id = $1 AND starts_with(claude_session, $2)`, owner, args[2]); err != nil {
			return err
		}
	case "endepisode":
		// Ends a mirrored session's OPEN stop now, as the owner's own word
		// would (end_reason 'owner'): the stop a fleet proposal was filed in
		// is over, so the proposal expires (chief-fleet-proposals.spec.ts).
		owner, err := num(1)
		if err != nil || len(args) != 3 {
			return fmt.Errorf("usage: endepisode <owner-id> <session-key>")
		}
		tag, err := conn.Exec(ctx, `UPDATE session_episodes SET ended_at = now(), end_reason = 'owner', updated_at = now()
			WHERE owner_id = $1 AND session_kind = 'mirror' AND session_key = $2 AND ended_at IS NULL`, owner, args[2])
		if err != nil {
			return err
		}
		if tag.RowsAffected() != 1 {
			return fmt.Errorf("endepisode: %d open stops of %s, want 1", tag.RowsAffected(), args[2])
		}
	case "episodestreak":
		owner, err := num(1)
		if err != nil || len(args) != 3 {
			return fmt.Errorf("usage: episodestreak <owner-id> <session-key>")
		}
		var streak string
		if err := conn.QueryRow(ctx, `SELECT coalesce(max(streak_key), '') FROM session_episodes
			WHERE owner_id = $1 AND session_kind = 'mirror' AND session_key = $2 AND ended_at IS NULL`, owner, args[2]).Scan(&streak); err != nil {
			return err
		}
		fmt.Println(streak)
	case "rmfleetactions":
		// Removes the fleet actions on sessions whose key starts with the
		// prefix. The log is append-only BY TRIGGER (0158), so the trigger is
		// switched off for this one statement, in one transaction (the
		// fixture's connection owns the table).
		owner, err := num(1)
		if err != nil || len(args) != 3 {
			return fmt.Errorf("usage: rmfleetactions <owner-id> <session-key-prefix>")
		}
		tx, err := conn.Begin(ctx)
		if err != nil {
			return err
		}
		defer func() { _ = tx.Rollback(ctx) }()
		for _, q := range []string{`ALTER TABLE fleet_actions DISABLE TRIGGER fleet_actions_append_only`,
			`UPDATE send_queue SET fleet_action_id = NULL WHERE fleet_action_id IN (SELECT id FROM fleet_actions WHERE owner_id = $1 AND starts_with(subject_key, $2))`,
			`DELETE FROM fleet_actions WHERE owner_id = $1 AND starts_with(subject_key, $2)`,
			`ALTER TABLE fleet_actions ENABLE TRIGGER fleet_actions_append_only`} {
			var err error
			if strings.Contains(q, "$1") {
				_, err = tx.Exec(ctx, q, owner, args[2])
			} else {
				_, err = tx.Exec(ctx, q)
			}
			if err != nil {
				return err
			}
		}
		if err := tx.Commit(ctx); err != nil {
			return err
		}
	case "rmepisodes":
		owner, err := num(1)
		if err != nil || len(args) != 3 {
			return fmt.Errorf("usage: rmepisodes <owner-id> <session-key-prefix>")
		}
		if _, err := conn.Exec(ctx, `DELETE FROM session_episodes WHERE owner_id = $1 AND starts_with(session_key, $2)`, owner, args[2]); err != nil {
			return err
		}
	case "rmprsessions":
		owner, err := num(1)
		if err != nil || len(args) != 3 {
			return fmt.Errorf("usage: rmprsessions <owner-id> <claude-session-prefix>")
		}
		if _, err := conn.Exec(ctx, `DELETE FROM session_prs WHERE owner_id = $1 AND starts_with(claude_session, $2)`, owner, args[2]); err != nil {
			return err
		}
	case "rmask":
		owner, err := num(1)
		if err != nil || len(args) != 3 {
			return fmt.Errorf("usage: rmask <owner-id> <ask-id>")
		}
		id, err := num(2)
		if err != nil {
			return err
		}
		if _, err := conn.Exec(ctx, `DELETE FROM attention_asks WHERE owner_id = $1 AND id = $2`, owner, id); err != nil {
			return err
		}
	case "draft":
		owner, err := num(1)
		if err != nil || (len(args) != 4 && len(args) != 5) {
			return fmt.Errorf("usage: draft <owner-id> <agent-name> <plugin-name> [body]")
		}
		body := "Yes, noon works."
		if len(args) == 5 {
			body = args[4]
		}
		var agentID int64
		if err := conn.QueryRow(ctx, `SELECT id FROM agents WHERE owner_id = $1 AND name = $2`, owner, args[2]).Scan(&agentID); err != nil {
			return fmt.Errorf("agent %s: %w", args[2], err)
		}
		var pluginID, msgID, draftID int64
		if err := conn.QueryRow(ctx, `INSERT INTO plugins (owner_id, name, label, token_hash, data_scope)
			VALUES ($1, $2, $2, 'e2e-fixture-' || $2 || '-' || gen_random_uuid()::text, $2) RETURNING id`, owner, args[3]).Scan(&pluginID); err != nil {
			return fmt.Errorf("plugin: %w", err)
		}
		if err := conn.QueryRow(ctx, `INSERT INTO plugin_messages (owner_id, plugin_id, external_id, sender, body, status, delivered_at, agent_id)
			VALUES ($1, $2, 'e2e-1', 'someone', 'Are you free at noon?', 'delivered', now(), $3) RETURNING id`,
			owner, pluginID, agentID).Scan(&msgID); err != nil {
			return fmt.Errorf("message: %w", err)
		}
		if err := conn.QueryRow(ctx, `INSERT INTO plugin_reply_drafts (owner_id, message_id, agent_id, agent_name, body, expires_at)
			VALUES ($1, $2, $3, $4, $5, now() + interval '1 hour') RETURNING id`,
			owner, msgID, agentID, args[2], body).Scan(&draftID); err != nil {
			return fmt.Errorf("draft: %w", err)
		}
		fmt.Println(draftID)
	case "outbound":
		// outbound <owner-id> <agent-name> <plugin-name> <venue> <body> [media-ref]:
		// a PENDING outbound post draft (no message) by officer marketing:acme,
		// with its one medium uploaded (a 1×1 PNG's facts; the bytes are never
		// read here — a browser spec serves /plugins/drafts/<id>/media/0 itself).
		owner, err := num(1)
		if err != nil || (len(args) != 6 && len(args) != 7) {
			return fmt.Errorf("usage: outbound <owner-id> <agent-name> <plugin-name> <venue> <body> [media-ref]")
		}
		var agentID int64
		if err := conn.QueryRow(ctx, `SELECT id FROM agents WHERE owner_id = $1 AND name = $2`, owner, args[2]).Scan(&agentID); err != nil {
			return fmt.Errorf("agent %s: %w", args[2], err)
		}
		var pluginID, draftID int64
		if err := conn.QueryRow(ctx, `INSERT INTO plugins (owner_id, name, label, token_hash, data_scope)
			VALUES ($1, $2, $2, 'e2e-fixture-' || $2 || '-' || gen_random_uuid()::text, $2) RETURNING id`, owner, args[3]).Scan(&pluginID); err != nil {
			return fmt.Errorf("plugin: %w", err)
		}
		refs, media := []string{}, "[]"
		if len(args) == 7 {
			refs = []string{args[6]}
			m, _ := json.Marshal([]map[string]any{{"ref": args[6], "sha256": strings.Repeat("0a", 32), "content_type": "image/png", "size": 70,
				"key": "e2e/" + args[6], "uploaded_at": time.Now().UTC()}})
			media = string(m)
		}
		if err := conn.QueryRow(ctx, `INSERT INTO plugin_reply_drafts (owner_id, agent_id, agent_name, body, expires_at, plugin_id, venue, target_kind, officer, media_refs, media)
			VALUES ($1, $2, $3, $4, now() + interval '1 hour', $5, $6, 'post', 'marketing:acme', $7, $8::jsonb) RETURNING id`,
			owner, agentID, args[2], args[5], pluginID, args[4], refs, media).Scan(&draftID); err != nil {
			return fmt.Errorf("outbound draft: %w", err)
		}
		fmt.Println(draftID)
	case "contententry":
		// contententry <owner-id> <officer> <plugin-name> <venue> <body>: a
		// plugin, a content set of officer's under it (a day to expire), and
		// one entry, posting today, no media — what an officer's Content tab
		// card opens (/plugins/content-entries/{id}). rmplugin removes all
		// three (the set and its entries cascade).
		owner, err := num(1)
		if err != nil || len(args) != 6 {
			return fmt.Errorf("usage: contententry <owner-id> <officer> <plugin-name> <venue> <body>")
		}
		var pluginID, setID, entryID int64
		if err := conn.QueryRow(ctx, `INSERT INTO plugins (owner_id, name, label, token_hash, data_scope)
			VALUES ($1, $2, $2, 'e2e-fixture-' || $2 || '-' || gen_random_uuid()::text, $2) RETURNING id`, owner, args[3]).Scan(&pluginID); err != nil {
			return fmt.Errorf("plugin: %w", err)
		}
		if err := conn.QueryRow(ctx, `INSERT INTO plugin_content_sets (owner_id, plugin_id, officer, title, set_sha256, expires_at)
			VALUES ($1, $2, $3, 'e2e content', repeat('a', 64), now() + interval '1 day') RETURNING id`, owner, pluginID, args[2]).Scan(&setID); err != nil {
			return fmt.Errorf("content set: %w", err)
		}
		if err := conn.QueryRow(ctx, `INSERT INTO plugin_content_entries (owner_id, set_id, key, venue, target_kind, body, body_sha256, post_on, tz)
			VALUES ($1, $2, 'e2e-1', $3, 'post', $4, encode(sha256(convert_to($4, 'UTF8')), 'hex'), current_date, 'UTC') RETURNING id`,
			owner, setID, args[4], args[5]).Scan(&entryID); err != nil {
			return fmt.Errorf("content entry: %w", err)
		}
		fmt.Println(entryID)
	case "rmplugin":
		owner, err := num(1)
		if err != nil || len(args) != 3 {
			return fmt.Errorf("usage: rmplugin <owner-id> <plugin-name>")
		}
		if _, err := conn.Exec(ctx, `DELETE FROM plugins WHERE owner_id = $1 AND name = $2`, owner, args[2]); err != nil {
			return err
		}
	case "ccagent":
		// A running claude-code agent (its page draws the folded header).
		owner, err := num(1)
		if err != nil || len(args) != 4 {
			return fmt.Errorf("usage: ccagent <owner-id> <name> <token>")
		}
		var id int64
		if err := conn.QueryRow(ctx, `INSERT INTO agents (owner_id, name, namespace, display_name, status, hooks_token, kicked_off, kind, cc_account)
			VALUES ($1, $2, $3, $2, 'running', $4, true, 'claude-code', 'e2e-account') RETURNING id`, owner, args[2], "devpod-"+args[2], args[3]).Scan(&id); err != nil {
			return err
		}
		fmt.Println(id)
	case "page":
		// A page as a session's create_page writes it: made <age> seconds ago
		// by agent <agent-id> (0 for none) or by session <mirror-session> on
		// host <mirror-host> ("-" for none), with <versions> versions (the
		// last current) and, when <live> is 1, a live link.
		owner, err := num(1)
		if err != nil || len(args) != 9 {
			return fmt.Errorf("usage: page <owner-id> <title> <agent-id|0> <mirror-host|-> <mirror-session|-> <versions> <live 0|1> <age-seconds>")
		}
		agent, err := num(3)
		if err != nil {
			return err
		}
		versions, err := num(6)
		if err != nil || versions < 1 {
			return fmt.Errorf("page: versions must be 1 or more")
		}
		age, err := num(8)
		if err != nil {
			return err
		}
		var agentArg, sessArg any
		host := ""
		if agent > 0 {
			agentArg = agent
		} else {
			host = args[4]
			if args[5] != "-" {
				sessArg = args[5]
			}
		}
		var id int64
		if err := conn.QueryRow(ctx, `INSERT INTO pages (owner_id, title, current_version, agent_id, mirror_host, mirror_session, creator_label, created_at, updated_at)
			VALUES ($1, $2, $3, $4, $5, $6, 'e2e', now() - make_interval(secs => $7), now() - make_interval(secs => $7)) RETURNING id`,
			owner, args[2], versions, agentArg, host, sessArg, float64(age)).Scan(&id); err != nil {
			return err
		}
		for v := int64(1); v <= versions; v++ {
			blocks := fmt.Sprintf(`[{"type":"markdown","text":"# %s\n\nVersion %d of this page."}]`, args[2], v)
			if _, err := conn.Exec(ctx, `INSERT INTO page_versions (owner_id, page_id, version, title, blocks, size_bytes, created_by)
				VALUES ($1, $2, $3, $4, $5::jsonb, $6, 'e2e')`, owner, id, v, args[2], blocks, len(blocks)); err != nil {
				return err
			}
		}
		if args[7] == "1" {
			if _, err := conn.Exec(ctx, `INSERT INTO page_links (owner_id, page_id, token_sha256, state, requested_by, decided_at)
				VALUES ($1, $2::bigint, encode(sha256(convert_to('e2e-page-link-' || $2::bigint::text || '-' || clock_timestamp()::text, 'UTF8')), 'hex'), 'live', 'e2e', now())`, owner, id); err != nil {
				return err
			}
		}
		fmt.Println(id)
	case "sessask":
		owner, err := num(1)
		if err != nil || len(args) < 7 || len(args) > 8 {
			return fmt.Errorf("usage: sessask <owner-id> <agent-id|0> <mirror-host|-> <mirror-session|-> <age-seconds> <question> [answer]")
		}
		agent, err := num(2)
		if err != nil {
			return err
		}
		age, err := num(5)
		if err != nil {
			return err
		}
		var agentArg, hostArg, sessArg, answerArg, byArg, deliveryArg any
		label := "e2e session"
		if agent > 0 {
			agentArg = agent
		} else {
			hostArg, sessArg, label = args[3], args[4], "work @ "+args[3]
		}
		status := "open"
		if len(args) == 8 {
			status, answerArg, byArg, deliveryArg = "answered", args[7], "operator", "waited"
		}
		var id int64
		if err := conn.QueryRow(ctx, `INSERT INTO attention_asks (owner_id, agent_id, mirror_host, mirror_session, asker_label, question, options,
				status, answer, answered_by, delivery, created_at, expires_at, resolved_at)
			VALUES ($1, $2, $3, $4, $5, $6, '[]'::jsonb, $7, $8, $9, $10, now() - make_interval(secs => $11), now() + interval '1 hour',
				CASE WHEN $7 = 'open' THEN NULL ELSE now() END) RETURNING id`,
			owner, agentArg, hostArg, sessArg, label, args[6], status, answerArg, byArg, deliveryArg, float64(age)).Scan(&id); err != nil {
			return fmt.Errorf("sessask: %w", err)
		}
		fmt.Println(id)
	case "rmpage":
		// Deletes one page by id (its versions and links cascade).
		id, err := num(1)
		if err != nil || len(args) != 2 {
			return fmt.Errorf("usage: rmpage <page-id>")
		}
		if _, err := conn.Exec(ctx, `DELETE FROM pages WHERE id = $1`, id); err != nil {
			return err
		}
	default:
		return fmt.Errorf("unknown command %q", args[0])
	}
	return nil
}
