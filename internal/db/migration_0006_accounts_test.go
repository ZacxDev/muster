package db_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ZacxDev/muster/internal/db"
)

// applyThroughFrom applies every on-disk migration NEWER than the database's
// recorded version and no newer than max, the way db.Migrate does (one
// transaction each, recorded). It lets a test stop a populated database at an
// exact version, which db.Migrate (always "latest") cannot.
func applyThroughFrom(ctx context.Context, t *testing.T, pool *pgxpool.Pool, max int) {
	t.Helper()
	var cur int
	if err := pool.QueryRow(ctx, `SELECT coalesce(max(version), 0) FROM schema_migrations`).Scan(&cur); err != nil {
		t.Fatal(err)
	}
	files, err := filepath.Glob(filepath.Join("migrations", "*.sql"))
	if err != nil || len(files) == 0 {
		t.Fatalf("list migrations: %v (%d files)", err, len(files))
	}
	slices.Sort(files)
	for _, f := range files {
		name := filepath.Base(f)
		var v int
		if _, err := fmt.Sscanf(name, "%04d_", &v); err != nil {
			t.Fatalf("migration %s: %v", name, err)
		}
		if v <= cur || v > max {
			continue
		}
		body, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		tx, err := pool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := tx.Exec(ctx, string(body)); err != nil {
			_ = tx.Rollback(ctx)
			t.Fatalf("apply %s: %v", name, err)
		}
		if _, err := tx.Exec(ctx, `INSERT INTO schema_migrations (version, name) VALUES ($1, $2)`, v, name); err != nil {
			_ = tx.Rollback(ctx)
			t.Fatal(err)
		}
		if err := tx.Commit(ctx); err != nil {
			t.Fatal(err)
		}
	}
}

// Migration 0006 — accounts, schema only. These tests run against real
// Postgres in SCRATCH databases: the package database is copied from an
// already-migrated template, so it can never show a database that holds rows
// when 0006 arrives, and the cross-owner cases need a second user that must not
// leak into other tests.

// ownedTables is every table 0006 gives an owner_id. A LEDGER: the test that
// reads it fails if a table gains or loses the column without this list
// changing.
// ownedAfter0006 are owned tables a LATER migration created, in 0006's shape
// and under 0007's row-level security. They are not in ownedTables because the
// backfill fixture builds a version-5 database, where they do not exist yet;
// the owner-column and RLS ledgers check both (rlsTables).
//
//   - mirror_tokens (0008, the mirrored-agents plugin's per-host tokens).
//   - user_credentials (0011, members' own Claude/OpenRouter credentials).
//   - cc_account_marks (0011: SHARED until then — the environment pool's marks
//     — and owned since, because an account is (owner, name) once members bring
//     their own).
//   - flow_jobs, flow_runner_tokens (0012, browser flows' queue and per-host
//     runner tokens).
//   - push_subscriptions, push_preferences (0013, muster-native Web Push).
//   - flow_requests (0014, an agent's per-run browser-flow request).
//   - plugins, plugin_messages (0015, the plugin interface's tokens and
//     inbound messages); plugin_reply_drafts (0016, its reply drafts).
//   - pins (0017, the Agents list's pinned entries).
//   - recents (0018, the Agents list's recently viewed entries).
//   - send_queue (0019, the server-side send queue).
//   - session_routes (0021, the chief's routed plugin messages).
//   - agent_focus_history (0022, every focus a session has had).
//   - attention_asks (0025, the attention queue's explicit asks).
//   - agent_focus (0020, each session's focus).
//   - uploads (0024, the composer's attached files).
//   - jobs (0037, the machine job API's jobs).
//   - devices, device_pairing_codes (0039, the Android app's paired phones).
//   - connector_standing_grants (0043, an owner's shared connector approvals).
//   - suggest_preferences (0048, suggested replies' per-user toggle).
//   - suggest_usage (0049, suggested replies' per-user counts).
//   - plugin_threads (0054, the threads a mirrored session started).
//   - session_prs (0055, the pull requests a mirrored session authored).
//   - mail_resumes (0056, the ended sessions mail resumed).
//   - device_challenges (0058, a paired phone's signed-action challenges).
//   - chief_preferences (0060, the chief's per-user on/off toggle).
//   - chief_nudges (0064, the chief's stall-nudge decisions).
//   - cc_account_failovers (0066, a claude-code agent's account rebinds).
//   - task_ref_writes (0072, the writes queued on a plugin task reference).
//   - session_episodes (0073, one row per stop of one of the owner's sessions).
//   - officer_llm_usage (0075, the officer LLM proxy's per-day usage).
//   - officer_judgement_sessions (0082, the judgement session cap's ledger).
//   - officer_pr_loops (0119, a draft officer's review-loop announcements).
//   - officer_public_branches (0138, a draft officer's public branches and their items).
//   - officer_connector_blocks (0148, an officer's items blocked on a pending connector grant).
//   - chief_session_llm_usage, chief_session_llm_reservations (0144, what the
//     chief's OpenRouter sessions spend, and hold in flight).
//   - fleet_owner_marks (0147, the fleet digest's marks).
//   - officer_seen (0156, when each person last looked at each officer's page).
//   - officer_cap_raises (0157, an owner's raise of an officer's daily budget for one UTC day).
//   - officer_chat_cards (0160, the confirm cards an officer asked for in a person's chat with it).
//   - morning_reports (0161, one morning report per user per day).
//   - page_assets, page_version_assets (0164, a page's author assets and the versions using them).
//   - host_jobs, host_job_runs (0166, scheduled host jobs and their runs).
//   - officer_pr_queue (0169, a draft officer's creates the open cap held back).
//   - officer_auto_restarts (0170, the wake loop's auto-restart record per officer, day and instance).
//   - plugin_server_users, plugin_server_tasks (0172, a server app's grants and the tasks it filed, per person).
//   - managed_sessions and managed_rounds (0272, the sessions an owner asked their chief to keep going).
//   - agent_wake_queue (0274, what waits for a sleeping agent to be up, or for a slot).
//   - session_wakes (0177, the lines owed to a mirrored session for its owner's decisions).
//   - officer_task_handoffs (0208, a builtin officer's tasks handed to its owner's chief).
//   - plugin_readbacks (0210, an officer's read-back requests to its bound plugin).
//   - session_shares (0211, a mirrored session's share links).
//   - asks_wait_done (0243, a waiting window's Done on the Asks page).
//   - plugin_content_policies (0246, an owner's auto-approval policies for content sets).
//   - plugin_post_metrics (0248, engagement snapshots of sent posts, read by their plugin).
//   - officer_kpi_baselines (0252, an officer's frozen KPI baselines).
//   - push_log (0255, one row per push sent to a person),
//   - codex_llm_requests (0269, what a container's Codex spends).
//   - lander_state, lander_batches, lander_changes, lander_records, lander_matches, lander_reviews, lander_events (0273, the Lander's merge queue).
//   - officer_host_spawns (0125, a host officer's spawned sessions).
//   - plugin_pair_requests (0122, a plugin's request for a token).
//   - agent_secrets (0128, an agent's credentials, apart from its row).
//   - session_tags (0086, the per-owner session tags).
//   - asks (0089, the ask log: every question an agent put to its owner).
//   - host_dispatches (0093, the chief's host spawns).
//   - notify_preferences (0094, the per-user notification preferences).
//   - chief_proposals (0100, a session continuing one the owner viewed).
//   - plugin_handoffs (0104, a viewer plugin's one-time hand-off codes).
//   - plugin_chief_instructions (0141, a plugin's one section for its owner's chief).
//   - routing_rules, chief_turn_usage, plugin_message_handling (0107, the
//     chief's routing rules and its token telemetry).
//   - cc_account_usage (0108, each pooled Claude account's latest utilization).
//   - ask_attempts (0113, the answer-attempt log: one row per Submit or Dismiss of a question card).
//   - pages, page_versions, page_links, page_responses (0116, shareable pages).
//   - officer_types, officer_defs, officer_items, officer_schedules (0118, the
//     built-in officer backend's store).
//   - officer_contacts, officer_contact_events (0132, a builtin officer's
//     people and their engagement).
//   - plugin_content_sets, plugin_content_entries (0199, an owner's approved
//     content sets and their scheduled posts).
//   - plugin_content_templates, plugin_content_template_uses (0214, a content
//     set's approved message templates and the drafts they approved).
var ownedAfter0006 = []string{"agent_focus", "asks", "ask_attempts", "host_dispatches", "agent_focus_history", "attention_asks", "cc_account_failovers", "cc_account_marks", "cc_account_usage", "chief_nudges", "chief_preferences", "connector_standing_grants", "device_challenges", "device_pairing_codes", "devices", "flow_jobs", "flow_requests", "flow_runner_tokens",
	"jobs", "mail_resumes", "mirror_tokens", "notify_preferences", "officer_judgement_sessions", "officer_llm_usage", "officer_pr_loops", "officer_public_branches", "officer_host_spawns", "plugin_pair_requests", "agent_secrets", "pins", "plugin_chief_instructions", "plugin_handoffs", "plugin_messages", "plugin_reply_drafts", "plugin_threads", "plugins", "push_preferences",
	"push_subscriptions", "recents", "send_queue", "session_episodes", "session_prs", "session_routes", "chief_proposals", "session_tags", "suggest_preferences", "suggest_usage", "task_ref_writes", "uploads", "user_credentials",
	"routing_rules", "chief_turn_usage", "plugin_message_handling",
	"pages", "page_versions", "page_links", "page_responses",
	"officer_types", "officer_defs", "officer_items", "officer_schedules",
	"officer_contacts", "officer_contact_events",
	"plugin_content_sets", "plugin_content_entries",
	"plugin_content_templates", "plugin_content_template_uses",
	"chief_session_llm_usage", "chief_session_llm_reservations",
	"fleet_owner_marks",
	"officer_connector_blocks",
	"officer_seen",
	"officer_cap_raises",
	"officer_chat_cards",
	"morning_reports",
	"page_assets", "page_version_assets",
	"host_jobs", "host_job_runs",
	"lander_batches", "lander_changes", "lander_events", "lander_reviews", "lander_records", "lander_matches", "lander_state",
	"officer_pr_queue",
	"officer_auto_restarts",
	"plugin_server_users", "plugin_server_tasks",
	"session_wakes",
	"managed_sessions", "managed_rounds",
	"agent_wake_queue",
	"officer_task_handoffs",
	"plugin_readbacks",
	"session_shares",
	"preview_chat_tokens", "preview_chat_closed", "preview_chats", "preview_chat_messages",
	"preview_chat_llm_usage",
	"asks_wait_done",
	"plugin_content_policies",
	"plugin_post_metrics",
	"officer_kpi_baselines",
	"push_log", "codex_llm_requests"}

// droppedAfter0006 are tables in ownedTables a LATER migration dropped. They
// stay in ownedTables because the backfill fixture stops at version 6, where
// they still exist; they are not owned tables today.
//
//   - github_connection (0059, the removed per-user GitHub OAuth connection).
var droppedAfter0006 = []string{"github_connection"}

// ownedTablesNow is ownedTables less droppedAfter0006: the tables 0006 made
// owned that still exist after every migration.
func ownedTablesNow() []string {
	return slices.DeleteFunc(slices.Clone(ownedTables), func(t string) bool { return slices.Contains(droppedAfter0006, t) })
}

// rlsTables is every owned table today: ownedTablesNow plus ownedAfter0006.
func rlsTables() []string { return append(ownedTablesNow(), ownedAfter0006...) }

var ownedTables = []string{
	"agents",
	"chat_messages",
	"chat_sessions",
	"connector_audit",
	"connector_grants",
	"connectors",
	"github_connection",
	"note_attachments",
	"note_comments",
	"notes",
	"task_sessions",
}

// sharedTables deliberately have NO owner: the global agent-name ledger and
// the migration ledger. (cc_account_marks was here until 0011 made it owned.)
var sharedTables = []string{"agent_retired_names", "schema_migrations"}

// wantForeignKeys is EVERY foreign key in the public schema after 0006, as
// `table|constraint|definition`. It pins the RELATIONSHIP — each owned
// parent->child link is composite over (parent_id, owner_id) — and fails when
// the set grows or shrinks, so a single-column FK surviving beside its
// composite replacement, a composite FK silently dropped, or a changed delete
// action all redden it by name.
var wantForeignKeys = []string{
	"agents|agents_note_owner_fkey|FOREIGN KEY (note_id, owner_id) REFERENCES notes(id, owner_id) ON DELETE SET NULL (note_id)",
	"agents|agents_owner_id_fkey|FOREIGN KEY (owner_id) REFERENCES users(id)",
	"cc_account_failovers|cc_account_failovers_agent_id_fkey|FOREIGN KEY (agent_id) REFERENCES agents(id) ON DELETE CASCADE",
	"cc_account_failovers|cc_account_failovers_owner_id_fkey|FOREIGN KEY (owner_id) REFERENCES users(id)",
	"cc_account_marks|cc_account_marks_owner_id_fkey|FOREIGN KEY (owner_id) REFERENCES users(id)",
	"api_tokens|api_tokens_user_id_fkey|FOREIGN KEY (user_id) REFERENCES users(id)",
	// 0219: the mirror token that requested a phone-approved key (revoking it
	// revokes the key; a deleted token leaves the key, already revoked, unlinked).
	"api_tokens|api_tokens_approved_mirror_token_id_fkey|FOREIGN KEY (approved_mirror_token_id) REFERENCES mirror_tokens(id) ON DELETE SET NULL",
	"audit_log|audit_log_user_id_fkey|FOREIGN KEY (user_id) REFERENCES users(id)",
	"chat_messages|chat_messages_agent_owner_fkey|FOREIGN KEY (agent_id, owner_id) REFERENCES agents(id, owner_id) ON DELETE CASCADE",
	"chat_messages|chat_messages_owner_id_fkey|FOREIGN KEY (owner_id) REFERENCES users(id)",
	"chat_messages|chat_messages_session_owner_fkey|FOREIGN KEY (session_id, owner_id) REFERENCES chat_sessions(id, owner_id) ON DELETE CASCADE",
	"chat_sessions|chat_sessions_agent_owner_fkey|FOREIGN KEY (agent_id, owner_id) REFERENCES agents(id, owner_id) ON DELETE CASCADE",
	"chat_sessions|chat_sessions_owner_id_fkey|FOREIGN KEY (owner_id) REFERENCES users(id)",
	"connector_audit|connector_audit_owner_id_fkey|FOREIGN KEY (owner_id) REFERENCES users(id)",
	"connector_grants|connector_grants_agent_owner_fkey|FOREIGN KEY (agent_id, owner_id) REFERENCES agents(id, owner_id) ON DELETE CASCADE",
	"connector_grants|connector_grants_owner_id_fkey|FOREIGN KEY (owner_id) REFERENCES users(id)",
	// 0043: an automatic approval names its standing grant, of the SAME owner.
	"connector_grants|connector_grants_standing_grant_owner_fkey|FOREIGN KEY (standing_grant_id, owner_id) REFERENCES connector_standing_grants(id, owner_id)",
	"connector_standing_grants|connector_standing_grants_owner_id_fkey|FOREIGN KEY (owner_id) REFERENCES users(id)",
	"connectors|connectors_owner_id_fkey|FOREIGN KEY (owner_id) REFERENCES users(id)",
	"suggest_preferences|suggest_preferences_owner_id_fkey|FOREIGN KEY (owner_id) REFERENCES users(id)",
	"chief_preferences|chief_preferences_owner_id_fkey|FOREIGN KEY (owner_id) REFERENCES users(id)",
	"chief_nudges|chief_nudges_owner_id_fkey|FOREIGN KEY (owner_id) REFERENCES users(id)",
	"suggest_usage|suggest_usage_owner_id_fkey|FOREIGN KEY (owner_id) REFERENCES users(id)",
	"officer_llm_usage|officer_llm_usage_owner_id_fkey|FOREIGN KEY (owner_id) REFERENCES users(id)",
	"officer_pr_loops|officer_pr_loops_owner_id_fkey|FOREIGN KEY (owner_id) REFERENCES users(id)",
	"officer_public_branches|officer_public_branches_owner_id_fkey|FOREIGN KEY (owner_id) REFERENCES users(id)",
	"officer_connector_blocks|officer_connector_blocks_owner_id_fkey|FOREIGN KEY (owner_id) REFERENCES users(id)",
	"officer_pr_queue|officer_pr_queue_owner_id_fkey|FOREIGN KEY (owner_id) REFERENCES users(id)",
	// 0156: a person's looks at officers go with them.
	"officer_seen|officer_seen_owner_id_fkey|FOREIGN KEY (owner_id) REFERENCES users(id) ON DELETE CASCADE",
	// 0157: an owner's cap raises go with them.
	"officer_cap_raises|officer_cap_raises_owner_id_fkey|FOREIGN KEY (owner_id) REFERENCES users(id) ON DELETE CASCADE",
	// 0160: a person's confirm cards go with them.
	"officer_chat_cards|officer_chat_cards_owner_id_fkey|FOREIGN KEY (owner_id) REFERENCES users(id) ON DELETE CASCADE",
	// 0166: a person's host jobs and their runs go with them; a run goes with
	// its job.
	"host_jobs|host_jobs_owner_id_fkey|FOREIGN KEY (owner_id) REFERENCES users(id) ON DELETE CASCADE",
	"host_job_runs|host_job_runs_owner_id_fkey|FOREIGN KEY (owner_id) REFERENCES users(id) ON DELETE CASCADE",
	"host_job_runs|host_job_runs_job_fkey|FOREIGN KEY (owner_id, job_id) REFERENCES host_jobs(owner_id, id) ON DELETE CASCADE",
	// 0273: an owner's Lander goes with them.
	"lander_state|lander_state_owner_id_fkey|FOREIGN KEY (owner_id) REFERENCES users(id) ON DELETE CASCADE",
	"lander_batches|lander_batches_owner_id_fkey|FOREIGN KEY (owner_id) REFERENCES users(id) ON DELETE CASCADE",
	"lander_changes|lander_changes_owner_id_fkey|FOREIGN KEY (owner_id) REFERENCES users(id) ON DELETE CASCADE",
	"lander_changes|lander_changes_batch_fkey|FOREIGN KEY (owner_id, batch_id) REFERENCES lander_batches(owner_id, id)",
	"lander_records|lander_records_owner_id_fkey|FOREIGN KEY (owner_id) REFERENCES users(id) ON DELETE CASCADE",
	"lander_matches|lander_matches_owner_id_fkey|FOREIGN KEY (owner_id) REFERENCES users(id) ON DELETE CASCADE",
	"lander_matches|lander_matches_record_fkey|FOREIGN KEY (owner_id, record_id) REFERENCES lander_records(owner_id, id) ON DELETE CASCADE",
	"lander_reviews|lander_reviews_owner_id_fkey|FOREIGN KEY (owner_id) REFERENCES users(id) ON DELETE CASCADE",
	"lander_reviews|lander_reviews_change_fkey|FOREIGN KEY (owner_id, change_id) REFERENCES lander_changes(owner_id, id) ON DELETE CASCADE",
	"lander_events|lander_events_owner_id_fkey|FOREIGN KEY (owner_id) REFERENCES users(id) ON DELETE CASCADE",
	// 0170: an owner's auto-restart record goes with them.
	"officer_auto_restarts|officer_auto_restarts_owner_id_fkey|FOREIGN KEY (owner_id) REFERENCES users(id) ON DELETE CASCADE",
	"chief_session_llm_usage|chief_session_llm_usage_owner_id_fkey|FOREIGN KEY (owner_id) REFERENCES users(id)",
	"chief_session_llm_reservations|chief_session_llm_reservations_owner_id_fkey|FOREIGN KEY (owner_id) REFERENCES users(id)",
	"agent_wake_queue|agent_wake_queue_owner_id_fkey|FOREIGN KEY (owner_id) REFERENCES users(id)",
	"agent_wake_queue|agent_wake_queue_agent_id_fkey|FOREIGN KEY (agent_id) REFERENCES agents(id) ON DELETE CASCADE",
	"agent_wake_queue|agent_wake_queue_message_id_fkey|FOREIGN KEY (message_id) REFERENCES chat_messages(id) ON DELETE CASCADE",
	"managed_sessions|managed_sessions_owner_id_fkey|FOREIGN KEY (owner_id) REFERENCES users(id)",
	"managed_rounds|managed_rounds_managed_fkey|FOREIGN KEY (owner_id, managed_id) REFERENCES managed_sessions(owner_id, id) ON DELETE CASCADE",
	"managed_rounds|managed_rounds_owner_id_fkey|FOREIGN KEY (owner_id) REFERENCES users(id)",
	"session_wakes|session_wakes_owner_id_fkey|FOREIGN KEY (owner_id) REFERENCES users(id)",
	"officer_task_handoffs|officer_task_handoffs_owner_id_fkey|FOREIGN KEY (owner_id) REFERENCES users(id) ON DELETE CASCADE",
	// 0208: a hand-off goes with its task (plugin_server_tasks' shape; the
	// store checks the task is the owner's, filed by the officer).
	"officer_task_handoffs|officer_task_handoffs_task_id_fkey|FOREIGN KEY (task_id) REFERENCES notes(id) ON DELETE CASCADE",
	// 0210: a read-back goes with its owner and with its plugin.
	"plugin_readbacks|plugin_readbacks_owner_id_fkey|FOREIGN KEY (owner_id) REFERENCES users(id) ON DELETE CASCADE",
	"plugin_readbacks|plugin_readbacks_plugin_id_fkey|FOREIGN KEY (plugin_id) REFERENCES plugins(id) ON DELETE CASCADE",
	// 0246: an auto-approval policy goes with its owner and with its plugin.
	"plugin_content_policies|plugin_content_policies_owner_id_fkey|FOREIGN KEY (owner_id) REFERENCES users(id) ON DELETE CASCADE",
	"plugin_content_policies|plugin_content_policies_plugin_id_fkey|FOREIGN KEY (plugin_id) REFERENCES plugins(id) ON DELETE CASCADE",
	// 0248: a post-metric read goes with its owner, its plugin and its draft.
	"plugin_post_metrics|plugin_post_metrics_draft_id_fkey|FOREIGN KEY (draft_id) REFERENCES plugin_reply_drafts(id) ON DELETE CASCADE",
	"plugin_post_metrics|plugin_post_metrics_owner_id_fkey|FOREIGN KEY (owner_id) REFERENCES users(id) ON DELETE CASCADE",
	"plugin_post_metrics|plugin_post_metrics_plugin_id_fkey|FOREIGN KEY (plugin_id) REFERENCES plugins(id) ON DELETE CASCADE",
	// 0252: a frozen KPI baseline goes with its owner.
	"officer_kpi_baselines|officer_kpi_baselines_owner_id_fkey|FOREIGN KEY (owner_id) REFERENCES users(id) ON DELETE CASCADE",
	// 0255: a push's record goes with the person it was sent to.
	"codex_llm_requests|codex_llm_requests_owner_id_fkey|FOREIGN KEY (owner_id) REFERENCES users(id)",
	"push_log|push_log_owner_id_fkey|FOREIGN KEY (owner_id) REFERENCES users(id) ON DELETE CASCADE",
	// 0211: a share link goes with its owner and its maker; the account a
	// full link bound to may go without it.
	"session_shares|session_shares_owner_id_fkey|FOREIGN KEY (owner_id) REFERENCES users(id) ON DELETE CASCADE",
	"session_shares|session_shares_created_by_fkey|FOREIGN KEY (created_by) REFERENCES users(id) ON DELETE CASCADE",
	"session_shares|session_shares_redeemed_by_fkey|FOREIGN KEY (redeemed_by) REFERENCES users(id) ON DELETE SET NULL",
	// 0228: chat inside a preview. A token names its owner's plugin (and goes
	// with it); a message is its chat's (and goes with it).
	"preview_chat_tokens|preview_chat_tokens_owner_id_fkey|FOREIGN KEY (owner_id) REFERENCES users(id)",
	"preview_chat_tokens|preview_chat_tokens_plugin_owner_fkey|FOREIGN KEY (plugin_id, owner_id) REFERENCES plugins(id, owner_id) ON DELETE CASCADE",
	"preview_chat_closed|preview_chat_closed_owner_id_fkey|FOREIGN KEY (owner_id) REFERENCES users(id)",
	"preview_chats|preview_chats_owner_id_fkey|FOREIGN KEY (owner_id) REFERENCES users(id)",
	"preview_chat_messages|preview_chat_messages_owner_id_fkey|FOREIGN KEY (owner_id) REFERENCES users(id)",
	"preview_chat_messages|preview_chat_messages_chat_owner_fkey|FOREIGN KEY (chat_id, owner_id) REFERENCES preview_chats(id, owner_id) ON DELETE CASCADE",
	"preview_chat_llm_usage|preview_chat_llm_usage_owner_id_fkey|FOREIGN KEY (owner_id) REFERENCES users(id)",
	// 0243: a waiting window's Done goes with its owner.
	"asks_wait_done|asks_wait_done_owner_id_fkey|FOREIGN KEY (owner_id) REFERENCES users(id) ON DELETE CASCADE",
	// 0213: a share's preview hand-off goes with its share.
	"plugin_handoffs|plugin_handoffs_share_id_fkey|FOREIGN KEY (share_id) REFERENCES session_shares(id) ON DELETE CASCADE",
	"fleet_owner_marks|fleet_owner_marks_owner_id_fkey|FOREIGN KEY (owner_id) REFERENCES users(id)",
	"fleet_owner_marks|fleet_owner_marks_fleet_chat_id_fkey|FOREIGN KEY (fleet_chat_id) REFERENCES chat_sessions(id) ON DELETE SET NULL",
	"morning_reports|morning_reports_owner_id_fkey|FOREIGN KEY (owner_id) REFERENCES users(id)",
	"officer_host_spawns|officer_host_spawns_owner_id_fkey|FOREIGN KEY (owner_id) REFERENCES users(id)",
	"plugin_pair_requests|plugin_pair_requests_owner_id_fkey|FOREIGN KEY (owner_id) REFERENCES users(id)",
	// 0128: an agent's credentials are its own and its owner's, and go with it.
	"agent_secrets|agent_secrets_agent_owner_fkey|FOREIGN KEY (agent_id, owner_id) REFERENCES agents(id, owner_id) ON DELETE CASCADE",
	"agent_secrets|agent_secrets_owner_id_fkey|FOREIGN KEY (owner_id) REFERENCES users(id)",
	"officer_judgement_sessions|officer_judgement_sessions_owner_id_fkey|FOREIGN KEY (owner_id) REFERENCES users(id)",
	"plugin_threads|plugin_threads_owner_id_fkey|FOREIGN KEY (owner_id) REFERENCES users(id)",
	"session_prs|session_prs_owner_id_fkey|FOREIGN KEY (owner_id) REFERENCES users(id)",
	"session_episodes|session_episodes_owner_id_fkey|FOREIGN KEY (owner_id) REFERENCES users(id)",
	// 0089: the ask log; an ask's episode is the SAME owner's.
	"asks|asks_owner_id_fkey|FOREIGN KEY (owner_id) REFERENCES users(id)",
	// 0093: a host dispatch is its owner's; its task is unlinked when deleted.
	"host_dispatches|host_dispatches_owner_id_fkey|FOREIGN KEY (owner_id) REFERENCES users(id)",
	"host_dispatches|host_dispatches_task_id_fkey|FOREIGN KEY (task_id) REFERENCES notes(id) ON DELETE SET NULL",
	// 0113: an answer attempt is its owner's.
	"ask_attempts|ask_attempts_owner_id_fkey|FOREIGN KEY (owner_id) REFERENCES users(id)",
	// 0108: an account's usage reading is its owner's.
	"cc_account_usage|cc_account_usage_owner_id_fkey|FOREIGN KEY (owner_id) REFERENCES users(id)",
	// 0116: a page, and every version, link and response of it, is its
	// owner's; each child names its page (and a response its link) by the
	// composite key, so it cannot name another owner's.
	"pages|pages_owner_id_fkey|FOREIGN KEY (owner_id) REFERENCES users(id)",
	// 0226: the owner-asks key that made the page (same rule).
	"pages|pages_api_token_id_fkey|FOREIGN KEY (api_token_id) REFERENCES api_tokens(id) ON DELETE CASCADE",
	"page_versions|page_versions_owner_id_fkey|FOREIGN KEY (owner_id) REFERENCES users(id)",
	"page_versions|page_versions_page_fkey|FOREIGN KEY (page_id, owner_id) REFERENCES pages(id, owner_id) ON DELETE CASCADE",
	"page_links|page_links_owner_id_fkey|FOREIGN KEY (owner_id) REFERENCES users(id)",
	"page_links|page_links_page_fkey|FOREIGN KEY (page_id, owner_id) REFERENCES pages(id, owner_id) ON DELETE CASCADE",
	"page_responses|page_responses_owner_id_fkey|FOREIGN KEY (owner_id) REFERENCES users(id)",
	"page_responses|page_responses_page_fkey|FOREIGN KEY (page_id, owner_id) REFERENCES pages(id, owner_id) ON DELETE CASCADE",
	"page_responses|page_responses_link_fkey|FOREIGN KEY (link_id, owner_id) REFERENCES page_links(id, owner_id) ON DELETE CASCADE",
	// 0164: an asset names its page, and a version's reference its version
	// and its asset, by the composite key — so none names another owner's,
	// and a reference names only its OWN page's asset (NO ACTION: a version
	// keeps its asset).
	"page_assets|page_assets_owner_id_fkey|FOREIGN KEY (owner_id) REFERENCES users(id)",
	"page_assets|page_assets_page_fkey|FOREIGN KEY (page_id, owner_id) REFERENCES pages(id, owner_id) ON DELETE CASCADE",
	"page_version_assets|page_version_assets_owner_id_fkey|FOREIGN KEY (owner_id) REFERENCES users(id)",
	"page_version_assets|page_version_assets_version_fkey|FOREIGN KEY (page_id, version, owner_id) REFERENCES page_versions(page_id, version, owner_id) ON DELETE CASCADE",
	"page_version_assets|page_version_assets_asset_fkey|FOREIGN KEY (page_id, asset_id, owner_id) REFERENCES page_assets(page_id, public_id, owner_id)",
	// 0118: the built-in officer backend's rows are their owner's; an officer
	// names its type, and an item or a schedule its officer, by the composite
	// key, so none can name another owner's.
	"officer_types|officer_types_owner_id_fkey|FOREIGN KEY (owner_id) REFERENCES users(id)",
	"officer_defs|officer_defs_owner_id_fkey|FOREIGN KEY (owner_id) REFERENCES users(id)",
	"officer_defs|officer_defs_type_fkey|FOREIGN KEY (owner_id, type_key) REFERENCES officer_types(owner_id, key)",
	"officer_items|officer_items_owner_id_fkey|FOREIGN KEY (owner_id) REFERENCES users(id)",
	"officer_items|officer_items_def_fkey|FOREIGN KEY (owner_id, officer) REFERENCES officer_defs(owner_id, officer)",
	// 0232: the officer-relay key that queued the item (set only from the
	// authenticated key, so always the item owner's own key).
	"officer_items|officer_items_api_token_id_fkey|FOREIGN KEY (api_token_id) REFERENCES api_tokens(id) ON DELETE SET NULL",
	"officer_schedules|officer_schedules_owner_id_fkey|FOREIGN KEY (owner_id) REFERENCES users(id)",
	"officer_schedules|officer_schedules_def_fkey|FOREIGN KEY (owner_id, officer) REFERENCES officer_defs(owner_id, officer)",
	// 0132: a contact names its officer, and an event its contact, by the
	// composite key, so neither can name another owner's.
	"officer_contacts|officer_contacts_owner_id_fkey|FOREIGN KEY (owner_id) REFERENCES users(id)",
	"officer_contacts|officer_contacts_def_fkey|FOREIGN KEY (owner_id, officer) REFERENCES officer_defs(owner_id, officer)",
	"officer_contact_events|officer_contact_events_owner_id_fkey|FOREIGN KEY (owner_id) REFERENCES users(id)",
	"officer_contact_events|officer_contact_events_contact_fkey|FOREIGN KEY (contact_id, owner_id) REFERENCES officer_contacts(id, owner_id) ON DELETE CASCADE",
	// 0199: a content set names its plugin, an entry its set, and a draft
	// its entry, by the composite key, so none can name another owner's.
	"plugin_content_sets|plugin_content_sets_owner_id_fkey|FOREIGN KEY (owner_id) REFERENCES users(id)",
	"plugin_content_sets|plugin_content_sets_plugin_fkey|FOREIGN KEY (plugin_id, owner_id) REFERENCES plugins(id, owner_id) ON DELETE CASCADE",
	"plugin_content_entries|plugin_content_entries_owner_id_fkey|FOREIGN KEY (owner_id) REFERENCES users(id)",
	"plugin_content_entries|plugin_content_entries_set_fkey|FOREIGN KEY (set_id, owner_id) REFERENCES plugin_content_sets(id, owner_id) ON DELETE CASCADE",
	"plugin_reply_drafts|plugin_reply_drafts_content_entry_fkey|FOREIGN KEY (content_entry_id, owner_id) REFERENCES plugin_content_entries(id, owner_id) ON DELETE CASCADE",
	// 0214: a template names its set, a use its template, and a draft its
	// template, by the composite key.
	"plugin_content_templates|plugin_content_templates_owner_id_fkey|FOREIGN KEY (owner_id) REFERENCES users(id)",
	"plugin_content_templates|plugin_content_templates_set_fkey|FOREIGN KEY (set_id, owner_id) REFERENCES plugin_content_sets(id, owner_id) ON DELETE CASCADE",
	"plugin_content_template_uses|plugin_content_template_uses_owner_id_fkey|FOREIGN KEY (owner_id) REFERENCES users(id)",
	"plugin_content_template_uses|plugin_content_template_uses_template_fkey|FOREIGN KEY (template_id, owner_id) REFERENCES plugin_content_templates(id, owner_id) ON DELETE CASCADE",
	"plugin_reply_drafts|plugin_reply_drafts_content_template_fkey|FOREIGN KEY (content_template_id, owner_id) REFERENCES plugin_content_templates(id, owner_id) ON DELETE CASCADE",
	// 0094: one notification-preferences row per user.
	"notify_preferences|notify_preferences_owner_id_fkey|FOREIGN KEY (owner_id) REFERENCES users(id)",
	// 0100: a proposal is its owner's; its successor is a host dispatch.
	"chief_proposals|chief_proposals_owner_id_fkey|FOREIGN KEY (owner_id) REFERENCES users(id)",
	"chief_proposals|chief_proposals_host_dispatch_id_fkey|FOREIGN KEY (host_dispatch_id) REFERENCES host_dispatches(id)",
	"asks|asks_episode_owner_fkey|FOREIGN KEY (episode_id, owner_id) REFERENCES session_episodes(id, owner_id) ON DELETE SET NULL (episode_id)",
	"mail_resumes|mail_resumes_owner_id_fkey|FOREIGN KEY (owner_id) REFERENCES users(id)",
	// 0105: the instance's branding names the admin who changed it last.
	"instance_branding|instance_branding_updated_by_fkey|FOREIGN KEY (updated_by) REFERENCES users(id)",
	// 0174: an approved app sign-in names its approver.
	"signin_requests|signin_requests_approved_by_fkey|FOREIGN KEY (approved_by) REFERENCES users(id)",
	// 0201: a single sign-on link names its muster user, and goes with it.
	"user_identities|user_identities_user_id_fkey|FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE",
	// 0126: a membership names its team, its person and who added it — all
	// users rows (a team is one); the KIND each must be is a trigger's job.
	// 0127: an audit row names the team it acted on.
	"audit_log|audit_log_team_id_fkey|FOREIGN KEY (team_id) REFERENCES users(id)",
	// 0130: a host spawn names the team its owner lent it to (the KIND is
	// lend_target's job: it admits only a team the owner operates).
	"officer_host_spawns|officer_host_spawns_shared_team_id_fkey|FOREIGN KEY (shared_team_id) REFERENCES users(id)",
	"team_members|team_members_added_by_fkey|FOREIGN KEY (added_by) REFERENCES users(id)",
	"team_members|team_members_team_id_fkey|FOREIGN KEY (team_id) REFERENCES users(id)",
	"team_members|team_members_user_id_fkey|FOREIGN KEY (user_id) REFERENCES users(id)",
	// (github_connection|github_connection_owner_id_fkey went with its table in 0059.)
	"invites|invites_claim_user_id_fkey|FOREIGN KEY (claim_user_id) REFERENCES users(id)",
	"invites|invites_created_by_fkey|FOREIGN KEY (created_by) REFERENCES users(id)",
	"invites|invites_redeemed_by_fkey|FOREIGN KEY (redeemed_by) REFERENCES users(id)",
	"flow_jobs|flow_jobs_owner_id_fkey|FOREIGN KEY (owner_id) REFERENCES users(id)",
	"flow_requests|flow_requests_agent_id_fkey|FOREIGN KEY (agent_id) REFERENCES agents(id) ON DELETE SET NULL",
	"flow_requests|flow_requests_owner_id_fkey|FOREIGN KEY (owner_id) REFERENCES users(id)",
	"flow_runner_tokens|flow_runner_tokens_owner_id_fkey|FOREIGN KEY (owner_id) REFERENCES users(id)",
	"jobs|jobs_agent_id_fkey|FOREIGN KEY (agent_id) REFERENCES agents(id) ON DELETE SET NULL",
	"jobs|jobs_owner_id_fkey|FOREIGN KEY (owner_id) REFERENCES users(id)",
	"mirror_tokens|mirror_tokens_owner_id_fkey|FOREIGN KEY (owner_id) REFERENCES users(id)",
	"note_attachments|note_attachments_note_owner_fkey|FOREIGN KEY (note_id, owner_id) REFERENCES notes(id, owner_id) ON DELETE CASCADE",
	"note_attachments|note_attachments_owner_id_fkey|FOREIGN KEY (owner_id) REFERENCES users(id)",
	"note_comments|note_comments_note_owner_fkey|FOREIGN KEY (note_id, owner_id) REFERENCES notes(id, owner_id) ON DELETE CASCADE",
	"note_comments|note_comments_owner_id_fkey|FOREIGN KEY (owner_id) REFERENCES users(id)",
	"notes|notes_owner_id_fkey|FOREIGN KEY (owner_id) REFERENCES users(id)",
	// (0072's notes.ext_plugin_id has NO foreign key, deliberately — see the
	// migration: notes_ext_plugin_is_owners checks it instead.)
	// 0072: a write queued on a reference. Its plugin is a composite key (the
	// plugin is the write owner's); its task is plain, owner-checked by
	// task_ref_writes_task_is_owners (0027's reason).
	"task_ref_writes|task_ref_writes_note_id_fkey|FOREIGN KEY (note_id) REFERENCES notes(id) ON DELETE CASCADE",
	"task_ref_writes|task_ref_writes_owner_id_fkey|FOREIGN KEY (owner_id) REFERENCES users(id)",
	"task_ref_writes|task_ref_writes_plugin_owner_fkey|FOREIGN KEY (plugin_id, owner_id) REFERENCES plugins(id, owner_id) ON DELETE CASCADE",
	"agent_focus|agent_focus_agent_id_fkey|FOREIGN KEY (agent_id) REFERENCES agents(id) ON DELETE CASCADE",
	"agent_focus|agent_focus_owner_id_fkey|FOREIGN KEY (owner_id) REFERENCES users(id)",
	"agent_focus_history|agent_focus_history_agent_id_fkey|FOREIGN KEY (agent_id) REFERENCES agents(id) ON DELETE CASCADE",
	"agent_focus_history|agent_focus_history_owner_id_fkey|FOREIGN KEY (owner_id) REFERENCES users(id)",
	"attention_asks|attention_asks_agent_id_fkey|FOREIGN KEY (agent_id) REFERENCES agents(id) ON DELETE CASCADE",
	// 0185: where an officer's ask was made from (its owner checked by the
	// officer_origin_is_owners trigger).
	"attention_asks|attention_asks_origin_agent_id_fkey|FOREIGN KEY (origin_agent_id) REFERENCES agents(id) ON DELETE SET NULL",
	"attention_asks|attention_asks_origin_session_id_fkey|FOREIGN KEY (origin_session_id) REFERENCES chat_sessions(id) ON DELETE SET NULL",
	"attention_asks|attention_asks_owner_id_fkey|FOREIGN KEY (owner_id) REFERENCES users(id)",
	// 0226: the owner-asks key that raised the ask (set only from the
	// authenticated key, so always the ask owner's own key).
	"attention_asks|attention_asks_api_token_id_fkey|FOREIGN KEY (api_token_id) REFERENCES api_tokens(id) ON DELETE CASCADE",
	// 0244: the owner's typed message a chief's question was filed under
	// (internal/api chief_say_so.go): written by muster's own check, and the
	// message re-read as the chief's own, in the asking chat, when it is used.
	"attention_asks|attention_asks_say_so_message_id_fkey|FOREIGN KEY (say_so_message_id) REFERENCES chat_messages(id) ON DELETE SET NULL",
	"pins|pins_agent_id_fkey|FOREIGN KEY (agent_id) REFERENCES agents(id) ON DELETE CASCADE",
	"pins|pins_owner_id_fkey|FOREIGN KEY (owner_id) REFERENCES users(id)",
	"uploads|uploads_owner_id_fkey|FOREIGN KEY (owner_id) REFERENCES users(id)",
	"recents|recents_agent_id_fkey|FOREIGN KEY (agent_id) REFERENCES agents(id) ON DELETE CASCADE",
	"recents|recents_owner_id_fkey|FOREIGN KEY (owner_id) REFERENCES users(id)",
	"plugin_messages|plugin_messages_agent_id_fkey|FOREIGN KEY (agent_id) REFERENCES agents(id) ON DELETE SET NULL",
	"plugin_messages|plugin_messages_owner_id_fkey|FOREIGN KEY (owner_id) REFERENCES users(id)",
	"plugin_messages|plugin_messages_plugin_owner_fkey|FOREIGN KEY (plugin_id, owner_id) REFERENCES plugins(id, owner_id) ON DELETE CASCADE",
	"plugin_handoffs|plugin_handoffs_owner_id_fkey|FOREIGN KEY (owner_id) REFERENCES users(id)",
	"plugin_handoffs|plugin_handoffs_plugin_owner_fkey|FOREIGN KEY (plugin_id, owner_id) REFERENCES plugins(id, owner_id) ON DELETE CASCADE",
	// 0141: a plugin's chief section is its owner's, for one of their plugins,
	// and goes with the plugin row.
	"plugin_chief_instructions|plugin_chief_instructions_owner_id_fkey|FOREIGN KEY (owner_id) REFERENCES users(id)",
	// 0172: a server app's code names it (plugin_id is then NULL, so the
	// composite FK above skips it); its installer is bookkeeping only; its
	// grants and task ledger go with the person, the app and the task.
	"plugin_handoffs|plugin_handoffs_server_plugin_id_fkey|FOREIGN KEY (server_plugin_id) REFERENCES plugins(id) ON DELETE CASCADE",
	"plugins|plugins_installed_by_fkey|FOREIGN KEY (installed_by) REFERENCES users(id)",
	"plugin_server_users|plugin_server_users_owner_id_fkey|FOREIGN KEY (owner_id) REFERENCES users(id) ON DELETE CASCADE",
	"plugin_server_users|plugin_server_users_plugin_id_fkey|FOREIGN KEY (plugin_id) REFERENCES plugins(id) ON DELETE CASCADE",
	"plugin_server_tasks|plugin_server_tasks_owner_id_fkey|FOREIGN KEY (owner_id) REFERENCES users(id) ON DELETE CASCADE",
	"plugin_server_tasks|plugin_server_tasks_plugin_id_fkey|FOREIGN KEY (plugin_id) REFERENCES plugins(id) ON DELETE CASCADE",
	"plugin_server_tasks|plugin_server_tasks_task_id_fkey|FOREIGN KEY (task_id) REFERENCES notes(id) ON DELETE CASCADE",
	// 0179: a linked pair of server apps, one row per app (no owner): each
	// app, its partner, and the row's mirror.
	"plugin_server_pairs|plugin_server_pairs_mutual|FOREIGN KEY (partner_id, plugin_id) REFERENCES plugin_server_pairs(plugin_id, partner_id) ON DELETE CASCADE",
	"plugin_server_pairs|plugin_server_pairs_partner_id_fkey|FOREIGN KEY (partner_id) REFERENCES plugins(id) ON DELETE CASCADE",
	"plugin_server_pairs|plugin_server_pairs_plugin_id_fkey|FOREIGN KEY (plugin_id) REFERENCES plugins(id) ON DELETE CASCADE",
	"plugin_chief_instructions|plugin_chief_instructions_plugin_owner_fkey|FOREIGN KEY (plugin_id, owner_id) REFERENCES plugins(id, owner_id) ON DELETE CASCADE",
	// 0107: a rule is its owner's, for one of their plugins; the telemetry
	// rows name nothing but their owner (a row outlives what it counted).
	"routing_rules|routing_rules_owner_id_fkey|FOREIGN KEY (owner_id) REFERENCES users(id)",
	"routing_rules|routing_rules_plugin_owner_fkey|FOREIGN KEY (plugin_id, owner_id) REFERENCES plugins(id, owner_id) ON DELETE CASCADE",
	"chief_turn_usage|chief_turn_usage_owner_id_fkey|FOREIGN KEY (owner_id) REFERENCES users(id)",
	"plugin_message_handling|plugin_message_handling_owner_id_fkey|FOREIGN KEY (owner_id) REFERENCES users(id)",
	// 0027: a PLAIN key, its owner checked by plugin_messages_task_is_owners (a
	// composite onto notes would block 0006's re-run; see the migration).
	"plugin_messages|plugin_messages_task_id_fkey|FOREIGN KEY (task_id) REFERENCES notes(id) ON DELETE CASCADE",
	// 0032: the same shape, its owner checked by attention_asks_task_is_owners.
	"attention_asks|attention_asks_task_id_fkey|FOREIGN KEY (task_id) REFERENCES notes(id) ON DELETE SET NULL",
	// 0051: a PLAIN key with no owner check — its one writer, the unrouted-message
	// sweep, raises the ask as the message's own owner (see the migration).
	"attention_asks|attention_asks_plugin_message_id_fkey|FOREIGN KEY (plugin_message_id) REFERENCES plugin_messages(id) ON DELETE SET NULL",
	"plugin_reply_drafts|plugin_reply_drafts_agent_id_fkey|FOREIGN KEY (agent_id) REFERENCES agents(id) ON DELETE SET NULL",
	// 0185: where an officer's draft was filed from.
	"plugin_reply_drafts|plugin_reply_drafts_origin_agent_id_fkey|FOREIGN KEY (origin_agent_id) REFERENCES agents(id) ON DELETE SET NULL",
	"plugin_reply_drafts|plugin_reply_drafts_origin_session_id_fkey|FOREIGN KEY (origin_session_id) REFERENCES chat_sessions(id) ON DELETE SET NULL",
	"plugin_reply_drafts|plugin_reply_drafts_message_owner_fkey|FOREIGN KEY (message_id, owner_id) REFERENCES plugin_messages(id, owner_id) ON DELETE CASCADE",
	"plugin_reply_drafts|plugin_reply_drafts_owner_id_fkey|FOREIGN KEY (owner_id) REFERENCES users(id)",
	// 0121: an outbound draft names its plugin directly, under the same owner.
	"plugin_reply_drafts|plugin_reply_drafts_plugin_owner_fkey|FOREIGN KEY (plugin_id, owner_id) REFERENCES plugins(id, owner_id) ON DELETE CASCADE",
	// 0175: a retry's chain root, a draft of the same table. Simple on
	// purpose: 0175's trigger checks the root is the same owner's, so a
	// composite (retry_of, owner_id) would add nothing.
	"plugin_reply_drafts|plugin_reply_drafts_retry_of_fkey|FOREIGN KEY (retry_of) REFERENCES plugin_reply_drafts(id) ON DELETE CASCADE",
	"plugins|plugins_owner_id_fkey|FOREIGN KEY (owner_id) REFERENCES users(id)",
	"push_preferences|push_preferences_owner_id_fkey|FOREIGN KEY (owner_id) REFERENCES users(id)",
	"push_subscriptions|push_subscriptions_owner_id_fkey|FOREIGN KEY (owner_id) REFERENCES users(id)",
	// 0039: a native subscription names its device, and the composite key keeps
	// it to a device of the SAME owner.
	"push_subscriptions|push_subscriptions_device_owner_fkey|FOREIGN KEY (device_id, owner_id) REFERENCES devices(id, owner_id) ON DELETE CASCADE",
	"devices|devices_owner_id_fkey|FOREIGN KEY (owner_id) REFERENCES users(id)",
	"device_pairing_codes|device_pairing_codes_owner_id_fkey|FOREIGN KEY (owner_id) REFERENCES users(id)",
	// 0058: a challenge names its device, the composite key keeping it to a
	// device of the SAME owner.
	"device_challenges|device_challenges_device_owner_fkey|FOREIGN KEY (device_id, owner_id) REFERENCES devices(id, owner_id) ON DELETE CASCADE",
	"device_challenges|device_challenges_owner_id_fkey|FOREIGN KEY (owner_id) REFERENCES users(id)",
	"session_routes|session_routes_agent_id_fkey|FOREIGN KEY (agent_id) REFERENCES agents(id) ON DELETE SET NULL",
	"session_routes|session_routes_draft_id_fkey|FOREIGN KEY (draft_id) REFERENCES plugin_reply_drafts(id) ON DELETE SET NULL",
	"session_routes|session_routes_message_owner_fkey|FOREIGN KEY (plugin_message_id, owner_id) REFERENCES plugin_messages(id, owner_id) ON DELETE CASCADE",
	"session_routes|session_routes_owner_id_fkey|FOREIGN KEY (owner_id) REFERENCES users(id)",
	// 0053: 0027's shape, its owner checked by session_routes_task_is_owners.
	"session_routes|session_routes_task_id_fkey|FOREIGN KEY (task_id) REFERENCES notes(id) ON DELETE CASCADE",
	"send_queue|send_queue_owner_id_fkey|FOREIGN KEY (owner_id) REFERENCES users(id)",
	// 0086: pins' shape (an agent row dies with its agent).
	"session_tags|session_tags_agent_id_fkey|FOREIGN KEY (agent_id) REFERENCES agents(id) ON DELETE CASCADE",
	"session_tags|session_tags_owner_id_fkey|FOREIGN KEY (owner_id) REFERENCES users(id)",
	"task_sessions|task_sessions_note_owner_fkey|FOREIGN KEY (note_id, owner_id) REFERENCES notes(id, owner_id) ON DELETE CASCADE",
	"task_sessions|task_sessions_owner_id_fkey|FOREIGN KEY (owner_id) REFERENCES users(id)",
	"user_credentials|user_credentials_owner_id_fkey|FOREIGN KEY (owner_id) REFERENCES users(id)",
}

func freshMigrated(ctx context.Context, t *testing.T, name string) *pgxpool.Pool {
	t.Helper()
	pool, err := db.Connect(ctx, scratchDatabase(ctx, t, name, ""))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	if err := db.Migrate(ctx, pool, log.New(io.Discard, "", 0)); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	return pool
}

func ctx0006(t *testing.T) context.Context {
	ctx, cancel := context.WithTimeout(db.AsMigratorForTest(context.Background()), 2*time.Minute)
	t.Cleanup(cancel)
	return ctx
}

func scanID(ctx context.Context, t *testing.T, pool *pgxpool.Pool, sql string, args ...any) int64 {
	t.Helper()
	var id int64
	if err := pool.QueryRow(ctx, sql, args...).Scan(&id); err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
	return id
}

func mustExec(ctx context.Context, t *testing.T, pool *pgxpool.Pool, sql string, args ...any) {
	t.Helper()
	if _, err := pool.Exec(ctx, sql, args...); err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
}

func countRows(ctx context.Context, t *testing.T, pool *pgxpool.Pool, table string) int {
	t.Helper()
	var n int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM `+table).Scan(&n); err != nil {
		t.Fatalf("count %s: %v", table, err)
	}
	return n
}

// fkViolation asserts err is a foreign-key violation raised by EXACTLY the named
// constraint — not the owner->users FK, not some other check — so a test that
// goes red for the wrong reason cannot pass as this guard's coverage.
func fkViolation(t *testing.T, err error, constraint string) {
	t.Helper()
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) {
		t.Fatalf("want a 23503 from %s, got %v", constraint, err)
	}
	if pgErr.Code != "23503" || pgErr.ConstraintName != constraint {
		t.Fatalf("want 23503 from %s, got %s from %q: %s", constraint, pgErr.Code, pgErr.ConstraintName, pgErr.Message)
	}
}

// TestMigration0006BackfillsAPopulatedDatabaseToTheOperator is the deploy case:
// a database at 0005 with realistic rows in every table 0006 touches, linked the
// way production links them. Every row must survive, be owned by user 1, and
// the column must be NOT NULL.
func TestMigration0006BackfillsAPopulatedDatabaseToTheOperator(t *testing.T) {
	ctx := ctx0006(t)
	pool, err := db.Connect(ctx, scratchDatabase(ctx, t, "ms_0006_populated", ""))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)

	applyThrough(ctx, t, pool, 5)
	if columnExists(ctx, t, pool, "notes", "owner_id") {
		t.Fatal("fixture: notes.owner_id exists at version 5 — the fixture is not the old schema")
	}

	note := scanID(ctx, t, pool, `INSERT INTO notes (title, body, tags, status) VALUES ('Rotate the webhook secret', 'swap it', ARRAY['infra'], 'in_progress') RETURNING id`)
	note2 := scanID(ctx, t, pool, `INSERT INTO notes (title, body) VALUES ('Archive the doc', '') RETURNING id`)
	mustExec(ctx, t, pool, `INSERT INTO note_comments (note_id, author, body) VALUES ($1, 'operator', 'looking'), ($1, 'agent', 'done')`, note)
	mustExec(ctx, t, pool, `INSERT INTO note_attachments (note_id, filename, size_bytes, data) VALUES ($1, 'log.txt', 3, '\x616263')`, note)
	mustExec(ctx, t, pool, `INSERT INTO task_sessions (note_id, session_id, role) VALUES ($1, 'sess-a', 'created'), ($2, 'sess-a', 'read')`, note, note2)
	worker := scanID(ctx, t, pool, `INSERT INTO agents (name, namespace, status, note_id) VALUES ('brave-heron', 'muster-agent-brave-heron', 'running', $1) RETURNING id`, note)
	chief := scanID(ctx, t, pool, `INSERT INTO agents (name, namespace, status, kind, cc_account) VALUES ('chief', 'muster-agent-chief', 'running', 'claude-code', 'acct-a') RETURNING id`)
	session := scanID(ctx, t, pool, `INSERT INTO chat_sessions (agent_id, session_key) VALUES ($1, 'agent:brave-heron:main') RETURNING id`, worker)
	mustExec(ctx, t, pool, `INSERT INTO chat_messages (agent_id, session_id, role, content) VALUES ($1, $2, 'user', 'hi'), ($1, $2, 'assistant', 'hello')`, worker, session)
	mustExec(ctx, t, pool, `INSERT INTO chat_messages (agent_id, role, content) VALUES ($1, 'user', 'no session')`, chief)
	mustExec(ctx, t, pool, `INSERT INTO connectors (name, hosts, auth_scheme, secret_ciphertext) VALUES ('clickup', ARRAY['api.clickup.com'], 'bearer', '\x00')`)
	mustExec(ctx, t, pool, `INSERT INTO connector_grants (agent_id, connector_name, status) VALUES ($1, 'clickup', 'approved'), ($1, 'not-yet', 'pending')`, worker)
	mustExec(ctx, t, pool, `INSERT INTO connector_audit (kind, agent_id, agent_name, connector_name, method, host, path, status) VALUES ('proxy', $1, 'brave-heron', 'clickup', 'GET', 'api.clickup.com', '/v2/team', 200), ('grant', NULL, '', 'clickup', '', '', '', 0)`, worker)
	mustExec(ctx, t, pool, `INSERT INTO github_connection (id, login, scopes, token_ciphertext) VALUES (1, 'octo', 'repo', '\xdeadbeef')`)
	mustExec(ctx, t, pool, `INSERT INTO cc_account_marks (account, rate_limited_detail) VALUES ('acct-a', '429')`)
	gone := scanID(ctx, t, pool, `INSERT INTO agents (name, namespace) VALUES ('old-otter', 'muster-agent-old-otter') RETURNING id`)
	mustExec(ctx, t, pool, `DELETE FROM agents WHERE id=$1`, gone) // tombstones the name

	before := map[string]int{}
	for _, tbl := range append(slices.Clone(ownedTables), sharedTables...) {
		before[tbl] = countRows(ctx, t, pool, tbl)
		if before[tbl] == 0 {
			t.Fatalf("fixture: %s is empty; every affected table must hold a row so the backfill is exercised on data", tbl)
		}
	}

	// Through 0006 EXACTLY: this test is about 0006's backfill and its
	// temporary DEFAULT 1. 0007 replaces that default (TestRLS… in
	// migration_0007_rls_test.go covers the database after it).
	applyThroughFrom(ctx, t, pool, 6)

	for _, tbl := range ownedTables {
		if got := countRows(ctx, t, pool, tbl); got != before[tbl] {
			t.Errorf("%s: %d rows after 0006, %d before", tbl, got, before[tbl])
		}
		var notOne int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM `+tbl+` WHERE owner_id IS DISTINCT FROM 1`).Scan(&notOne); err != nil {
			t.Fatalf("%s: %v", tbl, err)
		}
		if notOne != 0 {
			t.Errorf("%s: %d rows are not owned by user 1 after the backfill", tbl, notOne)
		}
		var nullable, def string
		if err := pool.QueryRow(ctx, `SELECT is_nullable, coalesce(column_default, '') FROM information_schema.columns
			WHERE table_schema='public' AND table_name=$1 AND column_name='owner_id'`, tbl).Scan(&nullable, &def); err != nil {
			t.Fatalf("%s.owner_id: %v", tbl, err)
		}
		if nullable != "NO" || def != "1" {
			t.Errorf("%s.owner_id: is_nullable=%s default=%q, want NO and 1", tbl, nullable, def)
		}
	}
	for _, tbl := range sharedTables {
		if got := countRows(ctx, t, pool, tbl); tbl != "schema_migrations" && got != before[tbl] {
			t.Errorf("shared %s: %d rows after 0006, %d before", tbl, got, before[tbl])
		}
	}

	// The links survived the FK swap exactly as they were.
	var agentNote *int64
	if err := pool.QueryRow(ctx, `SELECT note_id FROM agents WHERE id=$1`, worker).Scan(&agentNote); err != nil || agentNote == nil || *agentNote != note {
		t.Errorf("worker's note_id after 0006 = %v (%v), want %d", agentNote, err, note)
	}
	var login string
	var ct []byte
	if err := pool.QueryRow(ctx, `SELECT login, token_ciphertext FROM github_connection WHERE owner_id=1`).Scan(&login, &ct); err != nil {
		t.Fatalf("the GitHub connection is not owner 1's after 0006: %v", err)
	}
	if login != "octo" || string(ct) != "\xde\xad\xbe\xef" {
		t.Errorf("github_connection changed: login %q ciphertext %x", login, ct)
	}

	// The seeded operator, and an identity that continues after it.
	var role, display string
	if err := pool.QueryRow(ctx, `SELECT role, display_name FROM users WHERE id=1`).Scan(&role, &display); err != nil {
		t.Fatalf("user 1: %v", err)
	}
	if role != "admin" || display != "operator" || countRows(ctx, t, pool, "users") != 1 {
		t.Errorf("users after 0006: id 1 role %q display %q, %d rows; want admin/operator/1", role, display, countRows(ctx, t, pool, "users"))
	}
	if next := scanID(ctx, t, pool, `INSERT INTO users (role) VALUES ('member') RETURNING id`); next != 2 {
		t.Errorf("first identity-minted user id = %d, want 2 (the sequence must continue after the seeded 1)", next)
	}
}

// TestMigration0006OwnerColumnLedger: exactly the owned tables carry owner_id,
// and the shared tables do not.
func TestMigration0006OwnerColumnLedger(t *testing.T) {
	ctx, pool := migrated(t)
	rows, err := pool.Query(ctx, `SELECT table_name FROM information_schema.columns
		WHERE table_schema='public' AND column_name='owner_id' ORDER BY table_name`)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			t.Fatal(err)
		}
		got = append(got, n)
	}
	rows.Close()
	wantOwned := rlsTables()
	slices.Sort(wantOwned)
	if !equal(got, wantOwned) {
		t.Fatalf("tables with owner_id changed.\n got: %v\nwant: %v", got, wantOwned)
	}
	for _, tbl := range sharedTables {
		if slices.Contains(got, tbl) {
			t.Errorf("shared table %s has an owner_id", tbl)
		}
	}
}

// TestAccountsCompositeForeignKeyLedger pins every foreign key in the schema.
func TestAccountsCompositeForeignKeyLedger(t *testing.T) {
	ctx, pool := migrated(t)
	rows, err := pool.Query(ctx, `
		SELECT conrelid::regclass::text || '|' || conname || '|' || pg_get_constraintdef(oid)
		  FROM pg_constraint
		 WHERE contype = 'f' AND connamespace = 'public'::regnamespace
		 ORDER BY 1`)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			t.Fatal(err)
		}
		got = append(got, s)
	}
	rows.Close()
	if len(got) == 0 {
		t.Fatal("the catalogue returned no foreign keys at all; the query is not observing the schema")
	}
	want := slices.Clone(wantForeignKeys)
	slices.Sort(want)
	if !equal(got, want) {
		for _, g := range got {
			if !slices.Contains(want, g) {
				t.Errorf("unexpected FK: %s", g)
			}
		}
		for _, w := range want {
			if !slices.Contains(got, w) {
				t.Errorf("missing FK: %s", w)
			}
		}
	}
}

// TestCrossOwnerLinksAreRefusedByTheCompositeForeignKeys is the property the
// composite FKs exist for: for EVERY owned parent->child link, a child owned by
// user 2 cannot point at a parent owned by user 1. Each case asserts the
// violation comes from THAT link's constraint (user 2 exists, so the plain
// owner->users FK cannot be what fires), and then the same insert as owner 1
// succeeds — so the refusal is about the owner, not about the row.
func TestCrossOwnerLinksAreRefusedByTheCompositeForeignKeys(t *testing.T) {
	ctx := ctx0006(t)
	pool := freshMigrated(ctx, t, "ms_0006_cross_owner")
	two := scanID(ctx, t, pool, `INSERT INTO users (role, display_name) VALUES ('member', 'b') RETURNING id`)

	note := scanID(ctx, t, pool, `INSERT INTO notes (title) VALUES ('a task') RETURNING id`) // owner 1 by DEFAULT
	agent := scanID(ctx, t, pool, `INSERT INTO agents (name, namespace) VALUES ('a-agent', 'ns-a') RETURNING id`)
	session := scanID(ctx, t, pool, `INSERT INTO chat_sessions (agent_id, session_key) VALUES ($1, 'k-a') RETURNING id`, agent)

	cases := []struct {
		fk   string
		sql  string
		args func(owner int64) []any
	}{
		{"note_comments_note_owner_fkey", `INSERT INTO note_comments (note_id, owner_id, body) VALUES ($1, $2, 'x')`,
			func(o int64) []any { return []any{note, o} }},
		{"note_attachments_note_owner_fkey", `INSERT INTO note_attachments (note_id, owner_id, filename, size_bytes, data) VALUES ($1, $2, 'f', 1, '\x00')`,
			func(o int64) []any { return []any{note, o} }},
		{"task_sessions_note_owner_fkey", `INSERT INTO task_sessions (note_id, owner_id, session_id, role) VALUES ($1, $2, 'sess-' || $2::bigint, 'read')`,
			func(o int64) []any { return []any{note, o} }},
		{"agents_note_owner_fkey", `INSERT INTO agents (note_id, owner_id, name, namespace) VALUES ($1, $2, 'agent-of-' || $2::bigint, 'ns')`,
			func(o int64) []any { return []any{note, o} }},
		{"chat_sessions_agent_owner_fkey", `INSERT INTO chat_sessions (agent_id, owner_id, session_key) VALUES ($1, $2, 'key-' || $2::bigint)`,
			func(o int64) []any { return []any{agent, o} }},
		{"chat_messages_agent_owner_fkey", `INSERT INTO chat_messages (agent_id, owner_id, role) VALUES ($1, $2, 'user')`,
			func(o int64) []any { return []any{agent, o} }},
		{"connector_grants_agent_owner_fkey", `INSERT INTO connector_grants (agent_id, owner_id, connector_name, status) VALUES ($1, $2, 'c-' || $2::bigint, 'denied')`,
			func(o int64) []any { return []any{agent, o} }},
	}
	for _, c := range cases {
		t.Run(c.fk, func(t *testing.T) {
			_, err := pool.Exec(ctx, c.sql, c.args(two)...)
			fkViolation(t, err, c.fk)
			if _, err := pool.Exec(ctx, c.sql, c.args(1)...); err != nil {
				t.Fatalf("control: the same insert as the parent's owner failed: %v", err)
			}
		})
	}

	// chat_messages.session_id: the agent link must agree for the insert to reach
	// the session check, so the message is owner 2 on an owner-2 agent and points
	// at owner 1's session.
	t.Run("chat_messages_session_owner_fkey", func(t *testing.T) {
		agentB := scanID(ctx, t, pool, `INSERT INTO agents (name, namespace, owner_id) VALUES ('b-agent', 'ns-b', $1) RETURNING id`, two)
		_, err := pool.Exec(ctx, `INSERT INTO chat_messages (agent_id, session_id, owner_id, role) VALUES ($1, $2, $3, 'user')`, agentB, session, two)
		fkViolation(t, err, "chat_messages_session_owner_fkey")
		sessionB := scanID(ctx, t, pool, `INSERT INTO chat_sessions (agent_id, session_key, owner_id) VALUES ($1, 'k-b', $2) RETURNING id`, agentB, two)
		mustExec(ctx, t, pool, `INSERT INTO chat_messages (agent_id, session_id, owner_id, role) VALUES ($1, $2, $3, 'user')`, agentB, sessionB, two)
	})

	// NULL parent references stay legal under MATCH SIMPLE (MATCH FULL would
	// refuse a NULL beside the NOT NULL owner_id).
	t.Run("null_parent_refs_are_unchecked", func(t *testing.T) {
		agentB := scanID(ctx, t, pool, `INSERT INTO agents (name, namespace, owner_id, note_id) VALUES ('b-free', 'ns-bf', $1, NULL) RETURNING id`, two)
		mustExec(ctx, t, pool, `INSERT INTO chat_messages (agent_id, session_id, owner_id, role) VALUES ($1, NULL, $2, 'user')`, agentB, two)
	})
}

// TestDeletingATaskDetachesItsAgentAndKeepsTheAgentsOwner: 0001's
// ON DELETE SET NULL, carried onto the composite FK. A bare SET NULL would null
// owner_id too and the DELETE would fail on NOT NULL.
func TestDeletingATaskDetachesItsAgentAndKeepsTheAgentsOwner(t *testing.T) {
	ctx := ctx0006(t)
	pool := freshMigrated(ctx, t, "ms_0006_delete_task")
	note := scanID(ctx, t, pool, `INSERT INTO notes (title) VALUES ('t') RETURNING id`)
	agent := scanID(ctx, t, pool, `INSERT INTO agents (name, namespace, note_id) VALUES ('w', 'ns', $1) RETURNING id`, note)
	mustExec(ctx, t, pool, `INSERT INTO note_comments (note_id, body) VALUES ($1, 'c')`, note)

	if _, err := pool.Exec(ctx, `DELETE FROM notes WHERE id=$1`, note); err != nil {
		t.Fatalf("deleting a task an agent worked failed: %v", err)
	}
	var noteID *int64
	var owner int64
	if err := pool.QueryRow(ctx, `SELECT note_id, owner_id FROM agents WHERE id=$1`, agent).Scan(&noteID, &owner); err != nil {
		t.Fatalf("the agent was deleted with its task: %v", err)
	}
	if noteID != nil || owner != 1 {
		t.Errorf("agent after its task was deleted: note_id %v owner %d, want NULL and 1", noteID, owner)
	}
	if n := countRows(ctx, t, pool, "note_comments"); n != 0 {
		t.Errorf("comments of a deleted task: %d, want 0 (CASCADE)", n)
	}
}

// TestConnectorNamesAreUniquePerOwner.
func TestConnectorNamesAreUniquePerOwner(t *testing.T) {
	ctx := ctx0006(t)
	pool := freshMigrated(ctx, t, "ms_0006_connectors")
	two := scanID(ctx, t, pool, `INSERT INTO users (role) VALUES ('member') RETURNING id`)
	const ins = `INSERT INTO connectors (owner_id, name, hosts, auth_scheme, secret_ciphertext) VALUES ($1, 'clickup', ARRAY['api.clickup.com'], 'bearer', '\x00')`
	mustExec(ctx, t, pool, ins, int64(1))
	if _, err := pool.Exec(ctx, ins, two); err != nil {
		t.Fatalf("a second owner could not create a connector with the same name: %v", err)
	}
	_, err := pool.Exec(ctx, ins, two)
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "23505" || pgErr.ConstraintName != "connectors_owner_name_key" {
		t.Fatalf("the same owner's duplicate name: got %v, want 23505 from connectors_owner_name_key", err)
	}
}

// TestMigration0006BodyReRunsCleanly: 0006 follows the set's IF [NOT] EXISTS
// convention, so re-applying its body by hand (a restore, a rebuild) on an
// already-migrated database is a no-op, not an error, and leaves the FK ledger
// as it was.
func TestMigration0006BodyReRunsCleanly(t *testing.T) {
	ctx := ctx0006(t)
	pool := freshMigrated(ctx, t, "ms_0006_rerun")
	body, err := os.ReadFile(filepath.Join("migrations", "0006_accounts_schema.sql"))
	if err != nil {
		t.Fatal(err)
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, string(body)); err != nil {
		_ = tx.Rollback(ctx)
		t.Fatalf("re-running 0006 failed: %v", err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if n := countRows(ctx, t, pool, "users"); n != 1 {
		t.Errorf("users after a re-run: %d, want 1 (the seed must not duplicate)", n)
	}
	var fks int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM pg_constraint WHERE contype='f' AND connamespace='public'::regnamespace`).Scan(&fks); err != nil {
		t.Fatal(err)
	}
	if fks != len(wantForeignKeys) {
		t.Errorf("FKs after a re-run: %d, want %d", fks, len(wantForeignKeys))
	}
}
