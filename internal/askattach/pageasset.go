package askattach

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/ZacxDev/muster/internal/noredirect"
	"github.com/ZacxDev/muster/internal/pages"
)

// A PAGE'S AUTHOR ASSET (internal/pages asset.go; docs/pages.md "Images and
// video") is a workspace file too, sent from where it is by the same client
// (Send): a mirrored session's host (muster-mirror's MCP proxy, for
// page_asset_upload) to PageAssetMirrorPath. (A dispatched agent has no way to
// send one from a session; `muster page asset add`, holding the owner's
// personal token, sends one to POST /api/pages/{id}/assets.) muster checks the bytes again on
// arrival — the type sniffed from them against the one declared, the size
// against the server's asset cap (pages.MaxAssetBytes) and the page's room — whatever sent them.

// PageAssetTool is the page tool whose file muster-mirror's MCP proxy sends
// from this host (internal/mirrorhost) before it forwards the call, and
// internal/api's name for it.
const PageAssetTool = "page_asset_upload"

// PageAssetMirrorPath is muster's route a mirror host sends one of page id's
// assets to, with its mirror token and the calling session.
func PageAssetMirrorPath(id int64) string {
	return "/mirror/pages/" + strconv.FormatInt(id, 10) + "/assets"
}

// DeclaredAssetType is pages.DeclaredAssetType (the rule lives there, so a
// client with no unix-only file open — the muster CLI on Windows — shares
// it).
func DeclaredAssetType(p, declared string) string { return pages.DeclaredAssetType(p, declared) }

// PageAsset is muster's answer to one sent asset: its id, the reference a
// block uses, and what was stored.
type PageAsset struct {
	ID   string `json:"asset_id"`
	Ref  string `json:"ref"`
	Name string `json:"name"`
	Type string `json:"type"`
	Size int64  `json:"size"`
}

// ErrAssetTooLarge is a file over pages.MaxAssetBytesCeiling: the most any
// muster takes as one asset. A sender does not know its server's own cap
// (MUSTER_PAGES_ASSET_MAX_BYTES), which the server checks (AssetTooLarge).
var ErrAssetTooLarge = errors.New(AssetTooLarge(pages.MaxAssetBytesCeiling))

// AssetTooLarge is the refusal of a file over limit bytes, the most one page
// asset may be.
func AssetTooLarge(limit int64) string {
	return "the file is over " + CapSize(limit) + ", the most one page asset may be"
}

// CapSize is a cap of n bytes in words: KiB under one MiB, else MiB (to three
// digits when it is no whole number of them), or GiB when it is a whole number
// of those.
func CapSize(n int64) string {
	switch {
	case n >= 1<<30 && n%(1<<30) == 0:
		return strconv.FormatInt(n>>30, 10) + " GiB"
	case n < 1<<20:
		return strconv.FormatInt(n>>10, 10) + " KiB"
	case n%(1<<20) == 0:
		return strconv.FormatInt(n>>20, 10) + " MiB"
	}
	return strconv.FormatFloat(float64(n>>20), 'g', 3, 64) + " MiB"
}

// UploadPageAsset sends file p — resolved inside root — to t as one of a
// page's assets, declared as declared (DeclaredAssetType's rule), and returns
// muster's record of it. The bytes are checked HERE first, as muster checks
// them again: an asset type, and the declared one when one is named
// (pages.SniffAsset); at most pages.MaxAssetBytesCeiling, before and while it
// streams (the server holds it to its own, smaller, cap). client nil follows no redirect (the request carries a credential).
func UploadPageAsset(ctx context.Context, client *http.Client, t Target, root, p, declared string) (PageAsset, error) {
	declared = DeclaredAssetType(p, declared)
	raw, err := Send(ctx, noredirect.Client(client), Spec{Target: t, MaxBytes: pages.MaxAssetBytesCeiling, Noun: filepath.Base(p),
		TooLarge: func(p string) error { return fmt.Errorf("%s: %w", p, ErrAssetTooLarge) },
		Type: func(p string, size int64, head []byte) (string, error) {
			if size == 0 {
				return "", fmt.Errorf("%s is empty", p)
			}
			ct, err := pages.SniffAsset(head, declared)
			if err != nil {
				return "", fmt.Errorf("%s: %s", p, strings.TrimPrefix(err.Error(), pages.ErrAssetType.Error()+": "))
			}
			return ct, nil
		}}, root, p)
	if err != nil {
		return PageAsset{}, err
	}
	var rec PageAsset
	if err := json.Unmarshal(raw, &rec); err != nil || rec.ID == "" {
		return PageAsset{}, errors.New("muster's answer carries no asset id")
	}
	return rec, nil
}
