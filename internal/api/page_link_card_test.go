package api

import (
	"bytes"
	"context"
	"errors"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/linkcard"
)

// The pictures kept and the turns to draw them (page_link_card.go pageCards).

func cardNamed(n int) linkcard.Card { return linkcard.Card{Title: "card " + strconv.Itoa(n)} }

// TestACardIsDrawnOnceAndAFailureIsNotKept: the second ask for the same card
// draws nothing; a different card is drawn; a failed draw is tried again.
func TestACardIsDrawnOnceAndAFailureIsNotKept(t *testing.T) {
	var c pageCards
	draws := 0
	fail := errors.New("no ink")
	var err error
	draw := func(k linkcard.Card) ([]byte, error) { draws++; return []byte(k.Title), err }
	ask := func(n int) ([]byte, error) { return c.draw(context.Background(), cardNamed(n), draw) }

	err = fail
	if _, got := ask(1); !errors.Is(got, fail) {
		t.Fatalf("a failed draw: %v", got)
	}
	err = nil
	for range 3 {
		if b, got := ask(1); got != nil || string(b) != "card 1" {
			t.Fatalf("card 1: %q %v", b, got)
		}
	}
	if draws != 2 {
		t.Errorf("%d draws, want 2 (the failure, then one)", draws)
	}
	if b, _ := ask(2); string(b) != "card 2" || draws != 3 {
		t.Errorf("another card: %q after %d draws", b, draws)
	}
}

// TestTheCardsKeptAreBounded: by count and by bytes, the least recently used
// going first, and one larger than the whole budget is not kept.
func TestTheCardsKeptAreBounded(t *testing.T) {
	var c pageCards
	for i := range pageCardsKept {
		c.keep(strconv.Itoa(i), []byte("x"))
	}
	c.get("0") // used again: 1 is now the oldest
	c.keep("new", []byte("x"))
	if _, ok := c.get("1"); ok || len(c.items) != pageCardsKept || c.order.Len() != pageCardsKept {
		t.Errorf("past the count: %d kept, the oldest still there: %v", len(c.items), ok)
	}
	if _, ok := c.get("0"); !ok {
		t.Error("the one just used was dropped")
	}
	c.keep("big", bytes.Repeat([]byte("x"), pageCardsKeptBytes-1))
	if c.bytes > pageCardsKeptBytes || len(c.items) != 2 {
		t.Errorf("past the bytes: %d bytes in %d", c.bytes, len(c.items))
	}
	c.keep("huge", bytes.Repeat([]byte("x"), pageCardsKeptBytes+1))
	if _, ok := c.get("huge"); ok {
		t.Error("one larger than the budget was kept")
	}
}

// TestOnlySoManyCardsAreDrawnAtOnce: with every turn taken, one more ask is
// refused as busy when its wait runs out, and a request that has gone stops
// waiting; a kept card needs no turn; once a turn is free the ask is drawn.
func TestOnlySoManyCardsAreDrawnAtOnce(t *testing.T) {
	was := pageCardWait
	t.Cleanup(func() { pageCardWait = was })
	pageCardWait = time.Millisecond

	var c pageCards
	quick := func(linkcard.Card) ([]byte, error) { return []byte("q"), nil }
	if _, err := c.draw(context.Background(), cardNamed(0), quick); err != nil {
		t.Fatal(err)
	}
	release, started := make(chan struct{}), make(chan struct{})
	var wg sync.WaitGroup
	for i := range pageCardRenders {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _ = c.draw(context.Background(), cardNamed(i+1), func(linkcard.Card) ([]byte, error) {
				started <- struct{}{}
				<-release
				return []byte("s"), nil
			})
		}()
	}
	for range pageCardRenders {
		<-started
	}
	if _, err := c.draw(context.Background(), cardNamed(99), quick); !errors.Is(err, errPageCardBusy) {
		t.Errorf("one past the turns: %v, want busy", err)
	}
	if b, err := c.draw(context.Background(), cardNamed(0), quick); err != nil || string(b) != "q" {
		t.Errorf("a kept card while every turn is taken: %q %v", b, err)
	}
	pageCardWait = time.Hour
	gone, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := c.draw(gone, cardNamed(99), quick); !errors.Is(err, context.Canceled) {
		t.Errorf("a request that has gone: %v", err)
	}
	close(release)
	wg.Wait()
	if _, err := c.draw(context.Background(), cardNamed(99), quick); err != nil {
		t.Errorf("control: with the turns free: %v", err)
	}
}
