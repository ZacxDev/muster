package opencodehost

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/ZacxDev/muster/internal/cctranscript"
	"github.com/ZacxDev/muster/internal/redact"
)

// RUNNING ONE OF OPENCODE'S SLASH COMMANDS (docs/design/opencode-first-class.md,
// "Commands"): POST /api/session/{id}/command {name, text, delivery}, whose
// list is Commands (send.go). Read at v2.6.7
// (packages/protocol/src/groups/session.ts, packages/protocol/src/errors.ts,
// packages/core/src/command.ts); no run was measured:
//
//   - 204, with no body: opencode ran the command, which for most admits a
//     prompt built from its template;
//   - 404 SessionNotFoundError or CommandNotFoundError: nothing ran;
//   - 500 CommandExecutionError: it STARTED and failed, so part of it may have
//     happened.
//
// 🔴 IT HAS NO IDEMPOTENCY KEY. A prompt posted twice under one message id
// lands once; a command posted twice runs twice. So nothing here, and nothing
// that calls it, posts one again on its own.

// ErrCommandNotFound: the session has no such command (404).
var ErrCommandNotFound = errors.New("opencode has no such command here (404)")

// RunCommand runs the session's command name (no leading "/") with args, the
// text typed after it, "queue"d as a prompt is. nil means opencode accepted
// it. ErrCommandNotFound, ErrSessionNotFound, ErrPromptRefused and
// ErrUnauthorized mean nothing ran; any other error leaves it unknown.
// 🔴 ONE OF THE PACKAGE'S WRITES (ledger_test.go): only the host's gated send
// calls it.
func (c *Client) RunCommand(ctx context.Context, session, name, args string) error {
	if !ValidSessionID(session) || name == "" {
		return fmt.Errorf("%w: not an opencode session id and a command name", ErrPromptRefused)
	}
	return c.command(ctx, "/api/session/"+url.PathEscape(session)+"/command",
		map[string]string{"name": name, "text": args, "delivery": "queue"})
}

// command is the command POST.
func (c *Client) command(ctx context.Context, path string, body any) error {
	req, err := c.request(ctx, http.MethodPost, path, nil, false)
	if err != nil {
		return err
	}
	b, err := json.Marshal(body)
	if err != nil {
		return err
	}
	// 🔴 No GetBody: net/http then has no copy of the body to send again.
	req.Body, req.ContentLength = io.NopCloser(bytes.NewReader(b)), int64(len(b))
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.http.Do(req)
	c.observed(req, resp, err)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	msg, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	var e struct {
		Tag     string `json:"_tag"`
		Message string `json:"message"`
	}
	_ = json.Unmarshal(msg, &e)
	switch resp.StatusCode {
	case http.StatusNoContent, http.StatusOK:
		return nil
	case http.StatusUnauthorized:
		return ErrUnauthorized
	case http.StatusNotFound:
		switch e.Tag {
		case "CommandNotFoundError":
			return ErrCommandNotFound
		case "SessionNotFoundError":
			return ErrSessionNotFound
		}
		// A server without the route.
		return fmt.Errorf("%w: opencode POST %s: HTTP 404", ErrPromptRefused, req.URL.Path)
	case http.StatusBadRequest:
		return fmt.Errorf("%w: %s", ErrPromptRefused, strings.TrimSpace(string(msg[:min(len(msg), 512)])))
	}
	if e.Message != "" {
		return fmt.Errorf("opencode answered HTTP %d: %s", resp.StatusCode, cctranscript.Redacting(redact.Secrets).Line(e.Message))
	}
	return fmt.Errorf("opencode answered HTTP %d", resp.StatusCode)
}
