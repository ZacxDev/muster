package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

// AN AGENT CLI'S ENTRY FOR MUSTER'S TOOLS, whichever CLI: what must be true of it
// for a runtime whose calls name their own session (docs/attention.md, "Mirrored
// opencode and Codex sessions").

// mcpEntry is one MCP server an agent CLI is configured with.
type mcpEntry struct {
	where, url string
	headers    map[string]string // the fixed ones
	off        bool
	// secret: it sends an Authorization header, from wherever it reads it.
	secret bool
}

// header is e's fixed header name, "" for none.
func (e mcpEntry) header(name string) string {
	for k, v := range e.headers {
		if strings.EqualFold(k, name) {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

// mcpEntryProblem is why e, which names muster's endpoint, does not work for the
// CLI whose X-Muster-Client value is client; "" when nothing here says so. It never quotes a header: one can hold the secret itself.
func mcpEntryProblem(e mcpEntry, client string) string {
	switch {
	case e.off:
		return "is turned off"
	case !strings.EqualFold(e.header("X-Muster-Client"), client):
		return "lacks the header X-Muster-Client: " + client + ", so muster cannot tell which session is calling"
	case !e.secret:
		return "sends no secret (its Authorization header is missing), so every call is refused"
	}
	return ""
}

// probeMCPEndpoint asks this machine's own MCP endpoint for the tools client's
// sessions get, and answers how many. It reads the secret itself and says nothing
// of it.
func probeMCPEndpoint(ctx context.Context, listen, secretFile, client string) (int, error) {
	secret, err := os.ReadFile(secretFile)
	if err != nil {
		return 0, err
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+listen+"/mcp", bytes.NewReader([]byte(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`)))
	if err != nil {
		return 0, err
	}
	req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(string(secret)))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("X-Muster-Client", client)
	resp, err := (&http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}).Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 0, fmt.Errorf("it answered HTTP %d", resp.StatusCode)
	}
	var out struct {
		Result struct {
			Tools []json.RawMessage `json:"tools"`
		} `json:"result"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(&out); err != nil {
		return 0, err
	}
	return len(out.Result.Tools), nil
}
