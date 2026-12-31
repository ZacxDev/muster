// Package runtimehttp is THE rule for how long muster keeps an idle connection
// to an agent's runtime.
//
// 🔴 MUSTER MUST HANG UP FIRST. A client keeps its connection to a runtime and
// sends the next request on it. A server closes a connection idle for longer
// than its own limit, and a request sent as it closes is lost: a turn is a POST,
// which net/http does not send again by itself, and muster must not either (a
// turn that did arrive would run twice). The turn then fails with "connection
// reset by peer", "broken pipe" or EOF. The gateway kind's runtime is a plain
// Node server, which closes after 5 seconds (measured: about 6 on Node 24), and
// Go's default transport keeps idle connections for 90. A tool that ran for
// about that long, between two requests of one turn, lost the turn.
package runtimehttp

import (
	"net/http"
	"time"
)

// IdleConnTimeout is how long an idle connection to a runtime is kept: less
// than the shortest limit of a runtime muster talks to, Node's 5 seconds.
const IdleConnTimeout = 4 * time.Second

// Transport is net/http's default transport with IdleConnTimeout: what a
// client of a runtime is built on.
func Transport() *http.Transport {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.IdleConnTimeout = IdleConnTimeout
	return t
}
