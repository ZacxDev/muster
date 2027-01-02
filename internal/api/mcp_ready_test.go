package api

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/agents"
)

const (
	startA = "0123456789abcdef0123456789abcdef"
	startB = "fedcba9876543210fedcba9876543210"
)

// 🔴 A CLI START HAS ITS TOOLS ONCE muster ANSWERED ITS tools/list — not its
// initialize, not another start's list, not another agent's.
func TestMCPReadyIsThisStartsToolsList(t *testing.T) {
	r := newKubeOfficerRig(t)
	a, b := r.addNamed(offKJudge+"1", 2971), r.addNamed(offKJudge+"2", 2972)
	rpc := func(ag agents.Agent, start, method string) {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"method":%q,"params":{}}`, method)))
		req.Header.Set("X-Muster-CC-Start", start)
		w := httptest.NewRecorder()
		r.s.handleMCP(w, req.WithContext(context.WithValue(req.Context(), agentCtxKey{}, ag)))
		if w.Code != http.StatusOK || strings.Contains(w.Body.String(), `"error":{`) {
			t.Fatalf("%s: %d %s", method, w.Code, w.Body.String())
		}
	}
	ready := func(ag agents.Agent, query string) (int, string) {
		req := httptest.NewRequest(http.MethodGet, "/mcp/ready?"+query, nil)
		w := httptest.NewRecorder()
		r.s.handleMCPReady(w, req.WithContext(context.WithValue(req.Context(), agentCtxKey{}, ag)))
		return w.Code, w.Body.String()
	}
	want := func(when string, ag agents.Agent, start string, listed bool) {
		t.Helper()
		code, body := ready(ag, "start="+start)
		if code != http.StatusOK || strings.Contains(body, `"listed":true`) != listed || strings.Contains(body, `"listed":false`) == listed {
			t.Fatalf("%s: %d %s; want listed=%v", when, code, body, listed)
		}
	}
	rpc(a, startA, "initialize")
	want("after initialize alone", a, startA, false)

	// A question already waiting is answered by the list itself.
	waiting := make(chan string, 1)
	go func() { _, body := ready(a, "start="+startA+"&wait=25"); waiting <- body }()
	rpc(a, startA, "tools/list")
	select {
	case body := <-waiting:
		if !strings.Contains(body, `"listed":true`) || !strings.Contains(body, `"age_ms":`) {
			t.Fatalf("the waiting question was answered %s", body)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("a question waiting for the list was not answered by it")
	}
	want("after its tools/list", a, startA, true)
	want("the same session's next start", a, startB, false)
	want("another agent asking about it", b, startA, false)
	for _, q := range []string{"", "start=", "start=short", "start=" + strings.ToUpper(startA), "start=" + startA + "&wait=x", "start=" + startA + "&wait=-1"} {
		if code, body := ready(a, q); code != http.StatusBadRequest {
			t.Errorf("?%s: %d %s, want 400", q, code, body)
		}
	}
}

// What one agent's token can make muster remember is bounded, newest kept, and
// a value that is no start's name is not kept at all.
func TestMCPStartsAreBounded(t *testing.T) {
	var m mcpStarts
	now := time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)
	m.note(1, "${CCD_CLI_START:-}", now)
	m.note(1, "", now)
	if len(m.byAgent) != 0 {
		t.Fatalf("kept %v", m.byAgent)
	}
	name := func(i int) string { return fmt.Sprintf("%032x", i) }
	for i := 0; i < 65; i++ {
		m.note(1, name(i), now.Add(time.Duration(i)*time.Second))
	}
	m.note(1, name(64), now.Add(time.Hour)) // asked again: its first answer stands
	if n := len(m.byAgent[1]); n != 64 {
		t.Fatalf("%d starts kept, want 64", n)
	}
	if _, ok, _ := m.listed(1, name(0)); ok {
		t.Error("the oldest start was kept past the bound")
	}
	if at, ok, _ := m.listed(1, name(64)); !ok || !at.Equal(now.Add(64*time.Second)) {
		t.Errorf("the newest start: %v %v", at, ok)
	}
}
