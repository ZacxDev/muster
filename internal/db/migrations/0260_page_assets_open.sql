-- muster 0260 — A PAGE'S ASSETS, FOR REAL APPS (internal/pages asset.go;
-- docs/pages.md "Assets").
--
--   page_assets.content_type   widened from 0164's six (PNG, JPEG, WebP, GIF,
--       MP4, WebM) to the asset types a page app needs: AVIF and SVG images
--       (SVG served only as an image, never a document), audio (MP3, Ogg,
--       WAV, AAC, M4A, FLAC), 3D models (glTF binary and JSON, OBJ, MTL,
--       STL, USDZ), JavaScript, CSS, WebAssembly, JSON, CSV, plain text and
--       fonts (WOFF2, WOFF, TTF, OTF). Still SNIFFED from the bytes, the
--       declared type only choosing among what the bytes may be
--       (pages.SniffAsset). The list is pages.AssetTypes() exactly
--       (TestTheAssetTypesAreTheMigrationsCheck).
--   page_assets.size_bytes     0164's 15 MiB bound becomes a setting
--       (MUSTER_PAGES_ASSET_MAX_BYTES, default 200 MiB), so the column holds
--       anything up to the setting's own ceiling, 4 GiB
--       (pages.MaxAssetBytesCeiling). The server enforces the setting.
--
-- Constraints only, on an existing table: its row-level security (0164,
-- 0165) is unchanged. Every row 0164 allowed is allowed here, so the new
-- checks validate at once.
--
-- Idempotent (DROP CONSTRAINT IF EXISTS before each ADD).
-- Must apply after its predecessor (the contiguity test refuses a gap).
-- 🔴 RENUMBER IT at merge if main moved.
--
-- ROLLBACK (after rolling the image back, and only once no row holds a new
-- type or a size over 15 MiB: delete those assets first, or the old checks
-- will not validate):
--   ALTER TABLE public.page_assets DROP CONSTRAINT IF EXISTS page_assets_content_type_check;
--   ALTER TABLE public.page_assets ADD CONSTRAINT page_assets_content_type_check CHECK (content_type IN
--       ('image/png', 'image/jpeg', 'image/webp', 'image/gif', 'video/mp4', 'video/webm'));
--   ALTER TABLE public.page_assets DROP CONSTRAINT IF EXISTS page_assets_size_bytes_check;
--   ALTER TABLE public.page_assets ADD CONSTRAINT page_assets_size_bytes_check CHECK (size_bytes BETWEEN 1 AND 15728640);
--   DELETE FROM schema_migrations WHERE version = 260;

SET LOCAL lock_timeout = '3s';

ALTER TABLE public.page_assets DROP CONSTRAINT IF EXISTS page_assets_content_type_check;
ALTER TABLE public.page_assets ADD CONSTRAINT page_assets_content_type_check CHECK (content_type IN (
        'application/json',
        'application/wasm',
        'audio/aac',
        'audio/flac',
        'audio/mp4',
        'audio/mpeg',
        'audio/ogg',
        'audio/wav',
        'font/otf',
        'font/ttf',
        'font/woff',
        'font/woff2',
        'image/avif',
        'image/gif',
        'image/jpeg',
        'image/png',
        'image/svg+xml',
        'image/webp',
        'model/gltf+json',
        'model/gltf-binary',
        'model/mtl',
        'model/obj',
        'model/stl',
        'model/vnd.usdz+zip',
        'text/css',
        'text/csv',
        'text/javascript',
        'text/plain',
        'video/mp4',
        'video/webm'));

ALTER TABLE public.page_assets DROP CONSTRAINT IF EXISTS page_assets_size_bytes_check;
ALTER TABLE public.page_assets ADD CONSTRAINT page_assets_size_bytes_check CHECK (size_bytes BETWEEN 1 AND 4294967296);
