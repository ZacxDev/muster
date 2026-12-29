package opencodehost

import "encoding/json"

// Message is one entry of a session's messages (Session.Message.Info, a union
// keyed by Type), as much of it as muster reads. The union's members share
// their field names, so one struct holds every one of them.
type Message struct {
	ID   string `json:"id"`
	Type string `json:"type"`
	Time struct {
		Created   float64 `json:"created"`
		Completed float64 `json:"completed,omitempty"`
	} `json:"time"`
	// Text: user, synthetic, system, skill.
	Text string `json:"text,omitempty"`
	// Description: synthetic, system.
	Description string `json:"description,omitempty"`
	// Content, Finish and Error: assistant (Error also idle).
	Content []Content       `json:"content,omitempty"`
	Finish  string          `json:"finish,omitempty"`
	Error   json.RawMessage `json:"error,omitempty"`
	// Outcome: idle (succeeded, failed, interrupted).
	Outcome string `json:"outcome,omitempty"`
	// Name: skill. Command, Status: shell.
	Name    string `json:"name,omitempty"`
	Command string `json:"command,omitempty"`
	Status  string `json:"status,omitempty"`
	// Model and Tokens: assistant (usage.go). Tokens is nil until the step
	// has reported its usage (a step still streaming has none).
	Model  *MessageModel `json:"model,omitempty"`
	Tokens *Tokens       `json:"tokens,omitempty"`
}

// MessageModel is the model an assistant message ran on.
type MessageModel struct {
	ID         string `json:"id"`
	ProviderID string `json:"providerID"`
}

// Tokens is an assistant message's token counts, as opencode reports them
// (Session.Message.Assistant.tokens at 6ec5682).
type Tokens struct {
	Input     int64 `json:"input"`
	Output    int64 `json:"output"`
	Reasoning int64 `json:"reasoning"`
	Cache     struct {
		Read  int64 `json:"read"`
		Write int64 `json:"write"`
	} `json:"cache"`
}

// Content is one item of an assistant message's content: text, reasoning
// or tool.
type Content struct {
	Type string `json:"type"`
	Text string `json:"text,omitempty"`
	// ID and Name: a tool call's.
	ID    string    `json:"id,omitempty"`
	Name  string    `json:"name,omitempty"`
	State ToolState `json:"state,omitempty"`
}

// ToolState is a tool call's state: streaming (Input is the raw text so far),
// running, completed or error (Input an object).
//
// Content and Error are its result: what the model was shown (completed; an
// error may have some too), and why it failed. Checked at v2.6.7
// (packages/schema/src/session-message.ts, tool.ts).
type ToolState struct {
	Status  string          `json:"status,omitempty"`
	Input   json.RawMessage `json:"input,omitempty"`
	Content []ToolContent   `json:"content,omitempty"`
	Error   json.RawMessage `json:"error,omitempty"`
}

// ToolContent is one item of a tool's result: text, or a file (its uri often
// a data: URL holding the file itself).
type ToolContent struct {
	Type string `json:"type"`
	Text string `json:"text,omitempty"`
	URI  string `json:"uri,omitempty"`
	Mime string `json:"mime,omitempty"`
}
