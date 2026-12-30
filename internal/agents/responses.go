package agents

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/ZacxDev/muster/internal/cctranscript"
	"github.com/ZacxDev/muster/internal/provision"
)

// Native function-tool calling against an agent runtime's /v1/responses
// endpoint.
//
// 🔴 TOOLS REACH THE MODEL THROUGH THE REQUEST, NOT THROUGH THE AGENT'S OWN
// CONFIGURATION, and that was established by measurement rather than by reading
// a runtime's documentation. Tools are passed in the request (the flat function
// shape below) and THIS side runs the client-side call→execute→continue loop,
// dispatching each function call to an in-process handler. A runtime's own skill
// files, instruction files and tool-server configuration do NOT surface tools to
// the model over this endpoint — wiring them there looks correct, deploys
// cleanly, and silently gives the model no tools at all.
//
// ⚠ THE ENDPOINT IS NOT UNIVERSAL. Older runtime builds answer 404 here; callers
// are expected to branch on ErrResponsesUnsupported and fall back to a plain
// chat-completions call, which carries no tools.

// ErrResponsesUnsupported signals the agent runtime lacks /v1/responses (404),
// so the caller should fall back to /v1/chat/completions (no tools).
var ErrResponsesUnsupported = errors.New("agent runtime does not support /v1/responses (HTTP 404)")

// sessionKeyHeader is the request header the agent runtime reads a conversation
// key from.
//
// 🔴 ITS VALUE IS A THIRD PARTY'S WIRE PROTOCOL, NOT THIS PROJECT'S IDENTITY,
// which is why it survived the scrub with a vendor name still in it. Changing
// the spelling would not genericise anything — it would simply stop the runtime
// recognising the header, and every turn would start with an empty context
// while everything still returned 200. It is a constant so there is exactly one
// place to change if the attached runtime ever changes.
const sessionKeyHeader = "X-Openclaw-Session-Key"

// errBodyReadLimit caps how much of a non-200 response body either transport reads
// before truncating it for the error message. It is 8 KiB — 16x the 512-byte message
// cap, not "a little above" it as an earlier wording said. The point is to bound the
// READ: a limit equal to the message cap would make every long body look identically
// truncated, while this leaves room to see that a body was long.
const errBodyReadLimit = 8 << 10

// MaxToolLoopIterations caps the call→execute→continue loop per user turn.
//
// ⚠ IT IS EXPORTED SO A CALLER CAN REASON ABOUT THE CEILING IT IMPLIES: each
// iteration is its own HTTP request with its own client timeout, so a turn-level
// budget is this many multiples of that — see agentgateway.DefaultTurnTimeout,
// whose doc asserted the opposite until an audit measured it.
const MaxToolLoopIterations = 8

// ToolDef is the flat Responses-API tool shape:
//
//	{"type":"function","name":"...","description":"...","parameters":{json-schema}}
//
// 🔴 THE SHAPE IS RUNTIME-VERSION-SPECIFIC, AND THE TWO FORMS ARE EACH OTHER'S
// HTTP 400. This comment used to read "verified against 2026.5.7 … The nested
// {"function":{...}} form is rejected (HTTP 400) on this codepath", which is true
// of that image and reads as universal. Measured live against two running agent
// gateways, one POST /v1/responses per cell — the reproducible form is
// internal/agentgateway/liveruntime_test.go, which re-runs the tool cell against
// whichever gateway it is pointed at:
//
//	agent image tag   flat (this type)                        nested {"function":{…}}
//	2026.5.7          200                                     400 tools.0.name: expected string
//	latest            400 tools.0.function: expected object   200
//
// So a reader debugging a 400 from a `latest` gateway is looking at a version
// mismatch, not at a malformed request — and the previous wording sent them to
// check their own JSON. The flat form is kept because it is the shape the image tag
// the measured deployment provisions accepts; agentspec takes that tag from
// configuration and has no default of its own.
//
// 🔴 A SHAPE MISMATCH IS A LOST TURN, NOT A DEGRADED ONE. The toolless fallback
// keys on ErrResponsesUnsupported, which is a 404 ONLY — a 400 propagates to the
// caller, so an agent on the wrong image loses its kickoff rather than delivering
// it without tools.
//
// ⚠ OWED, NAMED RATHER THAN FIXED, BECAUSE NOTHING IN THE DEPLOYED PATH NEEDS IT
// YET: the shape belongs on the runtime descriptor (agentgateway.Runtime), beside
// the bearer derivation and the model sentinel, which is where the other two
// version-specific facts already live. CLOSING CONDITION: either a Runtime method
// selecting the shape with a live 200 recorded for BOTH images, or a deployment
// that pins the agent image tag to one whose shape this type matches, with the pin
// asserted by a test. WHO CHECKS IT: whoever first provisions an agent on an image
// other than the one measured above — the symptom will be a kickoff that 400s.
type ToolDef struct {
	Type        string         `json:"type"`
	Name        string         `json:"name"`
	Description string         `json:"description"`
	Parameters  map[string]any `json:"parameters"`
}

// ToolDispatch executes a tool call (by name, with raw JSON arguments) and
// returns the output string fed back to the model as a function_call_output.
// Errors should be returned as a string the model can read (e.g. JSON error);
// the loop never aborts on a tool error.
type ToolDispatch func(name, arguments string) string

// StreamEvent is one server-side streaming event surfaced to the chat UI as the
// tool loop runs. Kind is one of "text", "thinking", "tool_call", "tool_result".
// The KICKOFF stream (provision.go) additionally uses two synthetic kinds the tool
// loop never emits: "user" (the kickoff prompt, shown first) and "done" (terminal,
// releasing the chat's streaming guard) — carried over the same StreamEmit/hook.
type StreamEvent struct {
	Kind       string // "text" | "thinking" | "tool_call" | "tool_result" | "user" | "done" | "queued" / "accepted" (muster's own: the message waits for a turn in flight, then the runtime took it; internal/api chat_busy.go)
	Text       string // text/thinking chunk; for "queued", the notice to show
	ToolID     string // tool_call / tool_result: the function call_id
	ToolName   string // tool_call / tool_result: the function name
	ToolArgs   string // tool_call: raw JSON arguments
	ToolOutput string // tool_result: dispatch output (truncated)
	ToolOK     bool   // tool_result: whether the dispatch reported success
	// Native: a tool the runtime ran itself (cctranscript.NativeToolItem),
	// whose events arrive together when the runtime writes its turn. Its
	// tool_result's time is ToolMS, the runtime's own (0: not known), never
	// the time between the events (PartCollector).
	Native bool
	ToolMS int64
}

// StreamEmit receives streaming events during a turn. It is always nil-safe at
// call sites (the kickoff path passes nil).
type StreamEmit func(StreamEvent)

// toolResultMaxBytes caps the tool_result output surfaced to the UI (the full
// output still feeds back to the model as the function_call_output).
const toolResultMaxBytes = 2048

// truncateForStream clips s to at most n bytes, appending an ellipsis marker.
func truncateForStream(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}

type inputItem struct {
	Type string `json:"type"`
	// type=message
	Role    string `json:"role,omitempty"`
	Content string `json:"content,omitempty"`
	// type=function_call_output
	CallID string `json:"call_id,omitempty"`
	Output string `json:"output,omitempty"`
}

type responsesRequest struct {
	Model        string      `json:"model"`
	Input        []inputItem `json:"input"`
	Instructions string      `json:"instructions,omitempty"`
	Tools        []ToolDef   `json:"tools,omitempty"`
	ToolChoice   any         `json:"tool_choice,omitempty"`
	Stream       bool        `json:"stream"`
}

type responsesMessageContentPart struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type responsesOutputItem struct {
	Type string `json:"type"`
	// type=message
	Role    string                        `json:"role,omitempty"`
	Content []responsesMessageContentPart `json:"content,omitempty"`
	// type=function_call
	ID        string `json:"id,omitempty"`
	CallID    string `json:"call_id,omitempty"`
	Name      string `json:"name,omitempty"`
	Arguments string `json:"arguments,omitempty"`
	// type=cctranscript.NativeToolItem (ccd): a call the runtime already RAN.
	Status string `json:"status,omitempty"`
	Output string `json:"output,omitempty"`
	// StartedAt and EndedAt (Unix ms): the runtime's own times for the call
	// (podagent.NativeToolItem); 0 when it does not know.
	StartedAt int64 `json:"started_at,omitempty"`
	EndedAt   int64 `json:"ended_at,omitempty"`
}

// nativeToolMS is a native tool item's duration from the runtime's own times,
// at least 1 ms; 0 (not measured) unless both are known and in order.
func nativeToolMS(it responsesOutputItem) int64 {
	if it.StartedAt <= 0 || it.EndedAt < it.StartedAt {
		return 0
	}
	return max(it.EndedAt-it.StartedAt, 1)
}

type responsesResponse struct {
	ID     string                `json:"id"`
	Status string                `json:"status"`
	Output []responsesOutputItem `json:"output"`
	// Usage is the turn's token usage as the runtime reported it
	// (turnusage.go), nil when it reported none.
	Usage *responsesUsage `json:"usage,omitempty"`
}

func (r *responsesResponse) messageText() string {
	// Join distinct output_text segments with a blank line, never bare
	// concatenation: a turn can carry several message items (the model narrates
	// around its native in-pod tools), and gluing them directly fuses the words at
	// the boundary ("configGood", "the PR.PR created"). segsep only inserts the
	// separator between two non-empty segments, so single-segment turns are
	// unchanged.
	var segs []string
	for _, item := range r.Output {
		if item.Type != "message" {
			continue
		}
		for _, part := range item.Content {
			if part.Type == "output_text" || part.Type == "text" {
				segs = append(segs, part.Text)
			}
		}
	}
	return joinSegments(segs)
}

// joinSegments concatenates assistant text segments, inserting a blank-line
// separator only between two adjacent NON-empty segments so distinct output_text
// items read as separate paragraphs instead of fusing at the boundary. Empty
// segments contribute nothing (and force no separator).
func joinSegments(segs []string) string {
	var b strings.Builder
	for _, s := range segs {
		if s == "" {
			continue
		}
		if b.Len() > 0 {
			b.WriteString("\n\n")
		}
		b.WriteString(s)
	}
	return b.String()
}

// itemText concatenates the text of an output item's content parts (used for a
// reasoning item carried in the completed output, defensive).
func (i responsesOutputItem) itemText() string {
	var b strings.Builder
	for _, part := range i.Content {
		if part.Type == "output_text" || part.Type == "text" || part.Type == "reasoning_text" || part.Type == "summary_text" {
			b.WriteString(part.Text)
		}
	}
	return b.String()
}

func (r *responsesResponse) functionCalls() []responsesOutputItem {
	out := make([]responsesOutputItem, 0, len(r.Output))
	for _, item := range r.Output {
		if item.Type == "function_call" {
			out = append(out, item)
		}
	}
	return out
}

func callID(item responsesOutputItem) string {
	if item.CallID != "" {
		return item.CallID
	}
	return item.ID
}

// ResponsesURL is the agent runtime's /v1/responses URL, derived from wherever
// the provisioner says that instance is reachable.
//
// 🔴 IT TAKES AN ENDPOINT BECAUSE UPSTREAM IT TOOK A NAME AND BUILT THE ADDRESS
// ITSELF. The upstream body interpolated the agent's name twice into a fixed
// in-cluster DNS format string, prefixed "http://" and appended the path —
// one cluster's DNS layout, one port, one scheme, hardcoded with no override
// anywhere in the codebase: not an environment variable, not a config field,
// not a per-agent one. Reaching an agent through anything that was not that
// specific cluster was simply not expressible. provision.Endpoint is the
// replacement, and it has three layers behind it (a per-instance override on
// the Spec, the driver's configurable template, the driver's default), so this
// function's whole job is now the path suffix.
//
// The trailing-slash trim matters: Endpoint.Path is a BASE path and a caller
// that spells it "/agent/" would otherwise produce a double slash, which some
// routers treat as a different route.
func ResponsesURL(ep provision.Endpoint) string {
	return strings.TrimSuffix(ep.URL(), "/") + "/v1/responses"
}

// sseEvent is one parsed Server-Sent Event from the /v1/responses stream.
type sseEvent struct {
	name string
	data string
}

// streamResponses POSTs one /v1/responses turn with stream:true and parses the
// OpenAI-Responses-style SSE stream, invoking emit for text/thinking deltas as
// they arrive. It assembles the authoritative *responsesResponse from the
// response.completed event's data.response.output (so functionCalls() /
// messageText() behave exactly as the non-streaming path). emit is nil-safe (the
// kickoff path assembles only). 404 → ErrResponsesUnsupported, preserved.
func streamResponses(ctx context.Context, client *http.Client, url, token, sessionKey string, body responsesRequest, emit StreamEmit) (*responsesResponse, error) {
	body.Stream = true
	bodyJSON, err := json.Marshal(body)
	if err != nil {
		return nil, fmt.Errorf("marshal: %w", err)
	}
	// An opencode session's turn goes to ccd's opencode path (turnroute.go).
	url, err = routedResponsesURL(ctx, url)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(bodyJSON))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if sessionKey != "" {
		req.Header.Set(sessionKeyHeader, sessionKey)
	}
	applyTurnRoute(req)
	// LAST, with every header set: ask ccd for its 103 and mark the turn
	// accepted, in this request's lane, when it comes (turnaccepted.go).
	req = traceTurnAccepted(req)
	// The send fence, if the turn carries one (sendfence.go): checked and held
	// from here to the request's verdict (or its cap), with nothing else in
	// between.
	freq, fenced, err := fenceRequest(req)
	if err != nil {
		return nil, err
	}
	resp, err := client.Do(freq)
	if err != nil {
		fenced(false)
		return nil, fmt.Errorf("request: %w", err)
	}
	fenced(resp.StatusCode == http.StatusOK)
	defer resp.Body.Close()
	observeTurnRoute(req, resp)
	if resp.StatusCode == http.StatusNotFound {
		if _, unsupported, ok := ownPath(ctx); ok {
			// 🔴 NEVER ErrResponsesUnsupported here: its callers retry the turn
			// toolless on the Claude CLI (ErrOpencodeUnsupported).
			return nil, unsupported
		}
		return nil, ErrResponsesUnsupported
	}
	if resp.StatusCode != http.StatusOK {
		// 🔴 BOUNDED: the 512 below caps the MESSAGE, not the READ, and an unbounded
		// ReadAll buffers whatever a non-200 runtime sends before truncating it.
		respBody, _ := io.ReadAll(io.LimitReader(resp.Body, errBodyReadLimit))
		snippet := string(respBody)
		if len(snippet) > 512 {
			snippet = snippet[:512] + "…"
		}
		return nil, newRuntimeError(resp.StatusCode, respBody, snippet)
	}
	out, err := parseResponsesSSE(activityBody(ctx, resp.Body), emit)
	if out != nil {
		// The request's tokens, into the turn's sink when its caller keeps one
		// (WithTurnUsage): each request of a tool loop adds its own.
		addTurnUsage(ctx, out.Usage)
	}
	if err != nil && ctx.Err() == nil && errors.Is(err, context.DeadlineExceeded) {
		// 🔴 THE CLIENT'S OWN TIMEOUT, NOT THE CALLER'S DEADLINE (ctx is alive).
		// net/http's timeout error matches context.DeadlineExceeded, and the
		// outcome tracker reads that as "the caller gave up" and records nothing
		// — so a runtime that held a turn open past the request timeout left the
		// agent `running` for ever. %v, not %w, on purpose: this is a failure
		// of the runtime, and must not match the caller's deadline.
		return nil, &ClientTimeoutError{cause: err.Error()}
	}
	return out, err
}

// ClientTimeoutError is the HTTP client's own Timeout ending a /v1/responses
// request while the caller's context was still alive (streamResponses).
//
// 🔴 IT DELIBERATELY DOES NOT MATCH context.DeadlineExceeded (net/http's error
// does): the outcome tracker reads DeadlineExceeded as "the caller gave up" and
// records nothing, and this is a failure of the runtime. A reader that wants
// "the turn outlived a budget" — a log label — asks [IsClientTimeout] as well.
type ClientTimeoutError struct{ cause string }

func (e *ClientTimeoutError) Error() string {
	return "the runtime's /v1/responses request timed out before the turn finished: " + e.cause
}

// IsClientTimeout reports whether err is (or wraps) a [ClientTimeoutError].
func IsClientTimeout(err error) bool {
	var c *ClientTimeoutError
	return errors.As(err, &c)
}

// RuntimeError is a non-200, non-404 answer from an agent runtime's
// /v1/responses endpoint.
//
// 🔴 ITS Error() IS BYTE-IDENTICAL TO THE fmt.Errorf IT REPLACED
// ("responses HTTP <status>: <body snippet>"), BECAUSE THAT TEXT IS STORED. It
// lands in agents.kickoff_error and is matched by prefix and scrubbed by
// ScrubNote; changing it would change every stored failure's rendering. What the
// type ADDS is the runtime's own typed failure, when the body carries one.
//
// ⚠ Type IS FILLED ONLY FROM THE WIRE SHAPE ccd SPEAKS —
// `{"error":{"type":…,"code":…,"upstream_status":…,"message":…,"usage_limit":…}}` (cmd/ccd's
// failure.go). A body that is not that JSON leaves Type empty, which every
// consumer treats as "untyped", never as a failure kind. That is what makes it
// safe to branch on: internal/agentgateway marks a Claude account rate-limited
// only when Type is exactly "rate_limited" AND it is the account's usage limit
// (ccpool.AccountFailure: UsageLimit, or the limit menu's 409), so neither a
// 429 from some other runtime or a proxy nor a transient one from ccd is
// mistaken for one.
type RuntimeError struct {
	Status         int
	Type           string
	Code           string
	UpstreamStatus int
	Message        string
	// UsageLimit: a rate_limited failure the runtime says is the model
	// account's usage limit, not a transient request rate limit (ccd's
	// `usage_limit`, cmd/ccd classifyAPIError). False when the body does not
	// say so — including from a runtime that predates the field.
	UsageLimit bool
	snippet    string
}

func (e *RuntimeError) Error() string {
	return fmt.Sprintf("responses HTTP %d: %s", e.Status, e.snippet)
}

func newRuntimeError(status int, body []byte, snippet string) *RuntimeError {
	e := &RuntimeError{Status: status, snippet: snippet}
	var typed struct {
		Error struct {
			Type           string `json:"type"`
			Code           string `json:"code"`
			UpstreamStatus int    `json:"upstream_status"`
			Message        string `json:"message"`
			UsageLimit     bool   `json:"usage_limit"`
		} `json:"error"`
	}
	if json.Unmarshal(body, &typed) == nil {
		e.Type = typed.Error.Type
		e.Code = typed.Error.Code
		e.UpstreamStatus = typed.Error.UpstreamStatus
		e.Message = typed.Error.Message
		e.UsageLimit = typed.Error.UsageLimit
	}
	return e
}

// parseResponsesSSE parses the SSE body of a streaming /v1/responses turn. It is
// split out from the HTTP plumbing so it is unit-testable against a synthetic
// byte stream. It mirrors gateway.go's bufio.Scanner SSE approach with a raised
// buffer cap (a single response.completed line carries the full output array).
//
// 🔴 IT STOPS READING AT THE TERMINAL EVENT — response.completed,
// response.failed, response.incomplete — NOT AT EOF OR [DONE]. A runtime that
// reports the turn failed and then keeps the connection open (a gateway
// runtime does, on a provider failure: see stream_failure_shapes_test.go) held
// the turn until the request timeout, with nothing stored and the outcome
// `running`. The terminal event is the end of the turn in the Responses stream
// protocol; nothing after it changes the answer.
//
// 🔴 A TERMINAL FAILURE IS AN ERROR WHATEVER THE STREAM CARRIED: a
// response.failed, or a completion whose status is "failed" (the same gateway
// writes one, carrying its placeholder text, after the failure). Only a BARE
// `error` event is forgiven by an answer that follows it.
//
// ⚠ A BODY THAT ENDS (EOF) WITH NO TERMINAL EVENT AND NO [DONE] IS AN ERROR,
// not an empty answer: a runtime that died mid-turn never answered, and reading
// that as "" recorded the agent as having replied nothing. An explicit [DONE]
// with no completion stays the empty answer it always was.
//
// ⚠ A BARE `error` IS NOT TERMINAL (a fallback's completion may follow it, after
// a pause: TestAnErrorFollowedByACompletionIsNotAFailure), so the reader reads on
// after one. A runtime that then goes silent is bounded by the HTTP client's
// Timeout, and the read error that ends it is answered with the runtime's own
// `error` (below), which streamResponses' timeout rewrap leaves counted.
func parseResponsesSSE(body io.Reader, emit StreamEmit) (*responsesResponse, error) {
	var final *responsesResponse
	sc := bufio.NewScanner(body)
	sc.Buffer(make([]byte, 0, 64*1024), 8*1024*1024)

	var ev sseEvent
	// failed is the runtime's own report that the turn FAILED (streamFailure):
	// set, the turn is an error whatever else the stream carried.
	var failed *StreamError
	// terminal: a terminal event was read; terminalFailed: it was a failure;
	// done: the runtime's explicit end-of-stream marker ([DONE]) was read.
	var terminal, terminalFailed, done bool
	// lastTextIndex is the output_index of the most recent text delta emitted this
	// turn (-1 = none yet). A text delta whose index is higher belongs to a NEW
	// message item, so handleResponsesEvent injects a paragraph break before it —
	// this is what keeps distinct segments from fusing ("configGood").
	lastTextIndex := -1
	flush := func() {
		if ev.data == "" {
			ev = sseEvent{}
			return
		}
		f, isTerminal := streamFailure(ev)
		if f != nil && failed == nil {
			failed = f
		}
		if isTerminal {
			terminal = true
			terminalFailed = terminalFailed || f != nil
		}
		handleResponsesEvent(ev, emit, &final, &lastTextIndex)
		ev = sseEvent{}
	}

	for !terminal && sc.Scan() {
		line := sc.Text()
		// A blank line terminates an event.
		if strings.TrimSpace(line) == "" {
			flush()
			continue
		}
		if strings.HasPrefix(line, "event:") {
			ev.name = strings.TrimSpace(strings.TrimPrefix(line, "event:"))
			continue
		}
		if strings.HasPrefix(line, "data:") {
			d := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
			if d == "[DONE]" {
				flush()
				done = true
				break
			}
			if ev.data != "" {
				ev.data += "\n"
			}
			ev.data += d
		}
	}
	if !terminal {
		flush()
	}
	if terminalFailed {
		return nil, failed
	}
	// 🔴 A FAILURE ONLY WHEN NO ANSWER FOLLOWED. A runtime can report an
	// `error` event mid-stream (a failover attempt) and then complete the turn
	// on its fallback; a completed response that answers (text, or tool calls)
	// is the answer, not the error. A completion that answers NOTHING after an
	// error is the error: read as an empty answer it lost the runtime's own
	// sentence, and the agent's outcome said "no reply text" instead. And a read
	// that broke after the error (the request timeout) is
	// the runtime's error, in its words, not the read's.
	//
	// ⚠ SO A CALLER MUST CHECK ctx.Err() BEFORE CLASSIFYING THE ERROR: a turn
	// CANCELLED (or past the caller's deadline) after a bare `error` event comes
	// back as that runtime StreamError, not as context.Canceled /
	// DeadlineExceeded. turnFailureCounts (internal/api) does check ctx first.
	if failed != nil && (final == nil || final.answersNothing()) {
		return nil, failed
	}
	if err := sc.Err(); err != nil && !terminal {
		return nil, err
	}
	if final == nil && done {
		// An explicit [DONE] with no completion is the runtime ENDING the turn
		// with nothing to say, which the transport has always read as an empty
		// answer (not a truncation, which has no marker).
		return &responsesResponse{}, nil
	}
	if final == nil {
		return nil, errors.New("the runtime's stream ended without a terminal event " +
			"(no response.completed or response.failed): the turn was never answered")
	}
	return final, nil
}

// handleResponsesEvent interprets one SSE event: text/reasoning deltas → emit;
// the response.completed event → assemble the authoritative *responsesResponse.
// The event "type" inside data takes precedence over the SSE event name; both
// are checked so the parser is robust to either being present.
func handleResponsesEvent(ev sseEvent, emit StreamEmit, final **responsesResponse, lastTextIndex *int) {
	var env struct {
		Type     string `json:"type"`
		Delta    string `json:"delta"`
		Text     string `json:"text"`
		Index    int    `json:"output_index"`
		Response struct {
			Output []responsesOutputItem `json:"output"`
			Usage  *responsesUsage       `json:"usage"`
		} `json:"response"`
		Item responsesOutputItem `json:"item"`
	}
	if err := json.Unmarshal([]byte(ev.data), &env); err != nil {
		return
	}
	kind := env.Type
	if kind == "" {
		kind = ev.name
	}

	switch {
	case kind == "response.output_item.done" && env.Item.Type == cctranscript.NativeToolItem:
		// A tool the runtime (ccd's Claude Code) ran ITSELF: drawn as a collapsed
		// row, live and — through PartCollector — persisted. 🔴 NEVER DISPATCHED:
		// functionCalls() reads only "function_call" items from the COMPLETED
		// response, and this item is neither of those (see
		// cctranscript.NativeToolItem).
		if emit != nil && env.Item.CallID != "" {
			// Native: the runtime wrote the turn at its end, so the two events
			// arrive back to back; the row's time is the runtime's own
			// (nativeToolMS), never the stream's.
			emit(StreamEvent{Kind: "tool_call", ToolID: env.Item.CallID, ToolName: env.Item.Name, ToolArgs: env.Item.Arguments, Native: true})
			if env.Item.Status == "completed" || env.Item.Status == "failed" {
				emit(StreamEvent{Kind: "tool_result", ToolID: env.Item.CallID, ToolName: env.Item.Name,
					ToolOK: env.Item.Status == "completed", ToolOutput: truncateForStream(env.Item.Output, toolResultMaxBytes),
					Native: true, ToolMS: nativeToolMS(env.Item)})
			}
		}
		// ⚠ lastTextIndex is left alone ON PURPOSE: a text-only consumer
		// (textDeltasOnly) never sees this row, and still needs the blank line
		// between the segments on either side of it. PartCollector starts a new
		// part at the row and drops that separator from the part's head.
	case kind == "response.completed" || kind == "response.incomplete":
		// response.incomplete (a length stop) is terminal too, and its output is
		// the answer as far as it got.
		r := &responsesResponse{Status: "completed", Output: env.Response.Output, Usage: env.Response.Usage}
		*final = r
	case kind == "response.output_text.delta":
		if emit != nil && env.Delta != "" {
			// A turn can stream several message items (the model narrates around its
			// native in-pod tools). Their deltas carry increasing output_index; when
			// it advances past the previous text delta's item, inject a blank-line
			// separator so the segments render as distinct paragraphs instead of
			// fusing at the boundary. Guarded by lastTextIndex >= 0 so the first
			// segment of a turn never gets a leading break.
			if lastTextIndex != nil && *lastTextIndex >= 0 && env.Index > *lastTextIndex {
				emit(StreamEvent{Kind: "text", Text: "\n\n"})
			}
			if lastTextIndex != nil {
				*lastTextIndex = env.Index
			}
			emit(StreamEvent{Kind: "text", Text: env.Delta})
		}
	case strings.Contains(kind, "reasoning"):
		// Defensive reasoning handling (not observed on deepseek-v4-flash): any
		// event whose name/type mentions reasoning carries thinking text via its
		// delta (preferred) or text field. An output_item with type "reasoning" is
		// handled below.
		if emit != nil {
			t := env.Delta
			if t == "" {
				t = env.Text
			}
			if t == "" && env.Item.Type == "reasoning" {
				t = env.Item.itemText()
			}
			if t != "" {
				emit(StreamEvent{Kind: "thinking", Text: t})
			}
		}
	case env.Item.Type == "reasoning":
		// Some streams carry reasoning only as an output item (no reasoning-named
		// event). Surface its text as thinking.
		if emit != nil {
			if t := env.Item.itemText(); t != "" {
				emit(StreamEvent{Kind: "thinking", Text: t})
			}
		}
	}
}

// RunToolLoop runs the /v1/responses call→execute→continue loop: POST {input,
// tools, instructions}; for each function_call, dispatch it and feed back a
// function_call_output; stop when the model emits no function_call (terminal
// text) or the iteration cap is hit. Each turn streams live via streamResponses
// — text/thinking deltas reach emit as they arrive; before each tool dispatch a
// "tool_call" event fires, after it a "tool_result" event. emit is OPTIONAL
// (nil-safe; the kickoff path passes nil and only the assembled text is used).
//
// Re-dispatch guard: the loop only continues while the model keeps emitting
// function_calls and is hard-capped at MaxToolLoopIterations, so a mid-turn
// failure cannot cause unbounded re-dispatch. The terminal-text turn (no calls)
// always stops the loop.
// RunToolLoop drives one user turn to completion: request, dispatch any
// function calls the model asks for, feed the outputs back, repeat.
//
// 🔴 model IS A PARAMETER RATHER THAN A CONSTANT, AND THE CALLER MUST SUPPLY
// THE ATTACHED RUNTIME'S OWN PASSTHROUGH SENTINEL. Upstream this was a
// hardcoded literal naming one specific agent image — a transport helper
// deciding what model a request names, which is neither its job nor portable.
// A runtime that runs whatever model its own configuration selects still
// requires the `model` field to be present and to carry the value IT expects;
// there is no neutral spelling this package can invent. See the carve note at
// the foot of this file.
func RunToolLoop(
	ctx context.Context,
	client *http.Client,
	url, token, sessionKey, model, instructions, userMessage string,
	tools []ToolDef,
	dispatch ToolDispatch,
	emit StreamEmit,
) (string, error) {
	input := []inputItem{{Type: "message", Role: "user", Content: userMessage}}

	ending := false
	for i := 0; i < MaxToolLoopIterations; i++ {
		if ctx.Err() != nil {
			return "", laterRequest(i, ctx.Err())
		}
		req := responsesRequest{
			Model:        model,
			Input:        input,
			Instructions: instructions,
			Tools:        tools,
		}
		resp, err := streamResponses(ctx, client, url, token, sessionKey, req, emit)
		if err != nil {
			return "", laterRequest(i, err)
		}
		calls := resp.functionCalls()
		// 🔴 AN ENDED TURN RUNS NO FURTHER TOOL, whatever this answer asks for.
		// The request above carried the round's outputs back (the runtime's
		// session must hold an output for every call it made) and nothing else:
		// no tool_choice, which no runtime this ships against has been shown to
		// accept. This return is the whole gate.
		if ending {
			return resp.messageText(), nil
		}
		if len(calls) == 0 {
			// Terminal text turn: the text already streamed live via emit during
			// streamResponses, so just return the assembled text (don't re-emit).
			return resp.messageText(), nil
		}
		// Execute each call; surface tool_call/tool_result to the UI and feed the
		// outputs back as the next turn's input.
		input = make([]inputItem, 0, len(calls))
		for _, call := range calls {
			id := callID(call)
			if emit != nil {
				emit(StreamEvent{Kind: "tool_call", ToolID: id, ToolName: call.Name, ToolArgs: call.Arguments})
			}
			// 🔴 A CALL AFTER THE TURN ENDED IS ANSWERED, NOT RUN: a model can ask
			// for ask_owner and agent_dispatch in ONE round, and the dispatch must
			// not start an agent the owner is being asked about.
			var out string
			if TurnEnded(ctx) {
				out = TurnEndedNotRun
			} else {
				out = dispatch(call.Name, call.Arguments)
			}
			if emit != nil {
				emit(StreamEvent{
					Kind:       "tool_result",
					ToolID:     id,
					ToolName:   call.Name,
					ToolOK:     !toolOutputIsError(out),
					ToolOutput: truncateForStream(out, toolResultMaxBytes),
				})
			}
			input = append(input, inputItem{
				Type:   "function_call_output",
				CallID: id,
				Output: out,
			})
		}
		ending = TurnEnded(ctx)
	}
	// Every request was answered with calls that ran, so this is never "nothing sent".
	return "", &AfterFirstRequestError{Request: MaxToolLoopIterations,
		Err: fmt.Errorf("tool loop exceeded %d iterations", MaxToolLoopIterations)}
}

// AfterFirstRequestError is a [RunToolLoop] failure on a request AFTER the first
// one: the runtime had already answered request 1 with function calls, and THIS
// process had already dispatched them.
//
// 🔴 IT EXISTS SO NO CALLER READS SUCH A FAILURE AS "NOTHING HAPPENED". The cause
// it wraps can be exactly the shape that means "nothing was sent" on a FIRST
// request — a typed 409 busy, a dial error after a pod restart, a 404 — and every
// reader that branches on those (agentgateway.Unsent, a toolless 404 fallback)
// would then resend a turn whose tools already ran: a second gated task, a second
// paste of the same message. [PastFirstRequest] is the test each of them applies
// first. Unwrap keeps the cause visible to errors.As (an account mark on a typed
// rate_limited, a log line); it is the CALLERS' rule, not the wrapper's, that
// decides what the cause may no longer mean.
type AfterFirstRequestError struct {
	// Request is the 1-based number of the request that failed (2 or more).
	Request int
	Err     error
}

// Error is the cause's text, unchanged: a RuntimeError's text is stored and
// matched by prefix (see RuntimeError), and the mark must not move it.
func (e *AfterFirstRequestError) Error() string { return e.Err.Error() }

func (e *AfterFirstRequestError) Unwrap() error { return e.Err }

// PastFirstRequest reports whether err is a [RunToolLoop] failure after its first
// request — one that must never be read as "nothing was sent".
func PastFirstRequest(err error) bool {
	var a *AfterFirstRequestError
	return errors.As(err, &a)
}

// laterRequest marks err as [AfterFirstRequestError] when iteration i (0-based)
// is not the first request, and returns it unchanged otherwise.
func laterRequest(i int, err error) error {
	if i == 0 {
		return err
	}
	return &AfterFirstRequestError{Request: i + 1, Err: err}
}

// TurnEndedNotRun is the output of a call made in the same round as, and after,
// a tool that ended the turn (EndTurn): it was not run.
const TurnEndedNotRun = `{"error":"not run: your turn ended (you asked your owner a question) before this call; wait for their answer"}`

// RunToollessTurn runs ONE /v1/responses turn carrying NO tools and returns the
// assembled assistant text, streaming text/thinking deltas to emit (nil-safe).
// 404 → ErrResponsesUnsupported, unwrapped, so a caller can fall back to
// [ChatStream].
//
// 🔴 IT EXISTS BECAUSE THE STREAMING CHAT-COMPLETIONS PATH LOSES A REASONING
// MODEL'S WHOLE ANSWER, AND THAT WAS MEASURED RATHER THAN REASONED. Against one
// live agent runtime, all else held identical and only the request changed:
// /v1/chat/completions with stream:true produced a role chunk, an EMPTY content
// delta and finish_reason=stop — zero content deltas, so ChatStream assembled the
// empty string and returned it with a nil error, which every caller reads as "the
// agent answered nothing". The same prompt over /v1/responses with stream:true
// returned the text, in two output_text deltas. Switching only the MODEL on the
// chat-completions path moved the delta count between 0 and 10, which is what
// identifies the model class rather than the request as the trigger — and the
// runtime's own log showed it rejecting the first non-reasoning attempt and
// retrying internally AFTER the HTTP call had already returned.
//
// ⚠ IT IS NOT RunToolLoop WITH NIL ARGUMENTS, AND THE DIFFERENCE IS A PANIC. That
// loop calls dispatch for every function_call the model emits; a nil dispatch there
// is a nil func call, i.e. a server crash, reachable the moment a runtime emits a
// call for a tool the request never offered. One turn with no loop cannot reach it.
//
// ⚠ THE TEXT COMES FROM response.completed, NOT FROM THE DELTAS, which is the same
// property RunToolLoop has: a stream that emits deltas and ends with [DONE] but no
// completion assembles to "", and one that simply stops (EOF, no [DONE]) is an
// error (parseResponsesSSE). That is the transport's contract, not a fallback this
// function adds.
func RunToollessTurn(
	ctx context.Context,
	client *http.Client,
	url, token, sessionKey, model, instructions, userMessage string,
	emit StreamEmit,
) (string, error) {
	resp, err := streamResponses(ctx, client, url, token, sessionKey, responsesRequest{
		Model:        model,
		Input:        []inputItem{{Type: "message", Role: "user", Content: userMessage}},
		Instructions: instructions,
	}, emit)
	if err != nil {
		return "", err
	}
	return resp.messageText(), nil
}

// toolOutputIsError best-effort detects whether a dispatch output represents an
// error, for the tool_result "ok" flag surfaced to the UI. Dispatch handlers
// return errors as a JSON object with an "error" field (the model reads them as
// strings); this is purely cosmetic for the UI and never affects the loop.
func toolOutputIsError(out string) bool {
	t := strings.TrimSpace(out)
	if t == "" {
		return false
	}
	var obj map[string]json.RawMessage
	if json.Unmarshal([]byte(t), &obj) == nil {
		if _, ok := obj["error"]; ok {
			return true
		}
	}
	return false
}

// ---------------------------------------------------------------------------
// ✅ THE OWED RECORD THAT STOOD HERE IS PAID, AND IT IS KEPT RATHER THAN DELETED
// BECAUSE THE TWO INPUTS IT NAMED ARE STILL THE TWO THINGS THIS PACKAGE CANNOT
// SUPPLY.
//
// It read: "NOTHING IN THIS REPOSITORY CALLS RunToolLoop YET" — true while the
// loop was exported transport with no consumer. Upstream its two callers were
// methods on the provisioning type, which also owned the HTTP client and
// computed the agent's address from a hardcoded cluster DNS format string.
// Neither came across: the address is now provision.Endpoint (see ResponsesURL),
// and the chat surface itself was a later carve.
//
// THE CALLER IS internal/agentgateway. It supplies both inputs the record named:
//
//  1. the `model` argument — from the runtime descriptor it is configured with,
//     because the sentinel is the attached runtime's and not this project's.
//  2. the endpoint — resolved per-turn through provision.Provisioner.Endpoint
//     and turned into a URL by ResponsesURL.
//
// ⚠ AND ITS CLOSING CONDITION WAS STRICTER THAN "A TEST PASSES", WHICH IS WHY IT
// IS RESTATED HERE: one real turn against a LIVE runtime, not against the test
// server in responses_test.go, which answers whatever it is asked. That control
// lives in internal/agentgateway/liveruntime_test.go behind `-tags liveenv`
// (`make test-liveenv`), because a test that reads a real cluster cannot be in
// `make test` — as a t.Skip it would no-op silently and the run would still look
// green. The httptest-server tests in this package and in agentgateway remain
// necessary and remain insufficient on their own.
// ---------------------------------------------------------------------------

// answersNothing reports whether a completed response carries no answer: no
// message text and no tool call.
func (r *responsesResponse) answersNothing() bool {
	return strings.TrimSpace(r.messageText()) == "" && len(r.functionCalls()) == 0
}
