package previewchat

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/ZacxDev/muster/internal/credentials"
)

const (
	testMgmt   = "sk-or-mgmt-example-management-key-not-real"
	testMinted = "sk-or-v1-example-minted-key-not-real-"
)

// memKeys is an in-memory KeyStore.
type memKeys struct {
	mu  sync.Mutex
	row *KeyRow
}

func (m *memKeys) LoadKey(context.Context) (KeyRow, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.row == nil {
		return KeyRow{}, false, nil
	}
	return *m.row, true, nil
}

func (m *memKeys) SwapKey(_ context.Context, old string, k KeyRow) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if (m.row == nil) != (old == "") || m.row != nil && m.row.Hash != old {
		return false, nil
	}
	m.row = &k
	return true, nil
}

func (m *memKeys) SaveKey(_ context.Context, k KeyRow) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.row = &k
	return nil
}

// fakeMgmt is OpenRouter's key-management API.
type fakeMgmt struct {
	mu    sync.Mutex
	calls []string // "METHOD path auth body"
	n     int
	fail  int // a status every POST answers, with a body echoing both keys
	// get answers a GET by path (status and body); unlisted: GET
	// /api/v1/key is 401 (the key is refused) and GET /api/v1/keys/{hash}
	// is 404 (OpenRouter has no such key).
	get map[string][2]string
}

func (f *fakeMgmt) handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		f.mu.Lock()
		defer f.mu.Unlock()
		f.calls = append(f.calls, r.Method+" "+r.URL.Path+" "+r.Header.Get("Authorization")+" "+string(b))
		if f.fail != 0 {
			w.WriteHeader(f.fail)
			_, _ = io.WriteString(w, `{"error":{"message":"refused `+testMgmt+` `+testMinted+`"}}`)
			return
		}
		switch r.Method {
		case http.MethodGet:
			if a, ok := f.get[r.URL.Path]; ok {
				code, _ := strconv.Atoi(a[0])
				w.WriteHeader(code)
				_, _ = io.WriteString(w, a[1])
				return
			}
			if r.URL.Path == "/api/v1/key" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			w.WriteHeader(http.StatusNotFound)
		case http.MethodPost:
			f.n++
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"hash": "hash-" + string(rune('0'+f.n))},
				"key": testMinted + string(rune('0'+f.n))})
		case http.MethodPatch, http.MethodDelete:
			w.WriteHeader(http.StatusOK)
			_, _ = io.WriteString(w, `{}`)
		}
	})
}

func newTestKeys(t *testing.T, store *memKeys, limit float64) (*Keys, *fakeMgmt, *bytes.Buffer) {
	t.Helper()
	f := &fakeMgmt{}
	srv := httptest.NewServer(f.handler())
	t.Cleanup(srv.Close)
	sealer, err := credentials.NewServerSealer([]byte("0123456789abcdef0123456789abcdef"))
	if err != nil {
		t.Fatal(err)
	}
	logs := &bytes.Buffer{}
	k, err := NewKeys(KeysConfig{Management: testMgmt, LimitUSD: limit, API: srv.URL + "/api/v1", Store: store, Sealer: sealer,
		Logger: log.New(logs, "", 0)})
	if err != nil {
		t.Fatal(err)
	}
	return k, f, logs
}

// TestMintingCallsTheManagementAPIWithTheLimitAndStoresTheKeySealed: the
// first Key mints ONE key through POST /api/v1/keys on the management key,
// with the configured limit; the stored row holds OpenRouter's hash, the
// limit and the key SEALED (its plaintext is not in the row); a second Key —
// and a fresh Keys over the same store, a restart — reuse it with no call.
func TestMintingCallsTheManagementAPIWithTheLimitAndStoresTheKeySealed(t *testing.T) {
	store := &memKeys{}
	k, f, _ := newTestKeys(t, store, 7.5)
	key, err := k.Key(context.Background())
	if err != nil || key != testMinted+"1" {
		t.Fatalf("Key: %q %v", key, err)
	}
	if len(f.calls) != 1 || f.calls[0] != `POST /api/v1/keys Bearer `+testMgmt+` {"limit":7.5,"name":"muster preview chats"}` {
		t.Fatalf("calls %q; want one mint with the limit, on the management key", f.calls)
	}
	if store.row == nil || store.row.Hash != "hash-1" || store.row.LimitUSD != 7.5 || bytes.Contains(store.row.Sealed, []byte(testMinted)) {
		t.Fatalf("stored %+v; want hash-1, 7.5 and a sealed key", store.row)
	}
	if again, _ := k.Key(context.Background()); again != key || len(f.calls) != 1 {
		t.Fatalf("a second Key: %q, %d calls; want the same key and no call", again, len(f.calls))
	}
	k2, f2, _ := newTestKeys(t, store, 7.5)
	if again, err := k2.Key(context.Background()); err != nil || again != key || len(f2.calls) != 0 {
		t.Fatalf("after a restart: %q %v, %d calls; want the stored key and no call", again, err, len(f2.calls))
	}
}

// TestMintingNeverLogsEitherKey: through a mint, a limit change, a rotation
// and a REFUSED mint whose body echoes both keys, neither the management key
// nor any minted key appears in the log or in an error.
func TestMintingNeverLogsEitherKey(t *testing.T) {
	store := &memKeys{}
	k, f, logs := newTestKeys(t, store, 5)
	key, err := k.Key(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := k.Rotate(context.Background(), key); err != nil {
		t.Fatal(err)
	}
	k2, f2, logs2 := newTestKeys(t, store, 6)
	if _, err := k2.Key(context.Background()); err != nil { // a PATCH of the limit
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(f2.calls, "\n"), `PATCH /api/v1/keys/hash-2 Bearer `+testMgmt+` {"limit":6}`) {
		t.Fatalf("calls %q; want a PATCH of hash-2's limit to 6", f2.calls)
	}
	bad, fb, logs3 := newTestKeys(t, &memKeys{}, 5)
	fb.fail = http.StatusForbidden
	_, berr := bad.Key(context.Background())
	if berr == nil {
		t.Fatal("a refused mint answered no error")
	}
	all := logs.String() + logs2.String() + logs3.String() + berr.Error()
	if strings.Contains(all, testMgmt) || strings.Contains(all, testMinted) || strings.Contains(all, "sk-or") {
		t.Fatalf("a key reached the log or an error:\n%s", all)
	}
	if !strings.Contains(logs.String(), "minted an OpenRouter key") {
		t.Fatalf("CONTROL: the mint logged nothing at all (the log is not being read):\n%s", logs.String())
	}
	_ = f
}

// TestRotateMintsAnotherAndDeletesTheRefusedKey: a key the provider refused is
// replaced by a new mint, stored, and the old one deleted at OpenRouter by
// its hash; rotating a key that is no longer current changes nothing.
func TestRotateMintsAnotherAndDeletesTheRefusedKey(t *testing.T) {
	store := &memKeys{}
	k, f, _ := newTestKeys(t, store, 5)
	first, _ := k.Key(context.Background())
	second, err := k.Rotate(context.Background(), first)
	if err != nil || second == first || second != testMinted+"2" || store.row.Hash != "hash-2" {
		t.Fatalf("Rotate: %q %v, stored %+v", second, err, store.row)
	}
	if got := f.calls[len(f.calls)-1]; !strings.HasPrefix(got, "DELETE /api/v1/keys/hash-1 Bearer "+testMgmt) {
		t.Fatalf("last call %q; want the old key deleted", got)
	}
	n := len(f.calls)
	if again, _ := k.Rotate(context.Background(), first); again != second || len(f.calls) != n {
		t.Fatalf("rotating a stale key: %q, %d calls; want the current key and no call", again, len(f.calls)-n)
	}
}

// TestRotateMintsOnlyWhenOpenRouterSaysTheKeyIsGone: after a 401, a key is
// minted ONLY when OpenRouter's management API answers 404 for the old key.
// A 5xx or a 429 there, or an answer that the key is alive (from the key
// itself or the management API), mints nothing and deletes nothing: the turn
// fails instead (ErrKeyNotReplaced). The 404 is the control: exactly one
// mint, and the old key deleted.
func TestRotateMintsOnlyWhenOpenRouterSaysTheKeyIsGone(t *testing.T) {
	alive := `{"data":{"limit":5,"limit_remaining":3}}`
	for name, get := range map[string]map[string][2]string{
		"management 500":          {"/api/v1/keys/hash-1": {"500", `{}`}},
		"management 429":          {"/api/v1/keys/hash-1": {"429", `{}`}},
		"management says alive":   {"/api/v1/keys/hash-1": {"200", alive}},
		"the key says it's alive": {"/api/v1/key": {"200", alive}},
	} {
		t.Run(name, func(t *testing.T) {
			store := &memKeys{}
			k, f, _ := newTestKeys(t, store, 5)
			first, _ := k.Key(context.Background())
			f.mu.Lock()
			f.get, f.calls = get, nil
			f.mu.Unlock()
			if key, err := k.Rotate(context.Background(), first); !errors.Is(err, ErrKeyNotReplaced) || key != "" {
				t.Fatalf("Rotate: %q %v; want ErrKeyNotReplaced", key, err)
			}
			for _, c := range f.calls {
				if strings.HasPrefix(c, "POST ") || strings.HasPrefix(c, "DELETE ") {
					t.Fatalf("calls %q; want no mint and no delete", f.calls)
				}
			}
			if store.row.Hash != "hash-1" {
				t.Fatalf("stored %s; want hash-1 kept", store.row.Hash)
			}
		})
	}
	t.Run("management 404 (CONTROL)", func(t *testing.T) {
		store := &memKeys{}
		k, f, _ := newTestKeys(t, store, 5)
		first, _ := k.Key(context.Background())
		f.mu.Lock()
		f.calls = nil
		f.mu.Unlock()
		if key, err := k.Rotate(context.Background(), first); err != nil || key != testMinted+"2" {
			t.Fatalf("Rotate: %q %v; want the second key", key, err)
		}
		var posts, deletes []string
		for _, c := range f.calls {
			if strings.HasPrefix(c, "POST ") {
				posts = append(posts, c)
			}
			if strings.HasPrefix(c, "DELETE ") {
				deletes = append(deletes, c)
			}
		}
		if len(posts) != 1 || len(deletes) != 1 || !strings.HasPrefix(deletes[0], "DELETE /api/v1/keys/hash-1 ") {
			t.Fatalf("calls %q; want exactly one mint and hash-1 deleted", f.calls)
		}
	})
}
