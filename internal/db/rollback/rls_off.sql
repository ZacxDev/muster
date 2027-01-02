-- muster rollback: turn OFF migration 0007's row-level security.
--
-- WHEN: before rolling the muster IMAGE back below accounts PR 3a (the first
-- image carrying migration 0007_row_level_security.sql). An older image never
-- sets muster.uid, so against 0007's schema every INSERT it makes into an owned
-- table fails (owner_id defaults to NULL), and — unless it connects as a
-- superuser, which production's `muster` role is — it reads an empty board.
--
-- HOW: `/muster-migrate --rls-off` (embedded from this file; run it from an
-- image that HAS the flag, i.e. this one or newer, BEFORE switching the
-- Deployment's image), or paste this file into psql as the database owner:
--
--     kubectl -n muster exec -i deploy/muster-postgres -- \
--         psql -U muster -d muster -v ON_ERROR_STOP=1 < internal/db/rollback/rls_off.sql
--
-- 🔴 THE OLDER IMAGE'S /muster-migrate IGNORES THE FLAG. It predates --rls-off,
-- logs "schema is at version 7; nothing to apply", EXITS 0 — and RLS stays on
-- (measured on 0.11.0). So revert the image pin LAST: run --rls-off with a
-- 3a-or-newer binary (or the psql path) FIRST, then check it took:
--     select relrowsecurity from pg_class where relname='notes';   -- must be f
-- (The 3a+ binary prints this read-back for every owned table and exits non-zero
-- if any is wrong.)
--
-- WHAT IT DOES, per owned table: NO FORCE, DISABLE row-level security, and
-- owner_id DEFAULT 1 again (0006's single-user default). It leaves the policies,
-- the muster_app role, its grants and the SECURITY DEFINER function in place —
-- all inert with RLS disabled — and does NOT touch schema_migrations, so a
-- newer image does not re-run 0007 on boot. To turn RLS back ON, run 0007's
-- body again (it is idempotent): `/muster-migrate --rls-on`.
--
-- It is idempotent and runs in one transaction.

BEGIN;
SET LOCAL lock_timeout = '3s';

DO $$
DECLARE
    t text;
BEGIN
    FOREACH t IN ARRAY ARRAY[
        'notes', 'note_comments', 'note_attachments', 'task_sessions', 'agents',
        'chat_sessions', 'chat_messages', 'connectors', 'connector_grants',
        'connector_audit', 'github_connection'
    ] LOOP
        -- 0059 drops github_connection; skip that ONE table when it is absent
        -- (any other table missing here is still an error).
        CONTINUE WHEN t = 'github_connection' AND to_regclass('public.github_connection') IS NULL;
        EXECUTE format('ALTER TABLE public.%I NO FORCE ROW LEVEL SECURITY', t);
        EXECUTE format('ALTER TABLE public.%I DISABLE ROW LEVEL SECURITY', t);
        EXECUTE format('ALTER TABLE public.%I ALTER COLUMN owner_id SET DEFAULT 1', t);
    END LOOP;
    -- 0008 (the mirror plugin's tokens), when this schema has it.
    IF to_regclass('public.mirror_tokens') IS NOT NULL THEN
        ALTER TABLE public.mirror_tokens NO FORCE ROW LEVEL SECURITY;
        ALTER TABLE public.mirror_tokens DISABLE ROW LEVEL SECURITY;
        ALTER TABLE public.mirror_tokens ALTER COLUMN owner_id SET DEFAULT 1;
    END IF;
    -- 0011 (bring-your-own credentials: user_credentials, and cc_account_marks
    -- made owned), when this schema has it. Both carry owner_id, so the
    -- read-back (RLSStatus) checks them with the rest; leaving them on would
    -- make --rls-off exit non-zero.
    IF to_regclass('public.user_credentials') IS NOT NULL THEN
        ALTER TABLE public.user_credentials NO FORCE ROW LEVEL SECURITY;
        ALTER TABLE public.user_credentials DISABLE ROW LEVEL SECURITY;
        ALTER TABLE public.user_credentials ALTER COLUMN owner_id SET DEFAULT 1;
        ALTER TABLE public.cc_account_marks NO FORCE ROW LEVEL SECURITY;
        ALTER TABLE public.cc_account_marks DISABLE ROW LEVEL SECURITY;
        ALTER TABLE public.cc_account_marks ALTER COLUMN owner_id SET DEFAULT 1;
    END IF;
    -- 0012 (browser flows: flow_jobs and flow_runner_tokens), when this schema
    -- has it. Both carry owner_id, so RLSStatus reads them back with the rest.
    IF to_regclass('public.flow_jobs') IS NOT NULL THEN
        ALTER TABLE public.flow_jobs NO FORCE ROW LEVEL SECURITY;
        ALTER TABLE public.flow_jobs DISABLE ROW LEVEL SECURITY;
        ALTER TABLE public.flow_jobs ALTER COLUMN owner_id SET DEFAULT 1;
        ALTER TABLE public.flow_runner_tokens NO FORCE ROW LEVEL SECURITY;
        ALTER TABLE public.flow_runner_tokens DISABLE ROW LEVEL SECURITY;
        ALTER TABLE public.flow_runner_tokens ALTER COLUMN owner_id SET DEFAULT 1;
    END IF;
    -- 0013 (muster-native Web Push: push_subscriptions, push_preferences),
    -- when this schema has it. Both carry owner_id; same reason as 0011.
    IF to_regclass('public.push_subscriptions') IS NOT NULL THEN
        ALTER TABLE public.push_subscriptions NO FORCE ROW LEVEL SECURITY;
        ALTER TABLE public.push_subscriptions DISABLE ROW LEVEL SECURITY;
        ALTER TABLE public.push_subscriptions ALTER COLUMN owner_id SET DEFAULT 1;
        ALTER TABLE public.push_preferences NO FORCE ROW LEVEL SECURITY;
        ALTER TABLE public.push_preferences DISABLE ROW LEVEL SECURITY;
        ALTER TABLE public.push_preferences ALTER COLUMN owner_id SET DEFAULT 1;
    END IF;
    -- 0014 (browser flows: agent requests), when this schema has it.
    IF to_regclass('public.flow_requests') IS NOT NULL THEN
        ALTER TABLE public.flow_requests NO FORCE ROW LEVEL SECURITY;
        ALTER TABLE public.flow_requests DISABLE ROW LEVEL SECURITY;
        ALTER TABLE public.flow_requests ALTER COLUMN owner_id SET DEFAULT 1;
    END IF;
    -- 0015 (plugins: plugins, plugin_messages), when this schema has it. Both
    -- carry owner_id; same reason as 0011.
    IF to_regclass('public.plugins') IS NOT NULL THEN
        ALTER TABLE public.plugins NO FORCE ROW LEVEL SECURITY;
        ALTER TABLE public.plugins DISABLE ROW LEVEL SECURITY;
        ALTER TABLE public.plugins ALTER COLUMN owner_id SET DEFAULT 1;
        ALTER TABLE public.plugin_messages NO FORCE ROW LEVEL SECURITY;
        ALTER TABLE public.plugin_messages DISABLE ROW LEVEL SECURITY;
        ALTER TABLE public.plugin_messages ALTER COLUMN owner_id SET DEFAULT 1;
    END IF;
    -- 0016 (plugin_reply_drafts), when this schema has it; same reason as 0011.
    IF to_regclass('public.plugin_reply_drafts') IS NOT NULL THEN
        ALTER TABLE public.plugin_reply_drafts NO FORCE ROW LEVEL SECURITY;
        ALTER TABLE public.plugin_reply_drafts DISABLE ROW LEVEL SECURITY;
        ALTER TABLE public.plugin_reply_drafts ALTER COLUMN owner_id SET DEFAULT 1;
    END IF;
    -- 0017 (pins), when this schema has it; same reason as 0011.
    IF to_regclass('public.pins') IS NOT NULL THEN
        ALTER TABLE public.pins NO FORCE ROW LEVEL SECURITY;
        ALTER TABLE public.pins DISABLE ROW LEVEL SECURITY;
        ALTER TABLE public.pins ALTER COLUMN owner_id SET DEFAULT 1;
    END IF;
    -- 0018 (recents), when this schema has it; same reason as 0011.
    IF to_regclass('public.recents') IS NOT NULL THEN
        ALTER TABLE public.recents NO FORCE ROW LEVEL SECURITY;
        ALTER TABLE public.recents DISABLE ROW LEVEL SECURITY;
        ALTER TABLE public.recents ALTER COLUMN owner_id SET DEFAULT 1;
    END IF;
    -- 0019 (send_queue), when this schema has it; same reason as 0011.
    IF to_regclass('public.send_queue') IS NOT NULL THEN
        ALTER TABLE public.send_queue NO FORCE ROW LEVEL SECURITY;
        ALTER TABLE public.send_queue DISABLE ROW LEVEL SECURITY;
        ALTER TABLE public.send_queue ALTER COLUMN owner_id SET DEFAULT 1;
    END IF;
    -- 0020 (agent_focus), when this schema has it; same reason as 0011.
    IF to_regclass('public.agent_focus') IS NOT NULL THEN
        ALTER TABLE public.agent_focus NO FORCE ROW LEVEL SECURITY;
        ALTER TABLE public.agent_focus DISABLE ROW LEVEL SECURITY;
        ALTER TABLE public.agent_focus ALTER COLUMN owner_id SET DEFAULT 1;
    END IF;
    -- 0021 (session_routes), when this schema has it; same reason as 0011.
    IF to_regclass('public.session_routes') IS NOT NULL THEN
        ALTER TABLE public.session_routes NO FORCE ROW LEVEL SECURITY;
        ALTER TABLE public.session_routes DISABLE ROW LEVEL SECURITY;
        ALTER TABLE public.session_routes ALTER COLUMN owner_id SET DEFAULT 1;
    END IF;
    -- 0022 (agent_focus_history), when this schema has it; same reason as 0011.
    IF to_regclass('public.agent_focus_history') IS NOT NULL THEN
        ALTER TABLE public.agent_focus_history NO FORCE ROW LEVEL SECURITY;
        ALTER TABLE public.agent_focus_history DISABLE ROW LEVEL SECURITY;
        ALTER TABLE public.agent_focus_history ALTER COLUMN owner_id SET DEFAULT 1;
    END IF;
    -- 0024 (uploads), when this schema has it; same reason as 0011.
    IF to_regclass('public.uploads') IS NOT NULL THEN
        ALTER TABLE public.uploads NO FORCE ROW LEVEL SECURITY;
        ALTER TABLE public.uploads DISABLE ROW LEVEL SECURITY;
        ALTER TABLE public.uploads ALTER COLUMN owner_id SET DEFAULT 1;
    END IF;
    -- 0025 (attention_asks), when this schema has it; same reason as 0011.
    IF to_regclass('public.attention_asks') IS NOT NULL THEN
        ALTER TABLE public.attention_asks NO FORCE ROW LEVEL SECURITY;
        ALTER TABLE public.attention_asks DISABLE ROW LEVEL SECURITY;
        ALTER TABLE public.attention_asks ALTER COLUMN owner_id SET DEFAULT 1;
    END IF;
    -- 0037 (jobs), when this schema has it; same reason as 0011.
    IF to_regclass('public.jobs') IS NOT NULL THEN
        ALTER TABLE public.jobs NO FORCE ROW LEVEL SECURITY;
        ALTER TABLE public.jobs DISABLE ROW LEVEL SECURITY;
        ALTER TABLE public.jobs ALTER COLUMN owner_id SET DEFAULT 1;
    END IF;
    -- 0039 (devices, device_pairing_codes), when this schema has them; same
    -- reason as 0011.
    IF to_regclass('public.devices') IS NOT NULL THEN
        ALTER TABLE public.devices NO FORCE ROW LEVEL SECURITY;
        ALTER TABLE public.devices DISABLE ROW LEVEL SECURITY;
        ALTER TABLE public.devices ALTER COLUMN owner_id SET DEFAULT 1;
    END IF;
    IF to_regclass('public.device_pairing_codes') IS NOT NULL THEN
        ALTER TABLE public.device_pairing_codes NO FORCE ROW LEVEL SECURITY;
        ALTER TABLE public.device_pairing_codes DISABLE ROW LEVEL SECURITY;
        ALTER TABLE public.device_pairing_codes ALTER COLUMN owner_id SET DEFAULT 1;
    END IF;
    -- 0043 (connector_standing_grants), when this schema has it; same reason
    -- as 0011.
    IF to_regclass('public.connector_standing_grants') IS NOT NULL THEN
        ALTER TABLE public.connector_standing_grants NO FORCE ROW LEVEL SECURITY;
        ALTER TABLE public.connector_standing_grants DISABLE ROW LEVEL SECURITY;
        ALTER TABLE public.connector_standing_grants ALTER COLUMN owner_id SET DEFAULT 1;
    END IF;
    -- 0048 (suggest_preferences), when this schema has it; same reason as
    -- 0011.
    IF to_regclass('public.suggest_preferences') IS NOT NULL THEN
        ALTER TABLE public.suggest_preferences NO FORCE ROW LEVEL SECURITY;
        ALTER TABLE public.suggest_preferences DISABLE ROW LEVEL SECURITY;
        ALTER TABLE public.suggest_preferences ALTER COLUMN owner_id SET DEFAULT 1;
    END IF;
    -- 0049 (suggest_usage), when this schema has it; same reason as 0011.
    IF to_regclass('public.suggest_usage') IS NOT NULL THEN
        ALTER TABLE public.suggest_usage NO FORCE ROW LEVEL SECURITY;
        ALTER TABLE public.suggest_usage DISABLE ROW LEVEL SECURITY;
        ALTER TABLE public.suggest_usage ALTER COLUMN owner_id SET DEFAULT 1;
    END IF;
    -- 0054 (plugin_threads), when this schema has it; same reason as 0011.
    IF to_regclass('public.plugin_threads') IS NOT NULL THEN
        ALTER TABLE public.plugin_threads NO FORCE ROW LEVEL SECURITY;
        ALTER TABLE public.plugin_threads DISABLE ROW LEVEL SECURITY;
        ALTER TABLE public.plugin_threads ALTER COLUMN owner_id SET DEFAULT 1;
    END IF;
    -- 0055 (session_prs), when this schema has it; same reason as 0011.
    IF to_regclass('public.session_prs') IS NOT NULL THEN
        ALTER TABLE public.session_prs NO FORCE ROW LEVEL SECURITY;
        ALTER TABLE public.session_prs DISABLE ROW LEVEL SECURITY;
        ALTER TABLE public.session_prs ALTER COLUMN owner_id SET DEFAULT 1;
    END IF;
    -- 0056 (mail_resumes), when this schema has it; same reason as 0011.
    IF to_regclass('public.mail_resumes') IS NOT NULL THEN
        ALTER TABLE public.mail_resumes NO FORCE ROW LEVEL SECURITY;
        ALTER TABLE public.mail_resumes DISABLE ROW LEVEL SECURITY;
        ALTER TABLE public.mail_resumes ALTER COLUMN owner_id SET DEFAULT 1;
    END IF;
    -- 0058 (device_challenges), when this schema has it; same reason as 0011.
    IF to_regclass('public.device_challenges') IS NOT NULL THEN
        ALTER TABLE public.device_challenges NO FORCE ROW LEVEL SECURITY;
        ALTER TABLE public.device_challenges DISABLE ROW LEVEL SECURITY;
        ALTER TABLE public.device_challenges ALTER COLUMN owner_id SET DEFAULT 1;
    END IF;
    -- 0060 (chief_preferences), when this schema has it; same reason as 0011.
    IF to_regclass('public.chief_preferences') IS NOT NULL THEN
        ALTER TABLE public.chief_preferences NO FORCE ROW LEVEL SECURITY;
        ALTER TABLE public.chief_preferences DISABLE ROW LEVEL SECURITY;
        ALTER TABLE public.chief_preferences ALTER COLUMN owner_id SET DEFAULT 1;
    END IF;
    -- 0064 (chief_nudges), when this schema has it; same reason as 0011.
    IF to_regclass('public.chief_nudges') IS NOT NULL THEN
        ALTER TABLE public.chief_nudges NO FORCE ROW LEVEL SECURITY;
        ALTER TABLE public.chief_nudges DISABLE ROW LEVEL SECURITY;
        ALTER TABLE public.chief_nudges ALTER COLUMN owner_id SET DEFAULT 1;
    END IF;
    -- 0066 (cc_account_failovers), when this schema has it; same reason as
    -- 0011.
    IF to_regclass('public.cc_account_failovers') IS NOT NULL THEN
        ALTER TABLE public.cc_account_failovers NO FORCE ROW LEVEL SECURITY;
        ALTER TABLE public.cc_account_failovers DISABLE ROW LEVEL SECURITY;
        ALTER TABLE public.cc_account_failovers ALTER COLUMN owner_id SET DEFAULT 1;
    END IF;
    -- 0072 (task_ref_writes), when this schema has it; same reason as 0011.
    IF to_regclass('public.task_ref_writes') IS NOT NULL THEN
        ALTER TABLE public.task_ref_writes NO FORCE ROW LEVEL SECURITY;
        ALTER TABLE public.task_ref_writes DISABLE ROW LEVEL SECURITY;
        ALTER TABLE public.task_ref_writes ALTER COLUMN owner_id SET DEFAULT 1;
    END IF;
    -- 0073 (session_episodes), when this schema has it; same reason as 0011.
    IF to_regclass('public.session_episodes') IS NOT NULL THEN
        ALTER TABLE public.session_episodes NO FORCE ROW LEVEL SECURITY;
        ALTER TABLE public.session_episodes DISABLE ROW LEVEL SECURITY;
        ALTER TABLE public.session_episodes ALTER COLUMN owner_id SET DEFAULT 1;
    END IF;
    -- 0075 (officer_llm_usage), when this schema has it; same reason as 0011.
    IF to_regclass('public.officer_llm_usage') IS NOT NULL THEN
        ALTER TABLE public.officer_llm_usage NO FORCE ROW LEVEL SECURITY;
        ALTER TABLE public.officer_llm_usage DISABLE ROW LEVEL SECURITY;
        ALTER TABLE public.officer_llm_usage ALTER COLUMN owner_id SET DEFAULT 1;
    END IF;
    -- 0082 (officer_judgement_sessions), when this schema has it; same reason as 0011.
    IF to_regclass('public.officer_judgement_sessions') IS NOT NULL THEN
        ALTER TABLE public.officer_judgement_sessions NO FORCE ROW LEVEL SECURITY;
        ALTER TABLE public.officer_judgement_sessions DISABLE ROW LEVEL SECURITY;
        ALTER TABLE public.officer_judgement_sessions ALTER COLUMN owner_id SET DEFAULT 1;
    END IF;
    -- 0122 (plugin_pair_requests), when this schema has it; same reason as 0011.
    IF to_regclass('public.plugin_pair_requests') IS NOT NULL THEN
        ALTER TABLE public.plugin_pair_requests NO FORCE ROW LEVEL SECURITY;
        ALTER TABLE public.plugin_pair_requests DISABLE ROW LEVEL SECURITY;
        ALTER TABLE public.plugin_pair_requests ALTER COLUMN owner_id SET DEFAULT 1;
    END IF;
    -- 0125 (officer_host_spawns), when this schema has it; same reason as 0011.
    IF to_regclass('public.officer_host_spawns') IS NOT NULL THEN
        ALTER TABLE public.officer_host_spawns NO FORCE ROW LEVEL SECURITY;
        ALTER TABLE public.officer_host_spawns DISABLE ROW LEVEL SECURITY;
        ALTER TABLE public.officer_host_spawns ALTER COLUMN owner_id SET DEFAULT 1;
    END IF;
    -- 0128 (agent_secrets), when this schema has it; same reason as 0011.
    IF to_regclass('public.agent_secrets') IS NOT NULL THEN
        ALTER TABLE public.agent_secrets NO FORCE ROW LEVEL SECURITY;
        ALTER TABLE public.agent_secrets DISABLE ROW LEVEL SECURITY;
        ALTER TABLE public.agent_secrets ALTER COLUMN owner_id SET DEFAULT 1;
    END IF;
    -- 0132 (officer_contacts, officer_contact_events), when this schema has
    -- them; same reason as 0011.
    IF to_regclass('public.officer_contacts') IS NOT NULL THEN
        ALTER TABLE public.officer_contacts NO FORCE ROW LEVEL SECURITY;
        ALTER TABLE public.officer_contacts DISABLE ROW LEVEL SECURITY;
        ALTER TABLE public.officer_contacts ALTER COLUMN owner_id SET DEFAULT 1;
        ALTER TABLE public.officer_contact_events NO FORCE ROW LEVEL SECURITY;
        ALTER TABLE public.officer_contact_events DISABLE ROW LEVEL SECURITY;
        ALTER TABLE public.officer_contact_events ALTER COLUMN owner_id SET DEFAULT 1;
    END IF;
    -- 0138 (officer_public_branches), when this schema has it; same reason as 0011.
    IF to_regclass('public.officer_public_branches') IS NOT NULL THEN
        ALTER TABLE public.officer_public_branches NO FORCE ROW LEVEL SECURITY;
        ALTER TABLE public.officer_public_branches DISABLE ROW LEVEL SECURITY;
        ALTER TABLE public.officer_public_branches ALTER COLUMN owner_id SET DEFAULT 1;
    END IF;
    -- 0141 (plugin_chief_instructions), when this schema has it; same reason as 0011.
    IF to_regclass('public.plugin_chief_instructions') IS NOT NULL THEN
        ALTER TABLE public.plugin_chief_instructions NO FORCE ROW LEVEL SECURITY;
        ALTER TABLE public.plugin_chief_instructions DISABLE ROW LEVEL SECURITY;
        ALTER TABLE public.plugin_chief_instructions ALTER COLUMN owner_id SET DEFAULT 1;
    END IF;
    -- 0144 (chief_session_llm_usage, chief_session_llm_reservations), when this schema has them; same reason as 0011.
    IF to_regclass('public.chief_session_llm_usage') IS NOT NULL THEN
        ALTER TABLE public.chief_session_llm_usage NO FORCE ROW LEVEL SECURITY;
        ALTER TABLE public.chief_session_llm_usage DISABLE ROW LEVEL SECURITY;
        ALTER TABLE public.chief_session_llm_usage ALTER COLUMN owner_id SET DEFAULT 1;
        ALTER TABLE public.chief_session_llm_reservations NO FORCE ROW LEVEL SECURITY;
        ALTER TABLE public.chief_session_llm_reservations DISABLE ROW LEVEL SECURITY;
        ALTER TABLE public.chief_session_llm_reservations ALTER COLUMN owner_id SET DEFAULT 1;
    END IF;
    -- 0147 (fleet_owner_marks), when this schema has it; same reason as 0011.
    IF to_regclass('public.fleet_owner_marks') IS NOT NULL THEN
        ALTER TABLE public.fleet_owner_marks NO FORCE ROW LEVEL SECURITY;
        ALTER TABLE public.fleet_owner_marks DISABLE ROW LEVEL SECURITY;
        ALTER TABLE public.fleet_owner_marks ALTER COLUMN owner_id SET DEFAULT 1;
    END IF;
    -- 0156 (officer_seen), when this schema has it; same reason as 0011.
    IF to_regclass('public.officer_seen') IS NOT NULL THEN
        ALTER TABLE public.officer_seen NO FORCE ROW LEVEL SECURITY;
        ALTER TABLE public.officer_seen DISABLE ROW LEVEL SECURITY;
        ALTER TABLE public.officer_seen ALTER COLUMN owner_id SET DEFAULT 1;
    END IF;
    -- 0157 (officer_cap_raises), when this schema has it; same reason as 0011.
    IF to_regclass('public.officer_cap_raises') IS NOT NULL THEN
        ALTER TABLE public.officer_cap_raises NO FORCE ROW LEVEL SECURITY;
        ALTER TABLE public.officer_cap_raises DISABLE ROW LEVEL SECURITY;
        ALTER TABLE public.officer_cap_raises ALTER COLUMN owner_id SET DEFAULT 1;
    END IF;
    -- 0160 (officer_chat_cards), when this schema has it; same reason as 0011.
    IF to_regclass('public.officer_chat_cards') IS NOT NULL THEN
        ALTER TABLE public.officer_chat_cards NO FORCE ROW LEVEL SECURITY;
        ALTER TABLE public.officer_chat_cards DISABLE ROW LEVEL SECURITY;
        ALTER TABLE public.officer_chat_cards ALTER COLUMN owner_id SET DEFAULT 1;
    END IF;
    -- 0164 (page_assets, page_version_assets), when this schema has them; same
    -- reason as 0011.
    IF to_regclass('public.page_assets') IS NOT NULL THEN
        ALTER TABLE public.page_assets NO FORCE ROW LEVEL SECURITY;
        ALTER TABLE public.page_assets DISABLE ROW LEVEL SECURITY;
        ALTER TABLE public.page_assets ALTER COLUMN owner_id SET DEFAULT 1;
        ALTER TABLE public.page_version_assets NO FORCE ROW LEVEL SECURITY;
        ALTER TABLE public.page_version_assets DISABLE ROW LEVEL SECURITY;
        ALTER TABLE public.page_version_assets ALTER COLUMN owner_id SET DEFAULT 1;
    END IF;
    -- 0170 (officer_auto_restarts), when this schema has it; same reason as 0011.
    IF to_regclass('public.officer_auto_restarts') IS NOT NULL THEN
        ALTER TABLE public.officer_auto_restarts NO FORCE ROW LEVEL SECURITY;
        ALTER TABLE public.officer_auto_restarts DISABLE ROW LEVEL SECURITY;
        ALTER TABLE public.officer_auto_restarts ALTER COLUMN owner_id SET DEFAULT 1;
    END IF;
    -- 0172 (plugin_server_users, plugin_server_tasks), when this schema has
    -- them; same reason as 0011.
    IF to_regclass('public.plugin_server_users') IS NOT NULL THEN
        ALTER TABLE public.plugin_server_users NO FORCE ROW LEVEL SECURITY;
        ALTER TABLE public.plugin_server_users DISABLE ROW LEVEL SECURITY;
        ALTER TABLE public.plugin_server_users ALTER COLUMN owner_id SET DEFAULT 1;
        ALTER TABLE public.plugin_server_tasks NO FORCE ROW LEVEL SECURITY;
        ALTER TABLE public.plugin_server_tasks DISABLE ROW LEVEL SECURITY;
        ALTER TABLE public.plugin_server_tasks ALTER COLUMN owner_id SET DEFAULT 1;
    END IF;
    -- 0273 (the Lander's seven tables), when this schema has them; same reason as 0011.
    IF to_regclass('public.lander_state') IS NOT NULL THEN
        ALTER TABLE public.lander_batches NO FORCE ROW LEVEL SECURITY;
        ALTER TABLE public.lander_batches DISABLE ROW LEVEL SECURITY;
        ALTER TABLE public.lander_batches ALTER COLUMN owner_id SET DEFAULT 1;
        ALTER TABLE public.lander_changes NO FORCE ROW LEVEL SECURITY;
        ALTER TABLE public.lander_changes DISABLE ROW LEVEL SECURITY;
        ALTER TABLE public.lander_changes ALTER COLUMN owner_id SET DEFAULT 1;
        ALTER TABLE public.lander_events NO FORCE ROW LEVEL SECURITY;
        ALTER TABLE public.lander_events DISABLE ROW LEVEL SECURITY;
        ALTER TABLE public.lander_events ALTER COLUMN owner_id SET DEFAULT 1;
        ALTER TABLE public.lander_records NO FORCE ROW LEVEL SECURITY;
        ALTER TABLE public.lander_records DISABLE ROW LEVEL SECURITY;
        ALTER TABLE public.lander_records ALTER COLUMN owner_id SET DEFAULT 1;
        ALTER TABLE public.lander_matches NO FORCE ROW LEVEL SECURITY;
        ALTER TABLE public.lander_matches DISABLE ROW LEVEL SECURITY;
        ALTER TABLE public.lander_matches ALTER COLUMN owner_id SET DEFAULT 1;
        ALTER TABLE public.lander_reviews NO FORCE ROW LEVEL SECURITY;
        ALTER TABLE public.lander_reviews DISABLE ROW LEVEL SECURITY;
        ALTER TABLE public.lander_reviews ALTER COLUMN owner_id SET DEFAULT 1;
        ALTER TABLE public.lander_state NO FORCE ROW LEVEL SECURITY;
        ALTER TABLE public.lander_state DISABLE ROW LEVEL SECURITY;
        ALTER TABLE public.lander_state ALTER COLUMN owner_id SET DEFAULT 1;
    END IF;

    -- 0166 (host_jobs, host_job_runs), when this schema has them; same reason as 0011.
    IF to_regclass('public.host_jobs') IS NOT NULL THEN
        ALTER TABLE public.host_jobs NO FORCE ROW LEVEL SECURITY;
        ALTER TABLE public.host_jobs DISABLE ROW LEVEL SECURITY;
        ALTER TABLE public.host_jobs ALTER COLUMN owner_id SET DEFAULT 1;
        ALTER TABLE public.host_job_runs NO FORCE ROW LEVEL SECURITY;
        ALTER TABLE public.host_job_runs DISABLE ROW LEVEL SECURITY;
        ALTER TABLE public.host_job_runs ALTER COLUMN owner_id SET DEFAULT 1;
    END IF;
    -- 0169 (officer_pr_queue), when this schema has it; same reason as 0011.
    IF to_regclass('public.officer_pr_queue') IS NOT NULL THEN
        ALTER TABLE public.officer_pr_queue NO FORCE ROW LEVEL SECURITY;
        ALTER TABLE public.officer_pr_queue DISABLE ROW LEVEL SECURITY;
        ALTER TABLE public.officer_pr_queue ALTER COLUMN owner_id SET DEFAULT 1;
    END IF;
    -- 0148 (officer_connector_blocks), when this schema has it; same reason as 0011.
    IF to_regclass('public.officer_connector_blocks') IS NOT NULL THEN
        ALTER TABLE public.officer_connector_blocks NO FORCE ROW LEVEL SECURITY;
        ALTER TABLE public.officer_connector_blocks DISABLE ROW LEVEL SECURITY;
        ALTER TABLE public.officer_connector_blocks ALTER COLUMN owner_id SET DEFAULT 1;
    END IF;
    -- 0272 (managed_sessions, managed_rounds), when this schema has them; same reason as 0011.
    IF to_regclass('public.managed_sessions') IS NOT NULL THEN
        ALTER TABLE public.managed_sessions NO FORCE ROW LEVEL SECURITY;
        ALTER TABLE public.managed_sessions DISABLE ROW LEVEL SECURITY;
        ALTER TABLE public.managed_sessions ALTER COLUMN owner_id SET DEFAULT 1;
        ALTER TABLE public.managed_rounds NO FORCE ROW LEVEL SECURITY;
        ALTER TABLE public.managed_rounds DISABLE ROW LEVEL SECURITY;
        ALTER TABLE public.managed_rounds ALTER COLUMN owner_id SET DEFAULT 1;
    END IF;
    -- 0274 (agent_wake_queue), when this schema has it; same reason as 0011.
    IF to_regclass('public.agent_wake_queue') IS NOT NULL THEN
        ALTER TABLE public.agent_wake_queue NO FORCE ROW LEVEL SECURITY;
        ALTER TABLE public.agent_wake_queue DISABLE ROW LEVEL SECURITY;
        ALTER TABLE public.agent_wake_queue ALTER COLUMN owner_id SET DEFAULT 1;
    END IF;
    -- 0177 (session_wakes), when this schema has it; same reason as 0011.
    IF to_regclass('public.session_wakes') IS NOT NULL THEN
        ALTER TABLE public.session_wakes NO FORCE ROW LEVEL SECURITY;
        ALTER TABLE public.session_wakes DISABLE ROW LEVEL SECURITY;
        ALTER TABLE public.session_wakes ALTER COLUMN owner_id SET DEFAULT 1;
    END IF;
    -- 0228 (chat inside a preview's owned tables), when this schema has them;
    -- same reason as 0011.
    IF to_regclass('public.preview_chats') IS NOT NULL THEN
        ALTER TABLE public.preview_chat_tokens NO FORCE ROW LEVEL SECURITY;
        ALTER TABLE public.preview_chat_tokens DISABLE ROW LEVEL SECURITY;
        ALTER TABLE public.preview_chat_tokens ALTER COLUMN owner_id SET DEFAULT 1;
        ALTER TABLE public.preview_chat_closed NO FORCE ROW LEVEL SECURITY;
        ALTER TABLE public.preview_chat_closed DISABLE ROW LEVEL SECURITY;
        ALTER TABLE public.preview_chat_closed ALTER COLUMN owner_id SET DEFAULT 1;
        ALTER TABLE public.preview_chats NO FORCE ROW LEVEL SECURITY;
        ALTER TABLE public.preview_chats DISABLE ROW LEVEL SECURITY;
        ALTER TABLE public.preview_chats ALTER COLUMN owner_id SET DEFAULT 1;
        ALTER TABLE public.preview_chat_messages NO FORCE ROW LEVEL SECURITY;
        ALTER TABLE public.preview_chat_messages DISABLE ROW LEVEL SECURITY;
        ALTER TABLE public.preview_chat_messages ALTER COLUMN owner_id SET DEFAULT 1;
        ALTER TABLE public.preview_chat_llm_usage NO FORCE ROW LEVEL SECURITY;
        ALTER TABLE public.preview_chat_llm_usage DISABLE ROW LEVEL SECURITY;
        ALTER TABLE public.preview_chat_llm_usage ALTER COLUMN owner_id SET DEFAULT 1;
    END IF;
    -- 0211 (session_shares), when this schema has it; same reason as 0011.
    IF to_regclass('public.session_shares') IS NOT NULL THEN
        ALTER TABLE public.session_shares NO FORCE ROW LEVEL SECURITY;
        ALTER TABLE public.session_shares DISABLE ROW LEVEL SECURITY;
        ALTER TABLE public.session_shares ALTER COLUMN owner_id SET DEFAULT 1;
    END IF;
    -- 0208 (officer_task_handoffs), when this schema has it; same reason as 0011.
    IF to_regclass('public.officer_task_handoffs') IS NOT NULL THEN
        ALTER TABLE public.officer_task_handoffs NO FORCE ROW LEVEL SECURITY;
        ALTER TABLE public.officer_task_handoffs DISABLE ROW LEVEL SECURITY;
        ALTER TABLE public.officer_task_handoffs ALTER COLUMN owner_id SET DEFAULT 1;
    END IF;
    -- 0243 (asks_wait_done), when this schema has it; same reason as 0011.
    IF to_regclass('public.asks_wait_done') IS NOT NULL THEN
        ALTER TABLE public.asks_wait_done NO FORCE ROW LEVEL SECURITY;
        ALTER TABLE public.asks_wait_done DISABLE ROW LEVEL SECURITY;
        ALTER TABLE public.asks_wait_done ALTER COLUMN owner_id SET DEFAULT 1;
    END IF;
    -- 0210 (plugin_readbacks), when this schema has it; same reason as 0011.
    IF to_regclass('public.plugin_readbacks') IS NOT NULL THEN
        ALTER TABLE public.plugin_readbacks NO FORCE ROW LEVEL SECURITY;
        ALTER TABLE public.plugin_readbacks DISABLE ROW LEVEL SECURITY;
        ALTER TABLE public.plugin_readbacks ALTER COLUMN owner_id SET DEFAULT 1;
    END IF;
    -- 0199 (plugin_content_sets, plugin_content_entries), when this schema
    -- has them; same reason as 0011.
    IF to_regclass('public.plugin_content_sets') IS NOT NULL THEN
        ALTER TABLE public.plugin_content_sets NO FORCE ROW LEVEL SECURITY;
        ALTER TABLE public.plugin_content_sets DISABLE ROW LEVEL SECURITY;
        ALTER TABLE public.plugin_content_sets ALTER COLUMN owner_id SET DEFAULT 1;
        ALTER TABLE public.plugin_content_entries NO FORCE ROW LEVEL SECURITY;
        ALTER TABLE public.plugin_content_entries DISABLE ROW LEVEL SECURITY;
        ALTER TABLE public.plugin_content_entries ALTER COLUMN owner_id SET DEFAULT 1;
    END IF;
    -- 0214 (plugin_content_templates, plugin_content_template_uses), when
    -- this schema has them; same reason as 0011.
    IF to_regclass('public.plugin_content_templates') IS NOT NULL THEN
        ALTER TABLE public.plugin_content_templates NO FORCE ROW LEVEL SECURITY;
        ALTER TABLE public.plugin_content_templates DISABLE ROW LEVEL SECURITY;
        ALTER TABLE public.plugin_content_templates ALTER COLUMN owner_id SET DEFAULT 1;
        ALTER TABLE public.plugin_content_template_uses NO FORCE ROW LEVEL SECURITY;
        ALTER TABLE public.plugin_content_template_uses DISABLE ROW LEVEL SECURITY;
        ALTER TABLE public.plugin_content_template_uses ALTER COLUMN owner_id SET DEFAULT 1;
    END IF;
    -- 0246 (plugin_content_policies), when this schema has it; same reason
    -- as 0011.
    IF to_regclass('public.plugin_content_policies') IS NOT NULL THEN
        ALTER TABLE public.plugin_content_policies NO FORCE ROW LEVEL SECURITY;
        ALTER TABLE public.plugin_content_policies DISABLE ROW LEVEL SECURITY;
        ALTER TABLE public.plugin_content_policies ALTER COLUMN owner_id SET DEFAULT 1;
    END IF;
    -- 0248 (plugin_post_metrics), when this schema has it; same reason as
    -- 0011.
    IF to_regclass('public.plugin_post_metrics') IS NOT NULL THEN
        ALTER TABLE public.plugin_post_metrics NO FORCE ROW LEVEL SECURITY;
        ALTER TABLE public.plugin_post_metrics DISABLE ROW LEVEL SECURITY;
        ALTER TABLE public.plugin_post_metrics ALTER COLUMN owner_id SET DEFAULT 1;
    END IF;
    -- 0252 (officer_kpi_baselines), when this schema has it; same reason as
    -- 0011.
    IF to_regclass('public.officer_kpi_baselines') IS NOT NULL THEN
        ALTER TABLE public.officer_kpi_baselines NO FORCE ROW LEVEL SECURITY;
        ALTER TABLE public.officer_kpi_baselines DISABLE ROW LEVEL SECURITY;
        ALTER TABLE public.officer_kpi_baselines ALTER COLUMN owner_id SET DEFAULT 1;
    END IF;
    -- 0255 (push_log), when this schema has it; same reason as 0011.
    IF to_regclass('public.push_log') IS NOT NULL THEN
        ALTER TABLE public.push_log NO FORCE ROW LEVEL SECURITY;
        ALTER TABLE public.push_log DISABLE ROW LEVEL SECURITY;
        ALTER TABLE public.push_log ALTER COLUMN owner_id SET DEFAULT 1;
    END IF;
    -- 0269 (codex_llm_requests), when this schema has it; same reason as 0011.
    IF to_regclass('public.codex_llm_requests') IS NOT NULL THEN
        ALTER TABLE public.codex_llm_requests NO FORCE ROW LEVEL SECURITY;
        ALTER TABLE public.codex_llm_requests DISABLE ROW LEVEL SECURITY;
        ALTER TABLE public.codex_llm_requests ALTER COLUMN owner_id SET DEFAULT 1;
    END IF;
    -- 0158 (fleet_actions), when this schema has it; same reason as 0011.
    IF to_regclass('public.fleet_actions') IS NOT NULL THEN
        ALTER TABLE public.fleet_actions NO FORCE ROW LEVEL SECURITY;
        ALTER TABLE public.fleet_actions DISABLE ROW LEVEL SECURITY;
        ALTER TABLE public.fleet_actions ALTER COLUMN owner_id SET DEFAULT 1;
    END IF;
    -- 0161 (morning_reports), when this schema has it; same reason as 0011.
    IF to_regclass('public.morning_reports') IS NOT NULL THEN
        ALTER TABLE public.morning_reports NO FORCE ROW LEVEL SECURITY;
        ALTER TABLE public.morning_reports DISABLE ROW LEVEL SECURITY;
        ALTER TABLE public.morning_reports ALTER COLUMN owner_id SET DEFAULT 1;
    END IF;
    -- 0119 (officer_pr_loops), when this schema has it; same reason as 0011.
    IF to_regclass('public.officer_pr_loops') IS NOT NULL THEN
        ALTER TABLE public.officer_pr_loops NO FORCE ROW LEVEL SECURITY;
        ALTER TABLE public.officer_pr_loops DISABLE ROW LEVEL SECURITY;
        ALTER TABLE public.officer_pr_loops ALTER COLUMN owner_id SET DEFAULT 1;
    END IF;
    -- 0086 (session_tags), when this schema has it; same reason as 0011.
    IF to_regclass('public.session_tags') IS NOT NULL THEN
        ALTER TABLE public.session_tags NO FORCE ROW LEVEL SECURITY;
        ALTER TABLE public.session_tags DISABLE ROW LEVEL SECURITY;
        ALTER TABLE public.session_tags ALTER COLUMN owner_id SET DEFAULT 1;
    END IF;
    -- 0089 (asks), when this schema has it; same reason as 0011.
    IF to_regclass('public.asks') IS NOT NULL THEN
        ALTER TABLE public.asks NO FORCE ROW LEVEL SECURITY;
        ALTER TABLE public.asks DISABLE ROW LEVEL SECURITY;
        ALTER TABLE public.asks ALTER COLUMN owner_id SET DEFAULT 1;
    END IF;
    -- 0093 (host_dispatches), when this schema has it; same reason as 0011.
    IF to_regclass('public.host_dispatches') IS NOT NULL THEN
        ALTER TABLE public.host_dispatches NO FORCE ROW LEVEL SECURITY;
        ALTER TABLE public.host_dispatches DISABLE ROW LEVEL SECURITY;
        ALTER TABLE public.host_dispatches ALTER COLUMN owner_id SET DEFAULT 1;
    END IF;
    -- 0094 (notify_preferences), when this schema has it; same reason as 0011.
    IF to_regclass('public.notify_preferences') IS NOT NULL THEN
        ALTER TABLE public.notify_preferences NO FORCE ROW LEVEL SECURITY;
        ALTER TABLE public.notify_preferences DISABLE ROW LEVEL SECURITY;
        ALTER TABLE public.notify_preferences ALTER COLUMN owner_id SET DEFAULT 1;
    END IF;
    -- 0118 (officer_types, officer_defs, officer_items, officer_schedules),
    -- when this schema has them; same reason as 0011.
    IF to_regclass('public.officer_types') IS NOT NULL THEN
        ALTER TABLE public.officer_types NO FORCE ROW LEVEL SECURITY;
        ALTER TABLE public.officer_types DISABLE ROW LEVEL SECURITY;
        ALTER TABLE public.officer_types ALTER COLUMN owner_id SET DEFAULT 1;
        ALTER TABLE public.officer_defs NO FORCE ROW LEVEL SECURITY;
        ALTER TABLE public.officer_defs DISABLE ROW LEVEL SECURITY;
        ALTER TABLE public.officer_defs ALTER COLUMN owner_id SET DEFAULT 1;
        ALTER TABLE public.officer_items NO FORCE ROW LEVEL SECURITY;
        ALTER TABLE public.officer_items DISABLE ROW LEVEL SECURITY;
        ALTER TABLE public.officer_items ALTER COLUMN owner_id SET DEFAULT 1;
        ALTER TABLE public.officer_schedules NO FORCE ROW LEVEL SECURITY;
        ALTER TABLE public.officer_schedules DISABLE ROW LEVEL SECURITY;
        ALTER TABLE public.officer_schedules ALTER COLUMN owner_id SET DEFAULT 1;
    END IF;
    -- 0116 (pages, page_versions, page_links, page_responses), when this
    -- schema has them; same reason as 0011.
    IF to_regclass('public.pages') IS NOT NULL THEN
        ALTER TABLE public.pages NO FORCE ROW LEVEL SECURITY;
        ALTER TABLE public.pages DISABLE ROW LEVEL SECURITY;
        ALTER TABLE public.pages ALTER COLUMN owner_id SET DEFAULT 1;
        ALTER TABLE public.page_versions NO FORCE ROW LEVEL SECURITY;
        ALTER TABLE public.page_versions DISABLE ROW LEVEL SECURITY;
        ALTER TABLE public.page_versions ALTER COLUMN owner_id SET DEFAULT 1;
        ALTER TABLE public.page_links NO FORCE ROW LEVEL SECURITY;
        ALTER TABLE public.page_links DISABLE ROW LEVEL SECURITY;
        ALTER TABLE public.page_links ALTER COLUMN owner_id SET DEFAULT 1;
        ALTER TABLE public.page_responses NO FORCE ROW LEVEL SECURITY;
        ALTER TABLE public.page_responses DISABLE ROW LEVEL SECURITY;
        ALTER TABLE public.page_responses ALTER COLUMN owner_id SET DEFAULT 1;
    END IF;
    -- 0108 (cc_account_usage), when this schema has it; same reason as 0011.
    IF to_regclass('public.cc_account_usage') IS NOT NULL THEN
        ALTER TABLE public.cc_account_usage NO FORCE ROW LEVEL SECURITY;
        ALTER TABLE public.cc_account_usage DISABLE ROW LEVEL SECURITY;
        ALTER TABLE public.cc_account_usage ALTER COLUMN owner_id SET DEFAULT 1;
    END IF;
    -- 0113 (ask_attempts), when this schema has it; same reason as 0011.
    IF to_regclass('public.ask_attempts') IS NOT NULL THEN
        ALTER TABLE public.ask_attempts NO FORCE ROW LEVEL SECURITY;
        ALTER TABLE public.ask_attempts DISABLE ROW LEVEL SECURITY;
        ALTER TABLE public.ask_attempts ALTER COLUMN owner_id SET DEFAULT 1;
    END IF;
    -- 0100 (chief_proposals), when this schema has it; same reason as 0011.
    IF to_regclass('public.chief_proposals') IS NOT NULL THEN
        ALTER TABLE public.chief_proposals NO FORCE ROW LEVEL SECURITY;
        ALTER TABLE public.chief_proposals DISABLE ROW LEVEL SECURITY;
        ALTER TABLE public.chief_proposals ALTER COLUMN owner_id SET DEFAULT 1;
    END IF;
    -- 0104 (plugin_handoffs), when this schema has it; same reason as 0011.
    IF to_regclass('public.plugin_handoffs') IS NOT NULL THEN
        ALTER TABLE public.plugin_handoffs NO FORCE ROW LEVEL SECURITY;
        ALTER TABLE public.plugin_handoffs DISABLE ROW LEVEL SECURITY;
        ALTER TABLE public.plugin_handoffs ALTER COLUMN owner_id SET DEFAULT 1;
    END IF;
    -- 0107 (routing_rules, chief_turn_usage, plugin_message_handling), when
    -- this schema has them; same reason as 0011.
    IF to_regclass('public.routing_rules') IS NOT NULL THEN
        ALTER TABLE public.routing_rules NO FORCE ROW LEVEL SECURITY;
        ALTER TABLE public.routing_rules DISABLE ROW LEVEL SECURITY;
        ALTER TABLE public.routing_rules ALTER COLUMN owner_id SET DEFAULT 1;
        ALTER TABLE public.chief_turn_usage NO FORCE ROW LEVEL SECURITY;
        ALTER TABLE public.chief_turn_usage DISABLE ROW LEVEL SECURITY;
        ALTER TABLE public.chief_turn_usage ALTER COLUMN owner_id SET DEFAULT 1;
        ALTER TABLE public.plugin_message_handling NO FORCE ROW LEVEL SECURITY;
        ALTER TABLE public.plugin_message_handling DISABLE ROW LEVEL SECURITY;
        ALTER TABLE public.plugin_message_handling ALTER COLUMN owner_id SET DEFAULT 1;
    END IF;
END
$$;

COMMIT;
