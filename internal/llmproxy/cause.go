package llmproxy

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"syscall"
)

// Why a request ended without the provider's (whole) answer: Record.Cause,
// the log line's `cause=`, and the last part of the error log's kind for a 502
// (`http.502.<cause>`, docs/errors.md). A closed set, so a count splits by it.
const (
	// CauseCallerGone: the caller ended its own request (the agent's process
	// exited, or it cancelled). Not the provider's failure.
	CauseCallerGone = "caller_gone"
	// CauseTimeout: a time limit passed with the request sent and no answer:
	// muster's own wait for the response headers, or the kernel's on the
	// connection (the log line says which).
	CauseTimeout = "timeout"
	// CauseUpstreamClosed: the provider's side closed or reset the connection.
	CauseUpstreamClosed = "upstream_closed"
	// CauseUnreachable: no connection to send the request on (DNS, refused,
	// TLS).
	CauseUnreachable = "unreachable"
	// CauseUpstreamOther: sent, and failed in none of the ways above.
	CauseUpstreamOther = "upstream_other"
)

// closedTexts are net/http's errors for a connection the provider's side
// ended that it exports no value for, and what the log says for each.
var closedTexts = []struct{ has, say string }{
	{"server closed idle connection", "the server closed the idle connection"},
	{"server sent GOAWAY", "HTTP/2 GOAWAY"},
	{"stream error: stream ID", "HTTP/2 stream reset"},
	{"http2: client connection lost", "HTTP/2 connection lost"},
}

// failureCause is which cause err, a failed request or response read, is, and
// a detail for the log.
//
// 🔴 THE DETAIL IS muster's OWN WORDS, NEVER err's, once the request was sent:
// net/http quotes the response in some errors (a malformed status line, a
// GOAWAY's debug data) and the URL with its query in every one from
// Client.Do. An error this does not know is described by its Go type.
func failureCause(err error, sent bool) (cause, detail string) {
	if errors.Is(err, context.Canceled) {
		return CauseCallerGone, "the caller ended its request"
	}
	if !sent {
		// Nothing was sent, so nothing was answered to quote: the error's own
		// words, without Client.Do's method and URL.
		return CauseUnreachable, withoutURL(err).Error()
	}
	var errno syscall.Errno
	isErrno := errors.As(err, &errno)
	var timeout interface{ Timeout() bool }
	if errors.As(err, &timeout) && timeout.Timeout() {
		if isErrno {
			return CauseTimeout, errno.Error()
		}
		return CauseTimeout, "muster's own time limit passed"
	}
	switch {
	case isErrno && (errno == syscall.ECONNRESET || errno == syscall.EPIPE || errno == syscall.ECONNABORTED):
		return CauseUpstreamClosed, errno.Error()
	case errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF):
		return CauseUpstreamClosed, "the connection was closed"
	}
	text := err.Error()
	for _, c := range closedTexts {
		if strings.Contains(text, c.has) {
			return CauseUpstreamClosed, c.say
		}
	}
	if isErrno {
		return CauseUpstreamOther, errno.Error()
	}
	return CauseUpstreamOther, fmt.Sprintf("%T", withoutURL(err))
}

// withoutURL is err without the method and URL (query included) that
// http.Client.Do puts in front of it.
func withoutURL(err error) error {
	var ue *url.Error
	if errors.As(err, &ue) && ue.Err != nil {
		return ue.Err
	}
	return err
}

// tellErrorCause hands cause to the response writer that records this
// request's status (internal/api's access log, whose 5xx go to the error
// log), found as http.ResponseController finds its own: through Unwrap. A
// writer with no SetErrorCause is not told.
func tellErrorCause(w http.ResponseWriter, cause string) {
	for w != nil {
		if s, ok := w.(interface{ SetErrorCause(string) }); ok {
			s.SetErrorCause(cause)
			return
		}
		u, ok := w.(interface{ Unwrap() http.ResponseWriter })
		if !ok {
			return
		}
		w = u.Unwrap()
	}
}
