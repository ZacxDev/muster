package db_test

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"testing"
)

// TestMigration0193PageReview: at 0192 the largest review Save — 200
// Changes with notes of 2000 three-byte runes under 64-character ids, ~1.2
// MB of JSON — is refused by the data CHECK (the control). At 0193 it
// inserts; data past 1.5 MiB is still refused, and a version's size bound is unchanged (512 KiB).
// Re-applying 0116's body (what --rls-on does) narrows nothing, and the
// header's ROLLBACK block runs as written and the file applies again after
// it.
func TestMigration0193PageReview(t *testing.T) {
	ctx := ctx0006(t)
	pool := freshAt(ctx, t, "ms_0193_page_review", 192)
	exec := func(q string, args ...any) error {
		_, err := pool.Exec(ctx, q, args...)
		return err
	}
	page := scanID(ctx, t, pool, `INSERT INTO pages (owner_id, title, mirror_host) VALUES (1, 'Review', 'tower') RETURNING id`)
	pg := strconv.FormatInt(page, 10)
	type decision struct {
		ID       string `json:"id"`
		Decision string `json:"decision"`
		Note     string `json:"note"`
	}
	ds := make([]decision, 200)
	for i := range ds {
		ds[i] = decision{ID: fmt.Sprintf("i%063d", i), Decision: "change", Note: strings.Repeat("漢", 2000)}
	}
	largest, _ := json.Marshal(map[string]any{"decisions": ds})
	response := func(data []byte) error {
		return exec(`INSERT INTO page_responses (owner_id, page_id, by_owner, version, component, kind, data)
			VALUES (1, `+pg+`, true, 1, 'posts', 'submit', $1::jsonb)`, string(data))
	}
	version := func(v, size int) error {
		return exec(`INSERT INTO page_versions (owner_id, page_id, version, title, blocks, size_bytes) VALUES (1, `+pg+`, $1, 'Review', '[]', $2)`, v, size)
	}
	pad := func(n int) []byte { return []byte(`{"pad":"` + strings.Repeat("x", n) + `"}`) }
	if err := response(largest); err == nil {
		t.Fatal("control: 0192 accepted the largest review response")
	}

	applyThroughFrom(ctx, t, pool, 193)

	if err := response(largest); err != nil {
		t.Fatalf("0193 refused the largest review response (%d bytes of JSON): %v", len(largest), err)
	}
	t.Logf("the largest review response: %d bytes of JSON", len(largest))
	if err := response(pad(3 << 19)); err == nil {
		t.Error("0193 accepted a response past 1.5 MiB")
	}
	if err := version(1, 524288); err != nil {
		t.Fatalf("a 512 KiB version: %v", err)
	}
	if err := version(2, 524289); err == nil {
		t.Error("0193 changed the version bound: a version over 512 KiB inserts")
	}

	mustExec(ctx, t, pool, readMigration(t, "0116_pages.sql"))
	mustExec(ctx, t, pool, readMigration(t, "0193_page_review.sql"))
	if err := response(largest); err != nil {
		t.Fatalf("after 0116's body ran again the largest review response was refused: %v", err)
	}

	// The header's ROLLBACK block, as written.
	for _, q := range []string{
		`DELETE FROM public.page_responses WHERE pg_column_size(data) > 40000`,
		`ALTER TABLE public.page_responses DROP CONSTRAINT IF EXISTS page_responses_data_check`,
		`ALTER TABLE public.page_responses ADD CONSTRAINT page_responses_data_check CHECK (pg_column_size(data) <= 40000)`,
		`DELETE FROM schema_migrations WHERE version = 193`,
	} {
		mustExec(ctx, t, pool, q)
	}
	if err := response(pad(50000)); err == nil {
		t.Fatal("the ROLLBACK block left a response over 40000 bytes insertable")
	}
	applyThroughFrom(ctx, t, pool, 193)
	if err := response(largest); err != nil {
		t.Fatalf("0193 did not apply again after its ROLLBACK: %v", err)
	}
}
