package db_test

import (
	"strconv"
	"strings"
	"testing"
)

// TestMigration0266CodexRuntime: at version 265 every CHECK a Codex window or
// a Codex ask meets refuses it BY NAME; after 0266 each stores it, the rows and
// values from before still pass, and a value that names no runtime is still
// refused by the same constraint. Every constraint is left validated, and
// re-applying the file is harmless.
func TestMigration0266CodexRuntime(t *testing.T) {
	ctx := ctx0006(t)
	pool := freshAt(ctx, t, "ms_0266_codex", 265)
	agent := scanID(ctx, t, pool, `INSERT INTO agents (owner_id, name, namespace) VALUES (1, 'codex-agent', 'ns-codex') RETURNING id`)
	plugin := scanID(ctx, t, pool, `INSERT INTO plugins (owner_id, name, label, token_hash, data_scope)
		VALUES (1, 'plugin-codex', 'Example inbox', 'pluginhash-codex', 'example') RETURNING id`)
	message := scanID(ctx, t, pool, `INSERT INTO plugin_messages (owner_id, plugin_id, external_id, body, status, agent_id)
		VALUES (1, $1, 'ext-codex', 'hello', 'delivering', $2) RETURNING id`, plugin, agent)

	const (
		claude   = "0b2c3d4e-5f60-4718-8a9b-0c1d2e3f4a5b"
		opencode = "opencode:ses_0fixture"
		codex    = "codex:01900000-0000-7000-8000-00000000000a"
	)
	keys := []string{claude, opencode}
	n := 0
	var after []func() // each CHECK's second half, run once 0266 is applied
	for _, c := range []struct {
		check string
		write func(v string) error
		had   []string
		add   []string
		never string
	}{
		{"agent_focus_subject_check", func(v string) error {
			_, err := pool.Exec(ctx, `INSERT INTO agent_focus (owner_id, subject_kind, subject_key, title) VALUES (1, 'mirror', $1, 't')
				ON CONFLICT DO NOTHING`, v)
			return err
		}, keys, []string{codex}, "gemini:abc"},
		{"agent_focus_history_subject_check", func(v string) error {
			_, err := pool.Exec(ctx, `INSERT INTO agent_focus_history (owner_id, subject_kind, subject_key, title) VALUES (1, 'mirror', $1, 't')`, v)
			return err
		}, keys, []string{codex}, "gemini:abc"},
		{"session_routes_key_check", func(v string) error {
			_, err := pool.Exec(ctx, `INSERT INTO session_routes (owner_id, route_id, plugin_message_id, agent_id, target_kind, target_key,
				timeout_at, state, finished_at) VALUES (1, 'rt_' || substr(md5($2), 1, 24), $3, $4, 'mirror', $1, now() + interval '1 hour', 'failed', now())`,
				v, "route-codex-"+strconv.Itoa(n), message, agent)
			return err
		}, keys, []string{codex}, "gemini:abc"},
		{"attention_asks_mirror_session_check", func(v string) error {
			_, err := pool.Exec(ctx, `INSERT INTO attention_asks (owner_id, mirror_host, mirror_session, question, expires_at)
				VALUES (1, 'ws', $1, 'which way?', now() + interval '1 hour')`, v)
			return err
		}, keys, []string{codex}, "gemini:abc"},
		{"session_wakes_mirror_session_check", func(v string) error {
			_, err := pool.Exec(ctx, `INSERT INTO session_wakes (owner_id, kind, ask_id, mirror_host, mirror_session)
				VALUES (1, 'ask_answered', $2, 'ws', $1)`, v, 1000+n)
			return err
		}, []string{claude}, []string{opencode, codex}, "gemini:abc"},
		{"session_wakes_via_session_check", func(v string) error {
			_, err := pool.Exec(ctx, `INSERT INTO session_wakes (owner_id, kind, ask_id, mirror_host, mirror_session, via_host, via_session)
				VALUES (1, 'ask_answered', $2, 'ws', 'abc', 'ws', $1)`, v, 1000+n)
			return err
		}, []string{claude}, []string{opencode, codex}, "gemini:abc"},
		{"asks_kind_check", func(v string) error {
			_, err := pool.Exec(ctx, `INSERT INTO asks (owner_id, kind, runtime) VALUES (1, $1, 'agent')`, v)
			return err
		}, []string{"plain_text", "ask_user_question", "attention_ask", "opencode_question", "opencode_permission"},
			[]string{"codex_question", "codex_permission"}, "codex"},
		{"asks_runtime_check", func(v string) error {
			_, err := pool.Exec(ctx, `INSERT INTO asks (owner_id, kind, runtime) VALUES (1, 'plain_text', $1)`, v)
			return err
		}, []string{"claude-code", "opencode", "agent"}, []string{"codex"}, "gemini"},
		{"ask_attempts_runtime_check", func(v string) error {
			_, err := pool.Exec(ctx, `INSERT INTO ask_attempts (owner_id, runtime, door, action, method, outcome, reason)
				VALUES (1, $1, 'card', 'submit', 'typed', 'ok', 'typed')`, v)
			return err
		}, []string{"claude-code", "opencode"}, []string{"codex"}, "agent"},
		{"host_dispatches_runtime_check", func(v string) error {
			_, err := pool.Exec(ctx, `INSERT INTO host_dispatches (owner_id, host, runtime, repo, reservation_id) VALUES (1, 'ws', $1, 'o/r', $2)`, v, 1000+n)
			return err
		}, []string{"claude", "opencode"}, []string{"codex"}, "gemini"},
		{"chief_proposals_target_check", func(v string) error {
			_, err := pool.Exec(ctx, `INSERT INTO chief_proposals (owner_id, kind, chief_agent, owner_message, subject_key, subject_runtime,
				subject_host, subject_tmux_session, subject_tmux_window, target) VALUES (1, 'end_session', 1, 1, 'k', 'claude', 'ws', 's', '@1', $1)`, v)
			return err
		}, []string{"", "host/ws/claude", "host/ws/opencode"}, []string{"host/ws/codex"}, "host/ws/gemini"},
	} {
		write := func(v string) error { n++; return c.write(v) }
		refused := func(when, v string) {
			t.Helper()
			if err := write(v); err == nil || !strings.Contains(err.Error(), `"`+c.check+`"`) {
				t.Errorf("%s 0266, %s did not refuse %q: %v", when, c.check, v, err)
			}
		}
		stored := func(when, v string) {
			t.Helper()
			if err := write(v); err != nil {
				t.Errorf("%s 0266, %s refused %q: %v", when, c.check, v, err)
			}
		}
		for _, v := range c.had {
			stored("before", v)
		}
		for _, v := range c.add {
			refused("before", v)
		}
		after = append(after, func() {
			for _, v := range append(append([]string{}, c.had...), c.add...) {
				stored("after", v)
			}
			refused("after", c.never)
			var valid bool
			if err := pool.QueryRow(ctx, `SELECT convalidated FROM pg_constraint WHERE conname = $1`, c.check).Scan(&valid); err != nil || !valid {
				t.Errorf("%s is not validated (%v)", c.check, err)
			}
		})
	}
	applyThroughFrom(ctx, t, pool, 266)
	for _, check := range after {
		check()
	}
	if _, err := pool.Exec(ctx, readMigration(t, "0266_codex_runtime.sql")); err != nil {
		t.Fatalf("re-applying 0266: %v", err)
	}
}
