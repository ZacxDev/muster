package mirror

import (
	"encoding/json"
	"slices"
)

// FitWindows is m with its window list cut, when m would not fit one frame (MaxFrame):
// a message over it ends the connection, and the same list would end the next one too.
//
// What is given up goes in order of its worth, from the list's end, and no further than
// needed: the program name of windows whose agent already names them, the last words
// before a prompt, why a window has no view, any other program name, the labels. Only
// then are windows themselves left out.
func FitWindows(m Msg) Msg {
	size := func(v any) int {
		b, _ := json.Marshal(v)
		return len(b)
	}
	if len(m.Windows) == 0 {
		return m
	}
	over := size(m) - MaxFrame
	if over <= 0 {
		return m
	}
	m.Windows = slices.Clone(m.Windows)
	for _, trim := range []func(w *Window){
		func(w *Window) {
			if w.AgentRuntime() != "" {
				w.Command = ""
			}
		},
		func(w *Window) {
			if w.Pending != nil {
				p := *w.Pending
				p.Last = ""
				w.Pending = CleanPending(&p)
			}
		},
		func(w *Window) { w.AgentNote = "" },
		func(w *Window) { w.Command = "" },
		func(w *Window) { w.Label = "" },
	} {
		for i := len(m.Windows) - 1; i >= 0; i-- {
			w := &m.Windows[i]
			before := size(*w)
			trim(w)
			if over -= before - size(*w); over <= 0 {
				return m
			}
		}
	}
	for over > 0 && len(m.Windows) > 0 {
		last := len(m.Windows) - 1
		over -= size(m.Windows[last]) + 1
		m.Windows = m.Windows[:last]
	}
	return m
}
