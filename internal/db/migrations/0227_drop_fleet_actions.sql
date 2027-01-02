-- muster 0227 — FLEET PROPOSALS REMOVED: THE ACTION LOG IS DROPPED
-- (docs/schema.md; docs/chief.md "Fleet digest").
--
-- Fleet proposals (MUSTER_FLEET_ORCHESTRATION=propose: the chief's
-- session_instruct, session_answer, session_wrap, work_reassign and
-- fleet_actions_list tools, the digest's Proposed cards, the automatic
-- "Write handoff, then close" and ci_result proposals, the "N proposals
-- waiting" push and notice) are gone from the code. This drops their log:
--
--   fleet_actions                       the table (0158, widened by 0159),
--       with its append-only trigger, its row-level security policy and its
--       indexes;
--   fleet_actions_append_only()         the trigger's function.
--
-- Before the drop, what the removed code would otherwise have left behind:
--
--   send_queue rows a fleet card queued (fleet_action_id set, still
--       'queued') are CANCELLED: nothing gates them now, so the worker would
--       paste the chief's text as if a person had queued it. A row already
--       'sending' is past cancelling and finishes. Finished rows are left to
--       the queue's own 7-day prune.
--   open "N proposals waiting" Attention notices (muster's own, labelled
--       "Fleet proposals") are CANCELLED: the digest group they pointed at is
--       no longer drawn.
--
-- KEPT, deliberately, so an older image still runs after this migration:
--   send_queue.fleet_action_id (and send_queue_one_origin, which names it):
--       no longer read or written; every image since 0158 selects the
--       column.
--   fleet_owner_marks.proposals_pushed_at / proposals_push_ids (0158, 0192):
--       no longer read or written; an image since 0192 writes them on
--       every pass, even with fleet proposals off.
-- A later migration may drop them once no image that reads them is deployed.
--
-- Every statement is idempotent. Must apply after its predecessor, 0226 (the
-- contiguity test refuses a gap). 🔴 RENUMBER IT at merge if main moved.
--
-- ROLLBACK. 🔴 An older image finds fleet_actions GONE. With
-- MUSTER_FLEET_ORCHESTRATION unset or off its server never reads the table
-- and runs as before (a demo deployment's nightly reset, which truncates
-- it, fails until the table is back). Do NOT set
-- MUSTER_FLEET_ORCHESTRATION=propose on an older image after this migration:
-- every fleet proposal read and write fails. The cancelled rows and notices
-- stay cancelled. To bring the table back, as the system scope in one
-- transaction:
--   1. run 0158_fleet_actions.sql's statements from `CREATE TABLE IF NOT
--      EXISTS public.fleet_actions` through `CREATE TRIGGER
--      fleet_actions_append_only` (the table, owner default, indexes, row-level
--      security and its policy, grants, the append-only function and trigger)
--      and its two `ADD COLUMN IF NOT EXISTS` lines (both columns are still
--      here, so they do nothing). 🔴 SKIP 0158's last two statements, the
--      send_queue_one_origin DROP and ADD: they re-create the rule with four
--      origins and silently drop session_wake_id, which 0177 added;
--   2. run 0159_fleet_actions_answers.sql whole (it touches only
--      fleet_actions' class CHECK);
-- then:
--   DELETE FROM schema_migrations WHERE version = 227;

SET LOCAL lock_timeout = '3s';

-- send_queue and attention_asks are under FORCED row-level security, which
-- binds their owner too, so the scope is set for this transaction (the
-- migration runner sets it as well; stated so the file is right when applied
-- by hand).
SET LOCAL muster.scope = 'all';

UPDATE public.send_queue SET state = 'cancelled', finished_at = now(),
        detail = 'cancelled: fleet proposals were removed', held_until = NULL, hold_token = NULL
    WHERE fleet_action_id IS NOT NULL AND state = 'queued';

UPDATE public.attention_asks SET status = 'cancelled', resolved_at = now()
    WHERE status = 'open' AND kind = 'notice' AND system_asker AND asker_label = 'Fleet proposals';

DROP TABLE IF EXISTS public.fleet_actions;
DROP FUNCTION IF EXISTS public.fleet_actions_append_only();
