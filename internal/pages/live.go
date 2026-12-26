package pages

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strconv"

	"github.com/jackc/pgx/v5"
)

// ---------------------------------------------------------------------------
// A PAGE'S LIVE DATA (migration 0261; docs/pages.md "Live updates"): keyed
// JSON the page's agent (page_data_put) or its owner's script (PUT
// /api/pages/{id}/data/{key}, the personal token) publishes WITHOUT a new
// version. The shell delivers it to the open page over its live connection,
// and the SDK hands it to the page's script (muster.data). Newest value
// wins; a page loaded later gets the current values; null deletes a key.
//
// 🔴 OWNER-ONLY WRITE, READ ONLY THROUGH THE PAGE: the writers are the page's
// creator (the tool, under PageFor) and its owner's personal token; a share
// link's viewer reads a page's data only through that page's own shell (the
// link's live route reads the link's page and nothing else), and never
// writes it.
// ---------------------------------------------------------------------------

// The data caps.
const (
	// MaxDataKeys bounds a page's keys.
	MaxDataKeys = 64
	// MaxDataValueBytes bounds one value, as compact JSON.
	MaxDataValueBytes = 64 << 10
	// MaxDataBytes bounds a page's data in all: every key and value, as
	// compact JSON.
	MaxDataBytes = 256 << 10
	// MaxDataDepth bounds a value's nesting, as a submit's (maxDepth).
	MaxDataDepth = 32
)

// ErrDataTooLarge is a value past MaxDataValueBytes; ErrDataFull a page past
// MaxDataBytes or MaxDataKeys.
var (
	ErrDataTooLarge = errors.New("pages: a data value is at most " + strconv.Itoa(MaxDataValueBytes>>10) + " KiB")
	ErrDataFull     = errors.New("pages: a page's data is at most " + strconv.Itoa(MaxDataBytes>>10) + " KiB and " + strconv.Itoa(MaxDataKeys) + " keys")
)

// dataKeyRE is a data key: a letter or digit, then letters, digits, "_",
// "-" or ".", 64 in all.
var dataKeyRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,63}$`)

// ValidDataKey reports whether k is a data key.
func ValidDataKey(k string) bool { return dataKeyRE.MatchString(k) }

// CleanDataValue is raw as the compact JSON stored and delivered: one JSON
// value, at most MaxDataDepth deep and MaxDataValueBytes long; null (delete)
// comes back as nil.
func CleanDataValue(raw []byte) (json.RawMessage, error) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 {
		return nil, fmt.Errorf("%w: the value is one JSON value (null deletes the key)", ErrInvalid)
	}
	var v any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&v); err != nil || dec.More() {
		return nil, fmt.Errorf("%w: the value is not one JSON value", ErrInvalid)
	}
	if v == nil {
		return nil, nil
	}
	if depth(v) > MaxDataDepth {
		return nil, fmt.Errorf("%w: the value is nested more than %d deep", ErrInvalid, MaxDataDepth)
	}
	var b bytes.Buffer
	if err := json.Compact(&b, raw); err != nil {
		return nil, fmt.Errorf("%w: the value is not one JSON value", ErrInvalid)
	}
	if b.Len() > MaxDataValueBytes {
		return nil, ErrDataTooLarge
	}
	return json.RawMessage(b.Bytes()), nil
}

func depth(v any) int {
	switch x := v.(type) {
	case map[string]any:
		m := 0
		for _, e := range x {
			if d := depth(e); d > m {
				m = d
			}
		}
		return m + 1
	case []any:
		m := 0
		for _, e := range x {
			if d := depth(e); d > m {
				m = d
			}
		}
		return m + 1
	}
	return 0
}

// DataSize is the size the caps count of data: each key and value.
func DataSize(d map[string]json.RawMessage) int {
	n := 0
	for k, v := range d {
		n += len(k) + len(v)
	}
	return n
}

// DataKeys is d's keys, sorted.
func DataKeys(d map[string]json.RawMessage) []string {
	out := make([]string, 0, len(d))
	for k := range d {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// Data is page id's live data (the caller's page, any creator's).
func (s *PGStore) Data(ctx context.Context, id int64) (map[string]json.RawMessage, error) {
	var raw []byte
	err := s.pool.QueryRow(ctx, `SELECT live_data FROM pages WHERE id = $1`, id).Scan(&raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, wrap("data", err)
	}
	return decodeData(raw)
}

// decodeData is a stored live_data as compact values (the database writes
// its JSONB with spaces of its own).
func decodeData(raw []byte) (map[string]json.RawMessage, error) {
	d := map[string]json.RawMessage{}
	if err := json.Unmarshal(raw, &d); err != nil {
		return nil, err
	}
	for k, v := range d {
		var b bytes.Buffer
		if err := json.Compact(&b, v); err != nil {
			return nil, err
		}
		d[k] = json.RawMessage(b.Bytes())
	}
	return d, nil
}

// PutData sets key of page id to value (CleanDataValue's), or deletes it
// when value is nil, under the page row's lock: ErrInvalid for a bad key,
// ErrDataFull past MaxDataKeys or MaxDataBytes. It returns the page's data
// after the write.
func (s *PGStore) PutData(ctx context.Context, id int64, key string, value json.RawMessage) (map[string]json.RawMessage, error) {
	if !ValidDataKey(key) {
		return nil, fmt.Errorf("%w: a data key is 1 to 64 letters, digits, \"_\", \"-\" or \".\", starting with a letter or digit", ErrInvalid)
	}
	if len(value) > MaxDataValueBytes {
		return nil, ErrDataTooLarge
	}
	var out map[string]json.RawMessage
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		var raw []byte
		err := tx.QueryRow(ctx, `SELECT live_data FROM pages WHERE id = $1 FOR UPDATE`, id).Scan(&raw)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		d, err := decodeData(raw)
		if err != nil {
			return err
		}
		if value == nil {
			if _, ok := d[key]; !ok {
				out = d
				return nil
			}
			delete(d, key)
		} else {
			d[key] = value
			if len(d) > MaxDataKeys || DataSize(d) > MaxDataBytes {
				return ErrDataFull
			}
		}
		enc, err := json.Marshal(d)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE pages SET live_data = $2 WHERE id = $1`, id, enc); err != nil {
			return err
		}
		out = d
		return nil
	})
	if errors.Is(err, ErrDataFull) || errors.Is(err, ErrDataTooLarge) {
		return nil, err
	}
	return out, wrap("put data", err)
}
