package push

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
)

// headerClient records the headers of the last request, and answers 201.
type headerClient struct{ h http.Header }

func (c *headerClient) Do(r *http.Request) (*http.Response, error) {
	c.h = r.Header.Clone()
	return &http.Response{StatusCode: http.StatusCreated, Body: io.NopCloser(strings.NewReader("")), Header: http.Header{}}, nil
}

// TestTheSignalIsKeptAMinuteAndIsNotUrgent: a phone that was away does not come
// back to an hour of signals; an ordinary push is as it was.
func TestTheSignalIsKeptAMinuteAndIsNotUrgent(t *testing.T) {
	priv, pub, err := GenerateVAPIDKeys()
	if err != nil {
		t.Fatal(err)
	}
	c := &headerClient{}
	p := NewWebpushPusher(VAPIDConfig{PublicKey: pub, PrivateKey: priv, Subject: "mailto:ops@example.com"})
	p.client = c
	d := Device{Kind: KindAndroid, Caps: CapStatus, Sub: realSubscription(t, "https://fcm.googleapis.com/fcm/send/signal")}
	s := NewService(&memStore{}, p, VAPIDConfig{PublicKey: pub}, nil)
	if got := s.SendStatus(context.Background(), d); got != ResultOK {
		t.Fatalf("SendStatus: %s", got)
	}
	if c.h.Get("TTL") != "60" || c.h.Get("Urgency") != "normal" {
		t.Errorf("the signal: TTL %q, urgency %q; want 60, normal", c.h.Get("TTL"), c.h.Get("Urgency"))
	}
	if r := p.Send(context.Background(), d.Sub, []byte("{}")); r.StatusCode != http.StatusCreated {
		t.Fatalf("an ordinary push: %+v", r)
	}
	if c.h.Get("TTL") != "3600" || c.h.Get("Urgency") != "high" {
		t.Errorf("an ordinary push: TTL %q, urgency %q; want 3600, high", c.h.Get("TTL"), c.h.Get("Urgency"))
	}
}
