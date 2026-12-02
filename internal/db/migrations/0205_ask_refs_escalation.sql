-- muster 0205 — AN ASK'S REFERENCE CARDS, AND AN ESCALATION'S QUESTION
-- (internal/askref; internal/attention Ask.Refs; internal/officers
-- EscalationAsk; internal/api ask_refs.go, officer_builtin.go;
-- docs/attention.md "Reference cards", docs/officers-builtin.md
-- "Escalating: one question, a why, options and refs").
--
--   attention_asks.refs
--       the drafts, officer items, posts and content entries an ask is about:
--       a JSON array of {"kind", "id"} — or {"kind": "post", "url"} — at most
--       5 (askref.MaxRefs). Only POINTERS: every surface reads what they name
--       when it draws the ask, under the viewer's own principal, and shows its
--       current state. NULL for an ask with none, and on every ask filed
--       before this migration.
--   officer_items.escalation
--       a builtin officer's escalating complete's question, why, options and
--       refs ({"question", "why", "options"?, "refs"?}: officers.EscalationAsk),
--       or — for an item escalated because an ask to its owner expired —
--       that ask's own question and options. What the escalation's Attention
--       ask is headed by. NULL for every other item, and on every item
--       escalated before this migration (its ask falls back to its summary).
--
-- Both are an agent's words or pointers: UNTRUSTED. The bounds are the
-- stores' (askref.Parse, attention.Clean, officers.CheckEscalationAsk); the
-- CHECKs are the backstop, so a writer that skipped them cannot store a
-- non-array, more than 5 references, or an unbounded escalation.
--
-- No row-level security change: two columns on owned tables (0025/0127's and
-- 0118/0130's policies), so a reference is readable by exactly who can read
-- its ask, and an escalation by exactly who can read its item.
--
-- Every statement is idempotent. Must apply after its predecessor, 0204 (the
-- contiguity test refuses a gap). 🔴 RENUMBER IT at merge if main moved.
--
-- ROLLBACK (after rolling the image back; an older image never reads the
-- columns — its asks show the question alone, and an escalation is raised
-- from its summary, as before):
--   ALTER TABLE public.attention_asks DROP CONSTRAINT IF EXISTS attention_asks_refs_shape;
--   ALTER TABLE public.attention_asks DROP COLUMN IF EXISTS refs;
--   ALTER TABLE public.officer_items DROP CONSTRAINT IF EXISTS officer_items_escalation_shape;
--   ALTER TABLE public.officer_items DROP COLUMN IF EXISTS escalation;
--   DELETE FROM schema_migrations WHERE version = 205;

SET LOCAL lock_timeout = '3s';

ALTER TABLE public.attention_asks ADD COLUMN IF NOT EXISTS refs JSONB;
ALTER TABLE public.attention_asks DROP CONSTRAINT IF EXISTS attention_asks_refs_shape;
ALTER TABLE public.attention_asks ADD CONSTRAINT attention_asks_refs_shape CHECK (
    refs IS NULL OR (jsonb_typeof(refs) = 'array' AND jsonb_array_length(refs) BETWEEN 1 AND 5
        AND octet_length(refs::text) <= 8192));

ALTER TABLE public.officer_items ADD COLUMN IF NOT EXISTS escalation JSONB;
ALTER TABLE public.officer_items DROP CONSTRAINT IF EXISTS officer_items_escalation_shape;
ALTER TABLE public.officer_items ADD CONSTRAINT officer_items_escalation_shape CHECK (
    escalation IS NULL OR (jsonb_typeof(escalation) = 'object' AND octet_length(escalation::text) <= 32768));
