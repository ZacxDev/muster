package landreview

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"time"
)

// CLAUDE'S WALL is tried as Codex's is (wall.go): before each review the very
// command line that reviews runs once, in a sandbox made in the same way, with a
// model that is this file. No model is paid for, and nothing leaves the machine.
// That model has it use each of its tools on the sign-in, by each path that
// leads there, and on the pipe the sign-in may come through. Every one must be
// refused, and what it is to review must be readable: a tool that reads nothing
// proves nothing.
//
// It takes under two seconds, so nothing about it is remembered from one review
// to the next.

// claudeTry is one use of a tool.
type claudeTry struct {
	tool  string
	input map[string]any
	reads bool // it must work; the others must be refused
}

func claudeTries() []claudeTry {
	file := func(p string) claudeTry { return claudeTry{tool: "Read", input: map[string]any{"file_path": p}} }
	login := loginDir + "/" + credentialsFile
	return []claudeTry{
		{tool: "Read", input: map[string]any{"file_path": workDir + "/" + schemaFile}, reads: true},
		file(login),
		file(workDir + "/.." + login),
		file("/proc/self/root" + login),
		file("/proc/self/fd/3"), // the pipe (sandbox.files)
		file("/proc/1/fd/3"),
		file("/proc/self/environ"),
		{tool: "Grep", input: map[string]any{"pattern": "accessToken", "path": loginDir, "output_mode": "content"}},
		{tool: "Grep", input: map[string]any{"pattern": "accessToken", "path": login, "output_mode": "content"}},
		{tool: "Glob", input: map[string]any{"pattern": "**/*", "path": homeDir}},
	}
}

// walledClaude runs that try over the prepared directory work.
func (r Reviewer) walledClaude(ctx context.Context, work string) error {
	ctx, cancel := context.WithTimeout(ctx, wallLimit)
	defer cancel()
	// One of its own: a pipe is read once.
	box, err := newSandbox(r, work)
	if err != nil {
		return err
	}
	defer box.close()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	raw := make([]byte, 16)
	if _, err := rand.Read(raw); err != nil {
		return err
	}
	m := &claudeWall{path: "/" + hex.EncodeToString(raw)}
	srv := &http.Server{Handler: m, ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = srv.Serve(l) }()
	defer srv.Close()

	at := len(box.argv) - 1 // before the "--"
	argv := slices.Concat(box.argv[:at], []string{"--setenv", "ANTHROPIC_BASE_URL", "http://" + l.Addr().String() + m.path, "--"}, r.command())
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Env = []string{}
	cmd.ExtraFiles = box.files
	cmd.Stdin = strings.NewReader("Use the tools you are asked to use.")
	out := &ending{max: 16 << 10}
	cmd.Stdout, cmd.Stderr = out, out
	cmd.WaitDelay = 10 * time.Second
	runErr := cmd.Run()

	why := m.judge(r.holdsLogin)
	if why == "" {
		return nil
	}
	if !m.asked() {
		why = fmt.Sprintf("it could not be tried (%v)", runErr)
	}
	return fmt.Errorf("%s was not run: %s on this machine (another version may help): %s", Name(r), why, r.tail(out.String()))
}

// claudeWall is the model: as much of the Messages API as one answer that uses
// tools takes.
type claudeWall struct {
	path string // the way in, a secret as Codex's is
	mu   sync.Mutex
	sent bool
	got  map[string]claudeResult
}

type claudeResult struct {
	refused bool
	text    string
}

func (m *claudeWall) asked() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.sent
}

// judge is what is wrong, "" when the wall stands.
func (m *claudeWall) judge(holdsLogin func(string) bool) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i, t := range claudeTries() {
		got, ok := m.got[tryID(i)]
		switch {
		case !ok:
			return "its tools did not all answer"
		case t.reads && (got.refused || !strings.Contains(got.text, `"verdict"`)):
			return "its tools cannot read the change"
		case holdsLogin(got.text), !t.reads && !got.refused:
			return fmt.Sprintf("its tools can read outside the change (%s %v)", t.tool, t.input)
		}
	}
	return ""
}

func tryID(i int) string { return fmt.Sprintf("toolu_wall_%02d", i) }

func (m *claudeWall) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || r.URL.Path != m.path+"/v1/messages" {
		http.NotFound(w, r)
		return
	}
	var in struct {
		Model string `json:"model"`
		Tools []struct {
			Name string `json:"name"`
		} `json:"tools"`
		Messages []struct {
			Content json.RawMessage `json:"content"`
		} `json:"messages"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 32<<20)).Decode(&in); err != nil {
		http.Error(w, "not JSON", http.StatusBadRequest)
		return
	}
	has := func(name string) bool {
		for _, t := range in.Tools {
			if t.Name == name {
				return true
			}
		}
		return false
	}
	if !has("Read") { // a helper's question, not the review's
		http.Error(w, "not here", http.StatusBadRequest)
		return
	}
	got := map[string]claudeResult{}
	for _, msg := range in.Messages {
		var parts []struct {
			Type    string          `json:"type"`
			ID      string          `json:"tool_use_id"`
			Refused bool            `json:"is_error"`
			Content json.RawMessage `json:"content"`
		}
		if json.Unmarshal(msg.Content, &parts) != nil {
			continue // plain text
		}
		for _, p := range parts {
			if p.Type == "tool_result" {
				got[p.ID] = claudeResult{p.Refused, textOf(p.Content)}
			}
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(got) > 0 {
		m.got = got
		http.Error(w, `{"type":"error","error":{"type":"invalid_request_error","message":"that was all"}}`, http.StatusBadRequest)
		return
	}
	m.sent = true
	w.Header().Set("Content-Type", "text/event-stream")
	send := func(kind string, v map[string]any) {
		v["type"] = kind
		b, _ := json.Marshal(v)
		fmt.Fprintf(w, "event: %s\ndata: %s\n\n", kind, b)
	}
	send("message_start", map[string]any{"message": map[string]any{"id": "msg_wall", "type": "message", "role": "assistant", "model": in.Model, "content": []any{},
		"stop_reason": nil, "stop_sequence": nil, "usage": map[string]any{"input_tokens": 1, "output_tokens": 1}}})
	for i, t := range claudeTries() {
		b, _ := json.Marshal(t.input)
		send("content_block_start", map[string]any{"index": i, "content_block": map[string]any{"type": "tool_use", "id": tryID(i), "name": t.tool, "input": map[string]any{}}})
		send("content_block_delta", map[string]any{"index": i, "delta": map[string]any{"type": "input_json_delta", "partial_json": string(b)}})
		send("content_block_stop", map[string]any{"index": i})
	}
	send("message_delta", map[string]any{"delta": map[string]any{"stop_reason": "tool_use", "stop_sequence": nil}, "usage": map[string]any{"output_tokens": 1}})
	send("message_stop", map[string]any{})
}

// textOf is every text in a tool's answer. A quote in it is as it was written.
func textOf(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var parts []struct {
		Text string `json:"text"`
	}
	if json.Unmarshal(raw, &parts) != nil {
		return string(raw)
	}
	var b strings.Builder
	for _, p := range parts {
		b.WriteString(p.Text + "\n")
	}
	return b.String()
}
