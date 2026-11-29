package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// THE RELAY'S ONLY WAY INTO MUSTER: the plugin API, with a plugin token whose
// one capability is `turns` (docs/plugins.md "Delivering a turn to an agent").
// GET /plugin/v1/agents lists the owner's agents that can take a turn, each
// with the keys this plugin already delivered to it; POST
// /plugin/v1/agents/{id}/turns delivers one. Nothing else: the relay reads no
// database, holds no agent credential and never sees an agent's reply.

// musterTimeout bounds one exchange with muster. A turn is answered as soon as
// it is recorded (202); the turn itself runs in muster.
const musterTimeout = 30 * time.Second

// Agent is one row of GET /plugin/v1/agents.
type Agent struct {
	ID       int64    `json:"id"`
	Name     string   `json:"name"`
	Repo     string   `json:"repo"`
	TaskRepo string   `json:"task_repo"`
	Keys     []string `json:"keys"`
}

// TurnResult is what muster answered a turn.
type TurnResult string

const (
	// TurnAccepted: 202, recorded and on its way.
	TurnAccepted TurnResult = "accepted"
	// TurnBusy: 409 session_claimed — another delivery holds the agent;
	// nothing was sent and the keys are free. Next tick.
	TurnBusy TurnResult = "busy"
	// TurnTaken: 409 key_taken — a key was already delivered (another
	// process of this plugin got there first).
	TurnTaken TurnResult = "key_taken"
	// TurnNotATarget: 404 or any other 409 — the agent is gone, not the
	// owner's, or cannot take a turn now.
	TurnNotATarget TurnResult = "not_a_target"
)

// Errors that end a tick: muster will answer the next turn the same way.
var (
	// ErrMusterRefused: 401 or 403 — the plugin token is revoked, its owner
	// disabled, or it lacks `turns`.
	ErrMusterRefused = errors.New("muster refused the plugin token")
	// ErrMusterLimited: 429 — one of the plugin's hourly limits is full.
	ErrMusterLimited = errors.New("muster's turn limit for this plugin is full")
	// ErrMusterUnavailable: no usable answer (unreachable, 5xx, a 404 on the
	// listing — a server with plugins off or no agent gateway).
	ErrMusterUnavailable = errors.New("muster could not be used")
)

// Muster is the plugin API client.
type Muster struct {
	base   string
	token  string
	client *http.Client
}

// NewMuster checks base (an http(s) URL with a host and nothing else) and
// token (an mpl_ plugin token).
func NewMuster(base, token string, client *http.Client) (*Muster, error) {
	u, err := url.Parse(base)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil ||
		u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
		return nil, fmt.Errorf("the muster URL must be http(s)://host[:port] with nothing after it, not %q", base)
	}
	if !strings.HasPrefix(token, "mpl_") {
		return nil, errors.New("the plugin token must be a muster plugin token (mpl_…), minted on /plugins with Delivers turns")
	}
	if client == nil {
		client = &http.Client{Timeout: musterTimeout}
	}
	return &Muster{base: strings.TrimRight(u.String(), "/"), token: token, client: client}, nil
}

func (m *Muster) do(ctx context.Context, method, path string, body []byte) (int, []byte, error) {
	ctx, cancel := context.WithTimeout(ctx, musterTimeout)
	defer cancel()
	var rd io.Reader
	if body != nil {
		rd = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, m.base+path, rd)
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Authorization", "Bearer "+m.token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := m.client.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	return resp.StatusCode, b, err
}

// refusal maps an answer every route shares to its error, or nil.
func refusal(code int) error {
	switch {
	case code == http.StatusUnauthorized || code == http.StatusForbidden:
		return fmt.Errorf("%w (HTTP %d)", ErrMusterRefused, code)
	case code == http.StatusTooManyRequests:
		return ErrMusterLimited
	case code >= 500:
		return fmt.Errorf("%w (HTTP %d)", ErrMusterUnavailable, code)
	}
	return nil
}

// Agents is GET /plugin/v1/agents.
func (m *Muster) Agents(ctx context.Context) ([]Agent, error) {
	code, body, err := m.do(ctx, http.MethodGet, "/plugin/v1/agents", nil)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrMusterUnavailable, err)
	}
	if err := refusal(code); err != nil {
		return nil, err
	}
	if code != http.StatusOK {
		return nil, fmt.Errorf("%w: the agent listing answered HTTP %d", ErrMusterUnavailable, code)
	}
	var out struct {
		Agents *[]Agent `json:"agents"`
	}
	if err := json.Unmarshal(body, &out); err != nil || out.Agents == nil {
		return nil, fmt.Errorf("%w: the agent listing is not {\"agents\": [...]}", ErrMusterUnavailable)
	}
	return *out.Agents, nil
}

// Turn is POST /plugin/v1/agents/{id}/turns.
func (m *Muster) Turn(ctx context.Context, agentID int64, text string, keys []string) (TurnResult, error) {
	raw, err := json.Marshal(map[string]any{"text": text, "keys": keys})
	if err != nil {
		return "", err
	}
	code, body, err := m.do(ctx, http.MethodPost, "/plugin/v1/agents/"+strconv.FormatInt(agentID, 10)+"/turns", raw)
	if err != nil {
		// The request may have been recorded; muster's keys keep it from
		// being sent twice, so the next tick simply sees what happened.
		return "", fmt.Errorf("%w: %v", ErrMusterUnavailable, err)
	}
	if err := refusal(code); err != nil {
		return "", err
	}
	var out struct {
		Reason string `json:"reason"`
	}
	_ = json.Unmarshal(body, &out)
	switch {
	case code == http.StatusAccepted:
		return TurnAccepted, nil
	case code == http.StatusConflict && out.Reason == "session_claimed":
		return TurnBusy, nil
	case code == http.StatusConflict && out.Reason == "key_taken":
		return TurnTaken, nil
	case code == http.StatusConflict || code == http.StatusNotFound:
		return TurnNotATarget, nil
	case code == http.StatusBadRequest:
		// The relay's own turn broke a stated cap: a defect here, never retried
		// into a loop (the next tick renders the same turn), so it is logged.
		return "", fmt.Errorf("muster refused the turn's shape (HTTP 400): %s", strings.TrimSpace(string(body)))
	}
	return "", fmt.Errorf("%w: a turn answered HTTP %d", ErrMusterUnavailable, code)
}
