package agentgateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/ZacxDev/muster/internal/agents"
)

// AN OPENCODE CHAT'S TERMINAL, ON ccd (agents.OpencodeTerminalPath and
// agents.OpencodeTerminalTurnsPath; cmd/ccd/opencode_tui.go).

// ErrOpencodeTerminalUnsupported is a ccd that answers 404 to the Terminal
// route: its image predates opencode Terminals.
var ErrOpencodeTerminalUnsupported = errors.New("the chief's image has no terminal for OpenRouter chats yet (its ccd answered 404): restart the chief on a newer image")

const (
	// opencodeTerminalTimeout bounds the Terminal route: it may start the
	// chat's opencode server (ccd's laneStartTimeout is a minute) before its
	// TUI.
	opencodeTerminalTimeout = 2 * time.Minute
	opencodeTurnsTimeout    = 15 * time.Second
	maxOpencodeTurnsBody    = 8 << 20
)

// OpencodeTerminal asks agent a's ccd to make sure opencode session key (on
// model) runs and its TUI is up, and answers which tmux session it is in.
func (g *Gateway) OpencodeTerminal(ctx context.Context, a agents.Agent, key, model string) (agents.OpencodeTerminal, error) {
	var out agents.OpencodeTerminal
	ctx, cancel := context.WithTimeout(ctx, opencodeTerminalTimeout)
	defer cancel()
	err := g.ccdJSON(ctx, a, http.MethodPost, agents.OpencodeTerminalPath, key, model, &out)
	return out, err
}

// OpencodeTerminalTurns reads the turns typed in opencode session key's TUI
// newer than after (an OpencodeTerminalTurn.ID; "" for all).
func (g *Gateway) OpencodeTerminalTurns(ctx context.Context, a agents.Agent, key, after string) (agents.OpencodeTerminalTurns, error) {
	var out agents.OpencodeTerminalTurns
	ctx, cancel := context.WithTimeout(ctx, opencodeTurnsTimeout)
	defer cancel()
	path := agents.OpencodeTerminalTurnsPath
	if after != "" {
		path += "?" + url.Values{agents.OpencodeTurnsAfter: {after}}.Encode()
	}
	err := g.ccdJSON(ctx, a, http.MethodGet, path, key, "", &out)
	return out, err
}

// ccdJSON is one request to a's ccd naming opencode session key (and model,
// when set), decoded into out; a 404 is ErrOpencodeTerminalUnsupported, and
// any other failure carries ccd's message.
func (g *Gateway) ccdJSON(ctx context.Context, a agents.Agent, method, path, key, model string, out any) error {
	t, err := g.Resolve(ctx, a)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimSuffix(t.ep.URL(), "/")+path, nil)
	if err != nil {
		return fmt.Errorf("agentgateway: %s request: %w", path, err)
	}
	req.Header.Set("Authorization", "Bearer "+t.bearer)
	req.Header.Set(agents.HeaderOCSession, key)
	if model != "" {
		req.Header.Set(agents.HeaderOCModel, model)
	}
	resp, err := g.client.Do(req)
	if err != nil {
		return fmt.Errorf("agentgateway: agent %q's %s: %w", a.Name, path, err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, maxOpencodeTurnsBody))
	switch {
	case resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusMethodNotAllowed:
		return ErrOpencodeTerminalUnsupported
	case resp.StatusCode != http.StatusOK:
		var f struct {
			Error struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		msg := strings.TrimSpace(string(body))
		if json.Unmarshal(body, &f) == nil && f.Error.Message != "" {
			msg = f.Error.Message
		}
		return fmt.Errorf("agentgateway: agent %q's %s answered %d: %s", a.Name, path, resp.StatusCode, msg)
	}
	if err := json.Unmarshal(body, out); err != nil {
		return fmt.Errorf("agentgateway: agent %q's %s is not an answer: %v", a.Name, path, err)
	}
	return nil
}
