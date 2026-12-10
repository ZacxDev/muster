package previewchat

// key.go — THE ONE OPENROUTER KEY PREVIEW CHATS RUN ON.
//
// The operator gives muster an OpenRouter MANAGEMENT key (a provisioning key:
// it can create, change and delete API keys, and cannot call a model), in a
// file (MUSTER_OPENROUTER_PROVISIONING_KEY_FILE). With it muster mints ONE API
// key for preview chats, with a USD limit (MUSTER_PREVIEW_CHAT_KEY_LIMIT_USD,
// default $5), through OpenRouter's key-management API:
//
//	POST   /api/v1/keys         {"name", "limit"} → 201 {"data": {"hash", …}, "key": "sk-or-…"}
//	PATCH  /api/v1/keys/{hash}  {"limit"}        → 200 (the limit changed in the config)
//	DELETE /api/v1/keys/{hash}                    (the old key, after a re-mint)
//
// The minted key is stored sealed (preview_chat_key, under a key derived from
// MUSTER_CONNECTOR_ENCRYPTION_KEY, as the user credentials are), so a restart
// does not mint another. It is RE-MINTED when there is none, when the stored
// one no longer opens (the encryption key changed), when OpenRouter no longer
// knows it (a PATCH answers 404), and when the provider refuses it on a chat
// (Rotate): the old one is then deleted at OpenRouter, best effort.
//
// 🔴 NEITHER KEY IS EVER LOGGED, AUDITED OR RETURNED: errors carry the HTTP
// status and muster's own words only, never a response body (which could echo
// a key). TestMintingNeverLogsEitherKey.
//
// 🔴 NO FALLBACK. Preview chats never use MUSTER_AGENT_OPENROUTER_KEY, the chief
// sessions' key or any owner's: with no management key there is no Keys, and
// the chat says it is not set up.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/ZacxDev/muster/internal/credentials"
)

// DefaultManagementAPI is OpenRouter's API base the key-management calls go to.
const DefaultManagementAPI = "https://openrouter.ai/api/v1"

// DefaultKeyLimitUSD is MUSTER_PREVIEW_CHAT_KEY_LIMIT_USD's default.
const DefaultKeyLimitUSD = 5.0

// KeyName is the name the minted key carries at OpenRouter.
const KeyName = "muster preview chats"

// sealKind and sealName bind the sealed key (credentials.ServerSealer).
const (
	sealKind = "preview-chat-openrouter"
	sealName = "minted"
)

// KeyStore is where the minted key is kept (PGStore).
type KeyStore interface {
	LoadKey(ctx context.Context) (KeyRow, bool, error)
	SaveKey(ctx context.Context, k KeyRow) error
	// SwapKey stores k only if the stored key is still old ("" : only if
	// there is none), atomically; ok false: another process got there first.
	SwapKey(ctx context.Context, old string, k KeyRow) (ok bool, err error)
}

// KeysConfig is NewKeys' input.
type KeysConfig struct {
	// Management is the management (provisioning) key. Required.
	Management string
	// LimitUSD is the minted key's USD limit (> 0).
	LimitUSD float64
	// API is the key-management API base ("" is DefaultManagementAPI): tests
	// and the e2e fake.
	API    string
	HTTP   *http.Client
	Store  KeyStore
	Sealer credentials.ServerSealer
	Logger *log.Logger
}

// Keys mints, stores and rotates the preview chats' key.
type Keys struct {
	mgmt   string
	limit  float64
	api    string
	http   *http.Client
	store  KeyStore
	sealer credentials.ServerSealer
	log    *log.Logger

	mu   sync.Mutex
	cur  string // the key in use, "" until loaded or minted
	hash string
}

// NewKeys builds Keys; it calls nothing yet.
func NewKeys(c KeysConfig) (*Keys, error) {
	m := strings.TrimSpace(c.Management)
	switch {
	case m == "":
		return nil, errors.New("previewchat: the management key is empty")
	case !(c.LimitUSD > 0) || math.IsInf(c.LimitUSD, 0):
		return nil, errors.New("previewchat: the key's USD limit must be above 0")
	case c.Store == nil:
		return nil, errors.New("previewchat: no store for the minted key")
	}
	api := strings.TrimRight(strings.TrimSpace(c.API), "/")
	if api == "" {
		api = DefaultManagementAPI
	}
	h := c.HTTP
	if h == nil {
		h = &http.Client{Timeout: 30 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	}
	l := c.Logger
	if l == nil {
		l = log.New(io.Discard, "", 0)
	}
	return &Keys{mgmt: m, limit: c.LimitUSD, api: api, http: h, store: c.Store, sealer: c.Sealer, log: l}, nil
}

// Key is the key preview chats run on: the one in memory, else the stored
// one (its limit brought to the configured one), else a newly minted one.
func (k *Keys) Key(ctx context.Context) (string, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.cur != "" {
		return k.cur, nil
	}
	row, ok, err := k.store.LoadKey(ctx)
	if err != nil {
		return "", fmt.Errorf("previewchat: read the stored key: %w", err)
	}
	if ok {
		key, err := k.sealer.Open(sealKind, sealName, row.Sealed)
		switch {
		case err != nil:
			k.log.Printf("preview chat: the stored OpenRouter key does not open with this server's encryption key; minting another")
		case row.LimitUSD != k.limit:
			switch status, err := k.patchLimit(ctx, row.Hash); {
			case status == http.StatusNotFound:
				k.log.Printf("preview chat: OpenRouter no longer knows the stored key; minting another")
			case err != nil:
				return "", err
			default:
				row.LimitUSD = k.limit
				if err := k.store.SaveKey(ctx, row); err != nil {
					return "", fmt.Errorf("previewchat: store the key's new limit: %w", err)
				}
				k.log.Printf("preview chat: the OpenRouter key's limit is now $%.2f", k.limit)
				k.cur, k.hash = key, row.Hash
				return key, nil
			}
		default:
			k.cur, k.hash = key, row.Hash
			return key, nil
		}
	}
	return k.mintLocked(ctx, row.Hash)
}

// MaxMintsPerHour bounds how many keys this server mints for preview chats in
// any hour (kept in preview_chat_key.mint_times, so it holds across restarts
// and replicas sharing the database): the backstop that keeps a fault in the
// refusal reading from turning the key's limit into no limit at all.
const MaxMintsPerHour = 3

// ErrKeySpent: the preview chats' key's own limit is spent (or the key was
// disabled at OpenRouter). Nothing is minted: the limit is the server's
// budget for preview chats.
var ErrKeySpent = errors.New("previewchat: the preview chats' key limit is spent")

// ErrMintBound: MaxMintsPerHour keys were minted in the last hour.
var ErrMintBound = errors.New("previewchat: too many preview chat keys minted in the last hour")

// ErrKeyNotReplaced: OpenRouter refused the key, but did not say it is gone
// (it answered that the key is alive, or the check failed): nothing is
// minted, and the turn fails as the provider's error.
var ErrKeyNotReplaced = errors.New("previewchat: the preview chats' key was refused, and OpenRouter did not confirm it is gone: nothing was minted")

// Rotate replaces bad — a key the provider answered 401 for — with a newly
// minted one and deletes bad at OpenRouter. A bad that is no longer current
// (another request rotated it first) changes nothing: the current key is
// answered.
//
// 🔴 IT MINTS ONLY ON PROOF. A key whose limit is spent must never be
// replaced by a fresh one (that would make the limit no limit), and a mint on
// a guess hands out a fresh limit too, so: another process's newer stored key
// is adopted first; then the old key is read (GET /api/v1/key with it, then
// the management API by its hash). Spent or disabled is ErrKeySpent; only a
// 404 from the management API ("no such key") replaces it — at most
// MaxMintsPerHour times an hour, and only if no other process replaced it
// meanwhile (KeyStore.SwapKey). Anything else (the key answers as alive, a
// 5xx, a 429, a network error) is ErrKeyNotReplaced: nothing is minted.
func (k *Keys) Rotate(ctx context.Context, bad string) (string, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.cur != "" && k.cur != bad {
		return k.cur, nil
	}
	if key, ok, err := k.adoptLocked(ctx, bad); err != nil {
		return "", err
	} else if ok {
		return key, nil
	}
	switch state := k.keyState(ctx, bad); state {
	case keySpent:
		k.log.Printf("preview chat: the OpenRouter key's limit is spent (or it was disabled): nothing is minted")
		return "", ErrKeySpent
	case keyGone:
		return k.mintLocked(ctx, k.hash)
	}
	k.log.Printf("preview chat: the OpenRouter key was refused, but OpenRouter did not confirm it is gone: nothing is minted")
	return "", ErrKeyNotReplaced
}

// adoptLocked takes the stored key when it is not bad (another process
// rotated first). k.mu is held.
func (k *Keys) adoptLocked(ctx context.Context, bad string) (string, bool, error) {
	row, ok, err := k.store.LoadKey(ctx)
	if err != nil {
		return "", false, fmt.Errorf("previewchat: read the stored key: %w", err)
	}
	if !ok {
		return "", false, nil
	}
	key, err := k.sealer.Open(sealKind, sealName, row.Sealed)
	if err != nil {
		return "", false, nil
	}
	if key == bad {
		// The stored key is the refused one: now its hash is known here too.
		k.cur, k.hash = key, row.Hash
		return "", false, nil
	}
	k.cur, k.hash = key, row.Hash
	return key, true, nil
}

type keyCondition int

const (
	keyUnknown keyCondition = iota
	keyGone
	keyAlive
	keySpent
)

// keyState is what OpenRouter says of key (and of the stored hash).
func (k *Keys) keyState(ctx context.Context, key string) keyCondition {
	type info struct {
		Data struct {
			LimitRemaining *float64 `json:"limit_remaining"`
			Disabled       bool     `json:"disabled"`
		} `json:"data"`
	}
	read := func(resp *http.Response) (info, bool) {
		defer resp.Body.Close()
		var in info
		if resp.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&in) != nil {
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
			return info{}, false
		}
		return in, true
	}
	spent := func(in info) bool {
		return in.Data.Disabled || in.Data.LimitRemaining != nil && *in.Data.LimitRemaining <= 0
	}
	if resp, err := k.callWith(ctx, key, http.MethodGet, "/key", nil); err == nil {
		if in, ok := read(resp); ok {
			if spent(in) {
				return keySpent
			}
			return keyAlive
		}
	}
	if k.hash == "" {
		return keyUnknown
	}
	resp, err := k.call(ctx, http.MethodGet, "/keys/"+url.PathEscape(k.hash), nil)
	if err != nil {
		return keyUnknown
	}
	if resp.StatusCode == http.StatusNotFound {
		_ = resp.Body.Close()
		return keyGone
	}
	in, ok := read(resp)
	switch {
	case !ok:
		return keyUnknown // a 5xx, a 429, an answer that does not parse
	case spent(in):
		return keySpent
	}
	return keyAlive
}

// mintLocked mints a key, stores it, makes it current and deletes old (its
// hash; "" none) at OpenRouter. k.mu is held.
func (k *Keys) mintLocked(ctx context.Context, old string) (string, error) {
	row, _, err := k.store.LoadKey(ctx)
	if err != nil {
		return "", fmt.Errorf("previewchat: read the stored key: %w", err)
	}
	now := time.Now()
	var recent []time.Time
	for _, t := range row.MintTimes {
		if now.Sub(t) < time.Hour {
			recent = append(recent, t)
		}
	}
	if len(recent) >= MaxMintsPerHour {
		k.log.Printf("preview chat: %d OpenRouter keys were minted in the last hour: not minting another", len(recent))
		return "", ErrMintBound
	}
	body, _ := json.Marshal(map[string]any{"name": KeyName, "limit": k.limit})
	resp, err := k.call(ctx, http.MethodPost, "/keys", body)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusCreated && resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
		return "", fmt.Errorf("previewchat: OpenRouter refused to mint the preview chats' key (HTTP %d): check "+
			"MUSTER_OPENROUTER_PROVISIONING_KEY_FILE holds a management key", resp.StatusCode)
	}
	var out struct {
		Data struct {
			Hash string `json:"hash"`
		} `json:"data"`
		Key string `json:"key"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&out); err != nil || out.Key == "" || out.Data.Hash == "" {
		return "", errors.New("previewchat: OpenRouter's answer to the key mint does not parse")
	}
	sealed, err := k.sealer.Seal(sealKind, sealName, out.Key)
	if err != nil {
		return "", fmt.Errorf("previewchat: seal the minted key: %w", err)
	}
	// Stored only if no other process replaced old meanwhile: two replicas
	// that rotate the same dead key both mint, one wins, and the other's key
	// — live at OpenRouter, held by nobody — is deleted and the winner's
	// adopted.
	swapped, err := k.store.SwapKey(ctx, old, KeyRow{Hash: out.Data.Hash, Sealed: sealed, LimitUSD: k.limit, MintTimes: append(recent, now)})
	if err != nil || !swapped {
		k.deleteKey(ctx, out.Data.Hash)
		if err != nil {
			return "", fmt.Errorf("previewchat: store the minted key: %w", err)
		}
		k.log.Printf("preview chat: another process replaced the OpenRouter key first: using its key, deleting the one minted here")
		if key, ok, err := k.adoptLocked(ctx, ""); err != nil || !ok {
			return "", fmt.Errorf("previewchat: adopt the key another process stored: %v", err)
		} else {
			return key, nil
		}
	}
	k.cur, k.hash = out.Key, out.Data.Hash
	k.log.Printf("preview chat: minted an OpenRouter key for preview chats with a $%.2f limit", k.limit)
	if old != "" && old != out.Data.Hash {
		k.deleteKey(ctx, old)
	}
	return out.Key, nil
}

// patchLimit sets hash's limit to the configured one; it answers the status.
func (k *Keys) patchLimit(ctx context.Context, hash string) (int, error) {
	body, _ := json.Marshal(map[string]any{"limit": k.limit})
	resp, err := k.call(ctx, http.MethodPatch, "/keys/"+url.PathEscape(hash), body)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusNotFound {
		return resp.StatusCode, nil
	}
	return resp.StatusCode, fmt.Errorf("previewchat: OpenRouter refused to change the preview chats' key's limit (HTTP %d)", resp.StatusCode)
}

// deleteKey deletes hash at OpenRouter, best effort (logged, never fatal).
func (k *Keys) deleteKey(ctx context.Context, hash string) {
	resp, err := k.call(context.WithoutCancel(ctx), http.MethodDelete, "/keys/"+url.PathEscape(hash), nil)
	if err != nil {
		k.log.Printf("preview chat: delete the old OpenRouter key: %v (delete it on OpenRouter's keys page)", err)
		return
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode/100 != 2 && resp.StatusCode != http.StatusNotFound {
		k.log.Printf("preview chat: delete the old OpenRouter key: HTTP %d (delete it on OpenRouter's keys page)", resp.StatusCode)
	}
}

// call sends one key-management request with the management key.
func (k *Keys) call(ctx context.Context, method, path string, body []byte) (*http.Response, error) {
	return k.callWith(ctx, k.mgmt, method, path, body)
}

// callWith sends one request to OpenRouter's API with bearer.
func (k *Keys) callWith(ctx context.Context, bearer, method, path string, body []byte) (*http.Response, error) {
	var rd io.Reader
	if body != nil {
		rd = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, k.api+path, rd)
	if err != nil {
		return nil, errors.New("previewchat: the key-management request could not be built")
	}
	req.Header.Set("Authorization", "Bearer "+bearer)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Accept", "application/json")
	resp, err := k.http.Do(req)
	if err != nil {
		// A transport error can name the URL, never a header: safe to wrap.
		var ue *url.Error
		if errors.As(err, &ue) {
			return nil, fmt.Errorf("previewchat: OpenRouter's key-management API did not answer: %v", ue.Err)
		}
		return nil, errors.New("previewchat: OpenRouter's key-management API did not answer")
	}
	return resp, nil
}
