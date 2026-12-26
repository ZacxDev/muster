package pages

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

// ---------------------------------------------------------------------------
// A PAGE'S AUTHOR ASSETS (migrations 0164 and 0258; docs/pages.md "Assets").
//
// The page's author — the agent or mirrored session that made it — attaches
// a file to the page (POST /mirror/pages/{id}/assets, from where the file is:
// muster-mirror sends it for a mirrored session), or its OWNER does over the
// API (POST /api/pages/{id}/assets, `muster page asset add`), and gets back
// its reference, `asset:<id>`, which a markdown block (`![alt](asset:<id>)`),
// an html block (`<img src="asset:<id>">`, `<video …>`, `<audio …>`,
// `<script src="asset:<id>">`, `<link rel="stylesheet" href="asset:<id>">`)
// or the page's script (muster.asset, muster.assetBytes) uses.
//
// 🔴 THE CONTENT FRAME KEEPS ITS SANDBOX: NO NETWORK. The frame's policy
// (ContentCSP) is not widened for assets. The SHELL — muster's own document,
// on muster's origin — fetches each asset the version refers to (a link's
// with no credentials, through its token; the owner's with their session) and
// hands the bytes over the private port as a Blob; the SDK makes a blob: URL
// of it in the frame and puts that in place of `asset:<id>` before the page's
// markup goes in — a script or stylesheet asset as an inline element of its
// text, a font as a data: URL (render.go sdkScript). So a page can use only
// the assets of ITS OWN version, by the shell's two routes, and nothing else.
// The one exception is a video's STREAM, which only a policy naming the
// stream route lets the frame play (asset_serve.go MediaStreamAllowed;
// internal/api page_asset_stream.go).
//
// 🔴 A VERSION REFERS ONLY TO ITS OWN PAGE'S ASSETS (0164's foreign key, and
// checked first with a sentence); a version keeps the assets it refers to
// (the key is NO ACTION, so DeleteAsset refuses one in use); deleting the
// page deletes every asset with it.
// ---------------------------------------------------------------------------

// AssetScheme begins a block's reference to an asset: asset:<public id>.
const AssetScheme = "asset:"

// The asset caps' defaults (docs/configuration.md): MUSTER_PAGES_ASSET_MAX_BYTES,
// MUSTER_PAGES_ASSETS_MAX_BYTES and MUSTER_PAGES_ASSETS_MAX_COUNT set them.
const (
	DefaultMaxAssetBytes        int64 = 200 << 20
	DefaultMaxAssetBytesPerPage int64 = 1 << 30
	DefaultMaxAssetsPerPage           = 200
	// MaxAssetBytesCeiling is the most one asset may ever be, whatever the
	// setting says: 0258's CHECK, and the bound the setting is read under.
	MaxAssetBytesCeiling int64 = 4 << 30
)

// The caps in force: the server sets them from its settings at start
// (internal/cmd/server), before it serves; a test lowers them.
var (
	// MaxAssetBytes bounds one asset.
	MaxAssetBytes = DefaultMaxAssetBytes
	// MaxAssetBytesPerPage bounds a page's assets in all.
	MaxAssetBytesPerPage = DefaultMaxAssetBytesPerPage
	// MaxAssetsPerPage bounds how many assets one page may hold.
	MaxAssetsPerPage = DefaultMaxAssetsPerPage
)

// AssetKind is what a page does with an asset of a type.
type AssetKind string

// The kinds.
const (
	KindImage  AssetKind = "image"  // an <img> (SVG too: an image, never a document)
	KindVideo  AssetKind = "video"  // a <video>
	KindAudio  AssetKind = "audio"  // an <audio>
	KindModel  AssetKind = "model"  // 3D: the page's script reads its bytes
	KindScript AssetKind = "script" // a <script src="asset:…">
	KindStyle  AssetKind = "style"  // a <link rel="stylesheet" href="asset:…">
	KindFont   AssetKind = "font"   // an @font-face src
	KindWasm   AssetKind = "wasm"   // WebAssembly: the page's script reads its bytes
	KindData   AssetKind = "data"   // JSON or CSV: the page's script reads it
	KindText   AssetKind = "text"   // plain text
)

// assetTypes are the types an asset may be, each with its kind. 0258's CHECK
// holds the same list (TestTheAssetTypesAreTheMigrationsCheck).
//
// 🔴 EACH IS DECIDED FROM THE BYTES (SniffAsset), with the declared type only
// choosing among what the bytes may be. Nothing here is ever served as a
// document: every asset response is an attachment under a sandbox CSP with
// nosniff (AssetServeHeaders), and the shell is the only reader.
var assetTypes = map[string]AssetKind{
	"image/png":          KindImage,
	"image/jpeg":         KindImage,
	"image/webp":         KindImage,
	"image/gif":          KindImage,
	"image/avif":         KindImage,
	"image/svg+xml":      KindImage,
	"video/mp4":          KindVideo,
	"video/webm":         KindVideo,
	"audio/mpeg":         KindAudio,
	"audio/ogg":          KindAudio,
	"audio/wav":          KindAudio,
	"audio/aac":          KindAudio,
	"audio/mp4":          KindAudio,
	"audio/flac":         KindAudio,
	"model/gltf-binary":  KindModel,
	"model/gltf+json":    KindModel,
	"model/obj":          KindModel,
	"model/mtl":          KindModel,
	"model/stl":          KindModel,
	"model/vnd.usdz+zip": KindModel,
	"text/javascript":    KindScript,
	"text/css":           KindStyle,
	"font/woff2":         KindFont,
	"font/woff":          KindFont,
	"font/ttf":           KindFont,
	"font/otf":           KindFont,
	"application/wasm":   KindWasm,
	"application/json":   KindData,
	"text/csv":           KindData,
	"text/plain":         KindText,
}

// AssetTypes is every type an asset may be, sorted.
func AssetTypes() []string {
	out := make([]string, 0, len(assetTypes))
	for t := range assetTypes {
		out = append(out, t)
	}
	sort.Strings(out)
	return out
}

// AssetTypesSentence names the types in words, for a refusal.
const AssetTypesSentence = "an image (PNG, JPEG, WebP, GIF, AVIF, SVG), video (MP4, WebM), audio (MP3, Ogg/Opus, WAV, AAC/M4A, FLAC), " +
	"3D model (glTF .glb/.gltf, OBJ/MTL, STL, USDZ), JavaScript, CSS, WebAssembly, JSON, CSV, plain text or a font (WOFF2, WOFF, TTF, OTF)"

// AssetTypeAllowed reports whether ct may be a page asset's type.
func AssetTypeAllowed(ct string) bool { return assetTypes[ct] != "" }

// AssetKindOf is the kind of an asset of type ct ("" for no asset type).
func AssetKindOf(ct string) AssetKind { return assetTypes[ct] }

// IsVideo reports whether an asset of type ct plays in a <video>.
func IsVideo(ct string) bool { return assetTypes[ct] == KindVideo }

// IsAudio reports whether an asset of type ct plays in an <audio>.
func IsAudio(ct string) bool { return assetTypes[ct] == KindAudio }

// IsImage reports whether an asset of type ct is drawn in an <img>.
func IsImage(ct string) bool { return assetTypes[ct] == KindImage }

// IsMedia reports whether an asset of type ct is played (video or audio): what
// may be streamed (asset_stream.go).
func IsMedia(ct string) bool { return IsVideo(ct) || IsAudio(ct) }

// ErrAssetType is a file that is not one of the asset types, or whose
// declared type is not what its bytes are.
var ErrAssetType = errors.New("pages: not a file a page can carry")

// assetTypeAliases are the other names a sender may declare a type by.
var assetTypeAliases = map[string]string{
	"application/javascript":      "text/javascript",
	"application/x-javascript":    "text/javascript",
	"application/ecmascript":      "text/javascript",
	"text/ecmascript":             "text/javascript",
	"audio/mp3":                   "audio/mpeg",
	"audio/x-mpeg":                "audio/mpeg",
	"audio/wave":                  "audio/wav",
	"audio/x-wav":                 "audio/wav",
	"audio/vnd.wave":              "audio/wav",
	"audio/opus":                  "audio/ogg",
	"application/ogg":             "audio/ogg",
	"audio/x-flac":                "audio/flac",
	"audio/x-m4a":                 "audio/mp4",
	"audio/m4a":                   "audio/mp4",
	"audio/x-aac":                 "audio/aac",
	"audio/aacp":                  "audio/aac",
	"application/font-woff":       "font/woff",
	"application/x-font-woff":     "font/woff",
	"font/sfnt":                   "font/ttf",
	"application/x-font-ttf":      "font/ttf",
	"application/x-font-otf":      "font/otf",
	"application/x-font-opentype": "font/otf",
	"model/x.stl-binary":          "model/stl",
	"model/x.stl-ascii":           "model/stl",
	"application/sla":             "model/stl",
	"application/vnd.ms-pki.stl":  "model/stl",
	"text/x-csv":                  "text/csv",
	"application/csv":             "text/csv",
	"text/json":                   "application/json",
}

// NormalizeAssetType is a declared type as SniffAsset reads it: lower-case,
// without parameters, an alias as its asset type's name, and "" for none
// (application/octet-stream is a sender naming none).
func NormalizeAssetType(declared string) string {
	t, _, _ := strings.Cut(declared, ";")
	t = strings.ToLower(strings.TrimSpace(t))
	if a, ok := assetTypeAliases[t]; ok {
		t = a
	}
	if t == "application/octet-stream" {
		return ""
	}
	return t
}

// SniffAsset is the type of an asset whose first bytes are head (at least
// uploads.SniffBytes of them, or the whole file when it is shorter), sent as
// declared ("" when the sender named none).
//
// 🔴 THE BYTES DECIDE. They say what the file may be (assetCandidates: a
// signature for every binary type; for text, only that it IS text, in UTF-8,
// and not markup), and the declared type may only choose among those: a
// declaration the bytes do not allow is refused, never believed. So a PNG
// cannot be sent as JavaScript, and HTML is no type at all. For a text type
// the bytes cannot tell JavaScript from CSS or CSV; the declaration names
// which, and each is served as what it was declared, inert (AssetServeHeaders).
func SniffAsset(head []byte, declared string) (string, error) {
	d := NormalizeAssetType(declared)
	if d != "" && !AssetTypeAllowed(d) {
		return "", fmt.Errorf("%w: the file was sent as %s; a page asset is %s", ErrAssetType, d, AssetTypesSentence)
	}
	cands := assetCandidates(head)
	// A binary STL has no signature: its 80-byte header is anything. It is
	// taken only when declared, and only for bytes that are not text and no
	// other type's (so not markup, never a script).
	if len(cands) == 0 && d == "model/stl" && len(head) >= 84 && !isText(head) {
		return d, nil
	}
	if len(cands) == 0 {
		return "", fmt.Errorf("%w: the file is %s; a page asset is %s", ErrAssetType, http.DetectContentType(head), AssetTypesSentence)
	}
	if d == "" {
		return cands[0], nil
	}
	for _, c := range cands {
		if c == d {
			return d, nil
		}
	}
	return "", fmt.Errorf("%w: the file was sent as %s, but its bytes are %s", ErrAssetType, d, cands[0])
}

// CheckAssetType reports whether a file whose first bytes are head may be an
// asset declared as declared (SniffAsset's rule).
func CheckAssetType(declared string, head []byte) error {
	_, err := SniffAsset(head, declared)
	return err
}

// assetCandidates is every asset type a file beginning with head may be, the
// most likely first; none for anything else.
func assetCandidates(h []byte) []string {
	// Text first: a file that is all text is text, whatever word it begins
	// with (a binary type's file has binary bytes in its first 512).
	if isText(h) {
		return textCandidates(h)
	}
	has := func(off int, sig string) bool { return len(h) >= off+len(sig) && string(h[off:off+len(sig)]) == sig }
	switch {
	case has(0, "\x89PNG\r\n\x1a\n"):
		return []string{"image/png"}
	case has(0, "\xff\xd8\xff"):
		return []string{"image/jpeg"}
	case has(0, "GIF87a"), has(0, "GIF89a"):
		return []string{"image/gif"}
	case has(0, "RIFF") && has(8, "WEBPVP"):
		return []string{"image/webp"}
	case has(0, "RIFF") && has(8, "WAVE"):
		return []string{"audio/wav"}
	case has(4, "ftyp"):
		return isoCandidates(h)
	case has(0, "\x1a\x45\xdf\xa3"):
		return []string{"video/webm"}
	case has(0, "OggS"):
		return []string{"audio/ogg"}
	case has(0, "fLaC"):
		return []string{"audio/flac"}
	case has(0, "ID3"):
		return []string{"audio/mpeg", "audio/aac"}
	case len(h) >= 2 && h[0] == 0xff && h[1]&0xe0 == 0xe0:
		// An MPEG audio frame's sync: layer 00 with the ADTS bits is AAC,
		// any other layer MPEG audio (MP3).
		if layer := (h[1] >> 1) & 3; layer == 0 {
			if h[1]&0xf6 == 0xf0 {
				return []string{"audio/aac"}
			}
			return nil
		}
		return []string{"audio/mpeg"}
	case has(0, "glTF"):
		return []string{"model/gltf-binary"}
	case has(0, "wOF2"):
		return []string{"font/woff2"}
	case has(0, "wOFF"):
		return []string{"font/woff"}
	case has(0, "OTTO"):
		return []string{"font/otf"}
	case has(0, "\x00\x01\x00\x00"), has(0, "true"):
		return []string{"font/ttf"}
	case has(0, "\x00asm"):
		return []string{"application/wasm"}
	case has(0, "PK\x03\x04"):
		// A USDZ is a zip whose first file is the stage (.usdc, .usda or
		// .usd); any other zip is no asset.
		if len(h) >= 30 {
			n := int(h[26]) | int(h[27])<<8
			if len(h) >= 30+n {
				name := strings.ToLower(string(h[30 : 30+n]))
				for _, ext := range []string{".usdc", ".usda", ".usd"} {
					if strings.HasSuffix(name, ext) {
						return []string{"model/vnd.usdz+zip"}
					}
				}
			}
		}
		return nil
	}
	return nil
}

// isoCandidates is an ISO base media file's (MP4, M4A, AVIF) types, by its
// ftyp box's brands.
func isoCandidates(h []byte) []string {
	end := int(binary.BigEndian.Uint32(h[0:4]))
	end = min(max(end, 16), len(h))
	major := string(h[8:12])
	brands := []string{major}
	for i := 16; i+4 <= end; i += 4 {
		brands = append(brands, string(h[i:i+4]))
	}
	for _, b := range brands {
		if b == "avif" || b == "avis" {
			return []string{"image/avif"}
		}
	}
	switch major {
	case "M4A ", "M4B ", "M4P ", "F4A ", "F4B ":
		return []string{"audio/mp4", "video/mp4"}
	case "qt  ", "heic", "heix", "hevc", "heim", "heis", "mif1", "msf1", "crx ":
		// QuickTime, HEIF and camera raw: not types a page carries.
		return nil
	}
	return []string{"video/mp4", "audio/mp4"}
}

// textCandidates is the text types a file beginning with h may be: none
// unless it is UTF-8 text with no control bytes, and none for markup but SVG
// (anything else beginning with "<", HTML above all, is no asset type).
func textCandidates(h []byte) []string {
	if !isText(h) {
		return nil
	}
	t := bytes.TrimLeft(bytes.TrimPrefix(h, []byte("\xef\xbb\xbf")), " \t\r\n\f")
	// What the browser's own sniffer makes of it must be plain text or XML:
	// never HTML, and never a document format that happens to be ASCII
	// (a PDF's or a PostScript file's header).
	if d := http.DetectContentType(h); !strings.HasPrefix(d, "text/plain") && !strings.HasPrefix(d, "text/xml") {
		return nil
	}
	if len(t) > 0 && t[0] == '<' {
		if looksSVG(t) {
			return []string{"image/svg+xml"}
		}
		return nil
	}
	var out []string
	if len(t) > 0 && (t[0] == '{' || t[0] == '[') {
		out = append(out, "application/json")
		if t[0] == '{' {
			out = append(out, "model/gltf+json")
		}
	}
	out = append(out, "text/plain", "text/javascript", "text/css", "text/csv", "model/obj", "model/mtl")
	if bytes.HasPrefix(t, []byte("solid")) {
		out = append(out, "model/stl")
	}
	return out
}

// looksSVG reports whether markup t (trimmed, beginning with "<") is an SVG
// document: its root element, after any XML declaration, comments and
// doctype, is <svg.
func looksSVG(t []byte) bool {
	for len(t) > 0 {
		t = bytes.TrimLeft(t, " \t\r\n\f")
		switch {
		case bytes.HasPrefix(t, []byte("<svg")) && len(t) > 4 && (t[4] == ' ' || t[4] == '>' || t[4] == '\n' || t[4] == '\t' || t[4] == '\r' || t[4] == '/'):
			return true
		case bytes.HasPrefix(t, []byte("<?xml")):
			i := bytes.Index(t, []byte("?>"))
			if i < 0 {
				return false
			}
			t = t[i+2:]
		case bytes.HasPrefix(t, []byte("<!--")):
			i := bytes.Index(t, []byte("-->"))
			if i < 0 {
				return false
			}
			t = t[i+3:]
		case bytes.HasPrefix(t, []byte("<!DOCTYPE svg")):
			i := bytes.IndexByte(t, '>')
			if i < 0 {
				return false
			}
			t = t[i+1:]
		default:
			return false
		}
	}
	return false
}

// isText reports whether h is UTF-8 text (an optional BOM; a rune the sniff
// window cut short at its end is allowed) with no control byte but tab, line
// feed, form feed and carriage return.
func isText(h []byte) bool {
	h = bytes.TrimPrefix(h, []byte("\xef\xbb\xbf"))
	if len(h) == 0 {
		return false
	}
	for _, c := range h {
		if c < 0x20 && c != '\t' && c != '\n' && c != '\f' && c != '\r' || c == 0x7f {
			return false
		}
	}
	for cut := 0; cut <= 3 && cut < len(h); cut++ {
		if utf8.Valid(h[:len(h)-cut]) {
			return true
		}
	}
	return false
}

// Asset is one of a page's author assets.
type Asset struct {
	ID          int64
	PageID      int64
	PublicID    string
	Filename    string
	ContentType string
	Size        int64
	CreatedBy   string
	CreatedAt   time.Time
}

// Ref is the asset's reference, as a block writes it.
func (a Asset) Ref() string { return AssetScheme + a.PublicID }

// ErrAssetInUse is an asset a version still refers to.
var ErrAssetInUse = errors.New("pages: a version of the page refers to this asset")

// assetRefPattern finds a reference in a block: asset: and an id's alphabet.
// Only a run of exactly 22 is a reference (an upload's public id); any other
// is text, left alone.
var assetRefPattern = regexp.MustCompile(`asset:([A-Za-z0-9_-]+)`)

// AssetRefs is every asset the blocks refer to — in a markdown block's text,
// an html block's markup, a gallery's items, a review's bodies and meta, a
// chat's header, or a callout's or a section's text (a stats block is plain
// words, and refers to none) —
// each once, in first-seen order.
func AssetRefs(blocks []Block) []string {
	var out []string
	seen := map[string]bool{}
	for _, b := range blocks {
		var s string
		switch b.Type {
		case BlockMarkdown:
			s = b.Text
		case BlockHTML:
			s = b.HTML
		case BlockReview:
			// Its bodies and meta lines are the page's markdown.
			var all strings.Builder
			for _, it := range b.Items {
				if it.Body != nil {
					all.WriteString(it.Body.Text)
					for _, v := range b.Variants {
						all.WriteString("\n" + it.Body.Variants[v])
					}
				}
				all.WriteString("\n" + it.Meta + "\n")
			}
			s = all.String()
		case BlockChat:
			// Its header is the page's markdown (a message is words, and
			// holds no reference: chatText).
			s = b.Header
		case BlockCallout:
			s = b.Text
		case BlockSections:
			// Each section's text is the page's markdown (a title is plain
			// words).
			var all strings.Builder
			for _, it := range b.Items {
				all.WriteString(it.Text + "\n")
			}
			s = all.String()
		case BlockGallery:
			for _, it := range b.Items {
				if id := strings.TrimPrefix(it.Asset, AssetScheme); len(id) == 22 && !seen[id] {
					seen[id] = true
					out = append(out, id)
				}
			}
			continue
		default:
			continue
		}
		for _, m := range assetRefPattern.FindAllStringSubmatch(s, -1) {
			if id := m[1]; len(id) == 22 && !seen[id] {
				seen[id] = true
				out = append(out, id)
			}
		}
	}
	return out
}

// GalleryAssets is every asset the blocks' galleries show, each once: the
// ones that must be images (a gallery draws each item as an <img>).
func GalleryAssets(blocks []Block) map[string]bool {
	out := map[string]bool{}
	for _, b := range blocks {
		if b.Type != BlockGallery {
			continue
		}
		for _, it := range b.Items {
			out[strings.TrimPrefix(it.Asset, AssetScheme)] = true
		}
	}
	return out
}
