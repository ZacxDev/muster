package main

import (
	"encoding/json"
	"log"
	"os"
	"path/filepath"
)

// A TURN'S MESSAGE SURVIVES A COMPACTION INSIDE THE TURN.
//
// opencode shortens a conversation near its context limit, in the middle of a turn
// if that is where the limit is reached: a delivery whose tool calls answered at
// length is enough. What the model is sent next is a summary the model itself wrote,
// and at most the newest 15,000 tokens beside it. The message the turn is about, with
// its message_id, is older than those tool results, so it is gone unless the summary
// happened to keep it (seen on 2.3.2 and 2.6.7: `ccd opencode-check`, "COMPACT"). The
// model then reported on an older topic and ended the turn, and the message was
// dropped.
//
// So every lane loads one opencode plugin of ccd's. Right before a model request of the
// turn, when the request opens with a compaction's checkpoint and the turn's own prompt
// is not in it, the plugin puts the prompt back after the checkpoint. It adds no model
// call, changes nothing stored, and does nothing in any other request. The prompt is
// ccd's word, in a file ccd writes before it posts it and removes when the turn is over:
// a turn typed in the Terminal has none.

// ocTurn is the file's content.
type ocTurn struct {
	Session string `json:"session"`
	Prompt  string `json:"prompt"`
}

// ocTurnPluginNote goes before the prompt that is put back.
const ocTurnPluginNote = "The conversation above was shortened while you were handling the message below. This is that message, " +
	"whole: it is the one this turn is about. Go on with it, and look at what you already did before doing it again.\n\n"

// ocTurnPluginJS is the plugin. An error in it must never cost the turn: it then
// leaves the request as opencode made it.
const ocTurnPluginJS = `import { readFileSync } from "node:fs"

const text = (m) =>
  typeof m.content === "string" ? m.content : (m.content ?? []).map((p) => p.text ?? "").join("\n")

export default {
  id: "muster-current-turn",
  async setup(ctx) {
    await ctx.session.hook("context", (event) => {
      try {
        const turn = JSON.parse(readFileSync(ctx.options.turn, "utf8"))
        if (!turn.prompt || turn.session !== event.sessionID) return
        const user = event.messages.map((m) => (m.role === "user" ? text(m) : ""))
        const checkpoint = user.findIndex((t) => t.startsWith("<conversation-checkpoint>"))
        if (checkpoint < 0 || user.some((t) => t.includes(turn.prompt))) return
        event.messages.splice(checkpoint + 1, 0, {
          role: "user",
          content: [{ type: "text", text: ctx.options.note + turn.prompt }],
        })
      } catch {}
    })
  },
}
`

// writeOCTurnPlugin writes the plugin under dir and answers its entry in the lane's
// config; turnFile is ocTurnFile's.
func writeOCTurnPlugin(dir, turnFile string) (map[string]any, error) {
	pkg := filepath.Join(dir, "current-turn")
	if err := os.MkdirAll(pkg, 0o700); err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(pkg, "index.js"), []byte(ocTurnPluginJS), 0o600); err != nil {
		return nil, err
	}
	return map[string]any{"package": pkg, "options": map[string]any{"turn": turnFile, "note": ocTurnPluginNote}}, nil
}

// ocTurnFile is where lane id's current prompt is kept.
func (c *ocConfig) ocTurnFile(id string) string { return filepath.Join(c.runDir, id, "turn.json") }

// holdTurn records prompt as the one ln's session sid is handling, until the returned
// func is called. A failure is logged and costs only the plugin's help.
func (c *ocConfig) holdTurn(ln *ocLane, sid, prompt string) func() {
	path := c.ocTurnFile(ln.id)
	b, err := json.Marshal(ocTurn{Session: sid, Prompt: prompt})
	if err == nil {
		err = os.WriteFile(path, b, 0o600)
	}
	if err != nil {
		log.Printf("ccd: opencode session %s: keep the turn's message for a compaction: %v", ln.id, err)
	}
	return func() { _ = os.Remove(path) }
}
