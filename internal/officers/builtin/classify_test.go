package builtin

import (
	"errors"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
)

// TestAClassifiedRefusalStillNamesItsConstraint: classify's error is the
// store's (ErrInvalid, ErrNotFound, ErrInUse), with the text it always had,
// AND still unwraps to the Postgres refusal — so a page that words the
// refusal for a person reads which constraint refused (ConstraintName) and
// never has to show the database's message.
//
// 🔴 RED on the base branch: classify spelled fmt.Errorf("%w: %s"), which
// dropped the *pgconn.PgError from the chain.
func TestAClassifiedRefusalStillNamesItsConstraint(t *testing.T) {
	for _, c := range []struct {
		pg   *pgconn.PgError
		kind error
		text string
	}{
		{&pgconn.PgError{Code: "23514", ConstraintName: "officer_types_key_check", Message: "check refused the key"}, ErrInvalid,
			"builtin: invalid: check refused the key"},
		{&pgconn.PgError{Code: "23503", ConstraintName: "officer_defs_type_fkey", Detail: "the type is not present"}, ErrNotFound,
			"builtin: not found: the type is not present"},
		{&pgconn.PgError{Code: "23503", ConstraintName: "officer_items_officer_fkey", Detail: "the officer is still referenced"}, ErrInUse,
			"builtin: in use: the officer is still referenced"},
	} {
		err := classify(c.pg)
		if !errors.Is(err, c.kind) || err.Error() != c.text {
			t.Errorf("%s: classify = %q (is %v: %v); want %q", c.pg.ConstraintName, err, c.kind, errors.Is(err, c.kind), c.text)
		}
		var pg *pgconn.PgError
		if !errors.As(err, &pg) || pg.ConstraintName != c.pg.ConstraintName {
			t.Errorf("%s: the classified error does not unwrap to its Postgres refusal (found %v)", c.pg.ConstraintName, pg)
		}
	}
	// CONTROL: an error that is no refusal is returned as it is.
	plain := errors.New("conn closed")
	if classify(plain) != plain {
		t.Error("classify changed an error that is no Postgres refusal")
	}
}
