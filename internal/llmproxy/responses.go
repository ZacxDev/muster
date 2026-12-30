package llmproxy

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptrace"
	"regexp"
	"strings"
	"sync/atomic"
	"time"

	"github.com/ZacxDev/muster/internal/metrics"
	"github.com/ZacxDev/muster/internal/openaiprice"
	"github.com/ZacxDev/muster/internal/openaireq"
)

// ---------------------------------------------------------------------------
// OPENAI'S RESPONSES API, FOR A CONTAINER'S CODEX (docs/codex-containers.md).
//
// Codex in a container calls POST /llm/v1/responses with its container's own muster
// token. The door (internal/api codex_containers.go) decides who may, on which model; this
// proxies the request with muster's OpenAI key, which exists nowhere else.
//
// 🔴 THE API REPORTS TOKENS, NEVER DOLLARS, so what muster books is its own price table
// (internal/openaiprice) times the tokens reported. Everything that would make a request
// cost something the table does not say is therefore taken out or refused (internal/openaireq):
//
//   - the model is the caller's pin, whatever the body names;
//   - service_tier is always "default": "auto", and none, follow the OpenAI project's own
//     setting, which can be a tier at twice the price;
//   - a tool OpenAI itself runs (web search, a code container, file search, an MCP server
//     it connects to) is charged by the call, and can reach where the container cannot;
//   - an input that is only a reference (a file, a URL, a stored item) costs what its size
//     here does not show;
//   - a prompt-cache write kept 12 hours costs twice one kept 30 minutes.
//
// 🔴 HOLD, SEND, SETTLE. Before it is sent, a request holds the most it can cost
// (openaiprice.MostInputUSD on its size, max_output_tokens on its answer) against the
// budget. Its size is what OpenAI counts it to be (countInput); when that cannot be had, a
// token for every byte, several times too many. To be counted it is sent whole, so a
// request the budget has no room for whatever its size (Room) is refused before that, and
// how often an agent may ask is bounded (responses_count.go). Then it is settled at what it cost, or, whenever that is not known (cancelled,
// broken off, timed out, an answer with no usage), at the WHOLE hold: what is booked is
// never below what OpenAI may charge. Only a request that never reached OpenAI, or that it
// refused (4xx), settles at nothing.
// ---------------------------------------------------------------------------

// OpenAIUpstream is the API base a Responses proxy sends to unless Config.Upstream says
// otherwise; ResponsesPath the one path it calls.
const (
	OpenAIUpstream = "https://api.openai.com/v1"
	ResponsesPath  = "/responses"
	// ResponsesCountPath says how many tokens a request's input is, and runs no model.
	ResponsesCountPath = ResponsesPath + "/input_tokens"
)

const (
	// responsesTimeout ends a request that OpenAI neither finishes nor fails.
	responsesTimeout = 30 * time.Minute
	// responsesCountTimeout is how long a count may keep the request itself waiting.
	responsesCountTimeout = 10 * time.Second
	// responsesMaxEvent bounds one event: the last one carries the whole answer.
	responsesMaxEvent = 32 << 20
	// responsesOverheadTokens is what the API may add to a request's own input.
	responsesOverheadTokens = 2_000
	// ResponsesMaxOutput is the answer a request may write unless it, or the budget left,
	// says less. ResponsesMinOutput is the least worth sending a request for.
	ResponsesMaxOutput, ResponsesMinOutput = 64_000, 2_048
)

// ResponsesCaller is who a Responses request is for.
type ResponsesCaller struct {
	// Label names it in the metrics, the log and the audit record.
	Label     string
	AgentID   int64
	AgentName string
	Model     openaiprice.Model
	Key       string
	Ledger    ResponsesLedger
}

// ResponsesAsk is a request asking to be sent: the most its input can cost, what each
// token of its answer can, and how many it asks for.
type ResponsesAsk struct {
	Day                    time.Time
	Model                  string
	InputUSD, USDPerOutput float64
	MaxOutput              int64
}

// ResponsesHold is the ledger's answer: a Refusal (nothing is held), or the answer it may
// write and what is held for it.
type ResponsesHold struct {
	Refusal   string
	MaxOutput int64
	USD       float64
	ID        int64
}

// ResponsesUsage settles a hold. Estimated: what it cost is not known, and USD is the hold.
type ResponsesUsage struct {
	Tokens    openaiprice.Tokens
	USD       float64
	Estimated bool
}

// ResponsesLedger is the budget: Hold before a request is sent, Settle once after it. Room
// holds nothing: it is the refusal Hold would give ask as things are, "" when there is none.
//
// 🔴 A HOLD THAT IS NEVER SETTLED KEEPS COUNTING, in full: muster died, or the write
// failed, and the request may have been charged.
type ResponsesLedger interface {
	Room(ctx context.Context, ask ResponsesAsk) (refusal string, err error)
	Hold(ctx context.Context, ask ResponsesAsk) (ResponsesHold, error)
	Settle(ctx context.Context, id int64, u ResponsesUsage) error
}

// RefuseResponses writes an OpenAI-shaped error. 🔴 muster's own are always 400: Codex
// ends the turn on one with its text, and sends again after a 429 or a 5xx.
func RefuseResponses(w http.ResponseWriter, status int, msg string) {
	b, _ := json.Marshal(map[string]any{"error": map[string]string{"type": "invalid_request_error", "message": "muster: " + msg}})
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_, _ = w.Write(b)
}

// responsesHeaders are the request headers sent on. The last one says how the body is
// shaped (tools as an input item), which Codex uses for every current model.
var responsesHeaders = []string{"Accept", "User-Agent", "X-Openai-Internal-Codex-Responses-Lite"}

// responsesEvent is what muster reads of an event.
type responsesEvent struct {
	Type     string `json:"type"`
	Response struct {
		ID          string `json:"id"`
		Model       string `json:"model"`
		ServiceTier string `json:"service_tier"`
		Usage       *struct {
			Input  *int64 `json:"input_tokens"`
			Output *int64 `json:"output_tokens"`
			In     struct {
				Cached int64 `json:"cached_tokens"`
				Write  int64 `json:"cache_write_tokens"`
			} `json:"input_tokens_details"`
		} `json:"usage"`
	} `json:"response"`
}

// tierFactor is what a tier multiplies the standard price by. muster asks for the
// standard one; the answer says which it was. An unknown one counts as the dearest.
func tierFactor(tier string) float64 {
	switch tier {
	case "", "default", "auto", "flex":
		return 1
	case "priority", "fast":
		return 2
	}
	return 6
}

// cost is what the answer cost, ok false when it does not say.
func (e responsesEvent) cost(pin openaiprice.Model) (openaiprice.Tokens, float64, bool) {
	u := e.Response.Usage
	if u == nil || u.Input == nil || u.Output == nil || *u.Input < 0 || *u.Output < 0 || u.In.Cached < 0 || u.In.Write < 0 {
		return openaiprice.Tokens{}, 0, false
	}
	t := openaiprice.Tokens{Input: *u.Input, Output: *u.Output, Cached: u.In.Cached, CacheWrite: u.In.Write}
	usd := pin.USD(t)
	if e.Response.Model != "" {
		served, ok := openaiprice.Served(e.Response.Model)
		if !ok {
			return openaiprice.Tokens{}, 0, false // served by a model with no price
		}
		usd = max(usd, served.USD(t))
	}
	return t, usd * tierFactor(e.Response.ServiceTier), true
}

// openAIKeyish is a key or an organisation as OpenAI's own errors quote them, masked ones
// included ("sk-proj-****abcd").
var openAIKeyish = regexp.MustCompile(`\b(sk|org|proj)[-_][^\s"',;)]+`)

// redactOpenAI is redactError for OpenAI's error texts.
func redactOpenAI(b []byte, key string) []byte {
	return openAIKeyish.ReplaceAll(redactError(b, key), []byte("[redacted]"))
}

func setResponsesHeaders(up, r *http.Request, key string) {
	for _, h := range responsesHeaders {
		if v := r.Header.Get(h); v != "" {
			up.Header.Set(h, v)
		}
	}
	up.Header.Set("Content-Type", "application/json")
	up.Header.Set("Accept-Encoding", "identity")
	up.Header.Set("Authorization", "Bearer "+key)
}

// countInput is how many tokens OpenAI counts req's input to be: "the exact count the model
// will receive" (developers.openai.com/api/docs/guides/token-counting).
func (p *Proxy) countInput(r *http.Request, c ResponsesCaller, req openaireq.Request) (tokens int64, err error) {
	if err := p.counts.enter(c.AgentID, p.now()); err != nil {
		return 0, err
	}
	defer func() {
		end := countGiven
		if r.Context().Err() != nil {
			end = countLeft
		} else if err != nil {
			end = countFailed
		}
		p.counts.done(c.AgentID, p.now(), end)
	}()
	body, err := req.EncodeCount(c.Model.ID)
	if err != nil {
		return 0, err
	}
	ctx, cancel := context.WithTimeout(r.Context(), responsesCountTimeout)
	defer cancel()
	up, err := http.NewRequestWithContext(ctx, http.MethodPost, p.upstream+ResponsesCountPath, bytes.NewReader(body))
	if err != nil {
		return 0, err
	}
	setResponsesHeaders(up, r, c.Key)
	up.Header.Set("Accept", "application/json")
	resp, err := p.http.Do(up)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxErrorBodyBytes))
	if err != nil {
		return 0, err
	}
	var n struct {
		Object string `json:"object"`
		Tokens int64  `json:"input_tokens"`
	}
	if resp.StatusCode != http.StatusOK || json.Unmarshal(b, &n) != nil || n.Object != "response.input_tokens" || n.Tokens <= 0 {
		return 0, fmt.Errorf("HTTP %d: %s", resp.StatusCode, upstreamError(b, c.Key))
	}
	return n.Tokens, nil
}

// ServeResponses proxies one POST /llm/v1/responses for c.
func (p *Proxy) ServeResponses(w http.ResponseWriter, r *http.Request, c ResponsesCaller) {
	start := p.now()
	rec := Record{Officer: c.Label, Instance: "container", AgentID: c.AgentID, AgentName: c.AgentName, Model: c.Model.ID, Provider: "openai"}
	bg := context.WithoutCancel(r.Context())
	finish := func(result string, status int) {
		rec.Result, rec.Status, rec.Duration = result, status, p.now().Sub(start)
		metrics.OfficerLLMRequests.WithLabelValues(c.Label, rec.Instance, result).Inc()
		p.log.Printf("llm proxy: agent=%q %s", c.AgentName, rec.Detail())
		if p.audit != nil {
			p.audit(bg, rec)
		}
	}
	refuse := func(result, msg string) {
		RefuseResponses(w, http.StatusBadRequest, msg)
		finish(result, http.StatusBadRequest)
	}

	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, MaxRequestBytes))
	if err != nil {
		refuse("refused_bad_request", fmt.Sprintf("the request could not be read (at most %d bytes); nothing was sent", MaxRequestBytes))
		return
	}
	if e := r.Header.Get("Content-Encoding"); e != "" && e != "identity" {
		refuse("refused_bad_request", "a compressed request is not served; nothing was sent")
		return
	}
	req, why := openaireq.Read(raw)
	if why != "" {
		refuse("refused_bad_request", why+"; nothing was sent")
		return
	}
	body, err := req.Encode(c.Model.ID, openaiprice.MaxOutputTokens)
	if err != nil {
		refuse("refused_bad_request", "the request could not be read; nothing was sent")
		return
	}
	noBudget := func(err error) {
		p.log.Printf("llm proxy: %s agent=%q: the budget could not be read (nothing run): %v", c.Label, c.AgentName, err)
		refuse("refused_store", "the budget could not be read just now, so this was not answered. Try again shortly")
	}
	asking := func(input, answer int64) ResponsesAsk {
		return ResponsesAsk{Day: Day(start), Model: c.Model.ID, InputUSD: c.Model.MostInputUSD(input), USDPerOutput: c.Model.MostOutputUSD(input), MaxOutput: answer}
	}
	// 🔴 BEFORE IT IS COUNTED: what the smallest request there is would hold.
	switch why, err := c.Ledger.Room(r.Context(), asking(responsesOverheadTokens, ResponsesMinOutput)); {
	case err != nil:
		noBudget(err)
		return
	case why != "":
		refuse("refused_budget", why)
		return
	}
	// 🔴 A TOKEN IS AT LEAST A BYTE, so a request's bytes, and the most an image can be,
	// are the most tokens it can have. The API takes none longer than MaxInputTokens.
	size, err := p.countInput(r, c, req)
	if err != nil {
		p.log.Printf("llm proxy: %s agent=%q: OpenAI did not count a request, so a token is held for every byte of it: %s",
			c.Label, c.AgentName, redactOpenAI([]byte(err.Error()), c.Key))
		size = int64(len(body)) + req.Images*openaiprice.MaxImageTokens
	}
	input := min(size+responsesOverheadTokens, openaiprice.MaxInputTokens)
	hold, err := c.Ledger.Hold(r.Context(), asking(input, ResponsesMaxOutput))
	if err != nil {
		noBudget(err)
		return
	}
	if hold.Refusal != "" {
		refuse("refused_budget", hold.Refusal)
		return
	}
	// 🔴 SETTLED ONCE, HOWEVER THIS ENDS, a panic included: at the whole hold until
	// something below knows better.
	spent := ResponsesUsage{USD: hold.USD, Estimated: true}
	settle := func() {
		rec.Input, rec.Output, rec.CacheRead, rec.CacheWrite = spent.Tokens.Input, spent.Tokens.Output, spent.Tokens.Cached, spent.Tokens.CacheWrite
		rec.CostUSD, rec.CostEstimated = spent.USD, spent.Estimated
		metrics.OfficerLLMTokens.WithLabelValues(c.Label, rec.Instance, "in").Add(float64(rec.Input))
		metrics.OfficerLLMTokens.WithLabelValues(c.Label, rec.Instance, "out").Add(float64(rec.Output))
		metrics.OfficerLLMCost.WithLabelValues(c.Label, rec.Instance).Add(spent.USD)
		if spent.Estimated {
			metrics.OfficerLLMCostEstimated.WithLabelValues(c.Label).Inc()
		}
		if err := c.Ledger.Settle(bg, hold.ID, spent); err != nil {
			metrics.OfficerLLMBookFailures.WithLabelValues(c.Label).Inc()
			p.log.Printf("llm proxy: 🔴 %s agent=%q: $%.6f could not be written; the $%.6f held for it keeps counting: %v",
				c.Label, c.AgentName, spent.USD, hold.USD, err)
		}
	}
	result, status := "upstream_error", http.StatusBadGateway
	defer func() { settle(); finish(result, status) }()

	if body, err = req.Encode(c.Model.ID, hold.MaxOutput); err != nil {
		spent = ResponsesUsage{}
		RefuseResponses(w, http.StatusBadRequest, "the request could not be read; nothing was sent")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), responsesTimeout)
	defer cancel()
	var sent atomic.Bool
	ctx = httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{WroteHeaders: func() { sent.Store(true) }})
	up, err := http.NewRequestWithContext(ctx, http.MethodPost, p.upstream+ResponsesPath, bytes.NewReader(body))
	if err != nil {
		spent = ResponsesUsage{}
		RefuseResponses(w, http.StatusBadGateway, "OpenAI could not be reached")
		return
	}
	setResponsesHeaders(up, r, c.Key)
	resp, err := p.http.Do(up)
	if err != nil {
		if !sent.Load() {
			spent = ResponsesUsage{}
		}
		p.log.Printf("llm proxy: %s agent=%q: OpenAI could not be reached: %s", c.Label, c.AgentName, redactOpenAI([]byte(err.Error()), c.Key))
		RefuseResponses(w, http.StatusBadGateway, "OpenAI could not be reached")
		return
	}
	defer resp.Body.Close()
	status = resp.StatusCode
	if status < 200 || status > 299 {
		if status < 500 {
			spent = ResponsesUsage{} // refused, or a redirect muster does not follow
		}
		result = "upstream_status"
		b, _ := io.ReadAll(io.LimitReader(resp.Body, maxErrorBodyBytes))
		switch status {
		case http.StatusUnauthorized, http.StatusForbidden:
			// 🔴 OPENAI'S TEXT QUOTES PART OF THE KEY: neither relayed nor kept.
			result = "upstream_auth"
			p.log.Printf("llm proxy: 🔴 OPENAI REFUSES MUSTER'S KEY (HTTP %d, agent %q): every Codex container fails until it is fixed",
				status, c.AgentName)
			RefuseResponses(w, http.StatusBadRequest, fmt.Sprintf("OpenAI refused muster's API key (HTTP %d). Your owner has to fix it "+
				"in muster's settings", status))
		default:
			rec.UpstreamError = upstreamError(redactOpenAI(b, c.Key), c.Key)
			if v := resp.Header.Get("Retry-After"); v != "" {
				w.Header().Set("Retry-After", v)
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(max(status, http.StatusBadRequest))
			_, _ = w.Write(redactOpenAI(b, c.Key))
		}
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	rc := http.NewResponseController(w)
	_ = rc.Flush()
	f := &framer{m: &meter{}, limit: responsesMaxEvent, data: func(b []byte) {
		var e responsesEvent
		if json.Unmarshal(b, &e) != nil {
			return
		}
		switch e.Type {
		case "response.completed", "response.incomplete", "response.failed":
			rec.MessageID, rec.StopReason = e.Response.ID, strings.TrimPrefix(e.Type, "response.")
			if t, usd, ok := e.cost(c.Model); ok {
				spent = ResponsesUsage{Tokens: t, USD: usd}
			}
		}
	}, emit: func(b []byte) error {
		if _, err := w.Write(redact(b, c.Key)); err != nil {
			return err
		}
		return rc.Flush()
	}}
	buf := make([]byte, 32<<10)
	for err = nil; err == nil; {
		var n int
		n, err = resp.Body.Read(buf)
		if n > 0 {
			if werr := f.write(buf[:n]); werr != nil {
				err = werr
			}
		}
	}
	if err == io.EOF {
		_ = f.flush()
	}
	if rec.StopReason == "completed" || rec.StopReason == "incomplete" {
		result = "ok"
	}
}
