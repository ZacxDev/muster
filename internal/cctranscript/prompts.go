package cctranscript

import (
	"bufio"
	"bytes"
	"errors"
	"io"
)

// THE PROMPT INDEX: every prompt in a WHOLE transcript, by its position and
// its first line — what the message index lists, including the prompts a
// viewer's backfill (the file's last window) never loaded.

// PromptRef is one prompt in a transcript.
type PromptRef struct {
	// Line is the prompt's Event.Line: the byte offset just past its record.
	Line int64 `json:"line"`
	// Text is the prompt's first non-blank line, capped at MaxPromptRefText —
	// read with the CLI's paste wrapper taken off (PastedPlainText), so a long
	// message is named by its own first line, never `<pasted_content id="…">`.
	Text string `json:"text"`
	// Start is the byte offset where the prompt's record BEGINS (the end of
	// the line before it): a read resumed there (mirror's watch offset) opens
	// on this prompt, its whole text included — which Line cannot give, as it
	// is already past the record. 0 for the file's first line and from a host
	// that predates the field (Line > 0 tells the two apart: a reader with no
	// Start falls back to the previous prompt's Line).
	//
	// 🔴 NO VERSION BUMP, BACKWARD-COMPATIBLE BOTH WAYS, like the index
	// itself: an older muster ignores it, an older host never sends it.
	Start int64 `json:"start,omitempty"`
	// At is the prompt's own timestamp (its record's, Unix ms: Event.PromptAt),
	// 0 when the record has none and from a host that predates the field. It
	// lets a reader skip prompts older than what it asks for without reading
	// them (internal/api user_messages.go).
	At int64 `json:"at,omitempty"`
}

// MaxPromptRefText bounds a PromptRef's Text, in bytes.
const MaxPromptRefText = 240

// maxPromptLine is the longest line Prompts decodes; a longer one is scanned
// past unread, so holding a line costs at most this much memory.
//
// ⚠ A PROMPT LONGER THAN THIS IS NOT INDEXED. Four times the backfill window,
// so it is far past anything the view itself could draw (ReadLines skips a line
// longer than its read): a prompt this size is pasted images, not text.
const maxPromptLine = 16 << 20

// Prompts is every prompt in r's first size bytes, in order — exactly the
// records Events draws as a prompt (a slash command included, as "/name args"),
// each named by the Line ReadLines gives its event.
//
// 🔴 IT READS THE WHOLE FILE AND DECODES ALMOST NONE OF IT. Only a line that
// holds the JSON string "user" and not "tool_result" can be a prompt (a user
// record's type; inside a JSON string a quote is escaped, so text can spell
// neither token, and JSON's own spacing cannot split one); the rest is scanned
// past. Like every reader here, a trailing line with no newline
// is not consumed.
func Prompts(r io.ReaderAt, size int64) ([]PromptRef, error) { return Shortener{}.Prompts(r, size) }

// Prompts is the package's Prompts, its text shortened by c.
func (c Shortener) Prompts(r io.ReaderAt, size int64) ([]PromptRef, error) {
	br := bufio.NewReaderSize(io.NewSectionReader(r, 0, size), 64<<10)
	var (
		out   []PromptRef
		pos   int64
		start int64 // where the line being read began
		line  []byte
		long  bool
	)
	for {
		if len(line) == 0 && !long {
			start = pos
		}
		chunk, err := br.ReadSlice('\n')
		pos += int64(len(chunk))
		if !long {
			if len(line)+len(chunk) > maxPromptLine {
				long, line = true, line[:0]
			} else {
				line = append(line, chunk...)
			}
		}
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				return out, nil // a partial last line: not consumed
			}
			return nil, err
		}
		if !long && bytes.Contains(line, []byte(`"user"`)) && !bytes.Contains(line, []byte(`"tool_result"`)) {
			if rec, ok := DecodeLine(line[:len(line)-1]); ok {
				for _, ev := range c.Events(rec) {
					if ev.Kind == KindPrompt {
						out = append(out, PromptRef{Line: pos, Text: Cap(firstLine(PastedPlainText(ev.Text)), MaxPromptRefText), Start: start, At: ev.PromptAt})
					}
				}
			}
		}
		line, long = line[:0], false
	}
}
