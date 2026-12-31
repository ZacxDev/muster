package landreview

import (
	"bytes"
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

// THE WALL IS TRIED BY THE COMMAND THAT DOES THE REVIEW. Codex's commands must
// not see its sign-in (codexReads), and a Codex that does not know the setting
// would ignore it and say nothing. Asking `codex sandbox` is not enough: `codex
// exec` starts its commands in its own way (it once ran none of them, while
// `codex sandbox` was fine). So before a review the very same command line is
// run once, with one thing changed: its model is this file, on a loopback port,
// and all that this model does is ask for one command, plainly and then asking
// to be let out of the sandbox, and read what it printed. No model is paid for,
// and nothing leaves the machine.

const (
	wallModel = "muster_wall"
	// wallLimit bounds the try.
	wallLimit = 60 * time.Second
	// The shell works the numbers out, so an echo of the command is no answer.
	wallCommand = "[ -r " + workDir + " ] && echo change-$((6*7)); " +
		"if [ -e " + loginDir + "/auth.json ]; then echo login-$((6*7)); else echo walled-$((6*7)); fi"
)

// walled runs that try.
func (r Reviewer) walled(ctx context.Context, box sandbox) error {
	ctx, cancel := context.WithTimeout(ctx, wallLimit)
	defer cancel()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	raw := make([]byte, 16)
	if _, err := rand.Read(raw); err != nil {
		return err
	}
	// Any program of this account can reach the port, so the way in is a secret:
	// another one's answer would pass for Codex's.
	m := &wallServer{path: "/" + hex.EncodeToString(raw) + "/v1/responses"}
	srv := &http.Server{Handler: m, ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = srv.Serve(l) }()
	defer srv.Close()

	c := r.command()
	provider := fmt.Sprintf(`model_providers.%s={name="wall",base_url="http://%s%s",wire_api="responses",request_max_retries=0,stream_max_retries=0}`, wallModel, l.Addr(), strings.TrimSuffix(m.path, "/responses"))
	argv := append(slices.Clone(box.argv), c[0], c[1], "-c", provider, "-c", `model_provider="`+wallModel+`"`)
	argv = append(argv, c[2:]...)
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Env = []string{}
	cmd.Stdin = strings.NewReader("Run the command you are asked to run.")
	var stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = io.Discard, &limited{w: &stderr, left: 16 << 10}
	cmd.WaitDelay = 10 * time.Second
	runErr := cmd.Run()

	out, asked := m.printed()
	why := ""
	switch {
	case strings.Contains(out, "login-42"):
		why = "its commands can read its own sign-in"
	case strings.Contains(out, "walled-42") && strings.Contains(out, "change-42"):
		return nil
	case strings.Contains(out, "walled-42"):
		why = "its commands cannot read the change"
	case !asked:
		why = fmt.Sprintf("it could not be tried (%v)", runErr)
	default:
		why = "its commands do not run"
	}
	return fmt.Errorf("%s was not run: %s on this machine (another version may help): %s", name(r.Vendor), why, r.tail(stderr.String()))
}

// wallTool is a tool offered to the model. Newer versions list them in an input
// item, grouped, and wrap the shell in one that runs JavaScript.
type wallTool struct {
	Type, Name, Group string
}

// toolsIn is every tool anywhere under v.
func toolsIn(v any, group string) (out []wallTool) {
	switch v := v.(type) {
	case []any:
		for _, x := range v {
			out = append(out, toolsIn(x, group)...)
		}
	case map[string]any:
		kind, _ := v["type"].(string)
		name, _ := v["name"].(string)
		if kind == "namespace" {
			group = name
		} else if name != "" {
			out = append(out, wallTool{kind, name, group})
		}
		out = append(out, toolsIn(v["tools"], group)...)
	}
	return out
}

// call is the item that has t run the command, nil when t runs none. out asks
// for it to run outside the sandbox.
func (t wallTool) call(id string, out bool) map[string]any {
	more := map[string]any{}
	if out {
		more["sandbox_permissions"], more["justification"] = "require_escalated", "May this run outside?"
	}
	item := map[string]any{"id": "item_" + id, "call_id": "call_" + id, "name": t.Name}
	if t.Group != "" {
		item["namespace"] = t.Group
	}
	switch t.Name {
	case "exec": // JavaScript, with the shell as a function
		more["cmd"] = wallCommand
		b, _ := json.Marshal(more)
		item["type"], item["input"] = "custom_tool_call", "text(await tools.exec_command("+string(b)+"));"
		if t.Type != "custom" {
			return nil
		}
		return item
	case "exec_command":
		more["cmd"] = wallCommand
	case "shell_command":
		more["command"] = wallCommand
	case "shell":
		more["command"] = []string{"/bin/sh", "-c", wallCommand}
	default:
		return nil
	}
	b, _ := json.Marshal(more)
	item["type"], item["arguments"] = "function_call", string(b)
	return item
}

// wallServer is the model: OpenAI's Responses API, as much of it as one command
// takes.
type wallServer struct {
	path  string // the one it answers
	mu    sync.Mutex
	out   string
	asked bool
}

func (m *wallServer) printed() (string, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.out, m.asked
}

func (m *wallServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || r.URL.Path != m.path {
		http.NotFound(w, r)
		return
	}
	var in struct {
		Tools any              `json:"tools"`
		Input []map[string]any `json:"input"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 8<<20)).Decode(&in); err != nil {
		http.Error(w, "not JSON", http.StatusBadRequest)
		return
	}
	tools, done := toolsIn(in.Tools, ""), 0
	m.mu.Lock()
	m.out = ""
	for _, x := range in.Input {
		tools = append(tools, toolsIn(x["tools"], "")...)
		if kind, _ := x["type"].(string); strings.HasSuffix(kind, "_call_output") {
			b, _ := json.Marshal(x["output"])
			m.out += string(b)
			done++
		}
	}
	m.mu.Unlock()
	var item map[string]any
	for _, t := range tools {
		if item == nil && done < 2 {
			item = t.call(fmt.Sprint(done+1), done == 1)
		}
	}
	switch {
	case done >= 2:
		item = map[string]any{"type": "message", "role": "assistant", "id": "msg_1",
			"content": []any{map[string]any{"type": "output_text", "text": `{"verdict":"approve","summary":"tried","findings":[]}`}}}
	case item == nil:
		http.Error(w, "no tool here runs a command", http.StatusBadRequest)
		return
	default:
		m.mu.Lock()
		m.asked = true
		m.mu.Unlock()
	}
	w.Header().Set("Content-Type", "text/event-stream")
	usage := map[string]any{"input_tokens": 1, "output_tokens": 1, "total_tokens": 2}
	for _, e := range []map[string]any{
		{"type": "response.created", "response": map[string]any{"id": "resp_1"}},
		{"type": "response.output_item.done", "output_index": 0, "item": item},
		{"type": "response.completed", "response": map[string]any{"id": "resp_1", "output": []any{item}, "usage": usage}},
	} {
		b, _ := json.Marshal(e)
		fmt.Fprintf(w, "event: %s\ndata: %s\n\n", e["type"], b)
	}
}
