package api

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"net/url"
	"os"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/ui"
	"github.com/ZacxDev/muster/internal/uploads"
)

// rawUpload opens a TCP connection to the test server and sends a signed-in,
// same-origin POST /uploads whose declared body is a `total`-byte file, but
// writes only `send` bytes of the file, then a chunk every `pace` (0: nothing
// more) until the file is whole. It returns the open connection and the error
// that stopped the writing, nil for none: whether the server may close the
// connection under it is the caller's to say.
func (w *upWorld) rawUpload(t *testing.T, send, total int, pace time.Duration) (net.Conn, error) {
	t.Helper()
	var head bytes.Buffer
	mw := multipart.NewWriter(&head)
	_, _ = mw.CreateFormFile("file", "big.bin")
	boundary := mw.Boundary()
	tail := "\r\n--" + boundary + "--\r\n"
	u, _ := url.Parse(w.ts.URL)
	c, err := net.Dial("tcp", u.Host)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	if _, err := fmt.Fprintf(c, "POST %s HTTP/1.1\r\nHost: %s\r\nOrigin: %s\r\nCookie: %s\r\nX-Requested-With: XMLHttpRequest\r\n"+
		"Content-Type: multipart/form-data; boundary=%s\r\nContent-Length: %d\r\n\r\n%s",
		ui.UploadPath, u.Host, w.ts.URL, sessionCookieFor(w.s), boundary, head.Len()+total+len(tail), head.Bytes()); err != nil {
		return c, err
	}
	chunk := bytes.Repeat([]byte{0xff}, 64<<10)
	for sent := 0; sent < send || (pace > 0 && sent < total); {
		end := send
		if sent >= send {
			time.Sleep(pace)
			end = total
		}
		k, err := c.Write(chunk[:min(end-sent, len(chunk))])
		if err != nil {
			return c, err
		}
		sent += k
	}
	return c, nil
}

// settled waits until no upload is in flight. A failed write's clean-up (the
// store's abort round trip, then the service's clean-up) runs inside the
// store call, before the handler leaves the count, so zero in flight means it
// has landed; no grace period is added, so a clean-up that ever went
// asynchronous would fail here rather than be waited out.
func (w *upWorld) settled(t *testing.T) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		w.s.uploadLimits.mu.Lock()
		n := w.s.uploadLimits.total
		w.s.uploadLimits.mu.Unlock()
		if n == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("%d upload(s) still in flight after 10s", n)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// nothingLeft fails t for anything the failed write left in the store.
func (w *upWorld) nothingLeft(t *testing.T) {
	t.Helper()
	if inc := w.objs.Incomplete(); len(inc) != 0 {
		t.Errorf("incomplete multipart uploads left: %v", inc)
	}
	if keys := w.objs.Keys(); len(keys) != 0 {
		t.Errorf("objects left: %v", keys)
	}
}

// cutAtTheDeadline uploads to a server whose read deadline passes before the
// file is whole, and checks that nothing is left. 🔴 EITHER SIDE MAY NOTICE THE
// CUT FIRST: the server closes the connection at its deadline, so a sender still
// writing gets a write error, which is this case and not a failure of it. The
// deadline runs from the request's start, so a slow machine can reach it before
// the first part has: no multipart upload was begun then, there was none to
// orphan, and the same is done again with twice the time.
func cutAtTheDeadline(t *testing.T, stillSending bool) {
	t.Helper()
	for wait := 500 * time.Millisecond; wait < time.Minute; wait *= 2 {
		w := uploadServer(t, true, 100<<20)
		w.s.uploadLimits.readTimeout = wait
		pace := time.Duration(0)
		if stillSending {
			pace = wait / 20 // the rest of the file would take over ten deadlines
		}
		c, werr := w.rawUpload(t, uploads.PartSize+uploads.PartSize/4, 4*uploads.PartSize, pace)
		if stillSending && werr == nil {
			t.Fatalf("the whole file was taken, %s past a deadline of %s", 10*wait, wait)
		}
		// The connection ends once the handler has: an answer then the end, or
		// a reset.
		_ = c.SetReadDeadline(time.Now().Add(wait + 30*time.Second))
		if _, err := io.Copy(io.Discard, c); errors.Is(err, os.ErrDeadlineExceeded) {
			t.Fatalf("the connection is still open 30s past a deadline of %s", wait)
		}
		w.settled(t)
		w.nothingLeft(t)
		if w.objs.Multiparts() > 0 {
			return
		}
		t.Logf("no part arrived within %s: again, with twice that", wait)
	}
	t.Fatal("no multipart upload was ever begun")
}

// TestAFailedUploadOrphansNoMultipartUpload: a multipart write (a file over
// one part) that fails — the client disconnects, the read deadline passes, or
// the cap overflows — leaves no incomplete multipart upload in the store and
// no object.
func TestAFailedUploadOrphansNoMultipartUpload(t *testing.T) {
	t.Run("client disconnects", func(t *testing.T) {
		w := uploadServer(t, true, 100<<20)
		c, err := w.rawUpload(t, uploads.PartSize+uploads.PartSize/2, 4*uploads.PartSize, 0)
		if err != nil {
			t.Fatalf("write: %v", err)
		}
		// It goes away while the server is reading the second part.
		for deadline := time.Now().Add(30 * time.Second); len(w.objs.Incomplete()) == 0; time.Sleep(time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatal("no multipart upload was begun in 30s")
			}
		}
		c.Close()
		w.settled(t)
		w.nothingLeft(t)
	})
	t.Run("read deadline, the sender idle", func(t *testing.T) { cutAtTheDeadline(t, false) })
	t.Run("read deadline, the sender still sending", func(t *testing.T) { cutAtTheDeadline(t, true) })
	t.Run("cap overflow", func(t *testing.T) {
		// One byte over a cap of two parts and a bit: the declared length is
		// inside the body limit, so the FILE cap is what trips, mid-stream.
		max := 2*uploads.PartSize + 5
		w := uploadServer(t, true, int64(max))
		resp, body := w.postFile(t, "over.bin", bytes.Repeat([]byte{0xff}, max+1), upOpt{})
		if resp.StatusCode != http.StatusRequestEntityTooLarge {
			t.Fatalf("over the cap: %d %q; want 413", resp.StatusCode, body)
		}
		w.settled(t)
		if inc := w.objs.Incomplete(); len(inc) != 0 {
			t.Errorf("incomplete multipart uploads left: %v", inc)
		}
	})
}
