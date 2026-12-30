package llmproxy

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/openaiprice"
)

// fakeKey is shaped like a key and is none.
const fakeKey = "sk-proj-" + "FAKEfakeFAKEfake0123"

// memLedger is a budget in memory.
type memLedger struct {
	mu       sync.Mutex
	budget   float64
	settled  map[int64]ResponsesUsage
	held     map[int64]float64
	next     int64
	readErr  error
	lastHold ResponsesAsk
}

func (l *memLedger) Room(ctx context.Context, a ResponsesAsk) (string, error) {
	probe := memLedger{budget: l.budget, readErr: l.readErr, held: map[int64]float64{}}
	l.mu.Lock()
	for _, u := range l.settled {
		probe.budget -= u.USD
	}
	for _, h := range l.held {
		probe.budget -= h
	}
	l.mu.Unlock()
	h, err := probe.Hold(ctx, a)
	return h.Refusal, err
}

func (l *memLedger) Hold(_ context.Context, a ResponsesAsk) (ResponsesHold, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.lastHold = a
	if l.readErr != nil {
		return ResponsesHold{}, l.readErr
	}
	used := 0.0
	for _, u := range l.settled {
		used += u.USD
	}
	for _, h := range l.held {
		used += h
	}
	usd := a.InputUSD + float64(a.MaxOutput)*a.USDPerOutput
	if used+usd > l.budget {
		return ResponsesHold{Refusal: "the limit is reached"}, nil
	}
	l.next++
	l.held[l.next] = usd
	return ResponsesHold{MaxOutput: a.MaxOutput, USD: usd, ID: l.next}, nil
}

func (l *memLedger) Settle(_ context.Context, id int64, u ResponsesUsage) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if _, ok := l.held[id]; !ok {
		return errors.New("settled twice, or never held")
	}
	delete(l.held, id)
	l.settled[id] = u
	return nil
}

type responsesRig struct {
	led    *memLedger
	logs   *strings.Builder
	recs   []Record
	door   *httptest.Server
	mu     sync.Mutex
	bodies []map[string]any
	heads  []http.Header
	// count answers a question for a request's size: 0, as a server that has no such answer.
	count  int64
	counts []map[string]any
	// countHold, when set, keeps each such answer waiting until it is closed.
	countHold chan struct{}
	// ahead is how far the proxy's clock is moved on.
	ahead time.Duration
}

// newResponsesRig is a proxy between a client and a stand-in OpenAI that answers with h.
func newResponsesRig(t *testing.T, budget float64, h http.HandlerFunc) *responsesRig {
	t.Helper()
	r := &responsesRig{led: &memLedger{budget: budget, settled: map[int64]ResponsesUsage{}, held: map[int64]float64{}}, logs: &strings.Builder{}}
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		b, _ := io.ReadAll(q.Body)
		var m map[string]any
		_ = json.Unmarshal(b, &m)
		if q.URL.Path == "/v1/responses/input_tokens" {
			r.mu.Lock()
			r.counts = append(r.counts, m)
			hold := r.countHold
			r.mu.Unlock()
			if hold != nil {
				<-hold
			}
			r.mu.Lock()
			defer r.mu.Unlock()
			if r.count == 0 {
				w.WriteHeader(http.StatusNotFound)
				_, _ = io.WriteString(w, `{"error":{"message":"no such path, `+fakeKey+`"}}`)
				return
			}
			_, _ = fmt.Fprintf(w, `{"object":"response.input_tokens","input_tokens":%d}`, r.count)
			return
		}
		r.mu.Lock()
		r.bodies, r.heads = append(r.bodies, m), append(r.heads, q.Header.Clone())
		r.mu.Unlock()
		if q.URL.Path != "/v1/responses" {
			t.Errorf("OpenAI was called at %s", q.URL.Path)
		}
		h(w, q)
	}))
	t.Cleanup(up.Close)
	at := time.Now()
	px, err := New(Config{Upstream: up.URL + "/v1", Logger: log.New(r.logs, "", 0),
		Now:   func() time.Time { r.mu.Lock(); defer r.mu.Unlock(); return at.Add(r.ahead) },
		Audit: func(_ context.Context, rec Record) { r.mu.Lock(); r.recs = append(r.recs, rec); r.mu.Unlock() }})
	if err != nil {
		t.Fatal(err)
	}
	sol, _ := openaiprice.Lookup("gpt-6.2-sol")
	r.door = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		px.ServeResponses(w, q, ResponsesCaller{Label: "codex", AgentID: 7, AgentName: "agent-a", Model: sol, Key: fakeKey, Ledger: r.led})
	}))
	t.Cleanup(r.door.Close)
	return r
}

func (r *responsesRig) passes(d time.Duration) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.ahead += d
}

// answered is how many requests reached the model.
func (r *responsesRig) answered() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.bodies)
}

func (r *responsesRig) post(t *testing.T, body string) (int, string) {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPost, r.door.URL, strings.NewReader(body))
	req.Header.Set("X-Muster-Token", "container-token")
	req.Header.Set("Authorization", "Bearer container-token")
	req.Header.Set("Session-Id", "s-1")
	req.Header.Set("X-Openai-Internal-Codex-Responses-Lite", "true")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

// spent waits for the one request to be settled and is what it was settled at.
func (r *responsesRig) spent(t *testing.T) ResponsesUsage {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		r.led.mu.Lock()
		if len(r.led.settled) == 1 && len(r.led.held) == 0 {
			u := r.led.settled[1]
			r.led.mu.Unlock()
			return u
		}
		r.led.mu.Unlock()
	}
	t.Fatalf("not settled once: held %v, settled %v", r.led.held, r.led.settled)
	return ResponsesUsage{}
}

func writeEvents(w http.ResponseWriter, events ...string) {
	w.Header().Set("Content-Type", "text/event-stream")
	for _, e := range events {
		_, _ = fmt.Fprintf(w, "data: %s\n\n", e)
	}
	w.(http.Flusher).Flush()
}

const (
	created = `{"type":"response.created","response":{"id":"resp_1","usage":null}}`
	hello   = `{"stream":true,"model":"gpt-9-dear","input":"hi"}`
)

// ended is a final event with the usage of openaiprice's own first case ($0.139 on Sol).
func ended(kind, more string) string {
	return `{"type":"response.` + kind + `","response":{"id":"resp_1"` + more + `,"usage":{"input_tokens":100000,` +
		`"input_tokens_details":{"cached_tokens":40000,"cache_write_tokens":10000},"output_tokens":1000,"output_tokens_details":{"reasoning_tokens":9}}}}`
}

func TestARequestIsBookedAtWhatItCost(t *testing.T) {
	for _, c := range []struct {
		name, last string
		usd        float64
		estimated  bool
	}{
		{"completed", ended("completed", ""), 0.139, false},
		{"cut short at its length", ended("incomplete", `,"model":"gpt-6.2-sol-2026-11-02"`), 0.139, false},
		{"failed, with its usage", ended("failed", ""), 0.139, false},
		{"at the tier that served it", ended("completed", `,"service_tier":"priority"`), 0.278, false},
		{"at a tier muster does not know", ended("completed", `,"service_tier":"new"`), 0.834, false},
		{"served by a dearer model", ended("completed", `,"model":"gpt-6.3-astra"`), 0.556, false},
		{"served by a cheaper one is not a discount", ended("completed", `,"model":"gpt-6-luna"`), 0.139, false},
		{"served by a model with no price", ended("completed", `,"model":"gpt-9"`), 0, true},
		{"failed, with no usage", `{"type":"response.failed","response":{"id":"resp_1"}}`, 0, true},
		{"broken off", created, 0, true},
		{"a count that is not one", strings.Replace(ended("completed", ""), "100000", "-1", 1), 0, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := newResponsesRig(t, 100, func(w http.ResponseWriter, _ *http.Request) { writeEvents(w, created, c.last) })
			if st, out := r.post(t, hello); st != 200 || !strings.Contains(out, "response.created") {
				t.Fatalf("%d %s", st, out)
			}
			u := r.spent(t)
			want := c.usd
			if c.estimated {
				want = r.led.lastHold.InputUSD + ResponsesMaxOutput*r.led.lastHold.USDPerOutput
			}
			if math.Abs(u.USD-want) > 1e-9 || u.Estimated != c.estimated {
				t.Errorf("booked $%v (estimated %v), want $%v (%v)", u.USD, u.Estimated, want, c.estimated)
			}
		})
	}
}

// A person stops a turn, or its container dies, while the answer is being written.
func TestACancelledRequestIsBookedAtTheMostItCouldCost(t *testing.T) {
	gone := make(chan struct{})
	r := newResponsesRig(t, 100, func(w http.ResponseWriter, q *http.Request) {
		writeEvents(w, created)
		<-q.Context().Done()
		close(gone)
	})
	ctx, cancel := context.WithCancel(context.Background())
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, r.door.URL, strings.NewReader(hello))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = resp.Body.Read(make([]byte, 8))
	cancel()
	resp.Body.Close()
	if u := r.spent(t); !u.Estimated || u.USD < 0.6 {
		t.Errorf("booked %+v", u)
	}
	select {
	case <-gone:
	case <-time.After(5 * time.Second):
		t.Error("OpenAI is still writing an answer nobody reads")
	}
}

func TestOnlyWhatOpenAIMayHaveChargedIsBooked(t *testing.T) {
	for st, booked := range map[int]bool{400: false, 401: false, 403: false, 429: false, 307: false, 500: true, 503: true} {
		r := newResponsesRig(t, 100, func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(st)
			_, _ = io.WriteString(w, `{"error":{"message":"Incorrect API key provided: sk-proj-****0123 in org-Abc123, `+fakeKey+`"}}`)
		})
		got, out := r.post(t, hello)
		if u := r.spent(t); (u.USD > 0) != booked {
			t.Errorf("HTTP %d: booked $%v", st, u.USD)
		}
		if want := map[int]int{401: 400, 403: 400, 307: 400}[st]; want != 0 && got != want || want == 0 && got != st {
			t.Errorf("HTTP %d reached the container as %d", st, got)
		}
		r.mu.Lock()
		all := out + r.logs.String() + fmt.Sprint(r.recs)
		r.mu.Unlock()
		for _, secret := range []string{fakeKey, "0123", "org-Abc"} {
			if strings.Contains(all, secret) {
				t.Errorf("HTTP %d: %q got out: %s", st, secret, all)
			}
		}
	}
	// Never reached: nothing is charged.
	px, _ := New(Config{Upstream: "http://127.0.0.1:1/v1", Logger: log.New(io.Discard, "", 0)})
	led := &memLedger{budget: 100, settled: map[int64]ResponsesUsage{}, held: map[int64]float64{}}
	w := httptest.NewRecorder()
	sol, _ := openaiprice.Lookup("gpt-6.2-sol")
	px.ServeResponses(w, httptest.NewRequest(http.MethodPost, "/", strings.NewReader(hello)), ResponsesCaller{Model: sol, Key: fakeKey, Ledger: led})
	if u := led.settled[1]; w.Code != http.StatusBadGateway || u.USD != 0 || len(led.held) != 0 {
		t.Errorf("unreachable: %d, %+v, held %v", w.Code, u, led.held)
	}
}

func TestTheKeyNeverReachesTheContainer(t *testing.T) {
	r := newResponsesRig(t, 100, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("X-Echo", fakeKey)
		writeEvents(w, `{"type":"response.output_text.delta","delta":"`+fakeKey+`"}`, ended("completed", ""))
	})
	_, out := r.post(t, hello)
	if strings.Contains(out, fakeKey) || strings.Contains(r.logs.String(), fakeKey) || !strings.Contains(out, "[redacted]") {
		t.Errorf("the key got out: %s\n%s", out, r.logs)
	}
	h := r.heads[0]
	if h.Get("Authorization") != "Bearer "+fakeKey {
		t.Errorf("OpenAI was sent %q", h.Get("Authorization"))
	}
	if h.Get("X-Muster-Token") != "" || h.Get("Session-Id") != "" || h.Get("X-Openai-Internal-Codex-Responses-Lite") != "true" {
		t.Errorf("headers sent on: %v", h)
	}
}

func TestSeveralRequestsAtOnceCannotPassTheLimitTogether(t *testing.T) {
	release := make(chan struct{})
	r := newResponsesRig(t, 2, func(w http.ResponseWriter, _ *http.Request) { <-release; writeEvents(w, ended("completed", "")) })
	// Each holds about $0.65 of the $2.
	codes := make(chan int, 12)
	for range 12 {
		go func() { st, _ := r.post(t, hello); codes <- st }()
	}
	refused := 0
	for range 9 {
		if st := <-codes; st == 400 {
			refused++
		}
	}
	close(release)
	for range 3 {
		if st := <-codes; st != 200 {
			t.Errorf("one with room was answered %d", st)
		}
	}
	if refused != 9 || len(r.bodies) != 3 {
		t.Errorf("%d refused, %d sent", refused, len(r.bodies))
	}
}

func TestWhatIsSentIsMustersChoice(t *testing.T) {
	r := newResponsesRig(t, 100, func(w http.ResponseWriter, _ *http.Request) { writeEvents(w, ended("completed", "")) })
	st, out := r.post(t, `{"stream":true,"model":"gpt-9-dear","service_tier":"priority","store":true,"background":true,"max_output_tokens":999999,
		"previous_response_id":"resp_0","conversation":"c","prompt":{"id":"p"},"metadata":{"a":"b"},"client_metadata":{"cwd":"/x"},
		"prompt_cache_options":{"ttl":"12h"},"prompt_cache_retention":"24h","instructions":"be brief","include":["reasoning.encrypted_content"],
		"tools":[{"type":"namespace","name":"mcp__muster","tools":[{"type":"function","name":"task_get","parameters":{"properties":{"file_url":{"type":"string"}}}}]}],
		"input":[{"type":"additional_tools","role":"developer","tools":[{"type":"custom","name":"exec"}]},
			{"role":"user","content":[{"type":"input_text","text":"a <b> & c","prompt_cache_breakpoint":{"mode":"explicit","ttl":"12h"}},
				{"type":"input_image","image_url":"data:image/png;base64,AAAA"}]},
			{"type":"function_call_output","call_id":"c1","output":"text"}]}`)
	if st != 200 {
		t.Fatalf("%d %s", st, out)
	}
	b := r.bodies[0]
	if b["model"] != "gpt-6.2-sol" || b["service_tier"] != "default" || b["store"] != false || b["max_output_tokens"] != float64(ResponsesMaxOutput) {
		t.Errorf("sent %v %v %v %v", b["model"], b["service_tier"], b["store"], b["max_output_tokens"])
	}
	for _, f := range []string{"background", "previous_response_id", "conversation", "prompt", "metadata", "client_metadata", "prompt_cache_options", "prompt_cache_retention"} {
		if _, ok := b[f]; ok {
			t.Errorf("%s was sent on", f)
		}
	}
	enc, _ := json.Marshal(b)
	if s := string(enc); strings.Contains(s, "12h") || !strings.Contains(s, `"mode":"explicit"`) || !strings.Contains(s, "file_url") || b["instructions"] != "be brief" {
		t.Errorf("sent %s", s)
	}
	// An image counts for the most one can cost: 36,000 tokens at the cache-write rate.
	if got := r.led.lastHold.InputUSD; got < 36_000*2.5/1e6 {
		t.Errorf("held $%v for a request with an image", got)
	}
}

func TestWhatThePriceDoesNotCoverIsNotSent(t *testing.T) {
	item := func(s string) string { return `{"stream":true,"input":[` + s + `]}` }
	for name, body := range map[string]string{
		"web search":                   `{"stream":true,"input":"x","tools":[{"type":"web_search"}]}`,
		"a server OpenAI connects to":  `{"stream":true,"input":"x","tools":[{"type":"mcp","server_url":"https://example.com"}]}`,
		"a code container in a group":  `{"stream":true,"input":"x","tools":[{"type":"namespace","tools":[{"type":"code_interpreter"}]}]}`,
		"tool search at OpenAI":        `{"stream":true,"input":"x","tools":[{"type":"tool_search"}]}`,
		"a tool hidden in the input":   item(`{"type":"additional_tools","tools":[{"type":"web_search"}]}`),
		"a tool in a search's answer":  item(`{"type":"tool_search_output","tools":[{"type":"file_search"}]}`),
		"a tool given twice":           `{"stream":true,"input":"x","tools":[],"tools":[{"type":"web_search"}]}`,
		"a chosen tool":                `{"stream":true,"input":"x","tool_choice":{"type":"web_search"}}`,
		"a stored item":                item(`{"type":"item_reference","id":"msg_1"}`),
		"a file by link":               item(`{"role":"user","content":[{"type":"input_file","file_url":"https://example.com/a.pdf"}]}`),
		"an image by link":             item(`{"role":"user","content":[{"type":"input_image","image_url":"https://example.com/a.png"}]}`),
		"a stored image":               item(`{"role":"user","content":[{"type":"input_image","image_url":"data:,","file_id":"file-1"}]}`),
		"an image by link from a tool": item(`{"type":"function_call_output","output":[{"type":"input_image","image_url":"https://example.com/a.png"}]}`),
		"content that is neither":      item(`{"role":"user","content":{"type":"input_file","file_id":"f"}}`),
		"not streamed":                 `{"input":"x"}`,
		"no input":                     `{"stream":true}`,
		"two bodies":                   hello + hello,
		"not JSON":                     "\x28\xb5\x2f\xfd",
	} {
		r := newResponsesRig(t, 100, func(w http.ResponseWriter, _ *http.Request) { writeEvents(w, ended("completed", "")) })
		if st, out := r.post(t, body); st != 400 || !strings.Contains(out, "nothing was sent") || len(r.bodies) != 0 || r.led.next != 0 {
			t.Errorf("%s: %d %s (sent %d, held %d)", name, st, out, len(r.bodies), r.led.next)
		}
	}
}

// 🔴 WHAT IS HELD IS WHAT OPENAI COUNTS, and a token for every byte when it does not say.
func TestALongRequestHoldsWhatOpenAICountsItToBe(t *testing.T) {
	body := `{"stream":true,"instructions":"i","prompt_cache_key":"k","reasoning":{"effort":"high"},"input":"` + strings.Repeat("four", 100_000) + `"}`
	for _, tc := range []struct {
		count int64
		held  float64
	}{
		{100_000, (100_000 + 2_000) * 2.50 / 1e6},
		{300_000, (300_000 + 2_000) * 5.00 / 1e6}, // over the line where the whole request costs double
		{5_000_000, 922_000 * 5.00 / 1e6},
	} {
		r := newResponsesRig(t, 100, func(w http.ResponseWriter, _ *http.Request) { writeEvents(w, ended("completed", "")) })
		r.count = tc.count
		if st, out := r.post(t, body); st != 200 {
			t.Fatalf("%d %s", st, out)
		}
		if got := r.led.lastHold.InputUSD; math.Abs(got-tc.held) > 1e-9 {
			t.Errorf("counted %d: held $%v for its input, want $%v", tc.count, got, tc.held)
		}
		// It counts what is sent: the same input and settings, on the same model.
		if len(r.counts) != 1 || r.counts[0]["model"] != "gpt-6.2-sol" || r.counts[0]["input"] != r.bodies[0]["input"] ||
			r.counts[0]["instructions"] != "i" || r.counts[0]["reasoning"] == nil || r.counts[0]["max_output_tokens"] != nil {
			t.Errorf("asked to count %.300v", r.counts)
		}
	}
	r := newResponsesRig(t, 100, func(w http.ResponseWriter, _ *http.Request) { writeEvents(w, ended("completed", "")) })
	if st, out := r.post(t, body); st != 200 {
		t.Fatalf("%d %s", st, out)
	}
	if got := r.led.lastHold.InputUSD; got < 400_000*5.00/1e6 || got > 403_000*5.00/1e6 {
		t.Errorf("not counted: held $%v for 400 kB", got)
	}
	if strings.Contains(r.logs.String(), fakeKey) {
		t.Errorf("the key is in the log: %s", r.logs)
	}
}

func TestABudgetThatCannotBeReadSendsNothing(t *testing.T) {
	r := newResponsesRig(t, 100, func(w http.ResponseWriter, _ *http.Request) { writeEvents(w, ended("completed", "")) })
	r.led.readErr = errors.New("down")
	if st, out := r.post(t, hello); st != 400 || len(r.bodies) != 0 {
		t.Errorf("%d %s", st, out)
	}
}
