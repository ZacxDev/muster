package users

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/authz"
)

const idIssuer = "https://idp.example.test"

func sealAs(tag string) func(int64) ([]byte, error) {
	return func(uid int64) ([]byte, error) { return []byte(tag), nil }
}

// TestAFirstSignInMakesAMemberWithItsLink: the account is a MEMBER, the link
// is (issuer, subject), and the audit row is written with them.
func TestAFirstSignInMakesAMemberWithItsLink(t *testing.T) {
	s, pool := storeFor(t)
	ctx := context.Background()
	u, idn, err := s.CreateMemberWithIdentity(ctx, "new@example.test", "New Person",
		NewIdentity{Issuer: idIssuer, Subject: "1001", Username: "newp", Seal: sealAs("sealed")}, okCreate(subA), nil)
	if err != nil {
		t.Fatal(err)
	}
	if r, err := s.Role(authz.System(ctx), u.ID); err != nil || r != authz.RoleMember {
		t.Fatalf("role = %q (%v), want member", r, err)
	}
	if idn.UserID != u.ID || !idn.CreatedUser || string(idn.RefreshSealed) != "sealed" {
		t.Fatalf("identity = %+v", idn)
	}
	got, err := s.IdentityBySubject(ctx, idIssuer, "1001")
	if err != nil || got.UserID != u.ID {
		t.Fatalf("lookup = %+v, %v", got, err)
	}
	if _, err := s.IdentityBySubject(ctx, idIssuer+"/", "1001"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("another issuer spelling found the link: %v", err)
	}
	var n int
	if err := pool.QueryRow(authz.System(ctx), `SELECT count(*) FROM audit_log WHERE action = 'oidc.account_create' AND user_id = $1`, u.ID).Scan(&n); err != nil || n != 1 {
		t.Fatalf("audit rows = %d (%v), want 1", n, err)
	}
}

// TestAFirstSignInNeverTakesAnExistingEmail: an email a muster user has is
// refused, case-insensitively, and the GoTrue login is never created.
func TestAFirstSignInNeverTakesAnExistingEmail(t *testing.T) {
	s, _ := storeFor(t)
	ctx := context.Background()
	if _, err := s.RedeemClaim(ctx, claimFor(t, s), "admin@example.test", okCreate(subA), nil); err != nil {
		t.Fatal(err)
	}
	created := false
	_, _, err := s.CreateMemberWithIdentity(ctx, "ADMIN@example.test", "", NewIdentity{Issuer: idIssuer, Subject: "1002", Seal: sealAs("x")},
		func(context.Context) (string, error) { created = true; return subB, nil }, nil)
	if !errors.Is(err, ErrEmailTaken) {
		t.Fatalf("err = %v, want ErrEmailTaken", err)
	}
	if created {
		t.Fatal("a GoTrue login was created for a refused email")
	}
	if _, err := s.IdentityBySubject(ctx, idIssuer, "1002"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a refused sign-in left a link: %v", err)
	}
}

func TestALinkedSubjectCannotMakeASecondAccountOrLinkTwice(t *testing.T) {
	s, _ := storeFor(t)
	ctx := context.Background()
	u, _, err := s.CreateMemberWithIdentity(ctx, "a@example.test", "", NewIdentity{Issuer: idIssuer, Subject: "1001", Seal: sealAs("x")}, okCreate(subA), nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.CreateMemberWithIdentity(ctx, "b@example.test", "", NewIdentity{Issuer: idIssuer, Subject: "1001", Seal: sealAs("x")},
		okCreate(subB), nil); !errors.Is(err, ErrIdentityTaken) {
		t.Fatalf("second account for one subject: %v", err)
	}
	if _, err := s.LinkIdentity(ctx, Actor{UserID: 1, Via: authz.ViaSession}, 1, NewIdentity{Issuer: idIssuer, Subject: "1001", Seal: sealAs("x")}); !errors.Is(err, ErrIdentityTaken) {
		t.Fatalf("linking another user's subject: %v", err)
	}
	if _, err := s.LinkIdentity(ctx, Actor{UserID: u.ID, Via: authz.ViaSession}, u.ID, NewIdentity{Issuer: idIssuer, Subject: "2002", Seal: sealAs("x")}); !errors.Is(err, ErrAlreadyLinked) {
		t.Fatalf("a second link to one provider: %v", err)
	}
}

func TestLinkAndUnlinkAreAudited(t *testing.T) {
	s, pool := storeFor(t)
	ctx := context.Background()
	by := Actor{UserID: 1, Via: authz.ViaSession}
	idn, err := s.LinkIdentity(ctx, by, 1, NewIdentity{Issuer: idIssuer, Subject: "1001", Username: "op", Seal: sealAs("rt")})
	if err != nil {
		t.Fatal(err)
	}
	if idn.CreatedUser {
		t.Fatal("a link from Account is marked as having created the user")
	}
	if got, err := s.IdentityOf(ctx, 1, idIssuer); err != nil || got.ID != idn.ID {
		t.Fatalf("IdentityOf = %+v, %v", got, err)
	}
	gone, err := s.UnlinkIdentity(ctx, by, 1, idIssuer)
	if err != nil || gone.ID != idn.ID || string(gone.RefreshSealed) != "rt" {
		t.Fatalf("unlink = %+v, %v", gone, err)
	}
	if _, err := s.UnlinkIdentity(ctx, by, 1, idIssuer); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unlinking twice: %v", err)
	}
	for _, action := range []string{"oidc.link", "oidc.unlink"} {
		var n int
		if err := pool.QueryRow(authz.System(ctx), `SELECT count(*) FROM audit_log WHERE action = $1 AND user_id = 1`, action).Scan(&n); err != nil || n != 1 {
			t.Errorf("%s audit rows = %d (%v), want 1", action, n, err)
		}
	}
}

// TestARecheckIsClaimedOnce: of many concurrent claims of one due link,
// exactly one wins (a rotating refresh token must not be spent twice).
func TestARecheckIsClaimedOnce(t *testing.T) {
	s, pool := storeFor(t)
	ctx := context.Background()
	idn, err := s.LinkIdentity(ctx, Actor{UserID: 1, Via: authz.ViaSession}, 1, NewIdentity{Issuer: idIssuer, Subject: "1001", Seal: sealAs("rt")})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(authz.System(ctx), `UPDATE user_identities SET last_checked_at = now() - interval '2 days' WHERE id = $1`, idn.ID); err != nil {
		t.Fatal(err)
	}
	before := time.Now().Add(-24 * time.Hour)
	due, err := s.IdentitiesDue(ctx, idIssuer, before, 10)
	if err != nil || len(due) != 1 || due[0].ID != idn.ID {
		t.Fatalf("due = %+v, %v", due, err)
	}
	var wg sync.WaitGroup
	var mu sync.Mutex
	wins := 0
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, ok, err := s.ClaimIdentityCheck(ctx, idn.ID, before); err == nil && ok {
				mu.Lock()
				wins++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if wins != 1 {
		t.Fatalf("%d claims won, want 1", wins)
	}
	if due, _ := s.IdentitiesDue(ctx, idIssuer, before, 10); len(due) != 0 {
		t.Fatalf("a claimed link is still due: %+v", due)
	}
	if err := s.RecordIdentityCheck(ctx, idn.ID, false, nil, "provider unreachable"); err != nil {
		t.Fatal(err)
	}
	got, _ := s.IdentityOf(ctx, 1, idIssuer)
	if got.CheckFailures != 1 || got.LastError != "provider unreachable" || string(got.RefreshSealed) != "rt" {
		t.Fatalf("after a failed check: %+v", got)
	}
	if err := s.RecordIdentityCheck(ctx, idn.ID, true, []byte("rt2"), ""); err != nil {
		t.Fatal(err)
	}
	got, _ = s.IdentityOf(ctx, 1, idIssuer)
	if got.CheckFailures != 0 || got.LastError != "" || string(got.RefreshSealed) != "rt2" {
		t.Fatalf("after a good check: %+v", got)
	}
}

func TestADisabledUsersLinkIsNotDue(t *testing.T) {
	s, pool := storeFor(t)
	ctx := context.Background()
	u, idn, err := s.CreateMemberWithIdentity(ctx, "a@example.test", "", NewIdentity{Issuer: idIssuer, Subject: "1001", Seal: sealAs("x")}, okCreate(subA), nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(authz.System(ctx), `UPDATE user_identities SET last_checked_at = now() - interval '2 days' WHERE id = $1`, idn.ID); err != nil {
		t.Fatal(err)
	}
	before := time.Now().Add(-time.Hour)
	if due, _ := s.IdentitiesDue(ctx, idIssuer, before, 10); len(due) != 1 {
		t.Fatalf("control: the enabled user's link is not due: %+v", due)
	}
	if _, err := s.SetDisabled(ctx, u.ID, true); err != nil {
		t.Fatal(err)
	}
	if due, _ := s.IdentitiesDue(ctx, idIssuer, before, 10); len(due) != 0 {
		t.Fatalf("a disabled user's link is due: %+v", due)
	}
}

// claimFor mints a claim link for user 1 and returns its hash.
func claimFor(t *testing.T, s *PGStore) []byte {
	t.Helper()
	h := hash("oidc-claim")
	if err := s.CreateClaimInvite(context.Background(), h, 1, 1, time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	return h
}
