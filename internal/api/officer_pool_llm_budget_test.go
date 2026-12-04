package api

import (
	"bytes"
	"context"
	"log"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/officers"
	"github.com/ZacxDev/muster/internal/officers/hqtest"
	"github.com/ZacxDev/muster/internal/provision"
)

// proxyOfficerServer is a server over one HQ (hqtest) and officer offT with
// tiers (its judgement pool on the LLM proxy), the proxy's store st.
type proxyOfficerServer struct {
	s     *Server
	rec   *officers.Reconciler
	hq    *hqtest.Server
	store *officerAgents
	st    *poolStore
	logs  *bytes.Buffer
}

func newProxyOfficerServer(t *testing.T, tiers string) *proxyOfficerServer {
	t.Helper()
	hq := hqtest.New(map[string]string{offTTok: offT})
	t.Cleanup(hq.Close)
	logs := &bytes.Buffer{}
	store := &officerAgents{}
	prov := &officerProv{store: store, phase: map[string]provision.Phase{}}
	s := New(nil, AuthConfig{UIPassword: testUIPassword, HookToken: testHookToken}, log.New(logs, "", 0))
	s.UseExtensions(Extensions{Agents: store, Provisioner: prov, Gateway: &repromptChat{}, SessionLiveness: stubLiveness{},
		Kinds: stubKinds{pick: "acct-one"}, Connectors: presenceStore{}})
	list, err := officers.Parse(`[{"id":"`+offT+`","hq_url":"`+hq.BaseURL()+`",`+tiers+`}]`, func(k string) string {
		return map[string]string{
			officers.TokenEnvPrefix + officers.TokenEnvSuffix(offT):  offTTok,
			officers.LLMKeyEnvPrefix + officers.TokenEnvSuffix(offT): "fixture-provider-key",
		}[k]
	}, "muster-agent-")
	if err != nil {
		t.Fatal(err)
	}
	st := &poolStore{spent: map[string]float64{}}
	rec, err := s.EnableOfficers(OfficersConfig{Officers: list, LLMStore: st, InstallSession: discardSession})
	if err != nil {
		t.Fatal(err)
	}
	return &proxyOfficerServer{s: s, rec: rec, hq: hq, store: store, st: st, logs: logs}
}

// TestTheWakeLoopReadsThePoolSpendTheProxyRefusesOn is the SEAM between the
// proxy's store and the wake loop, over the real EnableOfficers wiring: with
// the judgement pool's booked spend at its tiers.judgement.llm budget in the
// same store the proxy refuses on, a pass does not start a judgement instance
// for its claimable item (and says why, once); with the spend under it, the
// next pass does.
func TestTheWakeLoopReadsThePoolSpendTheProxyRefusesOn(t *testing.T) {
	r := newProxyOfficerServer(t, `"tiers":{"routine":{"model":"haiku"},"judgement":{"model":"deepseek/deepseek-v4-pro","llm":{"daily_budget_usd":20}}}`)
	hq, store, st, logs, rec := r.hq, r.store, r.st, r.logs, r.rec
	hq.AddTieredItem(offT, "gpu.alert", "node-j", officers.TierJudgement)
	st.mu.Lock()
	st.spent[st.key(offT, officers.TierJudgement, time.Now())] = 20
	st.mu.Unlock()
	if res := rec.Check(context.Background(), offT, true); res.Err != nil {
		t.Fatalf("pass: %+v", res)
	}
	if n := len(store.created); n != 0 {
		t.Fatalf("created %d instance(s) with the judgement pool's proxy budget spent, want none: %+v", n, store.created)
	}
	if !strings.Contains(logs.String(), "(judgement pool): its LLM budget is spent ($20.00 of $20.00") {
		t.Fatalf("no spent-budget line:\n%s", logs.String())
	}
	st.mu.Lock()
	st.spent[st.key(offT, officers.TierJudgement, time.Now())] = 19.5
	st.mu.Unlock()
	if res := rec.Check(context.Background(), offT, true); res.Err != nil {
		t.Fatalf("pass: %+v", res)
	}
	if len(store.created) != 1 || store.created[0].Name != offTJudge+"1" {
		t.Fatalf("under budget: created %+v, want judgement instance 1", store.created)
	}
}
