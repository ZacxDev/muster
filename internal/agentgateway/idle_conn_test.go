package agentgateway

import (
	"bufio"
	"context"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/ZacxDev/muster/internal/provision"
)

// closingRuntime is a runtime on in-memory connections that hangs up on a
// connection left idle for limit, as a Node server does: a request that
// arrives on one from then on is read and never answered, which is the moment
// a real server's close and the client's next request cross.
type closingRuntime struct {
	limit        time.Duration
	conns, turns int
}

func (c *closingRuntime) dial(context.Context, string, string) (net.Conn, error) {
	client, server := net.Pipe()
	c.conns++
	go func() {
		defer server.Close()
		br := bufio.NewReader(server)
		var answered time.Time
		for {
			req, err := http.ReadRequest(br)
			if err != nil {
				return // the client hung up
			}
			_, _ = io.Copy(io.Discard, req.Body)
			if !answered.IsZero() && time.Since(answered) >= c.limit {
				return
			}
			c.turns++
			body := "event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\"hi\",\"output_index\":0}\n\n" +
				"event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\",\"output\":[{\"type\":\"message\",\"role\":\"assistant\",\"content\":[{\"type\":\"output_text\",\"text\":\"hi\"}]}]}}\n\n"
			res := &http.Response{StatusCode: http.StatusOK, ProtoMajor: 1, ProtoMinor: 1, ContentLength: int64(len(body)),
				Header: http.Header{"Content-Type": {"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(body))}
			if res.Write(server) != nil {
				return
			}
			answered = time.Now()
		}
	}()
	return client, nil
}

// TestATurnAfterAnIdleGapIsNotLostToTheRuntimesClose: a gateway built as the
// server builds it (no Client of its own) sends a turn after the runtime's
// idle limit has passed, and the turn is answered: muster had already dropped
// the idle connection and opened a new one. On a fake clock, so the gap is
// exact. CONTROL, in the same place: net/http's default idle time loses the
// second turn.
func TestATurnAfterAnIdleGapIsNotLostToTheRuntimesClose(t *testing.T) {
	const nodeKeepAlive = 5 * time.Second
	for _, c := range []struct {
		name string
		gap  time.Duration
		idle time.Duration // set on the gateway's transport; 0 leaves what New built
		lost bool
	}{
		{name: "just past the limit", gap: nodeKeepAlive},
		{name: "well past the limit", gap: 30 * time.Second},
		{name: "control: the default idle time", gap: nodeKeepAlive, idle: http.DefaultTransport.(*http.Transport).IdleConnTimeout, lost: true},
	} {
		t.Run(c.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				gw, err := New(Config{Driver: &fixedResolver{ep: provision.Endpoint{Scheme: "http", Host: "runtime.example.test", Port: 80}},
					Runtime: HooksSHA256(), Model: testSentinel})
				if err != nil {
					t.Fatal(err)
				}
				tr, ok := gw.client.Transport.(*http.Transport)
				if !ok {
					t.Fatalf("the gateway's client has no transport of its own (%T): it runs on net/http's default", gw.client.Transport)
				}
				rt := &closingRuntime{limit: nodeKeepAlive}
				tr.Proxy, tr.DialContext = nil, rt.dial
				if c.idle > 0 {
					tr.IdleConnTimeout = c.idle
				}
				defer tr.CloseIdleConnections()

				turn := func() error {
					_, err := gw.Chat(t.Context(), fixtureAgent(), "s", "hello", nil)
					return err
				}
				if err := turn(); err != nil {
					t.Fatalf("the first turn: %v", err)
				}
				time.Sleep(c.gap)
				err = turn()
				if lost := err != nil; lost != c.lost {
					t.Fatalf("the turn after %s idle: %v; want it lost: %v", c.gap, err, c.lost)
				}
				// Never sent twice: the runtime took each turn at most once.
				if want := map[bool]int{false: 2, true: 1}[c.lost]; rt.turns != want {
					t.Errorf("the runtime ran %d turns, want %d", rt.turns, want)
				}
			})
		})
	}
}
