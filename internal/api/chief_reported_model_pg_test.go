package api

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/ui"
)

// THE MODEL A CHIEF TURN RAN ON IS THE RUNTIME'S READING (an operator ask: the
// chief chat's header names its model). A claude-code chief on Claude Code's
// DEFAULT has no configured model at all, so before the reading its chip named
// none ("38%") and its ⓘ said only "Claude Code's default". ccd now reports the
// model its CLI's status line names beside the window (cmd/ccd statusline.go,
// podagent.Usage.Model); the turn is recorded on it (turnModel) and the chip
// and the ⓘ's "Latest turn ran on" row name it.

// modelReportingRuntime answers every turn with reply, its usage reporting model
// and a 200k window (raw JSON fields).
func modelReportingRuntime(t *testing.T, model string) *httptest.Server {
	t.Helper()
	usage := `{"input_tokens":12,"output_tokens":34,"cache_read_input_tokens":60000,"cache_creation_input_tokens":4321,` +
		`"context_tokens":64333,"context_window":200000`
	if model != "" {
		usage += `,"model":"` + model + `"`
	}
	usage += `}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, nudgeCheckBody("noted", usage))
	}))
	t.Cleanup(srv.Close)
	return srv
}

// TestAChiefOnTheDefaultModelNamesTheModelItsRuntimeReported: a claude-code
// chief with no model of its own (the CLI's default: chiefTurnModel "") runs a
// real turn through the Responses client whose usage reports model X; the
// chat's context chip then names X and its answer fills the ⓘ's "Latest turn
// ran on" row with X. A model id no default or table produces, so the name can
// only have come from the reading. RED before the reading was carried: the row
// recorded "" and the chip named no model.
func TestAChiefOnTheDefaultModelNamesTheModelItsRuntimeReported(t *testing.T) {
	const reported = "claude-reported-sentinel-9-20261111"
	f := newChatsFixture(t, agents.KindClaudeCode)
	rt := modelReportingRuntime(t, reported)
	f.srv.ext.Gateway = ccdGateway{url: rt.URL + "/v1/responses"}
	ctx := asUser(1)
	sess, err := f.srv.primarySession(ctx, f.chief)
	if err != nil {
		t.Fatal(err)
	}
	if m := chiefTurnModel(f.chief, sess); m != "" {
		t.Fatalf("control: the chief is configured on %q, want the CLI's default", m)
	}
	if _, err := f.srv.chatTurn(ctx, f.chief, sess.SessionKey, "which model are you on?", nil); err != nil {
		t.Fatalf("the turn: %v", err)
	}
	w := f.call(t, http.MethodGet, ui.ChiefContextPath(f.chief.Name, sess.ID), nil, f.operator())
	body := w.Body.String()
	if _, _, title := chipReading(body); title != reported+" — 64,333 of 200,000 tokens (32%)" {
		t.Errorf("the chip's readout: %q; want it to name %s (body %s)", title, reported, body)
	}
	if !strings.Contains(body, `data-chief-info-ran="`+reported+`"`) {
		t.Errorf("the ⓘ's latest-turn row does not name %s: %s", reported, body)
	}
}

// TestAReportedModelBeatsTheConfiguredOne: a session started on a configured
// model ("opus", an alias) whose turn reports the id it resolved to is
// recorded on the REPORTED id; a turn that reports none keeps the configured
// one. Through the real turn path (turnModel's rule is pinned on literals by
// TestTurnModelPrefersTheReading).
func TestAReportedModelBeatsTheConfiguredOne(t *testing.T) {
	for _, c := range []struct{ reported, want string }{
		{"claude-opus-5-5-20261201", "claude-opus-5-5-20261201"},
		{"", "opus"},
	} {
		f := newChatsFixture(t, agents.KindClaudeCode)
		rt := modelReportingRuntime(t, c.reported)
		f.srv.ext.Gateway = ccdGateway{url: rt.URL + "/v1/responses"}
		ctx := asUser(1)
		sess, err := agents.NewPG(f.pool).CreateSessionOn(ctx, f.chief.ID, f.chief.Name, agents.SessionRuntimeClaudeCode, "opus")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.srv.chatTurn(ctx, f.chief, sess.SessionKey, "and now?", nil); err != nil {
			t.Fatalf("reported %q: the turn: %v", c.reported, err)
		}
		got, found := f.srv.chatContext(ctx, sess)
		if !found || got.model != c.want {
			t.Errorf("reported %q on a session configured on opus: recorded %q (found %v), want %q", c.reported, got.model, found, c.want)
		}
	}
}
