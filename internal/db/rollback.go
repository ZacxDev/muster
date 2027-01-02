package db

import (
	"context"
	_ "embed"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5/pgxpool"
)

// rlsOffSQL is rollback/rls_off.sql: the documented way back from migration
// 0007 before an OLDER image is deployed. See that file's header.
//
//go:embed rollback/rls_off.sql
var rlsOffSQL string

// rlsMigrationVersion is the migration whose body RLSOn re-applies.
const rlsMigrationVersion = 7

// RLSOff disables row-level security on every owned table and restores
// owner_id DEFAULT 1 (rollback/rls_off.sql), so that an image built before
// accounts PR 3a can run against this schema. It runs as the migrator (the
// login role), never as AppRole. cmd/muster-migrate --rls-off calls it.
//
// 🔴 schema_migrations IS NOT TOUCHED. Version 7 stays recorded, so a newer
// image booting afterwards does NOT re-enable RLS on its own; RLSOn does that,
// explicitly.
func RLSOff(ctx context.Context, pool *pgxpool.Pool) error {
	if _, err := pool.Exec(asMigrator(ctx), rlsOffSQL); err != nil {
		return fmt.Errorf("rls off: %w", err)
	}
	return nil
}

// mirrorTokensMigrationVersion is 0008: the mirror plugin's mirror_tokens, an
// owned table under the same row-level security. RLSOff turns it off with the
// rest and RLSOn re-applies its body (idempotent) — but only on a schema that
// HAS the table, so RLSOn never creates it outside Migrate.
const mirrorTokensMigrationVersion = 8

// userCredentialsMigrationVersion is 0011: user_credentials and the owned
// cc_account_marks, under the same row-level security. Same treatment as 0008:
// RLSOff turns them off, RLSOn re-applies 0011's (idempotent) body when the
// schema has user_credentials.
const userCredentialsMigrationVersion = 11

// flowJobsMigrationVersion is 0012: browser flows' flow_jobs and
// flow_runner_tokens, owned and under the same row-level security. Same
// treatment as 0008: RLSOff turns them off, RLSOn re-applies 0012's
// (idempotent) body when the schema has flow_jobs.
const flowJobsMigrationVersion = 12

// pushSubscriptionsMigrationVersion is 0013: push_subscriptions and
// push_preferences (muster-native Web Push), under the same row-level
// security. Same treatment as 0008 and 0011.
const pushSubscriptionsMigrationVersion = 13

// flowRequestsMigrationVersion is 0014: browser flows' agent requests, owned
// and under the same row-level security; same treatment again.
const flowRequestsMigrationVersion = 14

// pluginsMigrationVersion is 0015: plugins and plugin_messages, owned and
// under the same row-level security; same treatment again.
const pluginsMigrationVersion = 15

// pluginRepliesMigrationVersion is 0016: plugin_reply_drafts, owned and under
// the same row-level security; same treatment again, keyed on that table.
const pluginRepliesMigrationVersion = 16

// pinsMigrationVersion is 0017: pins (the session switcher's pinned entries), owned
// and under the same row-level security; same treatment again.
const pinsMigrationVersion = 17

// recentsMigrationVersion is 0018: recents (the session switcher's recently viewed
// entries), owned and under the same row-level security; same treatment again.
const recentsMigrationVersion = 18

// sendQueueMigrationVersion is 0019: send_queue (the server-side send queue),
// owned and under the same row-level security; same treatment again.
const sendQueueMigrationVersion = 19

// agentFocusMigrationVersion is 0020: agent_focus (each session's focus), owned
// and under the same row-level security; same treatment again.
const agentFocusMigrationVersion = 20

// sessionRoutesMigrationVersion is 0021: session_routes (the chief's routed plugin messages), owned
// and under the same row-level security; same treatment again.
const sessionRoutesMigrationVersion = 21

// agentFocusHistoryMigrationVersion is 0022: agent_focus_history (every focus a
// session has had), owned and under the same row-level security; same
// treatment again.
const agentFocusHistoryMigrationVersion = 22

// uploadsMigrationVersion is 0024: uploads (the composer's attached files),
// owned and under the same row-level security; same treatment again.
const uploadsMigrationVersion = 24

// attentionAsksMigrationVersion is 0025: attention_asks (the attention queue's
// explicit asks), owned and under the same row-level security; same treatment
// again.
const attentionAsksMigrationVersion = 25

// jobsMigrationVersion is 0037: jobs (the machine job API), owned and under the
// same row-level security; same treatment again.
const jobsMigrationVersion = 37

// devicesMigrationVersion is 0039: devices and device_pairing_codes (the
// Android app's paired phones), owned and under the same row-level security;
// same treatment again.
const devicesMigrationVersion = 39

// standingGrantsMigrationVersion is 0043: connector_standing_grants (an
// owner's shared connector approvals), owned and under the same row-level
// security; same treatment again.
const standingGrantsMigrationVersion = 43

// suggestPreferencesMigrationVersion is 0048: suggest_preferences (suggested
// replies' per-user toggle), owned and under the same row-level security;
// same treatment again.
const suggestPreferencesMigrationVersion = 48

// suggestUsageMigrationVersion is 0049: suggest_usage (suggested replies'
// per-user counts), owned and under the same row-level security; same
// treatment again.
const suggestUsageMigrationVersion = 49

// pluginThreadsMigrationVersion is 0054: plugin_threads (the threads a
// mirrored session started), owned and under the same row-level security;
// same treatment again.
const pluginThreadsMigrationVersion = 54

// sessionPRsMigrationVersion is 0055: session_prs (the pull requests a
// mirrored session authored), owned and under the same row-level security;
// same treatment again.
const sessionPRsMigrationVersion = 55

// mailResumesMigrationVersion is 0056: mail_resumes (the ended sessions agent
// mail resumed), owned and under the same row-level security; same treatment
// again.
const mailResumesMigrationVersion = 56

// deviceChallengesMigrationVersion is 0058: device_challenges (a paired
// phone's signed-action challenges), owned and under the same row-level
// security; same treatment again.
const deviceChallengesMigrationVersion = 58

// chiefPreferencesMigrationVersion is 0060: chief_preferences (the chief's
// per-user on/off toggle), owned and under the same row-level security; same
// treatment again.
const chiefPreferencesMigrationVersion = 60

// chiefNudgesMigrationVersion is 0064: chief_nudges (the chief's stall-nudge
// decisions), owned and under the same row-level security; same treatment
// again.
const chiefNudgesMigrationVersion = 64

// ccAccountFailoversMigrationVersion is 0066: cc_account_failovers (a
// claude-code agent's account rebinds), owned and under the same row-level
// security; same treatment again. Its body is idempotent (IF NOT EXISTS, DROP
// … IF EXISTS, CREATE OR REPLACE), so re-applying it is safe.
const ccAccountFailoversMigrationVersion = 66

// taskRefWritesMigrationVersion is 0072: task_ref_writes (the writes queued on
// a plugin task reference), owned and under the same row-level security; same
// treatment again. Its body is idempotent, so re-applying it is safe.
const taskRefWritesMigrationVersion = 72

// sessionEpisodesMigrationVersion is 0073: session_episodes (one row per stop
// of one of the owner's sessions), owned and under the same row-level
// security; same treatment again. Its body is idempotent.
const sessionEpisodesMigrationVersion = 73

// officerLLMUsageMigrationVersion is 0075: officer_llm_usage (the officer LLM
// proxy's per-day usage), owned and under the same row-level security; same
// treatment again. Its body is idempotent, the connector_audit CHECK it
// widens included.
//
// ⚠ LATENT TRAP: re-applying 0075 re-sets connector_audit_kind_check to
// exactly ('proxy','grant','query','llm'). Once a later migration adds a
// kind, RLSOn fails on that kind's rows: before adding one, move the CHECK out
// of what RLSOn re-applies (for example, skip 0075's ALTER here).
const officerLLMUsageMigrationVersion = 75

// officerJudgementSessionsMigrationVersion is 0082: officer_judgement_sessions
// (the judgement-tier daily session cap's ledger), owned and under the same
// row-level security; same treatment again. Its body is idempotent.
const officerJudgementSessionsMigrationVersion = 82

// sessionTagsMigrationVersion is session_tags' migration (the per-owner session
// tags, internal/sessiontags), owned and under the same row-level security;
// same treatment again. Its body is idempotent.
const sessionTagsMigrationVersion = 86

// asksMigrationVersion is asks' migration (the ask log, internal/asklog),
// owned and under the same row-level security; same treatment again. Its body
// is idempotent. 🔴 RENUMBER IT WITH THE FILE if the migration is renumbered at
// merge (TestMigrationAsksAppliesAndRollsBack checks the two agree).
const asksMigrationVersion = 89

// hostDispatchesMigrationVersion is host_dispatches' migration (the chief's
// host spawns, internal/plugins/host_dispatches.go), owned and under the same
// row-level security; same treatment again. Its body is idempotent. 🔴
// RENUMBER IT WITH THE FILE if the migration is renumbered at merge.
const hostDispatchesMigrationVersion = 93

// notifyPreferencesMigrationVersion is notify_preferences' migration (the
// per-user notification preferences, internal/notifypref), owned and under
// the same row-level security; same treatment again. Its body is idempotent.
// 🔴 RENUMBER IT WITH THE FILE if the migration is renumbered at merge.
const notifyPreferencesMigrationVersion = 94

// chiefProposalsMigrationVersion is chief_proposals' migration (a
// session that continues one the owner was viewing,
// internal/plugins/chief_proposals.go), owned and under the same
// row-level security; same treatment again. Its body is idempotent. 🔴
// RENUMBER IT WITH THE FILE if the migration is renumbered at merge.
const chiefProposalsMigrationVersion = 100

// pluginHandoffsMigrationVersion is plugin_handoffs' migration (a viewer
// plugin's one-time hand-off codes, internal/plugins/handoffs.go), owned and
// under the same row-level security; same treatment again. Its body is
// idempotent. 🔴 RENUMBER IT WITH THE FILE if the migration is renumbered at
// merge.
const pluginHandoffsMigrationVersion = 104

// routingRulesMigrationVersion is routing_rules', chief_turn_usage's and
// plugin_message_handling's migration (the chief's routing rules,
// internal/plugins/rules.go, and its token telemetry, internal/chiefusage),
// owned and under the same row-level security; same treatment again, re-applied
// when routing_rules exists (the one migration creates all three). Its body is
// idempotent. 🔴 RENUMBER IT WITH THE FILE if the migration is renumbered at
// merge.
const routingRulesMigrationVersion = 107

// ccAccountUsageMigrationVersion is cc_account_usage's migration (each pooled
// Claude account's latest utilization, internal/ccusage), owned and under the
// same row-level security; same treatment again. Its body is idempotent. 🔴
// RENUMBER IT WITH THE FILE if the migration is renumbered at merge.
const ccAccountUsageMigrationVersion = 108

// askAttemptsMigrationVersion is ask_attempts' migration (the answer-attempt
// log, internal/askattempt), owned and under the same row-level security;
// same treatment again. Its body is idempotent. 🔴 RENUMBER IT WITH THE FILE
// if the migration is renumbered at merge.
const askAttemptsMigrationVersion = 113

// pagesMigrationVersion is the shareable pages' migration (pages,
// page_versions, page_links and page_responses, internal/pages), owned and
// under the same row-level security; same treatment again, re-applied when
// pages exists (the one migration creates all four). Its body is idempotent.
// 🔴 RENUMBER IT WITH THE FILE if the migration is renumbered at merge.
const pagesMigrationVersion = 116

// officerBackendMigrationVersion is the built-in officer backend's migration
// (officer_types, officer_defs, officer_items and officer_schedules,
// internal/officers/builtin), owned and under the same row-level security;
// same treatment again, re-applied when officer_types exists (the one
// migration creates all four). Its body is idempotent. 🔴 RENUMBER IT WITH
// THE FILE if the migration is renumbered at merge.
const officerBackendMigrationVersion = 118

// officerPRLoopsMigrationVersion is 0119: officer_pr_loops (a draft officer's
// review-loop announcements, internal/officers prloops.go), owned and under
// the same row-level security; same treatment again. Its body is idempotent.
// 🔴 RENUMBER IT WITH THE FILE if the migration is renumbered at merge.
const officerPRLoopsMigrationVersion = 119

// outboundDraftsMigrationVersion is 0121: outbound drafts on
// plugin_reply_drafts (internal/plugins outbound.go). It owns no table, but
// it RE-CREATES 0016's replyable trigger with WHEN (NEW.message_id IS NOT
// NULL); RLSOn re-applies 0016 (the unconditional trigger), so it re-applies
// this file after it, or every outbound draft would be refused after an
// --rls-on. Keyed on the column it adds. Its body is idempotent.
// 🔴 RENUMBER IT WITH THE FILE if the migration is renumbered at merge.
const outboundDraftsMigrationVersion = 121

// pairRequestsMigrationVersion is 0122: plugin_pair_requests (plugin
// pairing, internal/plugins pairing.go), owned and under the same row-level
// security; same treatment again. Its body is idempotent.
// 🔴 RENUMBER IT WITH THE FILE if the migration is renumbered at merge.
const pairRequestsMigrationVersion = 122

// officerHostSpawnsMigrationVersion is 0125: officer_host_spawns (a host
// officer's spawned sessions, internal/officers hostspawns.go), owned and
// under the same row-level security; same treatment again. Its body is
// idempotent. 🔴 RENUMBER IT WITH THE FILE if the migration is renumbered at
// merge.
const officerHostSpawnsMigrationVersion = 125

// teamAccessMigrationVersion is 0127: the team access core (the four team
// policies on the share-class tables). It re-applies AFTER the owned-table migrations
// above, which re-create owner_isolation on those tables; its body drops it
// again. Applied only on a schema that has it (muster_team_ids exists).
// 🔴 RENUMBER IT WITH THE FILE if the migration is renumbered at merge.
const teamAccessMigrationVersion = 127

// agentSecretsMigrationVersion is 0128: agent_secrets (an agent's
// credentials, apart from its row; internal/agents secrets.go), owned and
// under the same row-level security; same treatment again. Its body is
// idempotent: the backfill fills only what a row lacks.
// 🔴 RENUMBER IT WITH THE FILE when the migration is renumbered at merge.
const agentSecretsMigrationVersion = 128

// teamAgentsMigrationVersion is 0131: agents joins 0127's shared class, and a
// team owner's agent keeps no credential in its row (muster_owner_is_team,
// agents_team_no_secret). It re-applies AFTER 0007, which re-creates
// owner_isolation on agents; its body drops it again. Applied only on a schema
// that has it. Idempotent.
// 🔴 RENUMBER IT WITH THE FILE when the migration is renumbered at merge.
const teamAgentsMigrationVersion = 131

// teamOfficersMigrationVersion is 0130: team officers (phase 3 of team
// sharing) — a host spawn's team lend (officer_host_spawns.shared_team_id,
// its team_lent_read policy and lend_target trigger) and who caused a draft.
// Re-applied after 0125 (which re-creates owner_isolation on
// officer_host_spawns and leaves team_lent_read alone), keyed on the column it
// adds. Its body is idempotent.
// 🔴 RENUMBER IT WITH THE FILE if the migration is renumbered at merge.
const teamOfficersMigrationVersion = 130

// officerContactsMigrationVersion is 0132: officer_contacts and
// officer_contact_events (a builtin officer's people and their engagement,
// internal/officers/builtin contacts.go), owned and under the same row-level
// security; same treatment again. It also widens 0121's outbound-draft
// constraints and re-creates 0121's conditional replyable trigger, so once it
// is applied RLSOn re-applies IT instead of 0121 (whose narrower constraints
// would refuse the widened rows). Its body is idempotent.
// 🔴 RENUMBER IT WITH THE FILE if the migration is renumbered at merge.
const officerContactsMigrationVersion = 132

// draftProjectMigrationVersion is 0198: plugin_reply_drafts.project, which
// restates 0132's plugin_reply_drafts_outbound_immutable with project in its
// list (the project is write-once). RLSOn re-applies 0132, whose own body of
// that function names no project, so it re-applies THIS file after it (by
// version) whenever the column exists — or an RLS cycle would silently make
// the project changeable again. Its body is idempotent.
// 🔴 RENUMBER IT WITH THE FILE if the migration is renumbered at merge.
const draftProjectMigrationVersion = 198

// teamHostsMigrationVersion is 0133: phase 2b of team sharing (team hosts) —
// team_members.notify, mirror_tokens.rotate_at and officer_host_spawns'
// team_owner_read policy. Re-applied after 0125 and 0130 (which re-create
// officer_host_spawns' other policies and leave team_owner_read alone), keyed
// on the column it adds. Its body is idempotent.
// 🔴 RENUMBER IT WITH THE FILE if the migration is renumbered at merge.
const teamHostsMigrationVersion = 133

// officerPublicBranchesMigrationVersion is 0138: officer_public_branches (a
// draft officer's branches in public repositories and the item each is for,
// internal/officers public_branches.go), owned and under row-level security
// in officer_pr_loops' share class; same treatment again. Its body is
// idempotent.
// 🔴 RENUMBER IT WITH THE FILE if the migration is renumbered at merge.
const officerPublicBranchesMigrationVersion = 138

// pluginChiefInstructionsMigrationVersion is 0141: plugin_chief_instructions
// (a plugin's one instruction section for its owner's chief,
// internal/plugins chief_instructions.go), owned and under row-level security,
// personal; same treatment again. Its body is idempotent.
// 🔴 RENUMBER IT WITH THE FILE if the migration is renumbered at merge.
const pluginChiefInstructionsMigrationVersion = 141

// chiefSessionLLMUsageMigrationVersion is 0144: chief_session_llm_usage and
// chief_session_llm_reservations (what the chief's OpenRouter sessions spend
// and hold in flight, internal/chiefusage sessionllm.go), owned and under the
// same row-level security; same treatment again, re-applied when
// chief_session_llm_usage exists (the one migration creates both). Its body is
// idempotent (the append-only trigger is re-created).
// 🔴 RENUMBER IT WITH THE FILE if the migration is renumbered at merge.
const chiefSessionLLMUsageMigrationVersion = 144

// fleetOwnerMarksMigrationVersion is 0147: fleet_owner_marks (the fleet
// digest's marks, internal/fleet), owned and under the same row-level
// security; same treatment again. Its body is idempotent.
// 🔴 RENUMBER IT WITH THE FILE if the migration is renumbered at merge.
const fleetOwnerMarksMigrationVersion = 147

// officerConnectorBlocksMigrationVersion is 0148: officer_connector_blocks (an
// officer's items blocked on a pending connector grant, internal/officers
// connector_blocks.go), owned and under row-level security in
// officer_pr_loops' share class; same treatment again. Its body is
// idempotent.
// 🔴 RENUMBER IT WITH THE FILE if the migration is renumbered at merge.
const officerConnectorBlocksMigrationVersion = 148

// officerSeenMigrationVersion is 0156: officer_seen (when each person last
// looked at each officer's page, internal/officers/builtin seen.go), owned
// and under the same row-level security, personal; same treatment again. Its
// body is idempotent.
// 🔴 RENUMBER IT WITH THE FILE if the migration is renumbered at merge.
const officerSeenMigrationVersion = 156

// officerCapRaisesMigrationVersion is 0157: officer_cap_raises (an owner's
// raise of a builtin officer's daily budget for one UTC day,
// internal/officers/builtin cap_raise.go), owned and under the same row-level
// security, personal; same treatment again. Its body is idempotent.
// 🔴 RENUMBER IT WITH THE FILE if the migration is renumbered at merge.
const officerCapRaisesMigrationVersion = 157

// fleetActionsMigrationVersion is 0158: fleet_actions (the retired fleet
// proposals' action log), owned and under the same row-level security; same
// treatment again. 0227 drops the table, so this re-applies only on a schema
// where it exists — one rolled back past 0227 with the table re-created by
// 0227's recipe. Its body is idempotent (the append-only trigger and the send
// queue's one-origin rule are re-created; 0177, re-applied after it, widens
// that rule back to session_wake_id).
// 🔴 RENUMBER IT WITH THE FILE if the migration is renumbered at merge.
const fleetActionsMigrationVersion = 158

// sessionWakesMigrationVersion is 0177: session_wakes (the lines owed to a
// mirrored session for its owner's decisions, internal/sessionwake), owned and
// under the same row-level security, personal; same treatment again. Its body
// is idempotent (the send queue's one-origin rule is re-created, widened).
// 🔴 RENUMBER IT WITH THE FILE if the migration is renumbered at merge.
const sessionWakesMigrationVersion = 177

// managedSessionsMigrationVersion is 0272: managed_sessions and managed_rounds
// (the sessions an owner asked their chief to keep going, internal/managed),
// owned and under the same row-level security, personal; same treatment again.
// Its body is idempotent, and re-applied after 0177 it widens the send queue's
// one-origin rule back to managed_round_id.
// 🔴 RENUMBER IT WITH THE FILE if the migration is renumbered at merge.
const managedSessionsMigrationVersion = 272

// agentSleepMigrationVersion is 0274: agent_wake_queue (what waits for a
// sleeping agent to be up, or for a slot: internal/api agent_wake.go), owned
// and under the same row-level security, personal; same treatment again. Its
// body is idempotent.
// 🔴 RENUMBER IT WITH THE FILE if the migration is renumbered at merge.
const agentSleepMigrationVersion = 274

// outboundMediaTenMigrationVersion is 0195: plugin_reply_drafts_outbound_shape
// with its media bound widened to 10.
//
// 🔴 RLSOn RE-APPLIES 0132 (officer contacts), whose body re-creates that
// constraint with the OLD bound of 4. Re-applying 0195 after it is not enough:
// once any outbound draft carries more than 4 media, 0132's ADD CONSTRAINT
// fails validation and the whole --rls-on stops there. 0132 cannot be skipped
// the way 0121 is (it also re-enables row-level security on the contact
// tables), so on a schema that recorded 0195 RLSOn re-applies 0132 with its
// bound widened (rlsOnSQL), and then 0195 itself. Its body is idempotent.
// 🔴 RENUMBER IT WITH THE FILE if the migration is renumbered at merge.
const outboundMediaTenMigrationVersion = 195

// outboundShapeMediaBound0132 and outboundShapeMediaBound0195 are the one line
// of plugin_reply_drafts_outbound_shape that 0195 changed.
const (
	outboundShapeMediaBound0132 = "AND cardinality(media_refs) <= 4\n"
	outboundShapeMediaBound0195 = "AND cardinality(media_refs) <= 10\n"
)

// taskDeliveryScopeMigrationVersion is 0217: api_tokens_scope_check widened
// to 'task-delivery'.
//
// 🔴 RLSOn RE-APPLIES 0199 (content sets), whose body re-creates that CHECK
// with the five scopes before 0217. Re-applied as written it would narrow
// the CHECK again — and once any task-delivery key exists, its ADD
// CONSTRAINT fails validation and the whole --rls-on stops there. So on a
// schema that recorded 0217, RLSOn re-applies 0199 with its scope list
// widened to 0217's (rlsOnSQL), as it does 0132's media bound for 0195.
// 🔴 RENUMBER IT WITH THE FILE if the migration is renumbered at merge.
const taskDeliveryScopeMigrationVersion = 217

// ownerAsksScopeMigrationVersion is 0226: api_tokens_scope_check widened
// again, to 'owner-asks'. The same hazard as 0217's: on a schema that
// recorded 0226, RLSOn re-applies 0199 with its scope list widened to
// 0226's, or an rls-off/rls-on round trip drops owner-asks from the CHECK
// (and fails validation once such a key exists).
// 🔴 RENUMBER IT WITH THE FILE if the migration is renumbered at merge.
const ownerAsksScopeMigrationVersion = 226

// officerRelayScopeMigrationVersion is 0232: api_tokens_scope_check widened
// again, to 'officer-relay'. The same hazard as 0217's and 0226's: on a
// schema that recorded 0232, RLSOn re-applies 0199 with its scope list
// widened to 0232's, or an rls-off/rls-on round trip drops officer-relay
// from the CHECK (and fails validation once such a key exists).
// 🔴 RENUMBER IT WITH THE FILE if the migration is renumbered at merge.
const officerRelayScopeMigrationVersion = 232

// officerItemsReadScopeMigrationVersion is 0250: api_tokens_scope_check
// widened again, to 'officer-items-read'. The same hazard as 0217's, 0226's
// and 0232's: on a schema that recorded 0250, RLSOn re-applies 0199 with its
// scope list widened to 0250's, or an rls-off/rls-on round trip drops
// officer-items-read from the CHECK (and fails validation once such a key
// exists).
// 🔴 RENUMBER IT WITH THE FILE if the migration is renumbered at merge.
const officerItemsReadScopeMigrationVersion = 250

// errorReportScopeMigrationVersion is 0259: api_tokens_scope_check widened
// again, to 'error-report' (the error log's intake key, docs/errors.md). The
// same hazard as 0250's: on a schema that recorded 0259, RLSOn re-applies
// 0199 with its scope list widened to 0259's.
// 🔴 RENUMBER IT WITH THE FILE if the migration is renumbered at merge.
const errorReportScopeMigrationVersion = 259

// apiTokenScopes0199, apiTokenScopes0217, apiTokenScopes0226,
// apiTokenScopes0232, apiTokenScopes0250 and apiTokenScopes0259 are the scope
// list of api_tokens_scope_check as 0199 writes it and as 0217, 0226, 0232,
// 0250 and 0259 widened it.
const (
	apiTokenScopes0199 = "CHECK (scope IN ('full', 'summary', 'agent-create', 'account-usage', 'content-sets'));"
	apiTokenScopes0217 = "CHECK (scope IN ('full', 'summary', 'agent-create', 'account-usage', 'content-sets', 'task-delivery'));"
	apiTokenScopes0226 = "CHECK (scope IN ('full', 'summary', 'agent-create', 'account-usage', 'content-sets', 'task-delivery', 'owner-asks'));"
	apiTokenScopes0232 = "CHECK (scope IN ('full', 'summary', 'agent-create', 'account-usage', 'content-sets', 'task-delivery', 'owner-asks', 'officer-relay'));"
	apiTokenScopes0250 = "CHECK (scope IN ('full', 'summary', 'agent-create', 'account-usage', 'content-sets', 'task-delivery', 'owner-asks', 'officer-relay', 'officer-items-read'));"
	apiTokenScopes0259 = "CHECK (scope IN ('full', 'summary', 'agent-create', 'account-usage', 'content-sets', 'task-delivery', 'owner-asks', 'officer-relay', 'officer-items-read', 'error-report'));"
)

// sessionToolsMigrationVersion is 0267: a decision, an item or a route may come from
// a session of any runtime. The same hazard as 0250's: RLSOn re-applies 0043, whose
// connector_grants_decided_via_check takes a Claude Code session id only, and which
// would fail on a grant an opencode or Codex session decided. On a schema that
// recorded 0267 its pattern is 0267's.
// 🔴 RENUMBER IT WITH THE FILE if the migration is renumbered at merge.
const sessionToolsMigrationVersion = 267

const (
	decidedViaSession0043 = `            AND decided_via_session ~ '^[0-9A-Za-z][0-9A-Za-z_-]{0,63}$'`
	decidedViaSession0267 = `            AND decided_via_session ~ '^([0-9A-Za-z][0-9A-Za-z_-]{0,63}|opencode:[0-9A-Za-z][0-9A-Za-z_-]{0,127}|codex:[0-9A-Za-z][0-9A-Za-z_-]{0,127})$'`
)

// sessionWakesRouteClosedMigrationVersion is 0282: a step-up card closed with its
// route (session_wakes.decision 'route_closed'). The same hazard as 0250's: RLSOn
// re-applies 0273, whose session_wakes_subject takes no route_closed wake, and
// which would fail on one already stored. On a schema that recorded 0282 the two
// clauses it widened are 0282's.
// 🔴 RENUMBER IT WITH THE FILE if the migration is renumbered at merge.
const sessionWakesRouteClosedMigrationVersion = 282

const (
	wakeDraftDecisions0273 = `AND decision NOT IN ('', 'plugin_refused') AND officer_item_id IS NULL)`
	wakeDraftDecisions0282 = `AND decision NOT IN ('', 'plugin_refused', 'route_closed') AND officer_item_id IS NULL)`
	wakeStepUp0273         = "'settled_approved', 'settled_rejected')\n        AND component <> '' AND route_id = ''\n"
	wakeStepUp0282         = "'settled_approved', 'settled_rejected', 'route_closed')\n        AND component <> '' AND (route_id = '') = (decision <> 'route_closed')\n"
)

// rlsOnSQL is migration m's body as RLSOn re-applies it: as written, except
// 0273's on a schema that recorded 0282 (sessionWakesRouteClosedMigrationVersion),
// 0043's on a schema that recorded 0267 (sessionToolsMigrationVersion),
// 0132's on a schema that recorded 0195, whose media bound is widened to
// 0195's (outboundMediaTenMigrationVersion), and 0199's on a schema that
// recorded 0217, whose token scope list is widened to the widest list the
// schema recorded (0217's, 0226's, 0232's, 0250's or 0259's). Each replacement must happen exactly
// once, or RLSOn refuses rather than guess.
func rlsOnSQL(m migration, widened, taskDelivery, ownerAsks, officerRelay, officerItemsRead, errorReport, sessionTools, routeClosed bool) (string, error) {
	if m.version == landerMigrationVersion && routeClosed {
		if a, b := strings.Count(m.sql, wakeDraftDecisions0273), strings.Count(m.sql, wakeStepUp0273); a != 1 || b != 1 {
			return "", fmt.Errorf("rls on: %s carries its session wake clauses %d and %d times, not once each: cannot widen them to 0282's", m.name, a, b)
		}
		return strings.NewReplacer(wakeDraftDecisions0273, wakeDraftDecisions0282, wakeStepUp0273, wakeStepUp0282).Replace(m.sql), nil
	}
	if m.version == standingGrantsMigrationVersion && sessionTools {
		if n := strings.Count(m.sql, decidedViaSession0043); n != 1 {
			return "", fmt.Errorf("rls on: %s carries its deciding session's pattern %d times, not once: cannot widen it to 0267's", m.name, n)
		}
		return strings.Replace(m.sql, decidedViaSession0043, decidedViaSession0267, 1), nil
	}
	if m.version == contentSetsMigrationVersion && (taskDelivery || ownerAsks || officerRelay || officerItemsRead || errorReport) {
		to, which := apiTokenScopes0217, "0217's"
		switch {
		case errorReport:
			to, which = apiTokenScopes0259, "0259's"
		case officerItemsRead:
			to, which = apiTokenScopes0250, "0250's"
		case officerRelay:
			to, which = apiTokenScopes0232, "0232's"
		case ownerAsks:
			to, which = apiTokenScopes0226, "0226's"
		}
		if n := strings.Count(m.sql, apiTokenScopes0199); n != 1 {
			return "", fmt.Errorf("rls on: %s carries its token scope list %d times, not once: cannot widen it to %s", m.name, n, which)
		}
		return strings.Replace(m.sql, apiTokenScopes0199, to, 1), nil
	}
	if m.version != officerContactsMigrationVersion || !widened {
		return m.sql, nil
	}
	if n := strings.Count(m.sql, outboundShapeMediaBound0132); n != 1 {
		return "", fmt.Errorf("rls on: %s carries its outbound media bound %d times, not once: cannot widen it to 0195's", m.name, n)
	}
	return strings.Replace(m.sql, outboundShapeMediaBound0132, outboundShapeMediaBound0195, 1), nil
}

// contentSetsMigrationVersion is 0199: plugin_content_sets and
// plugin_content_entries (approved content sets, internal/plugins
// content_sets.go), owned and under row-level security in plugin_messages'
// share class; same treatment again, re-applied when plugin_content_sets
// exists (the one migration creates both). Its body is idempotent.
// 🔴 RENUMBER IT WITH THE FILE if the migration is renumbered at merge.
const contentSetsMigrationVersion = 199

// officerChatCardsMigrationVersion is 0160: officer_chat_cards (the confirm
// cards an officer asks for in a person's chat with it, internal/officers/
// builtin chat_cards.go), owned and under the same row-level security,
// personal; same treatment again. Its body is idempotent.
// 🔴 RENUMBER IT WITH THE FILE if the migration is renumbered at merge.
const officerChatCardsMigrationVersion = 160

// morningReportsMigrationVersion is 0161: morning_reports (one morning report
// per owner per day, internal/morning), owned and under the same row-level
// security; same treatment again. Its body is idempotent.
// 🔴 RENUMBER IT WITH THE FILE if the migration is renumbered at merge.
const morningReportsMigrationVersion = 161

// pageAssetsMigrationVersion is 0164: page_assets and page_version_assets (a
// page's author images and video, and which versions refer to them,
// internal/pages asset.go), owned and under the same row-level security in
// the page tables' share class; same treatment again, re-applied when
// page_assets exists (the one migration creates both). Its body is
// idempotent.
// 🔴 RENUMBER IT WITH THE FILE if the migration is renumbered at merge.
const pageAssetsMigrationVersion = 164

// teamPagesMigrationVersion is 0165: a team's pages, readable by its members
// (the four pages tables' team policies, their guards and owner_fixed, and
// 0164's two asset tables', which follow the page). It re-applies AFTER 0116
// and 0164, which re-create owner_isolation on those tables; its body drops
// it again. Applied only on a schema that has it
// (muster_page_manager exists). Idempotent.
// 🔴 RENUMBER IT WITH THE FILE if the migration is renumbered at merge.
const teamPagesMigrationVersion = 165

// hostJobsMigrationVersion is 0166: host_jobs and host_job_runs (scheduled
// host jobs, internal/hostjobs), owned and under the same row-level
// security, personal; same treatment again. Its body is idempotent.
// 🔴 RENUMBER IT WITH THE FILE if the migration is renumbered at merge.
const hostJobsMigrationVersion = 166

// landerMigrationVersion is 0273: the Lander's seven tables (internal/lander),
// owned and under the same row-level security, personal; same treatment
// again. Its body is idempotent, and it restates the session wakes' checks,
// which it widens: it must be re-applied after 0177.
// 🔴 RENUMBER IT WITH THE FILE if the migration is renumbered at merge.
const landerMigrationVersion = 273

// officerPRQueueMigrationVersion is 0169: officer_pr_queue (a draft officer's
// creates the open cap held back, internal/officers pr_queue.go), owned and
// under row-level security in officer_pr_loops' share class; same treatment
// again. Its body is idempotent.
// 🔴 RENUMBER IT WITH THE FILE if the migration is renumbered at merge.
const officerPRQueueMigrationVersion = 169

// officerAutoRestartsMigrationVersion is 0170: officer_auto_restarts (the
// wake loop's bounded auto-restart, internal/officers autorestart.go), owned
// and under the same row-level security, personal; same treatment again. Its
// body is idempotent.
// 🔴 RENUMBER IT WITH THE FILE if the migration is renumbered at merge.
const officerAutoRestartsMigrationVersion = 170

// pluginServerScopeMigrationVersion is 0172: plugin_server_users and
// plugin_server_tasks (server-installed app plugins, internal/plugins
// server.go), owned and under the same row-level security, personal (not in
// 0127's team list); same treatment again. Its body is idempotent, and every
// constraint it adds is guarded, so the re-application narrows nothing.
// 🔴 RENUMBER IT WITH THE FILE if the migration is renumbered at merge.
const pluginServerScopeMigrationVersion = 172

// officerTaskHandoffsMigrationVersion is 0208: officer_task_handoffs (a
// builtin officer's tasks handed to its owner's chief, internal/officers/
// builtin handoffs.go), owned and under the same row-level security,
// personal; same treatment again. Its body is idempotent.
// 🔴 RENUMBER IT WITH THE FILE if the migration is renumbered at merge.
const officerTaskHandoffsMigrationVersion = 208

// pluginReadbacksMigrationVersion is 0210: plugin_readbacks (an officer's
// read-back requests to its bound plugin, internal/plugins readbacks.go),
// owned and under the same row-level security, personal; same treatment
// again. Its body is idempotent.
// 🔴 RENUMBER IT WITH THE FILE if the migration is renumbered at merge.
const pluginReadbacksMigrationVersion = 210

// sessionSharesMigrationVersion is 0211: session_shares (a mirrored
// session's share links, internal/sessionshare), owned and under the same
// row-level security, personal; same treatment again. Its body is idempotent.
// 🔴 RENUMBER IT WITH THE FILE if the migration is renumbered at merge.
const sessionSharesMigrationVersion = 211

// guestAccountsMigrationVersion is 0212: guest accounts and full-access
// session links (users.kind 'guest', the grant policies on session_shares
// and attention_asks, and the guest_none restrictive policies).
// Its body is idempotent; re-applied after 0007 and 0127 re-create the
// policies it sits beside. 🔴 RENUMBER IT WITH THE FILE at merge.
const guestAccountsMigrationVersion = 212

// contentTemplatesMigrationVersion is 0214: plugin_content_templates and
// plugin_content_template_uses (approved message templates, internal/plugins
// content_templates.go), owned and under row-level security in
// plugin_content_sets' share class; same treatment again, re-applied when
// plugin_content_templates exists (the one migration creates both). Its body
// is idempotent.
// 🔴 RENUMBER IT WITH THE FILE if the migration is renumbered at merge.
const contentTemplatesMigrationVersion = 214

// previewChatMigrationVersion is 0228: chat inside a preview's owned tables
// (preview_chat_tokens, preview_chat_closed, preview_chats,
// preview_chat_messages, preview_chat_llm_usage,
// and chief_session_llm_reservations.preview_id; internal/previewchat), under the same
// row-level security, personal; same treatment again, re-applied when
// preview_chats exists (the one migration creates them all). Its body is
// idempotent. 🔴 RENUMBER IT WITH THE FILE if the migration is renumbered at
// merge.
const previewChatMigrationVersion = 228

// asksWaitDoneMigrationVersion is 0243: asks_wait_done (a waiting window's
// Done on the Asks page, internal/waitdone), owned and under the same
// row-level security, personal; same treatment again. Its body is
// idempotent. 🔴 RENUMBER IT WITH THE FILE if the migration is renumbered at
// merge.
const asksWaitDoneMigrationVersion = 243

// contentPoliciesMigrationVersion is 0246: plugin_content_policies (an
// owner's auto-approval policies for content sets, internal/plugins
// content_policies.go), owned and under the same row-level security,
// personal; same treatment again. Its body is idempotent.
// 🔴 RENUMBER IT WITH THE FILE if the migration is renumbered at merge.
const contentPoliciesMigrationVersion = 246

// pluginPostMetricsMigrationVersion is 0248: plugin_post_metrics (engagement
// snapshots of sent posts, read by the plugin that sent them, internal/plugins
// post_metrics.go), owned and under the same row-level security, personal;
// same treatment again. Its body is idempotent. (0247, the post_metrics
// capability, owns no table and is never re-applied: a re-application would
// narrow a later capability CHECK.)
// 🔴 RENUMBER IT WITH THE FILE if the migration is renumbered at merge.
const pluginPostMetricsMigrationVersion = 248

// kpiBaselinesMigrationVersion is 0252: officer_kpi_baselines (an officer's
// frozen KPI baselines, internal/officers/metrics scoreboard.go), owned and
// under the same row-level security, personal; same treatment again. Its
// body is idempotent.
// 🔴 RENUMBER IT WITH THE FILE if the migration is renumbered at merge.
const kpiBaselinesMigrationVersion = 252

// pushLogMigrationVersion is 0255: push_log (one row per push sent to a
// person, internal/push ledger.go), owned and under the same row-level
// security, personal; same treatment again. Its body is idempotent (the
// attention_asks columns it adds too).
// 🔴 RENUMBER IT WITH THE FILE if the migration is renumbered at merge.
const pushLogMigrationVersion = 255

// codexContainersMigrationVersion is 0269: codex_llm_requests (what a container's Codex
// spends), under the same row-level security, so RLSOn re-applies its body when the table
// exists. Its body also states chat_sessions' runtime CHECK again, which is idempotent.
const codexContainersMigrationVersion = 269

// RLSOn re-applies migration 0007's body (it is idempotent): RLS enabled and
// forced on every owned table, the policies, owner_id defaulting to the
// principal, the role and its grants — and 0008's for mirror_tokens when that
// table exists. It undoes RLSOff.
func RLSOn(ctx context.Context, pool *pgxpool.Pool) error {
	ms, err := loadMigrations()
	if err != nil {
		return err
	}
	ctx = asMigrator(ctx)
	var hasMirrorTokens, hasUserCredentials, hasFlowJobs, hasPushSubscriptions, hasFlowRequests, hasPlugins, hasPluginReplies, hasPins, hasRecents, hasSendQueue, hasAgentFocus, hasSessionRoutes, hasAgentFocusHistory, hasUploads, hasAttentionAsks, hasJobs, hasDevices, hasStandingGrants, hasSuggestPreferences, hasSuggestUsage, hasPluginThreads, hasSessionPRs, hasMailResumes, hasDeviceChallenges, hasChiefPreferences, hasChiefNudges, hasCCAccountFailovers, hasTaskRefWrites, hasSessionEpisodes, hasOfficerLLMUsage, hasOfficerJudgementSessions, hasSessionTags, hasAsks, hasHostDispatches, hasNotifyPreferences, hasChiefProposals, hasPluginHandoffs, hasRoutingRules, hasCCAccountUsage, hasAskAttempts, hasPages, hasOfficerBackend, hasOfficerPRLoops, hasOutboundDrafts, hasPairRequests, hasOfficerHostSpawns, hasTeamAccess, hasAgentSecrets, hasTeamAgents, hasTeamOfficers, hasOfficerContacts, hasTeamHosts, hasOfficerPublicBranches, hasPluginChiefInstructions, hasChiefSessionLLMUsage, hasFleetOwnerMarks, hasOfficerConnectorBlocks, hasOfficerSeen, hasOfficerCapRaises, hasFleetActions, hasOfficerChatCards, hasMorningReports, hasPageAssets, hasTeamPages, hasHostJobs, hasOfficerPRQueue, hasOfficerAutoRestarts, hasPluginServerUsers, hasSessionWakes, hasOutboundMediaTen, hasDraftProject, hasContentSets, hasOfficerTaskHandoffs, hasPluginReadbacks, hasSessionShares, hasGuestAccounts, hasContentTemplates, hasPreviewChat, hasAsksWaitDone, hasContentPolicies, hasPluginPostMetrics, hasKPIBaselines, hasPushLog, hasCodexContainers, hasLander, hasTaskDeliveryScope, hasOwnerAsksScope, hasOfficerRelayScope, hasOfficerItemsReadScope, hasErrorReportScope, hasSessionTools, hasManagedSessions, hasAgentWakeQueue, hasWakeRouteClosed bool
	if err := pool.QueryRow(ctx, `SELECT to_regclass('public.mirror_tokens') IS NOT NULL,
		to_regclass('public.user_credentials') IS NOT NULL,
		to_regclass('public.flow_jobs') IS NOT NULL,
		to_regclass('public.push_subscriptions') IS NOT NULL,
		to_regclass('public.flow_requests') IS NOT NULL,
		to_regclass('public.plugins') IS NOT NULL,
		to_regclass('public.plugin_reply_drafts') IS NOT NULL,
		to_regclass('public.pins') IS NOT NULL,
		to_regclass('public.recents') IS NOT NULL,
		to_regclass('public.send_queue') IS NOT NULL,
		to_regclass('public.agent_focus') IS NOT NULL,
		to_regclass('public.session_routes') IS NOT NULL,
		to_regclass('public.agent_focus_history') IS NOT NULL,
		to_regclass('public.uploads') IS NOT NULL,
		to_regclass('public.attention_asks') IS NOT NULL,
		to_regclass('public.jobs') IS NOT NULL,
		to_regclass('public.devices') IS NOT NULL,
		to_regclass('public.connector_standing_grants') IS NOT NULL,
		to_regclass('public.suggest_preferences') IS NOT NULL,
		to_regclass('public.suggest_usage') IS NOT NULL,
		to_regclass('public.plugin_threads') IS NOT NULL,
		to_regclass('public.session_prs') IS NOT NULL,
		to_regclass('public.mail_resumes') IS NOT NULL,
		to_regclass('public.device_challenges') IS NOT NULL,
		to_regclass('public.chief_preferences') IS NOT NULL,
		to_regclass('public.chief_nudges') IS NOT NULL,
		to_regclass('public.cc_account_failovers') IS NOT NULL,
		to_regclass('public.task_ref_writes') IS NOT NULL,
		to_regclass('public.session_episodes') IS NOT NULL,
		to_regclass('public.officer_llm_usage') IS NOT NULL,
		to_regclass('public.officer_judgement_sessions') IS NOT NULL,
		to_regclass('public.session_tags') IS NOT NULL,
		to_regclass('public.asks') IS NOT NULL,
		to_regclass('public.host_dispatches') IS NOT NULL,
		to_regclass('public.notify_preferences') IS NOT NULL,
		to_regclass('public.chief_proposals') IS NOT NULL,
		to_regclass('public.plugin_handoffs') IS NOT NULL,
		to_regclass('public.routing_rules') IS NOT NULL,
		to_regclass('public.cc_account_usage') IS NOT NULL,
		to_regclass('public.ask_attempts') IS NOT NULL,
		to_regclass('public.pages') IS NOT NULL,
		to_regclass('public.officer_types') IS NOT NULL,
		to_regclass('public.officer_pr_loops') IS NOT NULL,
		EXISTS (SELECT 1 FROM information_schema.columns WHERE table_schema = 'public'
			AND table_name = 'plugin_reply_drafts' AND column_name = 'media_refs'),
		to_regclass('public.plugin_pair_requests') IS NOT NULL,
		to_regclass('public.officer_host_spawns') IS NOT NULL,
		to_regprocedure('public.muster_team_ids(integer)') IS NOT NULL,
		to_regclass('public.agent_secrets') IS NOT NULL,
		to_regprocedure('public.muster_agents_team_no_secret()') IS NOT NULL,
		EXISTS (SELECT 1 FROM information_schema.columns WHERE table_schema = 'public'
			AND table_name = 'officer_host_spawns' AND column_name = 'shared_team_id'),
		to_regclass('public.officer_contacts') IS NOT NULL,
		EXISTS (SELECT 1 FROM information_schema.columns WHERE table_schema = 'public'
			AND table_name = 'team_members' AND column_name = 'notify'),
		to_regclass('public.officer_public_branches') IS NOT NULL,
		to_regclass('public.plugin_chief_instructions') IS NOT NULL,
		to_regclass('public.chief_session_llm_usage') IS NOT NULL,
		to_regclass('public.fleet_owner_marks') IS NOT NULL,
		to_regclass('public.officer_connector_blocks') IS NOT NULL,
		to_regclass('public.officer_seen') IS NOT NULL,
		to_regclass('public.officer_cap_raises') IS NOT NULL,
		to_regclass('public.fleet_actions') IS NOT NULL,
		to_regclass('public.officer_chat_cards') IS NOT NULL,
		to_regclass('public.morning_reports') IS NOT NULL,
		to_regclass('public.page_assets') IS NOT NULL,
		to_regprocedure('public.muster_page_manager(bigint,bigint)') IS NOT NULL,
		to_regclass('public.host_jobs') IS NOT NULL,
		to_regclass('public.officer_pr_queue') IS NOT NULL,
		to_regclass('public.officer_auto_restarts') IS NOT NULL,
		to_regclass('public.plugin_server_users') IS NOT NULL,
		to_regclass('public.session_wakes') IS NOT NULL,
		EXISTS (SELECT 1 FROM schema_migrations WHERE version = $1),
		EXISTS (SELECT 1 FROM information_schema.columns WHERE table_schema = 'public'
			AND table_name = 'plugin_reply_drafts' AND column_name = 'project'),
		to_regclass('public.plugin_content_sets') IS NOT NULL,
		to_regclass('public.officer_task_handoffs') IS NOT NULL,
		to_regclass('public.plugin_readbacks') IS NOT NULL,
		to_regclass('public.session_shares') IS NOT NULL,
		to_regprocedure('public.muster_is_guest()') IS NOT NULL,
		to_regclass('public.plugin_content_templates') IS NOT NULL,
		to_regclass('public.preview_chats') IS NOT NULL,
		to_regclass('public.asks_wait_done') IS NOT NULL,
		to_regclass('public.plugin_content_policies') IS NOT NULL,
		to_regclass('public.plugin_post_metrics') IS NOT NULL,
		to_regclass('public.officer_kpi_baselines') IS NOT NULL,
		to_regclass('public.push_log') IS NOT NULL,
		to_regclass('public.codex_llm_requests') IS NOT NULL,
		to_regclass('public.lander_state') IS NOT NULL,
		EXISTS (SELECT 1 FROM schema_migrations WHERE version = $2),
		EXISTS (SELECT 1 FROM schema_migrations WHERE version = $3),
		EXISTS (SELECT 1 FROM schema_migrations WHERE version = $4),
		EXISTS (SELECT 1 FROM schema_migrations WHERE version = $5),
		EXISTS (SELECT 1 FROM schema_migrations WHERE version = $6),
		EXISTS (SELECT 1 FROM schema_migrations WHERE version = $7),
		to_regclass('public.managed_sessions') IS NOT NULL,
		to_regclass('public.agent_wake_queue') IS NOT NULL,
		EXISTS (SELECT 1 FROM schema_migrations WHERE version = $8)`, outboundMediaTenMigrationVersion, taskDeliveryScopeMigrationVersion, ownerAsksScopeMigrationVersion,
		officerRelayScopeMigrationVersion, officerItemsReadScopeMigrationVersion, errorReportScopeMigrationVersion, sessionToolsMigrationVersion, sessionWakesRouteClosedMigrationVersion).Scan(&hasMirrorTokens, &hasUserCredentials,
		&hasFlowJobs, &hasPushSubscriptions, &hasFlowRequests, &hasPlugins, &hasPluginReplies, &hasPins, &hasRecents, &hasSendQueue, &hasAgentFocus, &hasSessionRoutes, &hasAgentFocusHistory, &hasUploads, &hasAttentionAsks, &hasJobs, &hasDevices, &hasStandingGrants, &hasSuggestPreferences, &hasSuggestUsage, &hasPluginThreads, &hasSessionPRs, &hasMailResumes, &hasDeviceChallenges, &hasChiefPreferences, &hasChiefNudges, &hasCCAccountFailovers, &hasTaskRefWrites, &hasSessionEpisodes, &hasOfficerLLMUsage, &hasOfficerJudgementSessions, &hasSessionTags, &hasAsks, &hasHostDispatches, &hasNotifyPreferences, &hasChiefProposals, &hasPluginHandoffs, &hasRoutingRules, &hasCCAccountUsage, &hasAskAttempts, &hasPages, &hasOfficerBackend, &hasOfficerPRLoops, &hasOutboundDrafts, &hasPairRequests, &hasOfficerHostSpawns, &hasTeamAccess, &hasAgentSecrets, &hasTeamAgents, &hasTeamOfficers, &hasOfficerContacts, &hasTeamHosts, &hasOfficerPublicBranches, &hasPluginChiefInstructions, &hasChiefSessionLLMUsage, &hasFleetOwnerMarks, &hasOfficerConnectorBlocks, &hasOfficerSeen, &hasOfficerCapRaises, &hasFleetActions, &hasOfficerChatCards, &hasMorningReports, &hasPageAssets, &hasTeamPages, &hasHostJobs, &hasOfficerPRQueue, &hasOfficerAutoRestarts, &hasPluginServerUsers, &hasSessionWakes, &hasOutboundMediaTen, &hasDraftProject, &hasContentSets, &hasOfficerTaskHandoffs, &hasPluginReadbacks, &hasSessionShares, &hasGuestAccounts, &hasContentTemplates, &hasPreviewChat, &hasAsksWaitDone, &hasContentPolicies, &hasPluginPostMetrics, &hasKPIBaselines, &hasPushLog, &hasCodexContainers, &hasLander, &hasTaskDeliveryScope, &hasOwnerAsksScope, &hasOfficerRelayScope, &hasOfficerItemsReadScope, &hasErrorReportScope, &hasSessionTools, &hasManagedSessions, &hasAgentWakeQueue, &hasWakeRouteClosed); err != nil {
		return fmt.Errorf("rls on: %w", err)
	}
	applied := false
	for _, m := range ms {
		if m.version != rlsMigrationVersion && !(m.version == mirrorTokensMigrationVersion && hasMirrorTokens) &&
			!(m.version == userCredentialsMigrationVersion && hasUserCredentials) &&
			!(m.version == flowJobsMigrationVersion && hasFlowJobs) &&
			!(m.version == pushSubscriptionsMigrationVersion && hasPushSubscriptions) &&
			!(m.version == flowRequestsMigrationVersion && hasFlowRequests) &&
			!(m.version == pluginsMigrationVersion && hasPlugins) &&
			!(m.version == pluginRepliesMigrationVersion && hasPluginReplies) &&
			!(m.version == pinsMigrationVersion && hasPins) &&
			!(m.version == recentsMigrationVersion && hasRecents) &&
			!(m.version == sendQueueMigrationVersion && hasSendQueue) &&
			!(m.version == agentFocusMigrationVersion && hasAgentFocus) &&
			!(m.version == sessionRoutesMigrationVersion && hasSessionRoutes) &&
			!(m.version == agentFocusHistoryMigrationVersion && hasAgentFocusHistory) &&
			!(m.version == uploadsMigrationVersion && hasUploads) &&
			!(m.version == attentionAsksMigrationVersion && hasAttentionAsks) &&
			!(m.version == jobsMigrationVersion && hasJobs) &&
			!(m.version == devicesMigrationVersion && hasDevices) &&
			!(m.version == standingGrantsMigrationVersion && hasStandingGrants) &&
			!(m.version == suggestPreferencesMigrationVersion && hasSuggestPreferences) &&
			!(m.version == suggestUsageMigrationVersion && hasSuggestUsage) &&
			!(m.version == pluginThreadsMigrationVersion && hasPluginThreads) &&
			!(m.version == sessionPRsMigrationVersion && hasSessionPRs) &&
			!(m.version == mailResumesMigrationVersion && hasMailResumes) &&
			!(m.version == deviceChallengesMigrationVersion && hasDeviceChallenges) &&
			!(m.version == chiefPreferencesMigrationVersion && hasChiefPreferences) &&
			!(m.version == chiefNudgesMigrationVersion && hasChiefNudges) &&
			!(m.version == ccAccountFailoversMigrationVersion && hasCCAccountFailovers) &&
			!(m.version == taskRefWritesMigrationVersion && hasTaskRefWrites) &&
			!(m.version == sessionEpisodesMigrationVersion && hasSessionEpisodes) &&
			!(m.version == officerLLMUsageMigrationVersion && hasOfficerLLMUsage) &&
			!(m.version == officerJudgementSessionsMigrationVersion && hasOfficerJudgementSessions) &&
			!(m.version == sessionTagsMigrationVersion && hasSessionTags) &&
			!(m.version == asksMigrationVersion && hasAsks) &&
			!(m.version == hostDispatchesMigrationVersion && hasHostDispatches) &&
			!(m.version == notifyPreferencesMigrationVersion && hasNotifyPreferences) &&
			!(m.version == chiefProposalsMigrationVersion && hasChiefProposals) &&
			!(m.version == pluginHandoffsMigrationVersion && hasPluginHandoffs) &&
			!(m.version == routingRulesMigrationVersion && hasRoutingRules) &&
			!(m.version == ccAccountUsageMigrationVersion && hasCCAccountUsage) &&
			!(m.version == askAttemptsMigrationVersion && hasAskAttempts) &&
			!(m.version == pagesMigrationVersion && hasPages) &&
			!(m.version == officerBackendMigrationVersion && hasOfficerBackend) &&
			!(m.version == officerPRLoopsMigrationVersion && hasOfficerPRLoops) &&
			!(m.version == outboundDraftsMigrationVersion && hasOutboundDrafts && !hasOfficerContacts) &&
			!(m.version == pairRequestsMigrationVersion && hasPairRequests) &&
			!(m.version == officerHostSpawnsMigrationVersion && hasOfficerHostSpawns) &&
			!(m.version == teamAccessMigrationVersion && hasTeamAccess) &&
			!(m.version == agentSecretsMigrationVersion && hasAgentSecrets) &&
			!(m.version == teamAgentsMigrationVersion && hasTeamAgents) &&
			!(m.version == teamOfficersMigrationVersion && hasTeamOfficers) &&
			!(m.version == officerContactsMigrationVersion && hasOfficerContacts) &&
			!(m.version == teamHostsMigrationVersion && hasTeamHosts) &&
			!(m.version == officerPublicBranchesMigrationVersion && hasOfficerPublicBranches) &&
			!(m.version == pluginChiefInstructionsMigrationVersion && hasPluginChiefInstructions) &&
			!(m.version == chiefSessionLLMUsageMigrationVersion && hasChiefSessionLLMUsage) &&
			!(m.version == fleetOwnerMarksMigrationVersion && hasFleetOwnerMarks) &&
			!(m.version == officerConnectorBlocksMigrationVersion && hasOfficerConnectorBlocks) &&
			!(m.version == officerSeenMigrationVersion && hasOfficerSeen) &&
			!(m.version == officerCapRaisesMigrationVersion && hasOfficerCapRaises) &&
			!(m.version == fleetActionsMigrationVersion && hasFleetActions) &&
			!(m.version == officerChatCardsMigrationVersion && hasOfficerChatCards) &&
			!(m.version == morningReportsMigrationVersion && hasMorningReports) &&
			!(m.version == pageAssetsMigrationVersion && hasPageAssets) &&
			!(m.version == teamPagesMigrationVersion && hasTeamPages) &&
			!(m.version == hostJobsMigrationVersion && hasHostJobs) &&
			!(m.version == officerPRQueueMigrationVersion && hasOfficerPRQueue) &&
			!(m.version == officerAutoRestartsMigrationVersion && hasOfficerAutoRestarts) &&
			!(m.version == pluginServerScopeMigrationVersion && hasPluginServerUsers) &&
			!(m.version == sessionWakesMigrationVersion && hasSessionWakes) &&
			!(m.version == outboundMediaTenMigrationVersion && hasOutboundMediaTen) &&
			!(m.version == draftProjectMigrationVersion && hasDraftProject) &&
			!(m.version == contentSetsMigrationVersion && hasContentSets) &&
			!(m.version == officerTaskHandoffsMigrationVersion && hasOfficerTaskHandoffs) &&
			!(m.version == pluginReadbacksMigrationVersion && hasPluginReadbacks) &&
			!(m.version == sessionSharesMigrationVersion && hasSessionShares) &&
			!(m.version == guestAccountsMigrationVersion && hasGuestAccounts) &&
			!(m.version == contentTemplatesMigrationVersion && hasContentTemplates) &&
			!(m.version == previewChatMigrationVersion && hasPreviewChat) &&
			!(m.version == asksWaitDoneMigrationVersion && hasAsksWaitDone) &&
			!(m.version == contentPoliciesMigrationVersion && hasContentPolicies) &&
			!(m.version == pluginPostMetricsMigrationVersion && hasPluginPostMetrics) &&
			!(m.version == kpiBaselinesMigrationVersion && hasKPIBaselines) &&
			!(m.version == pushLogMigrationVersion && hasPushLog) &&
			!(m.version == codexContainersMigrationVersion && hasCodexContainers) &&
			!(m.version == managedSessionsMigrationVersion && hasManagedSessions) &&
			!(m.version == landerMigrationVersion && hasLander) &&
			!(m.version == agentSleepMigrationVersion && hasAgentWakeQueue) {
			continue
		}
		body, err := rlsOnSQL(m, hasOutboundMediaTen, hasTaskDeliveryScope, hasOwnerAsksScope, hasOfficerRelayScope, hasOfficerItemsReadScope, hasErrorReportScope, hasSessionTools, hasWakeRouteClosed)
		if err != nil {
			return err
		}
		tx, err := pool.Begin(ctx)
		if err != nil {
			return fmt.Errorf("rls on: begin: %w", err)
		}
		if _, err := tx.Exec(ctx, body); err != nil {
			_ = tx.Rollback(ctx)
			return fmt.Errorf("rls on: apply %s: %w", m.name, err)
		}
		if err := tx.Commit(ctx); err != nil {
			return fmt.Errorf("rls on: commit: %w", err)
		}
		applied = applied || m.version == rlsMigrationVersion
	}
	if applied {
		return nil
	}
	return fmt.Errorf("rls on: migration %04d is not embedded", rlsMigrationVersion)
}

// RLSState is what RLSStatus reads back: per owned table, whether row-level
// security is enabled and forced, and owner_id's default expression.
type RLSState struct {
	Table        string
	Enabled      bool
	Forced       bool
	OwnerDefault string
}

// RLSStatus reads pg_class and information_schema for every table that has an
// owner_id column — the verification after RLSOff / RLSOn, so a run that did
// nothing (an image whose muster-migrate predates the flag ignores it and exits
// 0) cannot pass for one that worked.
func RLSStatus(ctx context.Context, pool *pgxpool.Pool) ([]RLSState, error) {
	rows, err := pool.Query(asMigrator(ctx), `
		SELECT c.relname::text, c.relrowsecurity, c.relforcerowsecurity, coalesce(col.column_default, '')
		  FROM pg_class c
		  JOIN pg_namespace n ON n.oid = c.relnamespace AND n.nspname = 'public'
		  JOIN information_schema.columns col
		    ON col.table_schema = 'public' AND col.table_name = c.relname AND col.column_name = 'owner_id'
		 WHERE c.relkind = 'r'
		 ORDER BY 1`)
	if err != nil {
		return nil, fmt.Errorf("rls status: %w", err)
	}
	defer rows.Close()
	var out []RLSState
	for rows.Next() {
		var st RLSState
		if err := rows.Scan(&st.Table, &st.Enabled, &st.Forced, &st.OwnerDefault); err != nil {
			return nil, err
		}
		out = append(out, st)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("rls status: no table has an owner_id column — this is not a muster schema at version >= 6")
	}
	return out, nil
}
