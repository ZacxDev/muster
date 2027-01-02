-- muster 0228 — CHAT INSIDE A PREVIEW (internal/previewchat; docs/ui-kit.md
-- "<muster-chat>"; docs/design/previews.md "Chat inside a preview").
--
--   preview_chat_tokens   one row per CHAT TOKEN the preview gateway minted
--       for a viewer of one preview (POST /plugin/v1/preview-chat/tokens):
--       the owner, the plugin that asked (composite FK, so a row cannot name
--       another owner's plugin), the token's sha256 (the token itself is
--       never stored), the preview id, the exact preview origin the chat may
--       be framed by and post to, the viewer key ("owner" or "share:<id>"),
--       minted_at / expires_at / revoked_at.
--   preview_chat_closed   one row per preview the gateway said closed: no
--       token is minted for it again, and its chats answer "closed".
--   preview_chats         one conversation: its public handle (26 base32, the
--       frame holds it), the preview, the viewer key, the model its viewer
--       picked from MUSTER_PREVIEW_CHAT_MODELS (NULL: the list's first),
--       created_at, closed_at.
--   preview_chat_messages one turn's message, in the provider's (Anthropic
--       Messages) content-block shape: role user or assistant, content a JSON
--       array of blocks (text, tool_use, tool_result).
--   preview_chat_llm_usage  the per-preview daily cap's book: booked cost per
--       (owner, preview, viewer, UTC day) — the viewer so each share's
--       holders get their share of the cap and the owner keeps an allowance.
--   chief_session_llm_reservations.preview_id  the ONE reservation ledger
--       (0144's) also holds a preview's requests in flight: a row is a chief
--       session's (session_id) or a preview's (preview_id), exactly one, and
--       each budget sums only its own (internal/chiefusage).
--   preview_chat_key      the ONE OpenRouter key muster minted for preview
--       chats with the operator's management key: OpenRouter's hash of it
--       (not secret: it names the key in the management API), the key sealed
--       (AES-256-GCM under a key derived from MUSTER_CONNECTOR_ENCRYPTION_KEY,
--       internal/credentials), the USD limit it was minted or last patched
--       with, and when. A server table (no owner): one row, id 1.
--
-- 🔴 EVERY TABLE BUT preview_chat_key IS OWNED AND UNDER FORCED ROW-LEVEL
-- SECURITY, in 0104's shape: a preview's chats are its OWNER's rows, written
-- through a chat token that acts as that owner (authz.ViaPreviewChat), so
-- owner_isolation is what makes another owner's chat not exist. Re-applied by
-- db.RLSOn. preview_chat_key holds no person's data and is read by the
-- server alone.
--
-- Must apply after 0227 (the contiguity test refuses a gap). Idempotent.
--
-- ROLLBACK. An older image neither reads nor writes these tables; they may
-- stay. The minted OpenRouter key stays live at OpenRouter until it is
-- deleted there (its hash is in preview_chat_key). To drop them:
--   DROP TABLE IF EXISTS public.preview_chat_messages, public.preview_chats,
--     public.preview_chat_tokens, public.preview_chat_closed,
--     public.preview_chat_llm_usage, public.preview_chat_key;
--   DELETE FROM public.chief_session_llm_reservations WHERE preview_id IS NOT NULL;
--   ALTER TABLE public.chief_session_llm_reservations
--     DROP CONSTRAINT IF EXISTS chief_session_llm_reservations_one_budget,
--     DROP COLUMN IF EXISTS preview_id, DROP COLUMN IF EXISTS preview_viewer,
--     ALTER COLUMN session_id SET NOT NULL;
--   DELETE FROM schema_migrations WHERE version = 228;

SET LOCAL lock_timeout = '3s';

CREATE TABLE IF NOT EXISTS public.preview_chat_tokens (
    id          BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    owner_id    BIGINT      NOT NULL
                DEFAULT nullif(current_setting('muster.uid', true), '')::bigint
                REFERENCES public.users (id),
    plugin_id   BIGINT      NOT NULL,
    token_hash  TEXT        NOT NULL UNIQUE CHECK (token_hash ~ '^[0-9a-f]{64}$'),
    preview_id  TEXT        NOT NULL CHECK (preview_id ~ '^[a-z2-7]{26}$'),
    origin      TEXT        NOT NULL CHECK (char_length(origin) BETWEEN 9 AND 300 AND origin LIKE 'https://%'),
    viewer      TEXT        NOT NULL CHECK (viewer ~ '^(owner|share:[1-9][0-9]{0,18})$'),
    minted_at   TIMESTAMPTZ NOT NULL,
    expires_at  TIMESTAMPTZ NOT NULL,
    revoked_at  TIMESTAMPTZ,
    CONSTRAINT preview_chat_tokens_plugin_owner_fkey FOREIGN KEY (plugin_id, owner_id)
        REFERENCES public.plugins (id, owner_id) ON DELETE CASCADE,
    CONSTRAINT preview_chat_tokens_expiry_check CHECK (expires_at > minted_at)
);
CREATE INDEX IF NOT EXISTS preview_chat_tokens_preview ON public.preview_chat_tokens (owner_id, preview_id);
ALTER TABLE public.preview_chat_tokens ALTER COLUMN owner_id
    SET DEFAULT nullif(current_setting('muster.uid', true), '')::bigint;

CREATE TABLE IF NOT EXISTS public.preview_chat_closed (
    owner_id    BIGINT      NOT NULL
                DEFAULT nullif(current_setting('muster.uid', true), '')::bigint
                REFERENCES public.users (id),
    preview_id  TEXT        NOT NULL CHECK (preview_id ~ '^[a-z2-7]{26}$'),
    closed_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (owner_id, preview_id)
);
ALTER TABLE public.preview_chat_closed ALTER COLUMN owner_id
    SET DEFAULT nullif(current_setting('muster.uid', true), '')::bigint;

CREATE TABLE IF NOT EXISTS public.preview_chats (
    id          BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    owner_id    BIGINT      NOT NULL
                DEFAULT nullif(current_setting('muster.uid', true), '')::bigint
                REFERENCES public.users (id),
    handle      TEXT        NOT NULL UNIQUE CHECK (handle ~ '^[a-z2-7]{26}$'),
    preview_id  TEXT        NOT NULL CHECK (preview_id ~ '^[a-z2-7]{26}$'),
    viewer      TEXT        NOT NULL CHECK (viewer ~ '^(owner|share:[1-9][0-9]{0,18})$'),
    model       TEXT        CHECK (model IS NULL OR char_length(model) BETWEEN 3 AND 200),
    -- a running turn's lease (internal/previewchat PGStore.LockChat)
    turn_until  TIMESTAMPTZ,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    closed_at   TIMESTAMPTZ,
    CONSTRAINT preview_chats_id_owner UNIQUE (id, owner_id)
);
CREATE INDEX IF NOT EXISTS preview_chats_preview ON public.preview_chats (owner_id, preview_id);
ALTER TABLE public.preview_chats ALTER COLUMN owner_id
    SET DEFAULT nullif(current_setting('muster.uid', true), '')::bigint;

CREATE TABLE IF NOT EXISTS public.preview_chat_messages (
    id          BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    owner_id    BIGINT      NOT NULL
                DEFAULT nullif(current_setting('muster.uid', true), '')::bigint
                REFERENCES public.users (id),
    chat_id     BIGINT      NOT NULL,
    role        TEXT        NOT NULL CHECK (role IN ('user', 'assistant')),
    content     JSONB       NOT NULL CHECK (jsonb_typeof(content) = 'array'),
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT preview_chat_messages_chat_owner_fkey FOREIGN KEY (chat_id, owner_id)
        REFERENCES public.preview_chats (id, owner_id) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS preview_chat_messages_chat ON public.preview_chat_messages (chat_id, id);
ALTER TABLE public.preview_chat_messages ALTER COLUMN owner_id
    SET DEFAULT nullif(current_setting('muster.uid', true), '')::bigint;

CREATE TABLE IF NOT EXISTS public.preview_chat_llm_usage (
    id                 BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    owner_id           BIGINT      NOT NULL
                       DEFAULT nullif(current_setting('muster.uid', true), '')::bigint
                       REFERENCES public.users (id),
    preview_id         TEXT        NOT NULL CHECK (preview_id ~ '^[a-z2-7]{26}$'),
    day                DATE        NOT NULL,
    requests           BIGINT      NOT NULL DEFAULT 0 CHECK (requests >= 0),
    input_tokens       BIGINT      NOT NULL DEFAULT 0 CHECK (input_tokens >= 0),
    output_tokens      BIGINT      NOT NULL DEFAULT 0 CHECK (output_tokens >= 0),
    cost_usd           NUMERIC(14, 6) NOT NULL DEFAULT 0 CHECK (cost_usd >= 0),
    estimated_requests BIGINT      NOT NULL DEFAULT 0 CHECK (estimated_requests >= 0),
    updated_at         TIMESTAMPTZ NOT NULL DEFAULT now(),
    viewer             TEXT        NOT NULL DEFAULT 'owner' CHECK (viewer ~ '^(owner|share:[1-9][0-9]{0,18})$'),
    CONSTRAINT preview_chat_llm_usage_one_row UNIQUE (owner_id, preview_id, viewer, day)
);
ALTER TABLE public.preview_chat_llm_usage ALTER COLUMN owner_id
    SET DEFAULT nullif(current_setting('muster.uid', true), '')::bigint;

-- The one reservation ledger (0144) holds a preview's reservations too.
ALTER TABLE public.chief_session_llm_reservations ADD COLUMN IF NOT EXISTS preview_id TEXT
    CHECK (preview_id IS NULL OR preview_id ~ '^[a-z2-7]{26}$');
ALTER TABLE public.chief_session_llm_reservations ADD COLUMN IF NOT EXISTS preview_viewer TEXT
    CHECK (preview_viewer IS NULL OR preview_viewer ~ '^(owner|share:[1-9][0-9]{0,18})$');
ALTER TABLE public.chief_session_llm_reservations ALTER COLUMN session_id DROP NOT NULL;
ALTER TABLE public.chief_session_llm_reservations DROP CONSTRAINT IF EXISTS chief_session_llm_reservations_one_budget;
ALTER TABLE public.chief_session_llm_reservations ADD CONSTRAINT chief_session_llm_reservations_one_budget
    CHECK ((session_id IS NULL) <> (preview_id IS NULL) AND (preview_id IS NULL) = (preview_viewer IS NULL));
CREATE INDEX IF NOT EXISTS chief_session_llm_reservations_preview
    ON public.chief_session_llm_reservations (owner_id, preview_id, expires_at) WHERE preview_id IS NOT NULL;

DO $$
DECLARE t TEXT;
BEGIN
  FOREACH t IN ARRAY ARRAY['preview_chat_tokens', 'preview_chat_closed', 'preview_chats', 'preview_chat_messages',
                           'preview_chat_llm_usage'] LOOP
    EXECUTE format('ALTER TABLE public.%I ENABLE ROW LEVEL SECURITY', t);
    EXECUTE format('ALTER TABLE public.%I FORCE ROW LEVEL SECURITY', t);
    EXECUTE format('DROP POLICY IF EXISTS owner_isolation ON public.%I', t);
    EXECUTE format($p$CREATE POLICY owner_isolation ON public.%I
        AS PERMISSIVE FOR ALL TO PUBLIC
        USING (
            owner_id = nullif(current_setting('muster.uid', true), '')::bigint
            OR current_setting('muster.scope', true) = 'all'
        )
        WITH CHECK (
            owner_id = nullif(current_setting('muster.uid', true), '')::bigint
            OR current_setting('muster.scope', true) = 'all'
        )$p$, t);
    EXECUTE format('GRANT SELECT, INSERT, UPDATE, DELETE ON public.%I TO muster_app', t);
  END LOOP;
END $$;

GRANT USAGE, SELECT ON SEQUENCE public.preview_chat_tokens_id_seq TO muster_app;
GRANT USAGE, SELECT ON SEQUENCE public.preview_chats_id_seq TO muster_app;
GRANT USAGE, SELECT ON SEQUENCE public.preview_chat_messages_id_seq TO muster_app;
GRANT USAGE, SELECT ON SEQUENCE public.preview_chat_llm_usage_id_seq TO muster_app;

CREATE TABLE IF NOT EXISTS public.preview_chat_key (
    id          SMALLINT    PRIMARY KEY CHECK (id = 1),
    key_hash    TEXT        NOT NULL CHECK (char_length(key_hash) BETWEEN 1 AND 200),
    sealed      BYTEA       NOT NULL,
    limit_usd   NUMERIC(14, 6) NOT NULL CHECK (limit_usd > 0),
    -- when this server minted preview chat keys (the last hour's are kept):
    -- the server-wide bound on re-mints (internal/previewchat key.go).
    mint_times  TIMESTAMPTZ[] NOT NULL DEFAULT '{}',
    minted_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);
GRANT SELECT, INSERT, UPDATE, DELETE ON public.preview_chat_key TO muster_app;
