package uploads_test

import (
	"bytes"
	"context"
	"errors"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/uploads"
)

// scopedQ is a scoped credential's query as a fetch presents it.
func scopedQ(t *testing.T, raw string) url.Values {
	t.Helper()
	q, err := url.ParseQuery(raw)
	if err != nil {
		t.Fatal(err)
	}
	return q
}

// TestAScopedCredentialOpensOnlyItsFileInItsScopeForItsOwner: Scope mints,
// for the line of user 2's own file, a credential that opens that file in its
// scope — and nothing else: another file, another scope, another owner, a
// public link's own exp/sig, a revoked file, and use at its expiry are all
// refusals. Its expiry is the TTL from now, or the upload's own if sooner.
// The values are literals, never read back from the code under test.
func TestAScopedCredentialOpensOnlyItsFileInItsScopeForItsOwner(t *testing.T) {
	svc, _, _, c := newService(t, 1<<20)
	ctx := context.Background()
	mine, err := svc.Put(as(2), rd(png), "shot.png")
	if err != nil {
		t.Fatal(err)
	}
	other, err := svc.Put(as(2), rd([]byte("another file of the same person")), "other.txt")
	if err != nil {
		t.Fatal(err)
	}
	theirs, err := svc.Put(as(3), rd([]byte("a file of another person")), "theirs.txt")
	if err != nil {
		t.Fatal(err)
	}
	ref := func(st uploads.Stored) uploads.Ref {
		refs := uploads.FindRefs("before " + st.Line + " after")
		if len(refs) != 1 {
			t.Fatalf("the line %q parses to %d refs", st.Line, len(refs))
		}
		return refs[0]
	}
	const scope, otherScope = "operator-2-00112233aabbccdd", "operator-4-00112233aabbccdd"

	u, raw, err := svc.Scope(ctx, ref(mine), scope, 2, 10*time.Minute)
	if err != nil || u.PublicID != mine.PublicID {
		t.Fatalf("Scope of the owner's own file: %+v %v", u, err)
	}
	q := scopedQ(t, raw)
	// 1_800_000_000 + 600: ten minutes from the clock, before the link's hour.
	if q.Get("exp") != "1800000600" || len(q.Get("sig")) != 43 {
		t.Fatalf("the credential %q: want exp=1800000600 and a 43-character sig", raw)
	}
	f, err := svc.OpenScoped(ctx, mine.PublicID, scope, 2, q)
	if err != nil {
		t.Fatalf("its own file in its own scope: %v", err)
	}
	if got := read(t, f); !bytes.Equal(got, png) {
		t.Errorf("served %d bytes, not the file", len(got))
	}
	refusals := map[string]func() error{
		"another file of the same person": func() error {
			_, err := svc.OpenScoped(ctx, other.PublicID, scope, 2, q)
			return err
		},
		"another scope": func() error {
			_, err := svc.OpenScoped(ctx, mine.PublicID, otherScope, 2, q)
			return err
		},
		"another owner named": func() error {
			_, err := svc.OpenScoped(ctx, mine.PublicID, scope, 3, q)
			return err
		},
		"the public link's own exp and sig": func() error {
			_, lq := linkParts(t, mine.URL)
			_, err := svc.OpenScoped(ctx, mine.PublicID, scope, 2, lq)
			return err
		},
		"the credential presented as a public link": func() error {
			_, err := svc.OpenLink(ctx, mine.PublicID, q)
			return err
		},
		"an empty scope": func() error {
			_, err := svc.OpenScoped(ctx, mine.PublicID, "", 2, q)
			return err
		},
	}
	for name, try := range refusals {
		if err := try(); !uploads.IsRefusal(err) {
			t.Errorf("%s: %v; want a refusal", name, err)
		}
	}
	// No credential for a file that is not the person's own.
	if _, _, err := svc.Scope(ctx, ref(theirs), scope, 2, 10*time.Minute); !errors.Is(err, uploads.ErrNotFound) {
		t.Errorf("Scope of another person's file: %v; want ErrNotFound", err)
	}
	// …nor for a line whose link is not muster's (a forged signature).
	forged := ref(mine)
	forged.URL = strings.Replace(forged.URL, "sig=", "sig=A", 1)[:len(forged.URL)]
	if _, _, err := svc.Scope(ctx, forged, scope, 2, 10*time.Minute); !uploads.IsRefusal(err) {
		t.Errorf("Scope of a forged link: %v; want a refusal", err)
	}

	// The expiry: open one second before it, refused at it.
	c.t = time.Unix(1_800_000_599, 0)
	if _, err := svc.OpenScoped(ctx, mine.PublicID, scope, 2, q); err != nil {
		t.Errorf("one second before its expiry: %v", err)
	}
	c.t = time.Unix(1_800_000_600, 0)
	if _, err := svc.OpenScoped(ctx, mine.PublicID, scope, 2, q); !errors.Is(err, uploads.ErrLinkExpired) {
		t.Errorf("at its expiry: %v; want ErrLinkExpired", err)
	}

	// A TTL past the upload's own life ends with the upload: the link's hour.
	c.t = time.Unix(1_800_000_000, 0)
	_, raw, err = svc.Scope(ctx, ref(mine), scope, 2, 48*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if got := scopedQ(t, raw).Get("exp"); got != "1800003600" {
		t.Errorf("a two-day TTL on an hour's upload: exp %s; want 1800003600 (the upload's)", got)
	}

	// Revoked: refused, though the credential is in date.
	if _, err := svc.Revoke(as(2), mine.PublicID); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.OpenScoped(ctx, mine.PublicID, scope, 2, q); !errors.Is(err, uploads.ErrNotFound) {
		t.Errorf("after revoke: %v; want ErrNotFound", err)
	}
}
