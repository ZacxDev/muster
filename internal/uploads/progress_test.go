package uploads_test

import (
	"context"
	"errors"
	"io"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/uploads"
)

// paced is a body of total bytes, served chunk bytes per Read, each Read
// moving the clock on by step: a sender at chunk/step bytes a second, on
// fake time.
type paced struct {
	left, chunk int
	step        time.Duration
	c           *clock
}

func (p *paced) Read(b []byte) (int, error) {
	if p.left == 0 {
		return 0, io.EOF
	}
	n := min(len(b), p.chunk, p.left)
	for i := range b[:n] {
		b[i] = 'a'
	}
	p.left -= n
	p.c.t = p.c.t.Add(p.step)
	return n, nil
}

// progressRule is a page asset's rule on c: a minute idle, a minute's grace,
// 64 KiB a second.
func progressRule(c *clock, extends *int) *uploads.Progress {
	return &uploads.Progress{Idle: time.Minute, Grace: time.Minute, MinRate: 64 << 10, Now: c.now,
		Extend: func(time.Time) { *extends++ }}
}

func textType([]byte) (string, error) { return "text/plain", nil }

// TestALargeAssetThatKeepsArrivingHasTheTimeItNeeds: 60 MiB at 80 KiB a
// second — over 12 minutes of (fake) time, past DefaultWriteTimeout's 10 —
// is stored whole, and each chunk moved the read deadline on.
func TestALargeAssetThatKeepsArrivingHasTheTimeItNeeds(t *testing.T) {
	svc, _, obj, c := newService(t, 1<<20)
	start := c.t
	extends := 0
	body := &paced{left: 60 << 20, chunk: 80 << 10, step: time.Second, c: c}
	st, err := svc.PutPageAsset(context.Background(), body, "big.txt", 7, 64<<20, textType, progressRule(c, &extends))
	if err != nil {
		t.Fatalf("a steady upload over %s: %v", c.t.Sub(start), err)
	}
	if took := c.t.Sub(start); took < uploads.DefaultWriteTimeout || st.Size != 60<<20 || len(obj.Keys()) != 1 || extends < 700 {
		t.Fatalf("took %s, stored %d bytes in %d object(s), %d deadline moves", took, st.Size, len(obj.Keys()), extends)
	}
}

// TestATrickleIsCutOffSoonAfterItFallsBehind: 1 KiB a second falls below
// 64 KiB a second; past the minute's grace the upload fails ErrTooSlow (a
// timeout) within seconds, and nothing is stored.
func TestATrickleIsCutOffSoonAfterItFallsBehind(t *testing.T) {
	svc, _, obj, c := newService(t, 1<<20)
	start := c.t
	extends := 0
	body := &paced{left: 64 << 20, chunk: 1 << 10, step: time.Second, c: c}
	_, err := svc.PutPageAsset(context.Background(), body, "slow.txt", 7, 64<<20, textType, progressRule(c, &extends))
	var te interface{ Timeout() bool }
	if !errors.Is(err, uploads.ErrTooSlow) || !errors.As(err, &te) || !te.Timeout() {
		t.Fatalf("a trickle: %v, want ErrTooSlow", err)
	}
	if took := c.t.Sub(start); took > 70*time.Second {
		t.Errorf("the trickle was cut off after %s, want within about the grace", took)
	}
	if n := len(obj.Keys()); n != 0 {
		t.Errorf("a cut-off upload left %d object(s)", n)
	}
}

// TestAStallIsCutOff: a body that delivers nothing for longer than Idle
// fails ErrTooSlow.
func TestAStallIsCutOff(t *testing.T) {
	svc, _, _, c := newService(t, 1<<20)
	extends := 0
	body := &stall{c: c}
	// A long grace, so only the idle rule can cut it off.
	rule := progressRule(c, &extends)
	rule.Grace = 24 * time.Hour
	if _, err := svc.PutPageAsset(context.Background(), body, "stall.txt", 7, 64<<20, textType, rule); !errors.Is(err, uploads.ErrTooSlow) {
		t.Fatalf("a stall: %v, want ErrTooSlow", err)
	}
	// Cut off at the first silence past Idle, not later by the rate rule.
	if body.empty != 1 {
		t.Fatalf("a stall was cut off after %d silent reads, want 1 (the idle rule)", body.empty)
	}
}

// stall serves 1 KiB, then nothing (no byte, no error) while two minutes pass
// each read.
type stall struct {
	c     *clock
	sent  bool
	empty int
}

func (s *stall) Read(b []byte) (int, error) {
	if !s.sent {
		s.sent = true
		n := min(len(b), 1024)
		for i := range b[:n] {
			b[i] = 'a'
		}
		return n, nil
	}
	s.c.t = s.c.t.Add(2 * time.Minute)
	s.empty++
	return 0, nil
}
