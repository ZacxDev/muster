package db_test

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"testing"
)

// TestMigration0193PageReview: at 0192 a version of more than 512 KiB and a
// response whose data is past 40000 bytes are refused (the controls). At
// 0193 a version of 2 MiB and the largest review Save — 500 Changes with
// 2000-letter notes, ~2 MB of JSON — insert; a version past 2 MiB is still
// refused. Re-applying 0116's body (what --rls-on does) narrows nothing, and
// the header's ROLLBACK block runs as written and the file applies again
// after it.
func TestMigration0193PageReview(t *testing.T) {
	ctx := ctx0006(t)
	pool := freshAt(ctx, t, "ms_0193_page_review", 192)
	exec := func(q string, args ...any) error {
		_, err := pool.Exec(ctx, q, args...)
		return err
	}
	page := scanID(ctx, t, pool, `INSERT INTO pages (owner_id, title, mirror_host) VALUES (1, 'Review', 'tower') RETURNING id`)
	pg := strconv.FormatInt(page, 10)
	version := func(v, size int) error {
		return exec(`INSERT INTO page_versions (owner_id, page_id, version, title, blocks, size_bytes) VALUES (1, `+pg+`, $1, 'Review', '[]', $2)`, v, size)
	}
	type decision struct {
		ID       string `json:"id"`
		Decision string `json:"decision"`
		Note     string `json:"note"`
	}
	ds := make([]decision, 500)
	for i := range ds {
		ds[i] = decision{ID: fmt.Sprintf("i%063d", i), Decision: "change", Note: strings.Repeat("é", 2000)}
	}
	largest, _ := json.Marshal(map[string]any{"decisions": ds})
	response := func(data []byte) error {
		return exec(`INSERT INTO page_responses (owner_id, page_id, by_owner, version, component, kind, data)
			VALUES (1, `+pg+`, true, 1, 'posts', 'submit', $1::jsonb)`, string(data))
	}
	if err := version(1, 1000); err != nil {
		t.Fatalf("control: a small version: %v", err)
	}
	if err := version(2, 524289); err == nil {
		t.Fatal("control: 0192 accepted a version over 512 KiB")
	}
	if err := response(largest); err == nil {
		t.Fatal("control: 0192 accepted a review response of ~2 MB")
	}

	applyThroughFrom(ctx, t, pool, 193)

	if err := version(2, 2097152); err != nil {
		t.Fatalf("0193 refused a version of 2 MiB: %v", err)
	}
	if err := version(3, 2097153); err == nil {
		t.Error("0193 accepted a version over 2 MiB")
	}
	if err := response(largest); err != nil {
		t.Fatalf("0193 refused the largest review response (%d bytes of JSON): %v", len(largest), err)
	}
	var stored int
	if err := pool.QueryRow(ctx, `SELECT max(pg_column_size(data)) FROM page_responses WHERE page_id = `+pg).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	t.Logf("the largest review response: %d bytes of JSON, pg_column_size %d (the CHECK allows 3145728)", len(largest), stored)
	if err := response([]byte(`{"pad":"` + strings.Repeat("x", 3<<20) + `"}`)); err == nil {
		t.Error("0193 accepted a response past 3 MiB")
	}

	mustExec(ctx, t, pool, readMigration(t, "0116_pages.sql"))
	mustExec(ctx, t, pool, readMigration(t, "0193_page_review.sql"))
	if err := version(4, 2097152); err != nil {
		t.Fatalf("after 0116's body ran again a 2 MiB version was refused: %v", err)
	}

	// The header's ROLLBACK block, as written.
	for _, q := range []string{
		`DELETE FROM public.page_responses WHERE pg_column_size(data) > 40000`,
		`DELETE FROM public.pages WHERE id IN (SELECT page_id FROM public.page_versions WHERE size_bytes > 524288)`,
		`ALTER TABLE public.page_versions DROP CONSTRAINT IF EXISTS page_versions_size_bytes_check`,
		`ALTER TABLE public.page_versions ADD CONSTRAINT page_versions_size_bytes_check CHECK (size_bytes BETWEEN 0 AND 524288)`,
		`ALTER TABLE public.page_responses DROP CONSTRAINT IF EXISTS page_responses_data_check`,
		`ALTER TABLE public.page_responses ADD CONSTRAINT page_responses_data_check CHECK (pg_column_size(data) <= 40000)`,
		`DELETE FROM schema_migrations WHERE version = 193`,
	} {
		mustExec(ctx, t, pool, q)
	}
	page = scanID(ctx, t, pool, `INSERT INTO pages (owner_id, title, mirror_host) VALUES (1, 'Review', 'tower') RETURNING id`)
	pg = strconv.FormatInt(page, 10)
	if err := version(1, 524289); err == nil {
		t.Fatal("the ROLLBACK block left a version over 512 KiB insertable")
	}
	if err := response([]byte(`{"pad":"` + strings.Repeat("x", 50000) + `"}`)); err == nil {
		t.Fatal("the ROLLBACK block left a response over 40000 bytes insertable")
	}
	applyThroughFrom(ctx, t, pool, 193)
	if err := version(1, 2097152); err != nil {
		t.Fatalf("0193 did not apply again after its ROLLBACK: %v", err)
	}
}
