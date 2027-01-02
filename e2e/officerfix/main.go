// Command officerfix is the officer page spec's fixture
// (e2e/tests/officer-needs-you.spec.ts): the rows an officer's Needs-you and
// What-it-did sections draw, which the e2e harness cannot make through a real
// route because it runs no officer instance and no plugin.
//
//	DATABASE_URL=…_e2e go run ./e2e/officerfix seed <owner-id> <officer> <plugin-name>   → prints the ids as JSON
//	DATABASE_URL=…_e2e go run ./e2e/officerfix rmplugin <owner-id> <plugin-name>
//	DATABASE_URL=…_e2e go run ./e2e/officerfix activity <owner-id> <officer> <n>   → prints the ids as JSON
//	DATABASE_URL=…_e2e go run ./e2e/officerfix sourceask <owner-id> <officer>   → prints the ids as JSON
//	DATABASE_URL=…_e2e go run ./e2e/officerfix page <owner-id> <officer>   → prints the page id
//	DATABASE_URL=…_e2e go run ./e2e/officerfix chat <owner-id> <officer> <user-id>   → prints the agent id
//	DATABASE_URL=…_e2e go run ./e2e/officerfix chattools <owner-id> <officer> <user-id> <n>
//	DATABASE_URL=…_e2e go run ./e2e/officerfix chatsay <owner-id> <officer> <user-id> <text>
//	DATABASE_URL=…_e2e go run ./e2e/officerfix chatask <owner-id> <officer> <question>   → prints the ask id
//	DATABASE_URL=…_e2e go run ./e2e/officerfix rmchat <owner-id> <officer>
//
//   - seed: for an officer the spec declared (through the admin API, so its
//     type and def are muster's own), a plugin of that name and, as an officer
//     instance and its plugin would leave them: one PENDING post on X the
//     plugin checked sendable (no media); two pending FOLLOWS of the same UTC
//     day (the day's outreach batch), each with a recorded person; one
//     draft.refused item its plugin refused on cadence, open; one finished
//     item with the officer's summary; and one post SENT on X for a finished
//     item, with its reference. The officer's items and people go with the
//     officer (its delete), the drafts with the plugin (rmplugin).
//   - rmplugin: removes one plugin of the owner's by name (its drafts
//     cascade) and the agent row seed made for it.
//
// 🔴 IT REFUSES ANY DATABASE WHOSE NAME DOES NOT END IN "_e2e" (e2edb.Check):
// it writes as the login role with row-level security's scope set to all,
// which nothing outside a fixture may do.
package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/ZacxDev/muster/e2e/internal/e2edb"
	"github.com/ZacxDev/muster/internal/officers"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "officerfix:", err)
		os.Exit(1)
	}
}

// The texts the spec reads back (pinned there too).
const (
	// SourcePlanLine and SourceNoteLine are sourceask's items' first lines;
	// SourceQuestion its ask's question.
	SourcePlanLine = "Plan for Monday: three short posts about the new board"
	SourceNoteLine = "Reply to the question about exports"
	SourceQuestion = "Post the first of Monday's three posts now?"

	PostBody      = "The officers page now shows what needs you first."
	SentBody      = "Shipped: every officer decision on one page."
	SentRef       = "2122780902921224250"
	RefusalDetail = "cadence: 1 days since the last post, next window tomorrow"
	DoneSummary   = "Read four replies; none needed an answer."

	// ChatAsk and ChatReply are chat's first exchange: the person's words
	// and the officer's markdown reply (bold, code, a list and a link).
	ChatAsk   = "What waits on me today?"
	ChatReply = "**Two drafts** wait on you:\n\n- `release-notes` for Monday\n- a [reply](https://example.com/thread) to the export question"

	// ChatToolsAsk and ChatToolsReply are chattools' turn whose officer ran
	// two tools.
	ChatToolsAsk   = "Which drafts are ready?"
	ChatToolsReply = "The launch draft is ready for you."
)

func run(args []string) error {
	dsn := os.Getenv("DATABASE_URL")
	if err := e2edb.Check(dsn); err != nil {
		return err
	}
	if len(args) == 0 {
		return fmt.Errorf("usage: officerfix seed|spend|ask|sourceask|activity|page|rmplugin …")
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
	owner, err := strconv.ParseInt(argAt(args, 1), 10, 64)
	if err != nil {
		return fmt.Errorf("%s: the owner id: %w", args[0], err)
	}
	switch args[0] {
	case "seed":
		if len(args) != 4 {
			return fmt.Errorf("usage: seed <owner-id> <officer> <plugin-name>")
		}
		out, err := seed(ctx, conn, owner, args[2], args[3])
		if err != nil {
			return err
		}
		b, _ := json.Marshal(out)
		fmt.Println(string(b))
	case "spend":
		// Today's spend for the officer page's spend bar
		// (officer-page-redesign.spec.ts): one usage row of usd, today (UTC).
		if len(args) != 4 {
			return fmt.Errorf("usage: spend <owner-id> <officer> <usd>")
		}
		usd, err := strconv.ParseFloat(args[3], 64)
		if err != nil {
			return fmt.Errorf("spend: the amount: %w", err)
		}
		if _, err := conn.Exec(ctx, `INSERT INTO officer_llm_usage (owner_id, officer, pool, instance, day, requests, input_tokens, output_tokens,
			cache_read_tokens, cache_write_tokens, cost_usd, estimated_requests) VALUES ($1, $2, 'judgement', 1, (now() AT TIME ZONE 'UTC')::date, 1, 0, 0, 0, 0, $3, 1)
			ON CONFLICT ON CONSTRAINT officer_llm_usage_one_pool_row DO UPDATE SET cost_usd = EXCLUDED.cost_usd`, owner, args[2], usd); err != nil {
			return fmt.Errorf("spend: %w", err)
		}
	case "ask":
		// An OPEN ask the officer raised (a System ask labelled as the
		// officer: officerAskLabel), for its page's Needs you and the Asks
		// page (officer-page-redesign.spec.ts). Prints its id.
		if len(args) != 4 {
			return fmt.Errorf("usage: ask <owner-id> <officer> <question>")
		}
		var id int64
		if err := conn.QueryRow(ctx, `INSERT INTO attention_asks (owner_id, asker_label, question, options, expires_at, system_asker)
			VALUES ($1, 'officer ' || $2, $3, '[]'::jsonb, now() + interval '1 hour', true) RETURNING id`, owner, args[2], args[3]).Scan(&id); err != nil {
			return fmt.Errorf("ask: %w", err)
		}
		fmt.Println(id)
	case "sourceask":
		// An officer's ask with its source row's work chips and the earlier
		// ask it follows (ask-source.spec.ts): two OPEN items of the officer's
		// — a plan and a note, each with its own first line (its summary) —
		// an earlier ask raised from the note, and the ask raised from the
		// plan that references only the note (the plan is its first work chip
		// all the same: the item an ask was raised from). Prints the ids as
		// JSON. The items go with the officer (its delete), the asks with
		// pluginfix rmask.
		if len(args) != 3 {
			return fmt.Errorf("usage: sourceask <owner-id> <officer>")
		}
		out, err := sourceAsk(ctx, conn, owner, args[2])
		if err != nil {
			return fmt.Errorf("sourceask: %w", err)
		}
		b, _ := json.Marshal(out)
		fmt.Println(string(b))
	case "activity":
		// The officer full view's feed (officer-full-view.spec.ts): n finished
		// items, a minute apart, the newest an hour ago, each with its own
		// summary ("E2E note <i>"), and one item its schedule "morning" queued
		// (schedule_name) and finished three hours ago. Prints the ids as JSON.
		if len(args) != 4 {
			return fmt.Errorf("usage: activity <owner-id> <officer> <n>")
		}
		n, err := strconv.Atoi(args[3])
		if err != nil || n < 0 || n > 200 {
			return fmt.Errorf("activity: n is 0..200")
		}
		out := map[string]any{}
		var done []int64
		for i := 0; i < n; i++ {
			var id int64
			if err := conn.QueryRow(ctx, `INSERT INTO officer_items (owner_id, officer, kind, subject_key, status, outcome, summary, created_at, updated_at)
				VALUES ($1, $2, 'plugin.note', 'e2e-note-' || $3::text, 'done', 'done', 'E2E note ' || $3::text,
				        now() - make_interval(mins => 60 + $4), now() - make_interval(mins => 60 + $4)) RETURNING id`,
				owner, args[2], strconv.Itoa(i), n-i).Scan(&id); err != nil {
				return fmt.Errorf("activity: item %d: %w", i, err)
			}
			done = append(done, id)
		}
		out["done"] = done
		var fired int64
		if err := conn.QueryRow(ctx, `INSERT INTO officer_items (owner_id, officer, kind, subject_key, status, outcome, summary, schedule_name, created_at, updated_at)
			VALUES ($1, $2, 'scheduled.pass', 'scheduled-morning', 'done', 'no_action', 'E2E scheduled pass', 'morning',
			        now() - interval '3 hours', now() - interval '3 hours') RETURNING id`,
			owner, args[2]).Scan(&fired); err != nil {
			return fmt.Errorf("activity: the fired item: %w", err)
		}
		out["fired"] = fired
		b, _ := json.Marshal(out)
		fmt.Println(string(b))
	case "page":
		// The officer's own page (officer-full-view.spec.ts: the Overview's
		// Its page card), as officer_page_publish leaves it: a pages row of
		// the officer (officer_id) published by an instance's agent row, and
		// its one version — a heading and a few paragraphs, enough to read at
		// size. Prints the page id. It goes with the owner's pages.
		if len(args) != 3 {
			return fmt.Errorf("usage: page <owner-id> <officer>")
		}
		agentName := "e2e-officer-page-" + strconv.FormatInt(time.Now().UnixNano(), 36)
		var agent, page int64
		if err := conn.QueryRow(ctx, `INSERT INTO agents (owner_id, name, namespace, display_name, status, kicked_off)
			VALUES ($1, $2, $3, $2, 'stopped', true) RETURNING id`, owner, agentName, "devpod-"+agentName).Scan(&agent); err != nil {
			return fmt.Errorf("page: agent: %w", err)
		}
		if err := conn.QueryRow(ctx, `INSERT INTO pages (owner_id, title, current_version, agent_id, creator_label, rolling_versions, officer_id)
			VALUES ($1, 'Release board', 1, $2, $3, true, $4) RETURNING id`, owner, agent, agentName, args[2]).Scan(&page); err != nil {
			return fmt.Errorf("page: %w", err)
		}
		blocks := `[{"type":"markdown","text":"# Release board\n\nThree blockers are open this week.\n\n- The export job times out on large boards.\n- The sign-in page needs a new heading.\n- The weekly digest skips Mondays."}]`
		if _, err := conn.Exec(ctx, `INSERT INTO page_versions (owner_id, page_id, version, title, blocks, size_bytes, created_by)
			VALUES ($1, $2, 1, 'Release board', $3::jsonb, $4, $5)`, owner, page, blocks, len(blocks), agentName); err != nil {
			return fmt.Errorf("page: version: %w", err)
		}
		fmt.Println(page)
	case "chat":
		// A person's chat with the officer, as its instance's chat lane
		// leaves it (officer-chat-ui.spec.ts): the officer's instance 1 (an
		// agent row of the owner's named officers.InstanceName), the person's
		// chat session on it (officers.ChatSessionKey of OperatorChatID), and
		// its first exchange: the person's turn behind muster's header, then
		// the officer's markdown reply (ChatReply). Prints the agent id; the
		// session and messages go with it (rmchat).
		if len(args) != 4 {
			return fmt.Errorf("usage: chat <owner-id> <officer> <user-id>")
		}
		user, err := strconv.ParseInt(args[3], 10, 64)
		if err != nil {
			return fmt.Errorf("chat: the user id: %w", err)
		}
		name := officers.InstanceName(args[2], 1)
		var agent, sess int64
		if err := conn.QueryRow(ctx, `INSERT INTO agents (owner_id, name, namespace, display_name, status, kicked_off)
			VALUES ($1, $2, $3, $2, 'stopped', true) RETURNING id`, owner, name, "devpod-"+name).Scan(&agent); err != nil {
			return fmt.Errorf("chat: agent: %w", err)
		}
		key := officers.ChatSessionKey(officers.OperatorChatID(user, owner, args[2]))
		if err := conn.QueryRow(ctx, `INSERT INTO chat_sessions (agent_id, owner_id, session_key) VALUES ($1, $2, $3) RETURNING id`, agent, owner, key).Scan(&sess); err != nil {
			return fmt.Errorf("chat: session: %w", err)
		}
		for i, m := range []struct{ role, text string }{
			// The first turn as the lane stores it (header, then the words):
			// the Chat tab must draw only the words.
			{"user", officers.OperatorChatFirstTurn(officers.Officer{ID: args[2], Owner: owner}, ChatAsk)},
			{"assistant", ChatReply},
		} {
			if _, err := conn.Exec(ctx, `INSERT INTO chat_messages (agent_id, owner_id, session_id, role, content, created_at)
				VALUES ($1, $2, $3, $4, $5, now() - make_interval(mins => $6))`, agent, owner, sess, m.role, m.text, 10-i); err != nil {
				return fmt.Errorf("chat: message %d: %w", i, err)
			}
		}
		fmt.Println(agent)
	case "chattools", "chatsay":
		// More of a person's chat (after chat), as the lane stores a turn
		// (officer-chat-pane.spec.ts):
		//   chattools <owner-id> <officer> <user-id> <n>: n short exchanges
		//     (so the log scrolls), then a turn whose officer ran two tools — a
		//     tool_call and tool_result row each (Bash, then Read) — and its
		//     reply ChatToolsReply;
		//   chatsay <owner-id> <officer> <user-id> <text>: one new reply, now.
		if len(args) != 5 {
			return fmt.Errorf("usage: %s <owner-id> <officer> <user-id> <n|text>", args[0])
		}
		user, err := strconv.ParseInt(args[3], 10, 64)
		if err != nil {
			return fmt.Errorf("%s: the user id: %w", args[0], err)
		}
		var agent, sess int64
		key := officers.ChatSessionKey(officers.OperatorChatID(user, owner, args[2]))
		if err := conn.QueryRow(ctx, `SELECT agent_id, id FROM chat_sessions WHERE owner_id = $1 AND session_key = $2`, owner, key).Scan(&agent, &sess); err != nil {
			return fmt.Errorf("%s: the chat (run chat first): %w", args[0], err)
		}
		type row struct{ role, kind, text, toolID, toolName string }
		var rows []row
		if args[0] == "chatsay" {
			rows = []row{{"assistant", "text", args[4], "", ""}}
		} else {
			n, err := strconv.Atoi(args[4])
			if err != nil {
				return fmt.Errorf("chattools: n: %w", err)
			}
			for i := 1; i <= n; i++ {
				rows = append(rows, row{"user", "text", fmt.Sprintf("Question number %d about the board?", i), "", ""},
					row{"assistant", "text", fmt.Sprintf("Answer number %d: the board is on track.\n\nNothing else needs you for this one.", i), "", ""})
			}
			rows = append(rows, row{"user", "text", ChatToolsAsk, "", ""},
				row{"assistant", "tool_call", `{"command":"ls drafts"}`, "call-e2e-a", "Bash"},
				row{"assistant", "tool_result", "launch.md", "call-e2e-a", "Bash"},
				row{"assistant", "tool_call", `{"file_path":"drafts/launch.md"}`, "call-e2e-b", "Read"},
				row{"assistant", "tool_result", "# Launch", "call-e2e-b", "Read"},
				row{"assistant", "text", ChatToolsReply, "", ""})
		}
		for i, m := range rows {
			// Dated in order, the last now; tool rows succeeded.
			if _, err := conn.Exec(ctx, `INSERT INTO chat_messages (agent_id, owner_id, session_id, role, kind, content, tool_id, tool_name, tool_ok, created_at)
				VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, now() - make_interval(secs => $10))`,
				agent, owner, sess, m.role, m.kind, m.text, m.toolID, m.toolName, true, len(rows)-1-i); err != nil {
				return fmt.Errorf("%s: message %d: %w", args[0], i, err)
			}
		}
	case "chatask":
		// An OPEN ask the officer raised on an item of its own, recorded on
		// the item's asks as officer_ask_person records one — what the Chat
		// tab's questions slot draws (officer-chat-ui.spec.ts). Prints its id.
		if len(args) != 4 {
			return fmt.Errorf("usage: chatask <owner-id> <officer> <question>")
		}
		var item, id int64
		if err := conn.QueryRow(ctx, `INSERT INTO officer_items (owner_id, officer, kind, subject_key, status, summary)
			VALUES ($1, $2, 'plugin.plan', 'e2e-chat-ask', 'waiting', 'A plan for the week') RETURNING id`, owner, args[2]).Scan(&item); err != nil {
			return fmt.Errorf("chatask: item: %w", err)
		}
		ictx, _ := json.Marshal(map[string]any{"officer": args[2], "item_id": item, "kind": "plugin.plan", "subject": "e2e-chat-ask"})
		if err := conn.QueryRow(ctx, `INSERT INTO attention_asks (owner_id, asker_label, question, options, expires_at, system_asker, item_context)
			VALUES ($1, 'officer ' || $2, $3, '["Post it", "Not yet"]'::jsonb, now() + interval '1 hour', true, $4) RETURNING id`,
			owner, args[2], args[3], ictx).Scan(&id); err != nil {
			return fmt.Errorf("chatask: ask: %w", err)
		}
		entry, _ := json.Marshal([]map[string]any{{"ask_id": id, "question": args[3], "options": []string{"Post it", "Not yet"},
			"asked_by": officers.InstanceName(args[2], 1), "asked_at": time.Now().UTC(), "status": "open"}})
		if _, err := conn.Exec(ctx, `UPDATE officer_items SET asks = $2::jsonb WHERE id = $1`, item, entry); err != nil {
			return fmt.Errorf("chatask: the item's asks: %w", err)
		}
		fmt.Println(id)
	case "rmchat":
		if len(args) != 3 {
			return fmt.Errorf("usage: rmchat <owner-id> <officer>")
		}
		if _, err := conn.Exec(ctx, `DELETE FROM agents WHERE owner_id = $1 AND name = $2`, owner, officers.InstanceName(args[2], 1)); err != nil {
			return err
		}
	case "rmplugin":
		if len(args) != 3 {
			return fmt.Errorf("usage: rmplugin <owner-id> <plugin-name>")
		}
		if _, err := conn.Exec(ctx, `DELETE FROM plugins WHERE owner_id = $1 AND name = $2`, owner, args[2]); err != nil {
			return err
		}
		if _, err := conn.Exec(ctx, `DELETE FROM agents WHERE owner_id = $1 AND name = $2`, owner, "e2e-officer-"+args[2]); err != nil {
			return err
		}
	default:
		return fmt.Errorf("unknown command %q", args[0])
	}
	return nil
}

func argAt(args []string, i int) string {
	if i < len(args) {
		return args[i]
	}
	return ""
}

func sum(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

func seed(ctx context.Context, conn *pgx.Conn, owner int64, officer, plugin string) (map[string]any, error) {
	tx, err := conn.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	var pluginID int64
	if err := tx.QueryRow(ctx, `INSERT INTO plugins (owner_id, name, label, token_hash, data_scope, capabilities)
		VALUES ($1, $2, $2, 'e2e-fixture-' || $2 || '-' || gen_random_uuid()::text, $2, '{messages,draft_checks}') RETURNING id`, owner, plugin).Scan(&pluginID); err != nil {
		return nil, fmt.Errorf("plugin: %w", err)
	}
	item := func(kind, subject, status, outcome, summary string, payload any) (int64, error) {
		raw, _ := json.Marshal(payload)
		var id int64
		err := tx.QueryRow(ctx, `INSERT INTO officer_items (owner_id, officer, kind, subject_key, payload, status, outcome, summary)
			VALUES ($1, $2, $3, $4, $5, $6, nullif($7, ''), nullif($8, '')) RETURNING id`, owner, officer, kind, subject, raw, status, outcome, summary).Scan(&id)
		return id, err
	}
	out := map[string]any{}
	// The instance that filed them: an agent row of the owner's (a draft names
	// its agent, and the owner must own it). It holds no credential: the
	// fixture never names one (internal/agents secrets_ledger_test.go).
	agentName := "e2e-officer-" + plugin
	var agent int64
	if err := tx.QueryRow(ctx, `INSERT INTO agents (owner_id, name, namespace, display_name, status, kicked_off)
		VALUES ($1, $2, $3, $2, 'stopped', true) RETURNING id`, owner, agentName, "devpod-"+agentName).Scan(&agent); err != nil {
		return nil, fmt.Errorf("agent: %w", err)
	}
	// The pending post, checked sendable.
	var post int64
	if err := tx.QueryRow(ctx, `INSERT INTO plugin_reply_drafts (owner_id, agent_id, agent_name, body, expires_at, check_state, checked_at,
			plugin_id, venue, target_kind, officer)
		VALUES ($1, $6, $2, $3, now() + interval '6 days', 'sendable', now(), $4, 'x', 'post', $5) RETURNING id`,
		owner, agentName, PostBody, pluginID, officer, agent).Scan(&post); err != nil {
		return nil, fmt.Errorf("post: %w", err)
	}
	out["post"] = post
	// Two follows of today, each for a recorded person.
	var follows []int64
	for i, h := range []string{"ada-example", "bo-example"} {
		var contact int64
		if err := tx.QueryRow(ctx, `INSERT INTO officer_contacts (owner_id, officer, venue, handle, display, bio, profile_url, last_engaged)
			VALUES ($1, $2, 'x', $3, $4, $5, $6, now()) RETURNING id`, owner, officer, h, "Display "+h,
			"Builds small tools. <b>Not markup.</b>", "https://example.test/"+h).Scan(&contact); err != nil {
			return nil, fmt.Errorf("contact %s: %w", h, err)
		}
		var d int64
		if err := tx.QueryRow(ctx, `INSERT INTO plugin_reply_drafts (owner_id, agent_id, agent_name, body, expires_at, check_state, checked_at,
				plugin_id, venue, target_kind, target_ref, officer, because_ref, contact_id, outreach_reason)
			VALUES ($1, $9, $2, '', now() + interval '6 days', 'sendable', now(), $3, 'x', 'follow', $4, $5, $6, $7, $8) RETURNING id`,
			owner, agentName, pluginID, h, officer, "r-"+h, contact, "replied twice to our posts", agent).Scan(&d); err != nil {
			return nil, fmt.Errorf("follow %s: %w", h, err)
		}
		follows = append(follows, d)
		_ = i
	}
	out["follows"] = follows
	// The cadence refusal, open: the officer has not redrafted it.
	refusal, err := item("draft.refused", "draft:900001", "open", "", "", map[string]any{
		"draft_id": 900001, "venue": "x", "by": "plugin", "detail": RefusalDetail, "status": "rejected", "target": map[string]any{"kind": "post", "ref": ""}})
	if err != nil {
		return nil, fmt.Errorf("refusal: %w", err)
	}
	out["refusal"] = refusal
	// A finished item, then a sent post for another.
	done, err := item("plugin.reply", "reply-1", "done", "no_action", DoneSummary, map[string]any{})
	if err != nil {
		return nil, fmt.Errorf("done item: %w", err)
	}
	out["done"] = done
	sentItem, err := item("manual.run", "run-now-e2e", "done", "done", "posted "+SentRef, map[string]any{})
	if err != nil {
		return nil, fmt.Errorf("sent item: %w", err)
	}
	var sent int64
	if err := tx.QueryRow(ctx, `INSERT INTO plugin_reply_drafts (owner_id, agent_id, agent_name, body, expires_at, check_state, checked_at,
			plugin_id, venue, target_kind, officer, officer_item_id, status, decided_at, approved_at, approved_body_sha256, approved_media_sha256,
			claimed_at, lease_until, finished_at, external_ref)
		VALUES ($1, $9, $2, $3, now() + interval '6 days', 'sendable', now(), $4, 'x', 'post', $5, $6, 'sent', now(), now(), $7, '{}',
			now(), now() + interval '2 minutes', now(), $8) RETURNING id`,
		owner, agentName, SentBody, pluginID, officer, sentItem, sum(SentBody), SentRef, agent).Scan(&sent); err != nil {
		return nil, fmt.Errorf("sent post: %w", err)
	}
	out["sent"], out["sent_item"] = sent, sentItem
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return out, nil
}

// sourceAsk writes sourceask's rows (run's comment) in one transaction.
func sourceAsk(ctx context.Context, conn *pgx.Conn, owner int64, officer string) (map[string]int64, error) {
	tx, err := conn.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	item := func(kind, subject, summary string) (int64, error) {
		var id int64
		err := tx.QueryRow(ctx, `INSERT INTO officer_items (owner_id, officer, kind, subject_key, status, summary)
			VALUES ($1, $2, $3, $4, 'waiting', $5) RETURNING id`, owner, officer, kind, subject, summary).Scan(&id)
		return id, err
	}
	ask := func(question string, own int64, kind string, refs ...int64) (int64, error) {
		ictx, _ := json.Marshal(map[string]any{"officer": officer, "item_id": own, "kind": kind, "subject": "e2e-source"})
		var rs []map[string]any
		for _, r := range refs {
			rs = append(rs, map[string]any{"kind": "item", "id": r})
		}
		raw, _ := json.Marshal(rs)
		var id int64
		err := tx.QueryRow(ctx, `INSERT INTO attention_asks (owner_id, asker_label, question, options, expires_at, system_asker, item_context, refs)
			VALUES ($1, 'officer ' || $2, $3, '["Post it", "Not yet"]'::jsonb, now() + interval '1 hour', true, $4, $5) RETURNING id`,
			owner, officer, question, ictx, raw).Scan(&id)
		return id, err
	}
	out := map[string]int64{}
	if out["plan"], err = item("plugin.plan", "e2e-source-plan", SourcePlanLine+"\nThe rest of the plan."); err != nil {
		return nil, err
	}
	if out["note"], err = item("plugin.note", "e2e-source-note", SourceNoteLine); err != nil {
		return nil, err
	}
	if out["earlier"], err = ask("Answer the question about exports?", out["note"], "plugin.note", out["note"]); err != nil {
		return nil, err
	}
	if out["ask"], err = ask(SourceQuestion, out["plan"], "plugin.plan", out["note"]); err != nil {
		return nil, err
	}
	return out, tx.Commit(ctx)
}
