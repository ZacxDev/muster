package db_test

import (
	"context"
	"io"
	"log"
	"slices"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ZacxDev/muster/internal/db"
	"github.com/ZacxDev/muster/internal/dbtest"
)

// 🔴 THIS IS AN EXTERNAL TEST PACKAGE (`package db_test`) SO IT CAN IMPORT
// internal/dbtest. internal/dbtest deliberately does NOT import internal/db —
// that would be an import cycle for any internal test of this package — and the
// only reason it can advise about `schema_migrations` at all is that it names
// the table rather than calling the runner.

// tablesThisSchemaMustHave is the public schema after every migration has
// applied. (0005 dropped the five privilege and runbook tables 0001 created;
// 0006 added users, invites, api_tokens and audit_log; 0008 added mirror_tokens;
// 0011 added user_credentials; 0012 added flow_jobs and flow_runner_tokens;
// 0013 added push_subscriptions and push_preferences; 0014 added flow_requests; 0015 added plugins and plugin_messages; 0016 added plugin_reply_drafts; 0017 added pins; 0018 added recents; 0019 added send_queue; 0020 added agent_focus; 0021 added session_routes; 0022 added agent_focus_history; 0024 added uploads; 0025 added attention_asks; 0037 added jobs; 0039 added devices and device_pairing_codes; 0043 added connector_standing_grants; 0048 added suggest_preferences; 0049 added suggest_usage; 0054 added plugin_threads; 0055 added session_prs; 0056 added mail_resumes; 0058 added device_challenges; 0059 dropped github_connection; 0060 added chief_preferences; 0064 added chief_nudges; 0066 added cc_account_failovers; 0072 added task_ref_writes; 0073 added session_episodes; 0075 added officer_llm_usage; 0082 added officer_judgement_sessions; 0086 added session_tags; 0089 added asks; 0093 added host_dispatches; 0094 added notify_preferences; 0100 added chief_proposals; 0104 added plugin_handoffs; 0105 added instance_branding; 0107 added routing_rules, chief_turn_usage and plugin_message_handling; 0108 added cc_account_usage; 0113 added ask_attempts; 0116 added pages, page_versions, page_links and page_responses; 0118 added officer_types, officer_defs, officer_items and officer_schedules; 0119 added officer_pr_loops; 0122 added plugin_pair_requests and plugin_pair_decoys; 0125 added officer_host_spawns; 0126 added team_members; 0128 added agent_secrets; 0132 added officer_contacts and officer_contact_events; 0138 added officer_public_branches; 0141 added plugin_chief_instructions; 0144 added chief_session_llm_usage and chief_session_llm_reservations; 0147 added fleet_owner_marks; 0148 added officer_connector_blocks; 0156 added officer_seen; 0157 added officer_cap_raises; 0158 added fleet_actions (0227 dropped it); 0160 added officer_chat_cards; 0161 added morning_reports; 0164 added page_assets and page_version_assets; 0166 added host_jobs and host_job_runs; 0169 added officer_pr_queue; 0170 added officer_auto_restarts; 0172 added plugin_server_users and plugin_server_tasks; 0174 added signin_requests; 0177 added session_wakes; 0179 added plugin_server_pairs; 0188 added passkey_rules; 0199 added plugin_content_sets and plugin_content_entries; 0201 added user_identities; 0208 added officer_task_handoffs; 0210 added plugin_readbacks; 0211 added session_shares; 0214 added plugin_content_templates and plugin_content_template_uses; 0228 added preview_chat_tokens, preview_chat_closed, preview_chats, preview_chat_messages, preview_chat_llm_usage, and preview_chat_key; 0243 added asks_wait_done; 0246 added plugin_content_policies; 0253 added officer_lapse_epoch; 0255 added push_log; 0258 added error_events; 0259 added error_report_state and error_reports; 0269 added codex_llm_requests; 0272 added managed_sessions and managed_rounds; 0273 added lander_state, lander_batches, lander_changes, lander_records, lander_matches, lander_reviews and lander_events; 0274 added agent_wake_queue.)
//
// 🔴 A LEDGER, NOT A SPOT CHECK. It fails when the set GROWS or SHRINKS, so a
// table quietly dropped from 0001 reddens here and a table added without a
// decision does too. A "does `notes` exist" check would pass against a
// migration that created one table and lost twelve.
var tablesThisSchemaMustHave = []string{
	"agent_focus",
	"agent_focus_history",
	"agent_retired_names",
	"agent_secrets",
	"agent_wake_queue",
	"agents",
	"api_tokens",
	"ask_attempts",
	"asks",
	"asks_wait_done",
	"attention_asks",
	"audit_log",
	"cc_account_failovers",
	"cc_account_marks",
	"cc_account_usage",
	"chat_messages",
	"chat_sessions",
	"chief_nudges",
	"chief_preferences",
	"chief_proposals",
	"chief_session_llm_reservations",
	"chief_session_llm_usage",
	"chief_turn_usage",
	"codex_llm_requests",
	"connector_audit",
	"connector_grants",
	"connector_standing_grants",
	"connectors",
	"device_challenges",
	"device_pairing_codes",
	"devices",
	"error_events",
	"error_report_state",
	"error_reports",
	"fleet_owner_marks",
	"flow_jobs",
	"flow_requests",
	"flow_runner_tokens",
	"host_dispatches",
	"host_job_runs",
	"host_jobs",
	"instance_branding",
	"invites",
	"jobs",
	"lander_batches",
	"lander_changes",
	"lander_events",
	"lander_matches",
	"lander_records",
	"lander_reviews",
	"lander_state",
	"mail_resumes",
	"managed_rounds",
	"managed_sessions",
	"mirror_tokens",
	"morning_reports",
	"note_attachments",
	"note_comments",
	"notes",
	"notify_preferences",
	"officer_auto_restarts",
	"officer_cap_raises",
	"officer_chat_cards",
	"officer_connector_blocks",
	"officer_contact_events",
	"officer_contacts",
	"officer_defs",
	"officer_host_spawns",
	"officer_items",
	"officer_judgement_sessions",
	"officer_kpi_baselines",
	"officer_lapse_epoch",
	"officer_llm_usage",
	"officer_pr_loops",
	"officer_pr_queue",
	"officer_public_branches",
	"officer_schedules",
	"officer_seen",
	"officer_task_handoffs",
	"officer_types",
	"page_assets",
	"page_links",
	"page_responses",
	"page_version_assets",
	"page_versions",
	"pages",
	"passkey_rules",
	"pins",
	"plugin_chief_instructions",
	"plugin_content_entries",
	"plugin_content_policies",
	"plugin_content_sets",
	"plugin_content_template_uses",
	"plugin_content_templates",
	"plugin_handoffs",
	"plugin_message_handling",
	"plugin_messages",
	"plugin_pair_decoys",
	"plugin_pair_requests",
	"plugin_post_metrics",
	"plugin_readbacks",
	"plugin_reply_drafts",
	"plugin_server_pairs",
	"plugin_server_tasks",
	"plugin_server_users",
	"plugin_threads",
	"plugins",
	"preview_chat_closed",
	"preview_chat_key",
	"preview_chat_llm_usage",
	"preview_chat_messages",
	"preview_chat_tokens",
	"preview_chats",
	"push_log",
	"push_preferences",
	"push_subscriptions",
	"recents",
	"routing_rules",
	"send_queue",
	"session_episodes",
	"session_prs",
	"session_routes",
	"session_shares",
	"session_tags",
	"session_wakes",
	"signin_requests",
	"suggest_preferences",
	"suggest_usage",
	"task_ref_writes",
	"task_sessions",
	"team_members",
	"uploads",
	"usage_ping",
	"user_credentials",
	"user_identities",
	"users",
}

// tablesWithNoIdentityColumn names the tables that deliberately have none, each
// for its own stated reason:
//
//   - task_sessions is keyed by a composite.
//   - agent_retired_names is keyed by the NAME itself; a surrogate id there would
//     let one name be tombstoned twice.
//
// 🔴 IT IS A NAMED SET AND NOT A COUNT, AND THE DIFFERENCE IS THE WHOLE POINT.
// This used to be arithmetic — `n == len(tablesThisSchemaMustHave) - 2`, the
// two exemptions this schema had before agent_retired_names — and a
// count cannot see a COMPENSATING PAIR: one exempt table gaining an identity
// column while a non-exempt one loses its own leaves the total unchanged, so both
// defects ship under a green check. A count also cannot name the table in its
// failure message, which is the one thing the reader needs.
var tablesWithNoIdentityColumn = []string{
	"agent_retired_names",
	// agent_secrets is keyed by agent_id: one credentials row per agent
	// (0128), deleted with it, so the agent IS the key.
	"agent_secrets",
	// cc_account_marks is keyed by (owner_id, account) — the account NAME
	// within its owner (0003, per owner since 0011), for the agent_retired_names
	// reason: one account, one record.
	"cc_account_marks",
	// cc_account_usage is keyed by (owner_id, account), for cc_account_marks'
	// reason (0108): one latest reading per account.
	"cc_account_usage",
	// officer_host_spawns' id is DEFAULT nextval of host_dispatches' identity
	// sequence (0125), not an identity of its own: the id travels on the wire
	// as a host dispatch id, so it must come from the chief dispatches' own
	// sequence or the two could collide on a host. An explicit id is not
	// refused by the schema; the store's one INSERT (officers.
	// PGHostSpawnStore.InsertHostSpawn, its one caller pinned by
	// TestTheHostOfficerSeamsAreALedger) names no id column.
	"officer_host_spawns",
	// officer_seen is keyed by (owner_id, officer_owner, officer): one look
	// per viewer per officer (0156), for the agent_retired_names reason.
	"officer_seen",
	// officer_cap_raises is keyed by (owner_id, officer, day): one raised
	// cap per officer per UTC day (0157), for the same reason.
	"officer_cap_raises",
	// officer_auto_restarts is keyed by (owner_id, officer, day, instance):
	// one auto-restart record per instance per UTC day (0170), upserted.
	"officer_auto_restarts",
	// page_version_assets is keyed by (page_id, version, asset_id): one row
	// per asset a version refers to (0164), written with the version.
	"page_version_assets",
	// plugin_pair_decoys is keyed by its random public id (0122): a decoy is
	// found by the id the plugin polls with, and has no other identity.
	"plugin_pair_decoys",
	// push_preferences is keyed by owner_id: one preference row per user
	// (0013): one row per owner, so the owner IS the key.
	"push_preferences",
	// suggest_preferences is keyed by owner_id: one toggle row per user
	// (0048), for the push_preferences reason.
	"suggest_preferences",
	// chief_preferences is keyed by owner_id: one toggle row per user (0060),
	// for the push_preferences reason.
	"chief_preferences",
	// fleet_owner_marks is keyed by owner_id: one marks row per user (0147),
	// for the push_preferences reason.
	"fleet_owner_marks",
	// morning_reports is keyed by (owner_id, day): one report per user per
	// local day (0161), and the key IS the job's idempotency.
	"morning_reports",
	// notify_preferences is keyed by owner_id: one preferences row per user
	// (0094), for the push_preferences reason.
	"notify_preferences",
	// suggest_usage is keyed by owner_id: one counts row per user (0049).
	"suggest_usage",
	// instance_branding is keyed by `singleton` (always true): one row for the
	// whole server (0105), so there is nothing for an identity to number.
	"instance_branding",
	// preview_chat_key is keyed by id = 1: the server's one minted key for
	// preview chats (0227), for instance_branding's reason.
	"preview_chat_key",
	// preview_chat_closed is keyed by (owner_id, preview_id): a preview is
	// closed once (0227), for the agent_retired_names reason.
	"preview_chat_closed",
	// asks_wait_done is keyed by (owner_id, host, session, window): one Done
	// per window per owner (0243), replaced by the next, for the
	// agent_retired_names reason.
	"asks_wait_done",
	// passkey_rules is keyed by `singleton` too: one row, when the server
	// started recording which passkeys may approve a card (0188).
	"passkey_rules",
	// plugin_server_pairs is keyed by plugin_id: one row per linked server
	// app, naming its partner (0179), for the push_preferences reason.
	"plugin_server_pairs",
	// plugin_threads is keyed by (owner_id, thread): a thread is bound once
	// (0054), for the agent_retired_names reason.
	"plugin_threads",
	"task_sessions",
	// team_members is keyed by (team_id, user_id): one role per person per
	// team (0126), for the agent_retired_names reason.
	"team_members",
	// error_report_state is the server's ONE row (0259), keyed by
	// singleton, as instance_branding and usage_ping are.
	"error_report_state",
	// usage_ping is keyed by `singleton`: the server's one install id
	// (0200), for the instance_branding reason.
	"usage_ping",
	// officer_lapse_epoch is keyed by `singleton`: when the server started
	// lapsing unanswered escalations (0253), for the instance_branding reason.
	"officer_lapse_epoch",
}

func migrated(t *testing.T) (context.Context, *pgxpool.Pool) {
	t.Helper()
	dsn := dbtest.DSN(t) // skips, or fails, per MUSTER_TEST_REQUIRE_DB
	ctx, cancel := context.WithTimeout(db.AsMigratorForTest(context.Background()), 2*time.Minute)
	t.Cleanup(cancel)

	pool, err := db.Connect(ctx, dsn)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(pool.Close)
	// Quiet: a passing package's log is discarded anyway, and a failing one is
	// easier to read without the per-migration lines.
	if err := db.Migrate(ctx, pool, log.New(io.Discard, "", 0)); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	return ctx, pool
}

// TestMigrateCreatesEveryTableTheSchemaDeclares.
func TestMigrateCreatesEveryTableTheSchemaDeclares(t *testing.T) {
	ctx, pool := migrated(t)

	rows, err := pool.Query(ctx, `
		SELECT table_name FROM information_schema.tables
		 WHERE table_schema = 'public' AND table_type = 'BASE TABLE'
		   AND table_name <> 'schema_migrations'
		 ORDER BY table_name`)
	if err != nil {
		t.Fatalf("list tables: %v", err)
	}
	defer rows.Close()
	var got []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			t.Fatalf("scan: %v", err)
		}
		got = append(got, n)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("rows: %v", err)
	}
	if len(got) == 0 {
		t.Fatal("the catalogue query returned no tables at all; it is not observing the database")
	}
	if !equal(got, tablesThisSchemaMustHave) {
		t.Fatalf("the public schema changed.\n got: %v\nwant: %v", got, tablesThisSchemaMustHave)
	}
}

// TestEveryIdentityColumnIsGeneratedALWAYS.
//
// 🔴 THIS IS THE ONE PROPERTY OF 0001 WHOSE VIOLATION IS SILENT FOR MONTHS. A
// column weakened from ALWAYS to BY DEFAULT behaves identically for every write
// muster makes; it only shows up when an importer hands in an explicit id and
// succeeds where it should have been refused, or when someone concludes from
// `BY DEFAULT` that a hand-written INSERT migrator is fine and writes one.
//
// It asserts the RELATIONSHIP — "every identity column in the schema is ALWAYS"
// — rather than naming columns, so a table added later is covered without
// anybody remembering to extend a list.
//
// 🔴 AND IT ASSERTS WHICH TABLES HOLD ONE, AS A SET. See
// tablesWithNoIdentityColumn: the observed set of identity-holding tables must
// EQUAL the schema ledger minus the named exemptions, so the check fails when a
// non-exempt table loses its identity column, when an exempt one gains one, and —
// the case the old arithmetic could not see — when both happen at once. Every
// failure names the table.
func TestEveryIdentityColumnIsGeneratedALWAYS(t *testing.T) {
	ctx, pool := migrated(t)

	rows, err := pool.Query(ctx, `
		SELECT table_name, column_name, is_identity, identity_generation
		  FROM information_schema.columns
		 WHERE table_schema = 'public' AND is_identity = 'YES'
		 ORDER BY table_name, column_name`)
	if err != nil {
		t.Fatalf("list identity columns: %v", err)
	}
	defer rows.Close()
	var withIdentity []string
	for rows.Next() {
		var table, column, isIdentity string
		var generation *string
		if err := rows.Scan(&table, &column, &isIdentity, &generation); err != nil {
			t.Fatalf("scan: %v", err)
		}
		if !slices.Contains(withIdentity, table) {
			withIdentity = append(withIdentity, table)
		}
		if generation == nil || *generation != "ALWAYS" {
			got := "<null>"
			if generation != nil {
				got = *generation
			}
			t.Errorf("%s.%s is GENERATED %s AS IDENTITY, want ALWAYS.\n\n"+
				"BY DEFAULT lets a caller supply an id, which means a hand-written INSERT "+
				"migrator appears to work and a `pg_dump`-based one is no longer the only "+
				"supported path. The restriction is what makes the sequence the single "+
				"authority on ids.", table, column, got)
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("rows: %v", err)
	}

	want := make([]string, 0, len(tablesThisSchemaMustHave))
	for _, tbl := range tablesThisSchemaMustHave {
		if !slices.Contains(tablesWithNoIdentityColumn, tbl) {
			want = append(want, tbl)
		}
	}
	// The exemption ledger must be a subset of the schema ledger, or an
	// exemption for a table that no longer exists would silently shrink `want`
	// and excuse a real regression.
	for _, tbl := range tablesWithNoIdentityColumn {
		if !slices.Contains(tablesThisSchemaMustHave, tbl) {
			t.Errorf("tablesWithNoIdentityColumn names %q, which is not in "+
				"tablesThisSchemaMustHave; an exemption for a table that does not exist "+
				"excuses nothing and hides the next real one", tbl)
		}
	}
	// Positive control: an empty expectation would make everything below vacuous.
	if len(want) == 0 {
		t.Fatal("no table is expected to hold an identity column; this check would pass against " +
			"a schema with none at all")
	}

	slices.Sort(withIdentity)
	slices.Sort(want)
	for _, tbl := range want {
		if !slices.Contains(withIdentity, tbl) {
			t.Errorf("%s has NO identity column, and it is not in tablesWithNoIdentityColumn.\n\n"+
				"Either 0001 lost the `GENERATED ALWAYS AS IDENTITY` on its id — in which case "+
				"nothing stops a caller supplying one — or the table is a deliberate exemption "+
				"and belongs in that ledger with its reason written down.", tbl)
		}
	}
	for _, tbl := range withIdentity {
		if !slices.Contains(want, tbl) {
			t.Errorf("%s HAS an identity column but is not expected to.\n\n"+
				"It is either listed in tablesWithNoIdentityColumn — whose reason it now "+
				"contradicts — or it is a table missing from tablesThisSchemaMustHave "+
				"entirely.", tbl)
		}
	}
	if !equal(withIdentity, want) {
		t.Fatalf("the set of tables holding an identity column changed.\n got: %v\nwant: %v",
			withIdentity, want)
	}
}

// TestMigrateIsIdempotent — a second run must be a no-op, not an error.
func TestMigrateIsIdempotent(t *testing.T) {
	ctx, pool := migrated(t)
	if err := db.Migrate(ctx, pool, log.New(io.Discard, "", 0)); err != nil {
		t.Fatalf("second Migrate: %v", err)
	}
	var versions int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM schema_migrations`).Scan(&versions); err != nil {
		t.Fatalf("count schema_migrations: %v", err)
	}
	if versions == 0 {
		t.Fatal("schema_migrations is empty after two migrate runs; nothing was recorded")
	}
}

func equal(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
