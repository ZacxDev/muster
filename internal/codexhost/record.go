// Package codexhost reads the session files ("rollouts") the Codex CLI writes
// under $CODEX_HOME/sessions, one JSON record a line, and turns them into the
// rendered view's events (docs/design/codex-first-class.md). It is pure
// decoding: which file a window shows is the caller's to find. Every text it
// returns is redacted, before it is shortened (clean.go).
//
// Shapes measured on files of codex-cli 0.180.0. What it relies on:
//
//   - every record has a type and a payload, most an ordinal that grows by one;
//   - the first record is the file's own session_meta. A SUBAGENT's file goes
//     on with a copy of its parent's records, turns included, up to
//     subagent_history_start_ordinal: none of those are the subagent's;
//   - what the view draws is written as event_msg/item_completed. response_item
//     records repeat the messages in the model's format, instructions and
//     injected context among them, so no message is ever read from one.
//
// A line that is not a record, and a record or item of an unknown type, is
// skipped.
package codexhost

import (
	"bytes"
	"encoding/json"
	"errors"
	"time"
)

// record is one decoded line.
type record struct {
	Timestamp string          `json:"timestamp"`
	Ordinal   *int64          `json:"ordinal"`
	Type      string          `json:"type"`
	Payload   json.RawMessage `json:"payload"`

	at   int64  // Timestamp, Unix ms; 0 for none
	kind string // the payload's own type, "" for none
}

// wantedTypes are the JSON strings one of which every record this package
// reads holds. Text cannot spell one: a quote inside a JSON string is escaped.
var wantedTypes = [][]byte{
	[]byte(`"item_completed"`), []byte(`"token_count"`), []byte(`"token_usage_record"`),
	[]byte(`"custom_tool_call"`), []byte(`"custom_tool_call_output"`),
	[]byte(`"function_call"`), []byte(`"function_call_output"`),
	[]byte(`"task_started"`), []byte(`"task_complete"`), []byte(`"turn_aborted"`), []byte(`"turn_context"`),
}

// wanted reports whether line may be a record worth decoding: most of a file
// is reasoning, instructions and world state, which are not.
func wanted(line []byte) bool {
	for _, t := range wantedTypes {
		if bytes.Contains(line, t) {
			return true
		}
	}
	return false
}

// decode decodes one line, and is false for one that is not a record.
func decode(line []byte) (record, bool) {
	var r record
	if !unmarshal(line, &r) || r.Type == "" {
		return record{}, false
	}
	var p struct {
		Type string `json:"type"`
	}
	unmarshal(r.Payload, &p)
	r.kind = p.Type
	if t, err := time.Parse(time.RFC3339Nano, r.Timestamp); err == nil {
		r.at = t.UnixMilli()
	}
	return r, true
}

// unmarshal is json.Unmarshal that accepts a field of another JSON type than
// expected (it stays empty): one changed field must not lose the record.
func unmarshal(raw []byte, v any) bool {
	if len(raw) == 0 {
		return false
	}
	err := json.Unmarshal(raw, v)
	var te *json.UnmarshalTypeError
	return err == nil || errors.As(err, &te)
}
