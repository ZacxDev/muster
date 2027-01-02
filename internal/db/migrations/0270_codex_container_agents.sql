-- muster 0270 — AN AGENT, AND AN OFFICER'S INSTANCE, WHOSE CONTAINER RUNS CODEX
-- (docs/codex-containers.md).
--
--   agents   a claude-code agent whose model is one of OpenAI's ("gpt-…") runs Codex in
--       its container and no Claude Code. It is on no Claude account, so 0003's CHECK,
--       which asked every claude-code agent for one, no longer asks it. It may still
--       name one: an officer's instance keeps its account, since its officer can be
--       changed back to Claude Code. The trigger that keeps kind and account as they
--       are (0003, 0047) is untouched.
--   officer_defs   agent_cli 'codex' is now taken beside runtime 'pod' too. 0268
--       refused it, because a container ran Claude Code only.
--
-- Both only widen what is taken, so every existing row passes.
--
-- Must apply after its predecessor (the contiguity test refuses a gap); it may need
-- renumbering at merge. Not re-applied by db.RLSOn (it changes no policy, grant or
-- default). Idempotent.
--
-- ROLLBACK. An image from before this migration would start such an agent as Claude
-- Code, and an officer as nothing. So first delete the agents whose model is an OpenAI
-- one and choose Claude Code, or a machine, for such officers. Then roll the image back
-- and, optionally:
--   ALTER TABLE public.agents DROP CONSTRAINT IF EXISTS agents_cc_account_matches_kind;
--   ALTER TABLE public.agents ADD CONSTRAINT agents_cc_account_matches_kind
--     CHECK ((kind = 'claude-code') = (cc_account <> ''));
--   ALTER TABLE public.officer_defs DROP CONSTRAINT IF EXISTS officer_defs_agent_cli_check;
--   ALTER TABLE public.officer_defs ADD CONSTRAINT officer_defs_agent_cli_check
--     CHECK (agent_cli = 'claude' OR (agent_cli = 'codex' AND runtime IN ('host', 'auto')));
--   DELETE FROM schema_migrations WHERE version = 270;

SET LOCAL lock_timeout = '3s';

ALTER TABLE public.agents DROP CONSTRAINT IF EXISTS agents_cc_account_matches_kind;
ALTER TABLE public.agents ADD CONSTRAINT agents_cc_account_matches_kind
    CHECK (CASE WHEN kind = 'claude-code' THEN cc_account <> '' OR model LIKE 'gpt-_%' ELSE cc_account = '' END);

ALTER TABLE public.officer_defs DROP CONSTRAINT IF EXISTS officer_defs_agent_cli_check;
ALTER TABLE public.officer_defs ADD CONSTRAINT officer_defs_agent_cli_check
    CHECK (agent_cli IN ('claude', 'codex'));
