package server

import (
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/pages"
)

// TestThePageAssetCapsAreSettings: MUSTER_PAGES_ASSET_MAX_BYTES,
// MUSTER_PAGES_ASSETS_MAX_BYTES and MUSTER_PAGES_ASSETS_MAX_COUNT reach the
// config, and applyPageAssetCaps puts them in force (each unset is its
// default); a value outside its bounds, or not a number, refuses to boot
// naming the variable.
func TestThePageAssetCapsAreSettings(t *testing.T) {
	base := map[string]string{envDatabase: "postgres://x/y", envUIPassword: strings.Repeat("p", 40)}
	load := func(set map[string]string) (config, error) {
		return loadConfig(func(k string) string {
			if v, ok := set[k]; ok {
				return v
			}
			return base[k]
		})
	}
	defer func(one, all int64, n int) {
		pages.MaxAssetBytes, pages.MaxAssetBytesPerPage, pages.MaxAssetsPerPage = one, all, n
	}(pages.MaxAssetBytes, pages.MaxAssetBytesPerPage, pages.MaxAssetsPerPage)

	cfg, err := load(map[string]string{envPagesAssetMaxBytes: "52428800", envPagesAssetsMaxBytes: "314572800", envPagesAssetsMaxCount: "17"})
	if err != nil {
		t.Fatal(err)
	}
	applyPageAssetCaps(cfg)
	if pages.MaxAssetBytes != 52428800 || pages.MaxAssetBytesPerPage != 314572800 || pages.MaxAssetsPerPage != 17 {
		t.Errorf("set: caps in force %d, %d, %d", pages.MaxAssetBytes, pages.MaxAssetBytesPerPage, pages.MaxAssetsPerPage)
	}
	cfg, err = load(nil)
	if err != nil {
		t.Fatal(err)
	}
	applyPageAssetCaps(cfg)
	if pages.MaxAssetBytes != 200<<20 || pages.MaxAssetBytesPerPage != 1<<30 || pages.MaxAssetsPerPage != 200 {
		t.Errorf("unset: caps in force %d, %d, %d, want 200 MiB, 1 GiB, 200", pages.MaxAssetBytes, pages.MaxAssetBytesPerPage, pages.MaxAssetsPerPage)
	}
	for env, bad := range map[string][]string{
		envPagesAssetMaxBytes:  {"1048575", "4294967297", "lots", "-1"},
		envPagesAssetsMaxBytes: {"1048575", "107374182401", "1e9"},
		envPagesAssetsMaxCount: {"0", "10001", "many"},
	} {
		for _, v := range bad {
			if _, err := load(map[string]string{env: v}); err == nil || !strings.Contains(err.Error(), env) {
				t.Errorf("%s=%q: %v, want a refusal naming it", env, v, err)
			}
		}
	}
	for env, edge := range map[string]string{envPagesAssetMaxBytes: "4294967296", envPagesAssetsMaxBytes: "1048576", envPagesAssetsMaxCount: "10000"} {
		if _, err := load(map[string]string{env: edge}); err != nil {
			t.Errorf("%s=%q (its bound) refused: %v", env, edge, err)
		}
	}
}
