package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/cctranscript"
	"github.com/ZacxDev/muster/internal/chiefnudge"
	"github.com/ZacxDev/muster/internal/focus"
	"github.com/ZacxDev/muster/internal/mirror"
)

// user_messages against a real Postgres (agents, focus, attention) and a fake
// mirror hub that serves REAL transcript files the way muster-mirror does:
// the backfill and prompt index through cctranscript.Backfill / Prompts, and a
// resumed watch through ReadLines from the offset. Synthetic, scrubbed fixtures
// in Claude Code's record shapes: hosts "box-1"/"box-o", nothing real.

// umWindow is one mirrored window of the fake hub.
type umWindow struct {
	owner      int64
	host, id   string
	index      int
	sid        string
	file       []byte
	busy       bool
	activityAt int64
	offline    bool
	// opencode: an opencode window, served as its host serves one
	// (opencode_stream.go): its own events numbered line by line (Line is a
	// counter, not a byte offset), the newest ocBackfill of them as the
	// backfill, an index of its prompts with no Start and no At, and every
	// watch — a resume included — answered with that backfill (Reset).
	opencode bool
	ocEvents []cctranscript.Event
}

const ocBackfill = 4

// umHub is the fake hub: each principal sees only its own windows (Hosts and
// WatchWindow both check the owner, as the real hub's lookup does).
type umHub struct {
	Mirror
	mu      sync.Mutex
	windows []*umWindow
	// window is the backfill window (bytes): mirror.BackfillWindow in
	// production; small here so older history needs the resumed reads.
	window  int
	resumes int
	watches int
	// chunk is how much one resumed poll reads (the host's readChunk);
	// small, a long turn arrives over many batches, as it does from a host
	// polling a growing file.
	chunk int
}

func (h *umHub) mine(ctx context.Context) (int64, bool) {
	p, ok := authz.From(ctx)
	if !ok || p.All() {
		return 0, false
	}
	return p.UserID, true
}

func (h *umHub) Hosts(ctx context.Context) []mirror.HostView {
	uid, ok := h.mine(ctx)
	if !ok {
		return nil
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	by := map[string][]mirror.Window{}
	offline := map[string]bool{}
	var order []string
	for _, w := range h.windows {
		if w.owner != uid {
			continue
		}
		if _, seen := by[w.host]; !seen {
			order = append(order, w.host)
		}
		mw := mirror.Window{Session: "work", ID: w.id, Index: w.index, Claude: true, ClaudeSession: w.sid, Activity: w.activityAt}
		if w.opencode {
			mw = mirror.Window{Session: "work", ID: w.id, Index: w.index, Command: "opencode", Runtime: mirror.RuntimeOpenCode, AgentSession: w.sid, Activity: w.activityAt}
		}
		by[w.host] = append(by[w.host], mw)
		offline[w.host] = w.offline
	}
	var out []mirror.HostView
	for _, host := range order {
		out = append(out, overviewHost(host, !offline[host], by[host]...))
	}
	return out
}

func (h *umHub) find(ctx context.Context, host, window string) *umWindow {
	uid, ok := h.mine(ctx)
	if !ok {
		return nil
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, w := range h.windows {
		if w.owner == uid && w.host == host && w.id == window {
			return w
		}
	}
	return nil
}

func (h *umHub) AgentState(ctx context.Context, host, _, window string) mirror.AgentState {
	if w := h.find(ctx, host, window); w != nil && w.busy {
		return mirror.AgentState{Status: mirror.StatusBusy}
	}
	return mirror.AgentState{Status: mirror.StatusIdle}
}

// WatchWindow is the host's watch: a resume of THIS transcript at an offset
// it has sends a marker, then everything from there (the host's poll); any
// other watch sends the backfill (Reset) and then the prompt index. Both then
// stay open, as a live view does, until the watch's context ends.
func (h *umHub) WatchWindow(ctx context.Context, host, _, window, gen string, offset int64, out func(mirror.Msg) error) error {
	w := h.find(ctx, host, window)
	if w == nil {
		return mirror.ErrHostOffline
	}
	h.mu.Lock()
	h.watches++
	bw, chunk := h.window, h.chunk
	h.mu.Unlock()
	if chunk <= 0 {
		chunk = 1 << 20
	}
	f, size := bytes.NewReader(w.file), int64(len(w.file))
	send := func(msgs []mirror.Msg) error {
		for _, m := range msgs {
			m.Type, m.Gen = mirror.TypeEvents, w.sid
			if err := out(m); err != nil {
				return err
			}
		}
		return nil
	}
	if w.opencode {
		bf := w.ocEvents[max(0, len(w.ocEvents)-ocBackfill):]
		var refs []cctranscript.PromptRef
		for _, ev := range w.ocEvents {
			if ev.Kind == cctranscript.KindPrompt {
				refs = append(refs, cctranscript.PromptRef{Line: ev.Line, Text: ev.Text})
			}
		}
		n := int64(len(w.ocEvents))
		if err := send([]mirror.Msg{{Reset: true, Offset: n, Events: bf}, {Offset: n, PromptIndex: true, Prompts: refs}}); err != nil {
			return err
		}
	} else if gen != "" && gen == w.sid && offset >= 0 && offset <= size {
		h.mu.Lock()
		h.resumes++
		h.mu.Unlock()
		if err := send([]mirror.Msg{{Offset: offset}}); err != nil {
			return err
		}
		for off := offset; off < size && ctx.Err() == nil; {
			lines, next, err := cctranscript.ReadLines(f, off, size, chunk)
			if err != nil || next == off {
				break
			}
			batches := mirror.BatchLines(lines, off)
			if len(batches) > 0 {
				batches[len(batches)-1].Offset = next
			}
			if err := send(batches); err != nil {
				return err
			}
			off = next
		}
	} else {
		lines, next, err := cctranscript.Backfill(f, size, bw, mirror.MaxBackfillEvents)
		if err != nil {
			return err
		}
		batches := mirror.BatchLines(lines, next)
		if len(batches) == 0 {
			batches = []mirror.Msg{{Offset: next}}
		}
		batches[0].Reset = true
		if err := send(batches); err != nil {
			return err
		}
		refs, err := cctranscript.Prompts(f, next)
		if err != nil {
			return err
		}
		refs, more := mirror.BoundPrompts(refs)
		if err := send([]mirror.Msg{{Offset: next, PromptIndex: true, Prompts: refs, PromptsMore: more}}); err != nil {
			return err
		}
	}
	<-ctx.Done()
	return nil
}

// umTx writes a transcript in Claude Code's record shapes, timed relative to
// base, and names each prompt by the ref a reader gives it ("line:<end>").
type umTx struct {
	t    *testing.T
	base time.Time
	buf  bytes.Buffer
	n    int
}

func (x *umTx) rec(m map[string]any) {
	x.t.Helper()
	b, err := json.Marshal(m)
	if err != nil {
		x.t.Fatal(err)
	}
	x.buf.Write(b)
	x.buf.WriteByte('\n')
}

func (x *umTx) ts(ago time.Duration) string { return x.base.Add(-ago).UTC().Format(time.RFC3339Nano) }

// user writes a prompt and returns its ref.
func (x *umTx) user(ago time.Duration, text string) string {
	x.rec(map[string]any{"type": "user", "timestamp": x.ts(ago), "cwd": "/work/repo", "uuid": x.uuid(),
		"message": map[string]any{"role": "user", "content": text}})
	return "line:" + strconv.Itoa(x.buf.Len())
}

func (x *umTx) uuid() string { x.n++; return fmt.Sprintf("00000000-0000-4000-8000-%012d", x.n) }

func (x *umTx) reply(ago time.Duration, text string) {
	x.rec(map[string]any{"type": "assistant", "timestamp": x.ts(ago), "uuid": x.uuid(),
		"message": map[string]any{"role": "assistant", "content": []any{map[string]any{"type": "text", "text": text}}}})
}

// tool writes a tool call and its result.
func (x *umTx) tool(ago time.Duration, name string, input map[string]any, output string) {
	id := "toolu_" + strconv.Itoa(x.n+1)
	x.rec(map[string]any{"type": "assistant", "timestamp": x.ts(ago), "uuid": x.uuid(),
		"message": map[string]any{"role": "assistant", "content": []any{map[string]any{"type": "tool_use", "id": id, "name": name, "input": input}}}})
	x.rec(map[string]any{"type": "user", "timestamp": x.ts(ago), "uuid": x.uuid(),
		"message": map[string]any{"role": "user", "content": []any{map[string]any{"type": "tool_result", "tool_use_id": id, "content": output}}}})
}

func (x *umTx) notice(ago time.Duration, text string) {
	x.rec(map[string]any{"type": "user", "timestamp": x.ts(ago), "uuid": x.uuid(), "origin": map[string]any{"kind": "task-notification"},
		"message": map[string]any{"role": "user", "content": text}})
}

func (x *umTx) meta(ago time.Duration, text string) {
	x.rec(map[string]any{"type": "user", "timestamp": x.ts(ago), "uuid": x.uuid(), "isMeta": true,
		"message": map[string]any{"role": "user", "content": text}})
}

// umSessionA is the main fixture session's day, in Claude Code's shapes, and
// the refs of the owner's own messages inside the last 24 h, oldest first.
// Around them: a message older than the window, a host-dispatch kickoff, a
// routed paste (muster's fence), a chief nudge, a paste muster queued with no
// marker at all (only its send_queue row says it is muster's), a background
// task's notice and injected context — none of which is the owner's.
type umSessionA struct {
	file                       []byte
	m1, m2, m3, m4, m5         string
	queuedPaste, m2Body, reply string
}

func umFixtureA(t *testing.T, now time.Time) umSessionA {
	x := &umTx{t: t, base: now}
	var a umSessionA
	x.user(26*time.Hour, "an old message from before the window")
	x.reply(26*time.Hour-time.Minute, "Done long ago.")
	x.user(23*time.Hour, mirror.SpawnPreface+" on a task. The task: tidy the release notes.")
	x.reply(23*time.Hour-time.Minute, "Tidied.")
	a.m1 = x.user(20*time.Hour, "please run the e2e suite and fix whatever fails")
	for i := 0; i < 3; i++ {
		x.tool(20*time.Hour-time.Duration(i+1)*time.Minute, "Bash", map[string]any{"command": "make e2e"}, strings.Repeat("ok  e2e/spec "+strconv.Itoa(i)+"\n", 300))
	}
	x.reply(19*time.Hour+30*time.Minute, "Ran the e2e suite: two failures, both fixed and pushed.")
	x.notice(19*time.Hour+20*time.Minute, "<task-notification><status>completed</status><summary>e2e watcher done</summary></task-notification>")
	fenced := plugins_RoutedFixture()
	x.user(19*time.Hour, fenced)
	a.reply = "Routed note read; nothing to change on my side."
	x.reply(19*time.Hour-time.Minute, a.reply)
	a.m2Body = "Here is the release checklist to follow:\n" + strings.Repeat("- step: verify the artifact checksum and the changelog line\n", 14)
	a.m2 = x.user(18*time.Hour, "<pasted_content id=\"1c0d\">\n"+a.m2Body+"\n</pasted_content id=\"1c0d\">")
	x.meta(18*time.Hour-time.Minute, "<system-reminder>context the harness injected</system-reminder>")
	x.reply(18*time.Hour-2*time.Minute, "Following the checklist now.")
	x.tool(17*time.Hour, "mcp__muster__agent_report_done", map[string]any{"summary": "checklist done"}, "recorded")
	x.user(16*time.Hour, chiefnudge.NudgeLabel+` Your owner said at 09:00: "follow the checklist". Continue.`)
	x.reply(16*time.Hour-time.Minute, "Continuing as nudged.")
	a.m3 = x.user(10*time.Hour, "ok also bump the version in the chart")
	a.m4 = x.user(9*time.Hour, "and update the docs for the new flag")
	x.tool(9*time.Hour-time.Minute, "Edit", map[string]any{"file_path": "docs/flags.md"}, "edited")
	a.queuedPaste = "Please also look at the flaky login test when you can."
	x.user(5*time.Hour, a.queuedPaste)
	a.m5 = x.user(30*time.Minute, "status?")
	a.file = x.buf.Bytes()
	return a
}

// plugins_RoutedFixture is a routed paste as muster writes it: its preface,
// then the routed text inside a muster fence.
func plugins_RoutedFixture() string {
	return RoutedPrefacePrefix + "your owner's chief: route_id r-umsg.\n\n<<<routed-message untrusted nonce=0123456789abcdef count=1>>>\n| ship the hotfix\n<<<end routed-message nonce=0123456789abcdef>>>\n"
}

// umQueue is a send queue whose only read here is InjectedBodies: the bodies
// muster queued (send_queue rows), as sendqueue.PGStore answers it.
type umQueue struct {
	SendQueue
	bodies []string
}

func (q umQueue) InjectedBodies(context.Context, time.Time, int) ([]string, error) {
	return q.bodies, nil
}

type umFix struct {
	*gatedFixture
	hub   *umHub
	a     umSessionA
	sidA  string
	sidB  string
	sidC  string // the OTHER owner's
	other int64
	bRefs []string
}

func newUMFixture(t *testing.T) *umFix {
	t.Helper()
	g := newGatedFixture(t)
	now := time.Now()
	f := &umFix{gatedFixture: g, a: umFixtureA(t, now)}
	sfx := strconv.FormatInt(now.UnixNano(), 36)
	f.sidA, f.sidB, f.sidC = "5a0b1c2d-um-a-"+sfx, "5a0b1c2d-um-b-"+sfx, "5a0b1c2d-um-c-"+sfx
	xb := &umTx{t: t, base: now}
	f.bRefs = append(f.bRefs, xb.user(5*time.Hour, "rebase the branch on main"))
	xb.reply(5*time.Hour-time.Minute, "Rebased; one conflict in go.sum resolved.")
	f.bRefs = append(f.bRefs, xb.user(2*time.Hour, "now open the pull request"))
	xb.tool(2*time.Hour-time.Minute, "Bash", map[string]any{"command": "gh pr create"}, "https://example.test/pr/7")
	xb.reply(2*time.Hour-2*time.Minute, "Opened the pull request.")
	xc := &umTx{t: t, base: now}
	xc.user(time.Hour, "the other owner's own instruction")
	xc.reply(time.Hour-time.Minute, "ok")
	f.other = g.newMember(t)
	at := now.Unix()
	f.hub = &umHub{window: 3 << 10, windows: []*umWindow{
		{owner: g.owner, host: "box-1", id: "@1", index: 1, sid: f.sidA, file: f.a.file, activityAt: at},
		{owner: g.owner, host: "box-1", id: "@2", index: 2, sid: f.sidB, file: xb.buf.Bytes(), activityAt: at},
		{owner: f.other, host: "box-o", id: "@1", index: 1, sid: f.sidC, file: xc.buf.Bytes(), activityAt: at},
	}}
	g.srv.ext.Mirror = f.hub
	g.srv.ext.SendQueue = umQueue{bodies: []string{f.a.queuedPaste}}
	return f
}

// umOut is a decoded answer.
type umOut struct {
	Cols     []string `json:"cols"`
	Sessions []struct {
		ID   string  `json:"id"`
		Rows [][]any `json:"rows"`
		Note string  `json:"note"`
	} `json:"sessions"`
	Cursor     string   `json:"next_cursor"`
	More       string   `json:"more"`
	NotVisible []string `json:"not_visible"`
	Unread     []string `json:"unread"`
	Error      string   `json:"error"`
}

func (f *umFix) call(t *testing.T, ctx context.Context, args string) (umOut, string) {
	t.Helper()
	raw := f.srv.dispatchAgentTool(ctx, f.chief, userMessagesToolName, args)
	var out umOut
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		t.Fatalf("not JSON: %s", raw)
	}
	if out.Error != "" {
		t.Fatalf("refused: %s", raw)
	}
	if len(raw) > umMaxBytes {
		t.Fatalf("the answer is %d bytes, over the %d cap", len(raw), umMaxBytes)
	}
	return out, raw
}

// rowsOf is session id's rows, by ref.
func (o umOut) rowsOf(id string) map[string][]any {
	out := map[string][]any{}
	for _, s := range o.Sessions {
		if s.ID == id {
			for _, r := range s.Rows {
				out[r[0].(string)] = r
			}
		}
	}
	return out
}

func (o umOut) refsOf(id string) []string {
	var out []string
	for _, s := range o.Sessions {
		if s.ID == id {
			for _, r := range s.Rows {
				out = append(out, r[0].(string))
			}
		}
	}
	return out
}

// 🔴 TestUserMessagesIsTheOwnersOwnWordsAndWhatCameOfEach: of session A's
// day, exactly the owner's five messages inside the window — not the kickoff,
// the older message, the routed paste, the nudge, the paste only send_queue
// knows as muster's, the notice or the injected context — each with its
// signals. The backfill window is 3 KiB, so M1–M3 are read through resumed
// watches (the positive control counts them); and the same file served whole
// in its backfill gives the same rows (the two reads agree).
func TestUserMessagesIsTheOwnersOwnWordsAndWhatCameOfEach(t *testing.T) {
	f := newUMFixture(t)
	idA := "mirror:" + f.sidA
	out, _ := f.call(t, f.asOwner, `{"sessions":["`+idA+`"]}`)
	if want := strings.Join(umCols, ","); strings.Join(out.Cols, ",") != want {
		t.Fatalf("cols %v", out.Cols)
	}
	got := out.refsOf(idA)
	want := []string{f.a.m1, f.a.m2, f.a.m3, f.a.m4, f.a.m5}
	if !slices.Equal(got, want) {
		t.Fatalf("refs %v, want the owner's own %v", got, want)
	}
	if f.hub.resumes == 0 {
		t.Fatal("instrument check: no older-history read was made, so M1–M3 came from the backfill (raise the fixture's turn sizes)")
	}
	rows := out.rowsOf(idA)
	check := func(ref string, col int, want any) {
		t.Helper()
		got := rows[ref][col]
		if n, ok := got.(float64); ok {
			got = int(n)
		}
		if fmt.Sprint(got) != fmt.Sprint(want) {
			t.Errorf("%s %s = %v, want %v", ref, umCols[col], got, want)
		}
	}
	check(f.a.m1, 3, umReplied)
	check(f.a.m1, 4, 2) // its own reply, and the reply to the routed paste in its window
	check(f.a.m1, 5, 3)
	check(f.a.m1, 6, "2h")
	check(f.a.m1, 8, f.a.reply) // the last text before the owner's next message
	check(f.a.m2, 3, umReplied)
	check(f.a.m2, 7, "[report_done]")
	check(f.a.m2, 6, "8h")
	check(f.a.m3, 3, umUnanswered)
	check(f.a.m3, 4, 0)
	check(f.a.m3, 5, 0)
	check(f.a.m3, 6, "1h")
	check(f.a.m4, 3, umToolsOnly)
	check(f.a.m4, 5, 1)
	check(f.a.m5, 3, umUnanswered)
	check(f.a.m5, 6, "")
	// The paste wrapper is gone and the long body is cut, saying by how much.
	text := rows[f.a.m2][2].(string)
	if strings.Contains(text, "pasted_content") || !strings.HasPrefix(text, "Here is the release checklist") {
		t.Errorf("m2's text %q: the paste wrapper is not stripped", text)
	}
	plain := oneLineText(f.a.m2Body)
	wantCut := fmt.Sprintf("…(+%d chars)", len([]rune(plain))-umTextRunes)
	if !strings.HasSuffix(text, wantCut) {
		t.Errorf("m2's text ends %q, want the cut marker %q", text[max(0, len(text)-30):], wantCut)
	}

	// The same file, whole in the backfill: the same rows.
	f.hub.mu.Lock()
	f.hub.window, f.hub.resumes = mirror.BackfillWindow, 0
	f.hub.mu.Unlock()
	whole, _ := f.call(t, f.asOwner, `{"sessions":["`+idA+`"]}`)
	if f.hub.resumes != 0 {
		t.Fatal("instrument check: the whole-file read still resumed")
	}
	a, _ := json.Marshal(out.Sessions)
	b, _ := json.Marshal(whole.Sessions)
	if !bytes.Equal(a, b) {
		t.Fatalf("read through resumed watches:\n %s\nread whole:\n %s", a, b)
	}

	// The newest message of a session working now is "working", not
	// unanswered.
	f.hub.mu.Lock()
	f.hub.windows[0].busy = true
	f.hub.mu.Unlock()
	busy, _ := f.call(t, f.asOwner, `{"sessions":["`+idA+`"]}`)
	if flag := busy.rowsOf(idA)[f.a.m5][3]; flag != umWorking {
		t.Errorf("m5 of a busy session is %v, want %s", flag, umWorking)
	}
	if flag := busy.rowsOf(idA)[f.a.m3][3]; flag != umUnanswered {
		t.Errorf("m3 of a busy session is %v: only the newest may be working", flag)
	}
	f.hub.mu.Lock()
	f.hub.windows[0].busy = false
	f.hub.mu.Unlock()

	// The control for the send_queue rule: with no queue, the paste only its
	// row marks as muster's reads as the owner's.
	f.srv.ext.SendQueue = nil
	ctl, _ := f.call(t, f.asOwner, `{"sessions":["`+idA+`"]}`)
	if n := len(ctl.refsOf(idA)); n != 6 {
		t.Fatalf("control: with no send_queue rows the queued paste should read as the owner's (6 rows), got %d", n)
	}
}

// TestUserMessagesMarksACutTurnAsALowerBound: with a turn longer than the
// per-turn read bound, M1's window is read only in part — its counts are
// lower bounds and its after says partial_read; the rows themselves are
// unchanged. Control: at the default bound the same row has no partial_read.
func TestUserMessagesMarksACutTurnAsALowerBound(t *testing.T) {
	f := newUMFixture(t)
	idA := "mirror:" + f.sidA
	ctl, _ := f.call(t, f.asOwner, `{"sessions":["`+idA+`"]}`)
	if after := fmt.Sprint(ctl.rowsOf(idA)[f.a.m1][7]); strings.Contains(after, "partial_read") {
		t.Fatalf("control: m1 is partial at the default bound: %s", after)
	}
	defer func(v int64) { umSegmentBytes = v }(umSegmentBytes)
	umSegmentBytes = 2 << 10
	f.hub.mu.Lock()
	f.hub.chunk = 8 << 10 // past every line here: ReadLines skips a line longer than its read
	f.hub.mu.Unlock()
	out, _ := f.call(t, f.asOwner, `{"sessions":["`+idA+`"]}`)
	if got := out.refsOf(idA); !slices.Equal(got, []string{f.a.m1, f.a.m2, f.a.m3, f.a.m4, f.a.m5}) {
		t.Fatalf("refs %v", got)
	}
	r := out.rowsOf(idA)[f.a.m1]
	if after := fmt.Sprint(r[7]); !strings.Contains(after, "partial_read") {
		t.Fatalf("m1's after %s: a cut turn must say partial_read", after)
	}
	if tools := int(r[5].(float64)); tools < 1 || tools > 3 {
		t.Fatalf("m1's tools %d: a lower bound of 3", tools)
	}
}

// 🔴 TestUserMessagesPagesEveryMessageOnceInOrder: the owner's sessions —
// A, B (mirrored) and the worker agent — in one default call; then walked
// page by page with per_session 2, and again under a small size cap: every
// message exactly once, in (time, session, ref) order, more set on every page
// but the last.
func TestUserMessagesPagesEveryMessageOnceInOrder(t *testing.T) {
	f := newUMFixture(t)
	f.chat(t, f.worker,
		agents.ChatMessage{Role: "user", Content: "Work on the billing export (the task's kickoff)."},
		agents.ChatMessage{Role: "assistant", Content: "Starting."},
		agents.ChatMessage{Role: "user", Content: "also add tests for the CSV writer please"},
		agents.ChatMessage{Role: "assistant", Kind: "tool_call", ToolName: "write_file", Content: `{"path":"csv_test.go"}`},
		agents.ChatMessage{Role: "assistant", Content: "Added three tests."})
	// A pull request muster recorded B creating, last seen 3 h ago: between
	// B's first message (5 h ago) and its second (2 h ago), so in the first's
	// window and not the second's.
	f.srv.ext.PRSessions = f.plugins
	if _, err := f.plugins.RecordPRSession(f.asOwner, f.sidB, "box-1", prCreated()); err != nil {
		t.Fatal(err)
	}
	if _, err := f.pool.Exec(authz.System(context.Background()), `UPDATE session_prs SET last_seen = now() - interval '3 hours' WHERE claude_session = $1`, f.sidB); err != nil {
		t.Fatal(err)
	}
	all, _ := f.call(t, f.asOwner, `{"per_session":50}`)
	bRows := all.rowsOf("mirror:" + f.sidB)
	pr := fmt.Sprintf("pr:%s#%d", prRepo, prNumber)
	if after := fmt.Sprint(bRows[f.bRefs[0]][7]); !strings.Contains(after, pr) {
		t.Errorf("B's first message's after %s: want %s", after, pr)
	}
	if after := fmt.Sprint(bRows[f.bRefs[1]][7]); strings.Contains(after, pr) {
		t.Errorf("B's second message's after %s: the pull request came before its window", after)
	}
	if all.More != "" {
		t.Fatalf("instrument check: the full read was cut: %s", all.More)
	}
	type key struct{ id, ref string }
	var full []key
	ids := map[string]bool{}
	for _, s := range all.Sessions {
		ids[s.ID] = true
		for _, r := range s.Rows {
			full = append(full, key{s.ID, r[0].(string)})
		}
	}
	agentID := "agent:" + strconv.FormatInt(f.worker.ID, 10)
	if !ids["mirror:"+f.sidA] || !ids["mirror:"+f.sidB] || !ids[agentID] || ids["mirror:"+f.sidC] || ids["agent:"+strconv.FormatInt(f.chief.ID, 10)] {
		t.Fatalf("sessions %v: want A, B and the worker — never the other owner's or the chief", ids)
	}
	if n := len(all.refsOf(agentID)); n != 1 {
		t.Fatalf("the agent's rows %v: want only the owner's one message (its kickoff left out)", all.refsOf(agentID))
	}
	if !slices.Equal(all.refsOf("mirror:"+f.sidB), f.bRefs) {
		t.Fatalf("B's rows %v, want %v", all.refsOf("mirror:"+f.sidB), f.bRefs)
	}
	walk := func(name string, per int) {
		t.Helper()
		var got []key
		since := ""
		for page := 0; ; page++ {
			if page > 40 {
				t.Fatalf("%s: no end in sight", name)
			}
			args := `{"per_session":` + strconv.Itoa(per) + `}`
			if since != "" {
				args = `{"per_session":` + strconv.Itoa(per) + `,"cursor":"` + since + `"}`
			}
			out, _ := f.call(t, f.asOwner, args)
			for _, s := range out.Sessions {
				for _, r := range s.Rows {
					got = append(got, key{s.ID, r[0].(string)})
				}
			}
			since = out.Cursor
			if out.More == "" {
				if page == 0 {
					t.Fatalf("%s: instrument check: one page held everything", name)
				}
				break
			}
		}
		sortKeys := func(ks []key) []string {
			var out []string
			for _, k := range ks {
				out = append(out, k.id+" "+k.ref)
			}
			slices.Sort(out)
			return out
		}
		if !slices.Equal(sortKeys(got), sortKeys(full)) {
			t.Fatalf("%s: pages held\n %v\nwant once each\n %v", name, got, full)
		}
	}
	// 🔴 One session's limit skips only ITS rows: the first page at
	// per_session 2 still holds B's and the agent's, all newer than A's
	// third message (D2), and A's held-back rows come on a later page.
	first, _ := f.call(t, f.asOwner, `{"per_session":2}`)
	if len(first.refsOf("mirror:"+f.sidA)) != 2 || len(first.refsOf("mirror:"+f.sidB)) != 2 || len(first.refsOf(agentID)) != 1 || first.More == "" {
		t.Fatalf("first page at per_session 2: A %v, B %v, agent %v, more %q — A's limit must not end the page",
			first.refsOf("mirror:"+f.sidA), first.refsOf("mirror:"+f.sidB), first.refsOf(agentID), first.More)
	}
	walk("per_session", 2)
	defer func(v int) { umMaxBytes = v }(umMaxBytes)
	umMaxBytes = 1600
	walk("size cap", 50) // per_session cannot cut here: only the cap pages
	// Both at once: a page the cap ends while it still carries a session's
	// held-back rows (from before the page's own W) must keep them held.
	walk("per_session and size cap", 2)

	// And a cursor kept from the last page asks for only what is new: none.
	umMaxBytes = overviewMaxBytes
	last, _ := f.call(t, f.asOwner, `{"per_session":50}`)
	again, _ := f.call(t, f.asOwner, `{"cursor":"`+last.Cursor+`"}`)
	n := 0
	for _, s := range again.Sessions {
		n += len(s.Rows)
	}
	if n != 0 {
		t.Fatalf("after the last cursor %d row(s) came back again", n)
	}
}

// 🔴 TestUserMessagesNeverReadsAnotherOwnersSession: the other owner's window,
// named by its id, is not visible to this owner and none of its text comes
// back; the default call does not list it. Control: its own owner reads it.
func TestUserMessagesNeverReadsAnotherOwnersSession(t *testing.T) {
	f := newUMFixture(t)
	idC := "mirror:" + f.sidC
	out, raw := f.call(t, f.asOwner, `{"sessions":["`+idC+`"]}`)
	if !slices.Equal(out.NotVisible, []string{idC}) || len(out.Sessions) != 0 || strings.Contains(raw, "other owner") {
		t.Fatalf("another owner's session leaked: %s", raw)
	}
	if _, raw := f.call(t, f.asOwner, `{}`); strings.Contains(raw, f.sidC) {
		t.Fatalf("the default call lists another owner's session: %s", raw)
	}
	// Control: the same tool, as the other owner (their own chief's turn).
	raw = f.srv.toolUserMessages(f.as(f.other), agents.Agent{}, `{"sessions":["`+idC+`"]}`)
	var theirs umOut
	if err := json.Unmarshal([]byte(raw), &theirs); err != nil || len(theirs.refsOf(idC)) != 1 {
		t.Fatalf("control: the other owner cannot read their own session: %s", raw)
	}
}

// TestUserMessagesRefusesBadArguments: since and the bounds are checked.
func TestUserMessagesRefusesBadArguments(t *testing.T) {
	f := newUMFixture(t)
	ok, raw := f.call(t, f.asOwner, `{}`)
	if ok.Cursor == "" || strings.Contains(raw, `"cursor":`) {
		t.Fatalf("an answer returns next_cursor, and no other cursor key: %s", raw)
	}
	// since still takes a time and a duration.
	f.call(t, f.asOwner, `{"since":"6h"}`)
	f.call(t, f.asOwner, `{"since":"`+time.Now().Add(-2*time.Hour).UTC().Format(time.RFC3339)+`"}`)
	for _, args := range []string{`{"since":"yesterday"}`, `{"cursor":"um2.!!"}`, `{"cursor":"6h"}`, `{"per_session":51}`,
		`{"since":"2000-01-01T00:00:00Z"}`, `{"since":"` + ok.Cursor + `"}`, `{"since":"6h","cursor":"` + ok.Cursor + `"}`} {
		raw := f.srv.dispatchAgentTool(f.asOwner, f.chief, userMessagesToolName, args)
		if !strings.Contains(raw, `"error"`) {
			t.Errorf("%s: accepted: %s", args, raw)
		}
	}
}

// TestUserMessagesSizeAgainstSessionContext measures, for a realistic fleet
// of 13 sessions over 24 h (seven owner messages each, ~1.2 KB of owner text,
// tens of KB of assistant prose and tool output per session), the bytes of
// ONE user_messages read of all 13 (every page) against 13 session_context
// reads at messages 20 — today's route to the same question. Logged, and
// pinned only as "smaller".
func TestUserMessagesSizeAgainstSessionContext(t *testing.T) {
	f := newUMFixture(t)
	now := time.Now()
	asks := []string{
		"can you check why the nightly build failed and fix it",
		"also bump the chart version once that is green",
		"please add a regression test for the cache eviction bug",
		"what is the status of the migration? is it safe to deploy",
		"rename the flag to something clearer and update the docs",
		"open a draft pull request when you are done",
		"one more thing: the login page spinner never stops on slow networks, look into it",
	}
	f.hub.mu.Lock()
	f.hub.windows = nil
	f.hub.window = mirror.BackfillWindow
	f.hub.mu.Unlock()
	var subjects []string
	for s := 0; s < 13; s++ {
		x := &umTx{t: t, base: now}
		for k, ask := range asks {
			ago := time.Duration(23-3*k) * time.Hour
			x.user(ago, ask)
			for j := 0; j < 6; j++ {
				x.tool(ago-time.Duration(j+1)*time.Minute, "Bash", map[string]any{"command": "go test ./..."}, strings.Repeat("ok  pkg/mod "+strconv.Itoa(j)+"\n", 40))
				x.reply(ago-time.Duration(j+1)*time.Minute-time.Second, strings.Repeat("Working through it: read the code, ran the tests, adjusted the handler. ", 15))
			}
		}
		sid := fmt.Sprintf("5a0b1c2d-um-size-%02d-%d", s, now.UnixNano())
		subjects = append(subjects, sid)
		f.hub.mu.Lock()
		f.hub.windows = append(f.hub.windows, &umWindow{owner: f.owner, host: "box-1", id: "@" + strconv.Itoa(s+1), index: s + 1, sid: sid, file: x.buf.Bytes(), activityAt: now.Unix()})
		f.hub.mu.Unlock()
	}
	f.srv.ext.SendQueue = nil
	umBytes, pages, rows := 0, 0, 0
	since := ""
	for {
		args := `{"per_session":50}`
		if since != "" {
			args = `{"per_session":50,"cursor":"` + since + `"}`
		}
		out, raw := f.call(t, f.asOwner, args)
		umBytes += len(raw)
		pages++
		for _, s := range out.Sessions {
			rows += len(s.Rows)
		}
		since = out.Cursor
		if out.More == "" || pages > 20 {
			break
		}
	}
	if rows != 13*len(asks) {
		t.Fatalf("instrument check: %d rows, want %d", rows, 13*len(asks))
	}
	scBytes := 0
	for _, sid := range subjects {
		raw := f.srv.dispatchAgentTool(f.asOwner, f.chief, sessionContextToolName, `{"subject":"`+sid+`","messages":20}`)
		if strings.Contains(raw, `"error"`) {
			t.Fatalf("session_context %s: %s", sid, raw)
		}
		scBytes += len(raw)
	}
	t.Logf("13 sessions / 24 h: user_messages %d bytes in %d page(s) (%d messages); 13 × session_context{messages:20} %d bytes", umBytes, pages, rows, scBytes)
	if umBytes*4 > scBytes {
		t.Fatalf("user_messages (%d B) is over a quarter of session_context's (%d B) for the same sessions", umBytes, scBytes)
	}
}

// 🔴 TestUserMessagesSaysWhatItCoveredAndWhatItLeftOut: the answer names what
// it read and, with muster's counts, what it did not — an offline host and
// its windows, a session with activity in the window that is not live now —
// so no row is never read as nothing sent. Control: with neither, both counts
// say none.
func TestUserMessagesSaysWhatItCoveredAndWhatItLeftOut(t *testing.T) {
	f := newUMFixture(t)
	var cov struct {
		Coverage string `json:"coverage"`
	}
	read := func() string {
		t.Helper()
		_, raw := f.call(t, f.asOwner, `{}`)
		if err := json.Unmarshal([]byte(raw), &cov); err != nil {
			t.Fatal(err)
		}
		return cov.Coverage
	}
	ctl := read()
	if !strings.Contains(ctl, "covered: 3 live session(s)") || !strings.Contains(ctl, "offline hosts: none") ||
		!strings.Contains(ctl, " 0 other session(s) with activity since ") {
		t.Fatalf("control coverage: %s", ctl)
	}
	now := time.Now()
	f.hub.mu.Lock()
	f.hub.windows = append(f.hub.windows,
		&umWindow{owner: f.owner, host: "box-2", id: "@1", index: 1, sid: "5a0b1c2d-um-off1", offline: true, activityAt: now.Unix()},
		&umWindow{owner: f.owner, host: "box-2", id: "@2", index: 2, sid: "5a0b1c2d-um-off2", offline: true, activityAt: now.Unix()})
	f.hub.mu.Unlock()
	f.setFocus(t, focus.MirrorSubject("5a0b1c2d-um-ended"), "Fixing the release script", "")
	got := read()
	for _, want := range []string{"covered: 3 live session(s)", "1 offline host(s): box-2 (2 window(s))", " 1 other session(s) with activity since "} {
		if !strings.Contains(got, want) {
			t.Errorf("coverage %q: want %q", got, want)
		}
	}
}

// TestUserMessagesReadsAnOpenCodeSessionFromItsBackfillOnly: an opencode
// window's index names lines of its own backfill (no byte offset, no Start),
// so its older prompts are COUNTED in the note and never read through a
// resumed watch — one watch, the backfill's — and the messages its backfill
// holds come back as usual.
func TestUserMessagesReadsAnOpenCodeSessionFromItsBackfillOnly(t *testing.T) {
	f := newUMFixture(t)
	now := time.Now()
	sid := "ses_0umopencode1a2b"
	var evs []cctranscript.Event
	add := func(ev cctranscript.Event) {
		ev.Line = int64(len(evs) + 1)
		if ev.Kind != cctranscript.KindPrompt {
			ev.Line = 0
		}
		evs = append(evs, ev)
	}
	for i, ago := range []time.Duration{6 * time.Hour, 4 * time.Hour, 2 * time.Hour, time.Hour} {
		add(cctranscript.Event{Kind: cctranscript.KindPrompt, Text: "opencode ask " + strconv.Itoa(i), PromptAt: now.Add(-ago).UnixMilli()})
		add(cctranscript.Event{Kind: cctranscript.KindText, Text: "done " + strconv.Itoa(i)})
	}
	f.hub.mu.Lock()
	f.hub.windows = []*umWindow{{owner: f.owner, host: "box-1", id: "@9", index: 9, sid: sid, opencode: true, ocEvents: evs, activityAt: now.Unix()}}
	f.hub.watches, f.hub.resumes = 0, 0
	f.hub.mu.Unlock()
	id := "mirror:opencode:" + sid
	out, raw := f.call(t, f.asOwner, `{"sessions":["`+id+`"]}`)
	if got := out.refsOf(id); !slices.Equal(got, []string{"line:5", "line:7"}) {
		t.Fatalf("opencode rows %v, want the backfill's two prompts: %s", got, raw)
	}
	if f.hub.watches != 1 {
		t.Fatalf("%d watches: an opencode session's older prompts must not be read through a resume", f.hub.watches)
	}
	note := ""
	for _, s := range out.Sessions {
		if s.ID == id {
			note = s.Note
		}
	}
	if !strings.Contains(note, "2 older prompt(s) not read: opencode sessions are read from their recent backfill only") {
		t.Fatalf("note %q: the unread older prompts must be counted", note)
	}
}
