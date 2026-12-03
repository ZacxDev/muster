package demoseed

import (
	"encoding/json"
	"fmt"
	"strings"
)

func jsonMarshal(v any) ([]byte, error) { return json.Marshal(v) }

// toolOutcome reads one JSON-RPC tools/call reply: nil only for a result that
// is neither a JSON-RPC error, nor marked isError, nor a tool result carrying
// an "error" (muster's tool-result spelling of a refusal).
func toolOutcome(tool string, raw []byte) error {
	var reply struct {
		Result *struct {
			IsError bool `json:"isError"`
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
		} `json:"result"`
		Error *struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(raw, &reply); err != nil {
		return fmt.Errorf("%s: not a JSON-RPC reply: %s", tool, oneLine(raw))
	}
	if reply.Error != nil {
		return fmt.Errorf("%s: %s", tool, reply.Error.Message)
	}
	if reply.Result == nil {
		return fmt.Errorf("%s: the reply has no result", tool)
	}
	var text string
	if len(reply.Result.Content) > 0 {
		text = reply.Result.Content[0].Text
	}
	var out struct {
		Error string `json:"error"`
	}
	_ = json.Unmarshal([]byte(text), &out)
	if out.Error != "" {
		return fmt.Errorf("%s: %s", tool, out.Error)
	}
	if reply.Result.IsError {
		return fmt.Errorf("%s: %s", tool, oneLine([]byte(text)))
	}
	return nil
}

// oneLine is a reply body for an error message: one line, bounded.
func oneLine(b []byte) string {
	s := strings.Join(strings.Fields(string(b)), " ")
	if len(s) > 300 {
		s = s[:300] + "…"
	}
	return s
}
