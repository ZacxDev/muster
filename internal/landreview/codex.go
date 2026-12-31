package landreview

import (
	"bytes"
	"encoding/json"
)

// codexTurn reads what `codex exec --json` prints, one event a line, and keeps
// how the turn ended. 🔴 THAT IS WHY IT IS ASKED FOR EVENTS: in its plain output
// what a command printed (the change's own text) stands between Codex's own
// lines and looks like them. Here it is a string inside another kind of event.
type codexTurn struct {
	line []byte
	long bool // the line is over maxOutput: a command's, not the answer

	last   string // the last message
	answer string // that message, once the turn was completed
	failed string // Codex's own words for why it failed
}

func (c *codexTurn) Write(p []byte) (int, error) {
	n := len(p)
	for len(p) > 0 {
		part, rest, ended := bytes.Cut(p, []byte("\n"))
		if c.long = c.long || len(c.line)+len(part) > maxOutput; !c.long {
			c.line = append(c.line, part...)
		}
		if ended {
			c.end()
		}
		p = rest
	}
	return n, nil
}

// end reads the line that is there.
func (c *codexTurn) end() {
	line, long := c.line, c.long
	c.line, c.long = c.line[:0], false
	var e struct {
		Type string `json:"type"`
		Item struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"item"`
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if long || json.Unmarshal(line, &e) != nil {
		return
	}
	switch e.Type {
	case "item.completed":
		if e.Item.Type == "agent_message" {
			c.last = e.Item.Text
		}
	case "turn.completed":
		c.answer = c.last
	case "turn.failed":
		c.answer, c.failed = "", e.Error.Message
	}
}
