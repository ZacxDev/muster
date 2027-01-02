package pages

import (
	"path/filepath"
	"strings"
)

// assetExtTypes are the types a file's extension declares, for a sender told
// no type: only types a page asset may be (AssetTypeAllowed), and
// nothing the host's own MIME table says. For a text file (JavaScript, CSS,
// JSON, CSV, OBJ…) the extension is what names which text it is: the bytes
// say only that it is text (SniffAsset).
var assetExtTypes = map[string]string{
	".png": "image/png", ".jpg": "image/jpeg", ".jpeg": "image/jpeg", ".webp": "image/webp", ".gif": "image/gif",
	".avif": "image/avif", ".svg": "image/svg+xml",
	".mp4": "video/mp4", ".m4v": "video/mp4", ".webm": "video/webm",
	".mp3": "audio/mpeg", ".ogg": "audio/ogg", ".oga": "audio/ogg", ".opus": "audio/ogg", ".wav": "audio/wav",
	".aac": "audio/aac", ".m4a": "audio/mp4", ".flac": "audio/flac",
	".glb": "model/gltf-binary", ".gltf": "model/gltf+json", ".obj": "model/obj", ".mtl": "model/mtl", ".stl": "model/stl",
	".usdz": "model/vnd.usdz+zip",
	".js":   "text/javascript", ".mjs": "text/javascript", ".css": "text/css", ".wasm": "application/wasm",
	".json": "application/json", ".csv": "text/csv", ".txt": "text/plain",
	".woff2": "font/woff2", ".woff": "font/woff", ".ttf": "font/ttf", ".otf": "font/otf",
}

// DeclaredAssetType is the type a page asset at path p is sent as: declared
// when the caller named one, else its extension's (assetExtTypes), else ""
// (the bytes alone decide).
func DeclaredAssetType(p, declared string) string {
	if d := strings.ToLower(strings.TrimSpace(declared)); d != "" {
		return d
	}
	return assetExtTypes[strings.ToLower(filepath.Ext(p))]
}
