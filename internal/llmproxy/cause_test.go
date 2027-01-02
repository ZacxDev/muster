package llmproxy

import (
	"context"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// Why a model request failed (cause.go), through the real handler against a
// stub provider. The causes are spelled as literals: they are stored in the
// error log's kinds, so renaming one splits its history.

// causeRig is a proxy behind a real HTTP server whose response writer
// records what SetErrorCause is told, as internal/api's access log does.
type causeRig struct {
	*rig
	mu   sync.Mutex
	told []string
}

// causeWriter is the access log's recorder: a writer that takes the cause.
type causeWriter struct {
	http.ResponseWriter
	r *causeRig
}

func (c causeWriter) SetErrorCause(s string) {
	c.r.mu.Lock()
	c.r.told = append(c.r.told, s)
	c.r.mu.Unlock()
}
func (c causeWriter) Unwrap() http.ResponseWriter { return c.ResponseWriter }

// outerWriter stands for a wrapper between the access log and the handler.
type outerWriter struct{ http.ResponseWriter }

func (o outerWriter) Unwrap() http.ResponseWriter { return o.ResponseWriter }

// newCauseRig is newRigAt for the provider at upURL, with hc as the upstream
// client (nil: the proxy's own).
func newCauseRig(t *testing.T, officer, upURL string, hc *http.Client) *causeRig {
	t.Helper()
	cr := &causeRig{rig: newRigAt(t, officer, nil, upURL)}
	p, err := New(Config{Upstream: upURL + "/api", Store: cr.store, Logger: log.New(cr.logs, "", 0), HTTP: hc,
		Audit: func(_ context.Context, rec Record) {
			cr.rig.mu.Lock()
			cr.audit = append(cr.audit, rec)
			cr.rig.mu.Unlock()
		}})
	if err != nil {
		t.Fatal(err)
	}
	cr.p = p
	cr.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		cr.rig.mu.Lock()
		c := cr.caller
		cr.rig.mu.Unlock()
		p.ServeMessages(outerWriter{causeWriter{w, cr}}, req, c)
	}))
	t.Cleanup(cr.srv.Close)
	return cr
}

// want waits for the one request's audit record, then checks that the cause
// is in the record, in the log and (told) with the response writer.
func (cr *causeRig) want(t *testing.T, cause string, status int, told bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for len(cr.audits()) == 0 {
		if time.Now().After(deadline) {
			t.Fatal("no audit record")
		}
		time.Sleep(5 * time.Millisecond)
	}
	a := cr.audits()
	if len(a) != 1 || a[0].Status != status || a[0].Result != "upstream_error" || !strings.HasSuffix(a[0].Detail(), " cause="+cause) {
		t.Errorf("audit = %+v, want one upstream_error, status %d, cause %s", a, status, cause)
	}
	if !told {
		return
	}
	if !strings.Contains(cr.logs.String(), ": cause="+cause+" (") {
		t.Errorf("the log does not say cause=%s:\n%s", cause, cr.logs)
	}
	cr.mu.Lock()
	defer cr.mu.Unlock()
	if len(cr.told) != 1 || cr.told[0] != cause {
		t.Errorf("the response writer was told %q, want [%s]", cr.told, cause)
	}
}

// rawUpstream accepts connections, reads a whole request off each, and hands
// the connection to f.
func rawUpstream(t *testing.T, f func(net.Conn)) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				var got strings.Builder
				buf := make([]byte, 4096)
				// The forwarded body is one short JSON object, written whole.
				for !strings.Contains(got.String(), "\r\n\r\n{") || !strings.HasSuffix(got.String(), "}") {
					n, err := c.Read(buf)
					if err != nil {
						return
					}
					got.Write(buf[:n])
				}
				f(c)
			}()
		}
	}()
	return "http://" + ln.Addr().String()
}

// TestMustersOwnTimeoutIsItsCause: the provider takes the request and sends
// no headers within muster's limit.
func TestMustersOwnTimeoutIsItsCause(t *testing.T) {
	up := newUpstream(t, func(_ http.ResponseWriter, r *http.Request, _ int) { <-r.Context().Done() })
	tr := &http.Transport{ResponseHeaderTimeout: 50 * time.Millisecond}
	t.Cleanup(tr.CloseIdleConnections)
	r := newCauseRig(t, "cause:timeout", up.URL, &http.Client{Transport: tr})
	if resp, body := r.post(t); resp.StatusCode != http.StatusBadGateway {
		t.Fatalf("%d %s, want 502", resp.StatusCode, body)
	}
	r.want(t, "timeout", http.StatusBadGateway, true)
}

// TestTheProviderClosingIsItsCause: a closed and a reset connection, each
// after the whole request was read.
func TestTheProviderClosingIsItsCause(t *testing.T) {
	for name, f := range map[string]func(net.Conn){
		"closed": func(net.Conn) {},
		"reset":  func(c net.Conn) { _ = c.(*net.TCPConn).SetLinger(0) },
	} {
		t.Run(name, func(t *testing.T) {
			r := newCauseRig(t, "cause:"+name, rawUpstream(t, f), nil)
			if resp, body := r.post(t); resp.StatusCode != http.StatusBadGateway {
				t.Fatalf("%d %s, want 502", resp.StatusCode, body)
			}
			r.want(t, "upstream_closed", http.StatusBadGateway, true)
		})
	}
}

// leavingPost posts clientBody and hands back the response (nil when it never
// came) and the cancel that makes the caller leave.
func (cr *causeRig) leavingPost(t *testing.T, leave <-chan struct{}) *http.Response {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go func() { <-leave; cancel() }()
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, cr.srv.URL+"/llm/v1/messages?beta=true", strings.NewReader(clientBody))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil
	}
	return resp
}

// TestTheCallerLeavingIsItsCause: the caller ends its request while the
// provider has it, before any answer and in the middle of one.
func TestTheCallerLeavingIsItsCause(t *testing.T) {
	t.Run("before the answer", func(t *testing.T) {
		got := make(chan struct{})
		up := newUpstream(t, func(_ http.ResponseWriter, r *http.Request, _ int) { close(got); <-r.Context().Done() })
		r := newCauseRig(t, "cause:left", up.URL, nil)
		if resp := r.leavingPost(t, got); resp != nil {
			t.Fatalf("an answer: %d", resp.StatusCode)
		}
		r.want(t, "caller_gone", http.StatusBadGateway, true)
	})
	t.Run("during the answer", func(t *testing.T) {
		up := newUpstream(t, func(w http.ResponseWriter, r *http.Request, _ int) {
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, streamEvents(nil)[0])
			w.(http.Flusher).Flush()
			<-r.Context().Done()
		})
		r := newCauseRig(t, "cause:leftlate", up.URL, nil)
		leave := make(chan struct{})
		resp := r.leavingPost(t, leave)
		if resp == nil {
			t.Fatal("no answer")
		}
		defer resp.Body.Close()
		close(leave)
		// A 200 already went out, so no error answer is recorded: the cause is
		// the audit row's and the record line's.
		r.want(t, "caller_gone", http.StatusOK, false)
	})
}

// TestAnAnswerThatBreaksOffSaysWhy: the provider closes in the middle of a
// response.
func TestAnAnswerThatBreaksOffSaysWhy(t *testing.T) {
	r := newCauseRig(t, "cause:cut", rawUpstream(t, func(c net.Conn) {
		_, _ = io.WriteString(c, "HTTP/1.1 200 OK\r\nContent-Type: text/event-stream\r\nContent-Length: 9999\r\n\r\n"+streamEvents(nil)[0])
	}), nil)
	if resp, _ := r.post(t); resp.StatusCode != http.StatusOK {
		t.Fatalf("%d, want the 200 already sent", resp.StatusCode)
	}
	r.want(t, "upstream_closed", http.StatusOK, false)
}

// TestAnUnreachableProviderIsItsCause: nothing listens, so nothing is sent;
// the log keeps the dial error and not the URL's query.
func TestAnUnreachableProviderIsItsCause(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	dead := "http://" + ln.Addr().String()
	ln.Close()
	r := newCauseRig(t, "cause:dial", dead, nil)
	r.post(t)
	r.want(t, "unreachable", http.StatusBadGateway, true)
	if l := r.logs.String(); !strings.Contains(l, "connection refused") || strings.Contains(l, "beta=true") || strings.Contains(l, UpstreamPath) {
		t.Errorf("the log:\n%s", l)
	}
}

// TestAFailureLogsNoHeaderTokenOrBody: the provider answers with something
// that is not HTTP, which net/http's error quotes, as it does the URL. None of
// it, and nothing of the request, reaches the log, the audit record or the
// error log's cause.
func TestAFailureLogsNoHeaderTokenOrBody(t *testing.T) {
	const answer, prompt = "the-providers-own-words", "the-callers-own-words"
	r := newCauseRig(t, "cause:leak", rawUpstream(t, func(c net.Conn) { _, _ = io.WriteString(c, answer+" "+testKey+"\r\n\r\n") }), nil)
	if resp, body := r.postBody(t, strings.Replace(clientBody, `"hi"`, `"`+prompt+`"`, 1)); resp.StatusCode != http.StatusBadGateway {
		t.Fatalf("%d %s, want 502", resp.StatusCode, body)
	}
	r.want(t, "upstream_other", http.StatusBadGateway, true)
	r.mu.Lock()
	told := strings.Join(r.told, " ")
	r.mu.Unlock()
	for where, text := range map[string]string{"log": r.logs.String(), "audit": r.audits()[0].Detail(), "cause": told} {
		for _, secret := range []string{answer, prompt, testKey, instanceToken, "Bearer", "muster_session", "claude-code-20250219",
			"568a9f76", "beta=true", "127.0.0.1"} {
			if strings.Contains(text, secret) {
				t.Errorf("the %s carries %q:\n%s", where, secret, text)
			}
		}
	}
}
