-- muster 0217 — THE 'task-delivery' PERSONAL API TOKEN SCOPE
-- (internal/apitokens ScopeTaskDelivery; internal/api tokenScopeRoutes;
-- docs/auth.md "Token scopes").
--
--   api_tokens.scope 'task-delivery'
--       a token that reaches only a task's delivery writes — adding a file
--       (POST /api/tasks/{id}/attachments), a comment (POST
--       /api/tasks/{id}/comments) and its status (PATCH
--       /api/tasks/{id}/status), on its owner's own tasks — so a session
--       delivering an officer's task's files holds no full token. 0199's
--       CHECK, widened by one value.
--
-- No row-level security change. Every statement is idempotent. Must apply
-- after its predecessor, 0216 (the contiguity test refuses a gap).
-- 🔴 RENUMBER IT at merge if main moved.
--
-- ROLLBACK (after rolling the image back, which reads such a token as an
-- unknown scope that reaches nothing): delete those tokens first, as the
-- system scope in one transaction, then narrow the CHECK again:
--   SET LOCAL muster.scope = 'all';
--   DELETE FROM public.api_tokens WHERE scope = 'task-delivery';
--   ALTER TABLE public.api_tokens DROP CONSTRAINT IF EXISTS api_tokens_scope_check;
--   ALTER TABLE public.api_tokens ADD CONSTRAINT api_tokens_scope_check CHECK (scope IN ('full', 'summary', 'agent-create', 'account-usage', 'content-sets'));
--   DELETE FROM schema_migrations WHERE version = 217;

SET LOCAL lock_timeout = '3s';

ALTER TABLE public.api_tokens DROP CONSTRAINT IF EXISTS api_tokens_scope_check;
ALTER TABLE public.api_tokens ADD CONSTRAINT api_tokens_scope_check
    CHECK (scope IN ('full', 'summary', 'agent-create', 'account-usage', 'content-sets', 'task-delivery'));
