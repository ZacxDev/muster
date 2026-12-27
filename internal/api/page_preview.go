package api

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"image"
	"net/http"
	"strings"
	"time"

	"github.com/ZacxDev/muster/internal/imagecost"
	"github.com/ZacxDev/muster/internal/linkcard"
	"github.com/ZacxDev/muster/internal/pages"
	"github.com/ZacxDev/muster/internal/pagethumb"
)

// ---------------------------------------------------------------------------
// WHAT A PAGE'S LINK PREVIEW SHOWS OF THE PAGE (docs/pages.md "Link
// previews"): the picture, chosen here and drawn by page_link_card.go; the
// video its author picked; and the words that tell its owner and its agent so
// BEFORE it is public (pagePreview.words).
//
// 🔴 THE PICTURE GOES OUT BY ITSELF. A page with a live link and an image
// shows that image to every chat its link is posted in, and the apps keep it
// after a revoke. So the choice is one function (pages.Version.PreviewImage),
// `preview: "title"` turns all of it off, and every screen and tool that
// shares a page says what will be seen.
//
// 🔴 THE VIDEO NEVER DOES: only preview_video names one, and it is served at
// its own address (GET /s/{token}/preview.mp4) while it is the one picked.
// ---------------------------------------------------------------------------

const (
	// pagePreviewsKept is how many versions' choices are kept in memory: a few
	// hundred bytes each, and they never change under their key (previewKey).
	pagePreviewsKept = 1024
	// noPicturesKept is how many pictures none can be drawn from are
	// remembered, so each is decoded once.
	noPicturesKept = 1024
)

// pagePictureWait is how long a card waits for the server's one image decode
// (imagecost.Turn) before it is the title card. A var so a test can shorten
// it.
var pagePictureWait = 3 * time.Second

// errNoPicture is a picture no card can be drawn from, now or later.
var errNoPicture = errors.New("pages: no preview picture can be drawn from this image")

// pagePreview is what one version's link preview shows of the page. The zero
// value shows nothing.
type pagePreview struct {
	// asset is the picture's asset (contentType, size), or inline names an
	// image written into the page (its hash); both "" for none.
	asset, contentType string
	size               int64
	inline             string
	// cover: the picture is the page's cover, not the first image it shows.
	cover bool
	video pages.PreviewVideo
	// asked: its author asked for the title card.
	asked bool
}

// pictureID names the picture in a card's key, "" for none and for one that
// can be seen, without opening it, not to be drawable.
func (p pagePreview) pictureID() string {
	switch {
	case p.inline != "":
		return "inline:" + p.inline
	case p.asset == "" || p.undrawable() != "":
		return ""
	}
	return pages.AssetScheme + p.asset
}

// undrawable is why no card can be drawn from the picture, "" when it may be.
func (p pagePreview) undrawable() string {
	what := "the first image it shows"
	if p.cover {
		what = "its cover"
	}
	switch {
	case p.asset == "":
		return ""
	case p.contentType == "image/svg+xml" || p.contentType == "image/avif":
		return "The link's preview cannot show " + what + ", which is an SVG or AVIF, so it shows the title on a plain card. Set cover to a JPEG, PNG, WebP or GIF."
	case p.size <= 0 || p.size > pagethumb.MaxSource:
		return "The link's preview cannot show " + what + ", which is larger than " + pages.CapWords(pagethumb.MaxSource) + ", so it shows the title on a plain card. Set cover to a smaller image."
	}
	return ""
}

// words is what someone reading a chat sees of the page when its link is
// posted there, as its owner reads it. 🔴 PLAIN WORDS: no id, no address.
func (p pagePreview) words() string {
	pic := "a picture from this page"
	if p.cover {
		pic = "this page's cover picture"
	}
	switch {
	case p.pictureID() != "" && p.video.ID != "":
		return "Posted in a chat, the link shows " + pic + ", its title and a short video."
	case p.pictureID() != "":
		return "Posted in a chat, the link shows " + pic + " and its title."
	case p.video.ID != "":
		return "Posted in a chat, the link shows the page's title and a short video."
	}
	return "Posted in a chat, the link shows the page's title on a plain card."
}

// view is p as the page tools and the publish API tell it (preview_shows).
func (p pagePreview) view() map[string]any {
	out := map[string]any{"card": "title", "says": p.words() + " Chat apps keep their own copy, even after the link is revoked."}
	if p.pictureID() != "" {
		out["card"], out["picture"], out["picture_from"] = "picture", "an inline image", "the first image the page shows"
		if p.asset != "" {
			out["picture"] = pages.AssetScheme + p.asset
		}
		if p.cover {
			out["picture_from"] = "cover"
		}
	}
	if p.video.ID != "" {
		out["video"] = pages.AssetScheme + p.video.ID
	}
	return out
}

// previewKey is what a version's preview is kept under: the version, which
// never changes, and the page's own setting, which does (Page.Preview). So a
// choice made while the picture was on is never found once it is off.
func previewKey(page int64, version int, setting string) string {
	return embedArtKey(page, version) + "|" + setting
}

// pagePreviewOf is what v's preview shows. v has its blocks.
func (s *Server) pagePreviewOf(ctx context.Context, v pages.Version) (pagePreview, error) {
	key := previewKey(v.PageID, v.Version, v.Preview)
	p, ok := s.pageState.previews.get(key)
	if !ok {
		p = pagePreview{video: v.ShownVideo(), asked: v.Preview == pages.PreviewTitle}
		if !p.asked {
			list, err := s.ext.Pages.VersionAssets(ctx, v.PageID, v.Version)
			if err != nil {
				return pagePreview{}, err
			}
			types := map[string]string{}
			for _, a := range list {
				types[a.PublicID] = a.ContentType
			}
			id, data := v.PreviewImage(types)
			for _, a := range list {
				if a.PublicID == id && id != "" {
					p.asset, p.contentType, p.size, p.cover = id, a.ContentType, a.Size, id == v.Cover
				}
			}
			if data != "" {
				sum := sha256.Sum256([]byte(data))
				p.inline = hex.EncodeToString(sum[:])
			}
		}
		s.pageState.previews.put(key, p, 1, pagePreviewsKept, pagePreviewsKept)
	}
	if id := p.pictureID(); id != "" {
		if _, bad := s.pageState.noPictures.get(id); bad {
			p.asset, p.inline = "", ""
		}
	}
	return p, nil
}

// pagePreviewNow is the preview of p, a page just read: its current version's,
// reading that only when its choice is not kept.
func (s *Server) pagePreviewNow(ctx context.Context, p pages.Page) (pagePreview, error) {
	v := pages.Version{PageID: p.ID, Version: p.CurrentVersion, Preview: p.Preview}
	if _, ok := s.pageState.previews.get(previewKey(v.PageID, v.Version, v.Preview)); !ok {
		var err error
		if v, err = s.ext.Pages.Version(ctx, p.ID, p.CurrentVersion); err != nil {
			return pagePreview{}, err
		}
	}
	return s.pagePreviewOf(ctx, v)
}

// pagePreviewWords is what a chat will show of page p's link, for a screen or
// a card that offers to share it; "" when it cannot be read (logged).
func (s *Server) pagePreviewWords(ctx context.Context, p pages.Page) string {
	x, err := s.pagePreviewNow(ctx, p)
	if err != nil {
		s.logger.Printf("pages: page %d: what its preview shows: %v", p.ID, err)
		return ""
	}
	return x.words()
}

// withPagePreview adds what version v's preview shows to a page tool's or the
// publish API's answer, and what stands in its way (preview_notes, notes
// first).
func (s *Server) withPagePreview(ctx context.Context, out map[string]any, v pages.Version, notes []string) map[string]any {
	p, err := s.pagePreviewOf(ctx, v)
	if err != nil {
		s.logger.Printf("pages: page %d: what its preview shows: %v", v.PageID, err)
	} else {
		out["preview_shows"] = p.view()
		if why := p.undrawable(); why != "" {
			notes = append(notes, why)
		}
	}
	if v.Preview == pages.PreviewTitle && v.PreviewVideo.ID != "" {
		notes = append(notes, `preview is "title", so the video is not in the preview; preview: "" shows it again.`)
	}
	if len(notes) > 0 {
		out["preview_notes"] = notes
	}
	return out
}

// previewPicture is the picture p names, decoded and small enough to draw:
// errNoPicture when none ever will be, any other error for now only.
//
// 🔴 ON A STRANGER'S REQUEST. What it may cost is pagethumb's, one decode at a
// time on the whole server (imagecost.Turn), and pageCards draws each card
// once.
func (s *Server) previewPicture(ctx context.Context, v pages.Version, p pagePreview) (image.Image, error) {
	var src []byte
	var err error
	if p.inline != "" {
		// With no asset's type known, the first image is the first inline one:
		// the one chosen, which no asset came before.
		_, data := v.PreviewImage(nil)
		src, err = base64.StdEncoding.DecodeString(data)
	} else if s.ext.Uploads == nil {
		return nil, errors.New("no upload store")
	} else {
		src, err = s.readPageAsset(ctx, v.PageID, p.asset, p.size)
	}
	if err != nil {
		return nil, err
	}
	if !imagecost.Turn.LockWithin(ctx, pagePictureWait) {
		return nil, errors.New("another image is being decoded")
	}
	defer imagecost.Turn.Unlock()
	img, err := pagethumb.Picture(src, linkcard.PictureMaxWidth, linkcard.PictureMaxHeight)
	if errors.Is(err, pagethumb.ErrNoThumb) {
		return nil, errNoPicture
	}
	return img, err
}

// --- the video ------------------------------------------------------------------

// previewVideoTag is the ?v= of a preview video's address: which video it is,
// so the address of one that is no longer picked ends with it. It says nothing
// of the asset's id.
func previewVideoTag(asset string) string {
	sum := sha256.Sum256([]byte("preview-video|" + asset))
	return hex.EncodeToString(sum[:])[:16]
}

// previewVideoName is the file name a preview's video goes out under: never
// the one its author's file had.
const previewVideoName = "preview.mp4"

// handlePageLinkVideo is GET /s/{token}/preview.mp4: the video the link's
// page's current version has picked for its preview, or a Range of it.
//
// 🔴 THAT ONE FILE AND NO OTHER, AND NOT FOR LONGER: which one is read from the
// page on every request (Store.PreviewVideo), never from the address, and
// nothing may be kept without asking again. So the link's revoke, another
// video, none, or `preview: "title"` ends it at the next request, a range in
// mid-play included. Its bytes are an asset's (servePageAsset): the link's own
// limits, inert, no cookie, no CORS header; CORP is cross-origin, as a
// stream's is, since a chat's own page plays it.
func (s *Server) handlePageLinkVideo(w http.ResponseWriter, r *http.Request) {
	l, _ := pageLinkOf(r.Context())
	if !s.takeLinkRead(l, r) {
		throttlePageLink(w, "video", pageCardThrottled)
		return
	}
	a, err := s.ext.Pages.PreviewVideo(r.Context(), l.PageID)
	if err != nil && !errors.Is(err, pages.ErrNotFound) {
		s.logger.Printf("pages: link %d: read its preview's video: %v", l.ID, err)
	}
	if v := r.URL.Query().Get("v"); err != nil || s.ext.Uploads == nil || (v != "" && v != previewVideoTag(a.PublicID)) {
		refusePageLink(w, "video")
		return
	}
	a.Filename = previewVideoName
	if s.servePageAsset(w, r, a, true, pageCardCache, s.spendAsset(w, l, "video")) {
		countPageLink("video")
	}
}

// --- what a version is asked to show -----------------------------------------------

// pageExtrasInput is a new version's fields beside its title and blocks, as
// page_create, page_update and the publish API read them: one left out keeps
// the page's, "" removes it.
type pageExtrasInput struct {
	Summary      *string `json:"summary"`
	Cover        *string `json:"cover"`
	Preview      *string `json:"preview"`
	PreviewVideo *string `json:"preview_video"`
}

// any reports whether one is given.
func (in pageExtrasInput) any() bool {
	return in.Summary != nil || in.Cover != nil || in.Preview != nil || in.PreviewVideo != nil
}

// check is THE check of the four: each cleaned in place, or the sentence that
// refuses one. That an asset is the page's own, and of the right kind, is
// pagePreviewVideo's and the store's.
func (in *pageExtrasInput) check() (refusal string) {
	for _, f := range []struct {
		at    **string
		clean func(string) (string, error)
	}{{&in.Summary, pages.CleanSummary}, {&in.Cover, pages.CleanCover}, {&in.Preview, pages.CleanPreview}, {&in.PreviewVideo, pages.CleanPreviewVideo}} {
		if *f.at == nil {
			continue
		}
		clean, err := f.clean(**f.at)
		if err != nil {
			return strings.TrimPrefix(err.Error(), pages.ErrInvalid.Error()+": ")
		}
		*f.at = &clean
	}
	return ""
}

// pageBlocksRequired is the refusal of a version with nothing in it.
const pageBlocksRequired = "blocks is required: a list of blocks (summary, cover, preview and preview_video can be changed without them)"

// errPreviewVideoUnread is a video whose file could not be read now, and
// errPreviewVideoBusy one whose turn to be read did not come.
var (
	errPreviewVideoUnread = errors.New("the video could not be read; try again")
	errPreviewVideoBusy   = errors.New("other videos are being read; try again in a moment")
)

// previewVideoReads is how many videos are read at once on the server: each
// one's whole file, up to pages.MaxPreviewVideoBytes, is in memory while it
// is. previewVideoWait is how long a writer waits for its turn.
const (
	previewVideoReads = 2
	previewVideoWait  = 15 * time.Second
)

// readPreviewVideo reads what is in a, a page's MP4 asset; ok false for a file
// that is no MP4 with a video in it. err is one of the two above.
func (s *Server) readPreviewVideo(ctx context.Context, a pages.Asset) (m pages.MP4, ok bool, err error) {
	leave, turn := s.pageState.videoReads.take(ctx, previewVideoReads, previewVideoWait)
	if !turn {
		return pages.MP4{}, false, errPreviewVideoBusy
	}
	defer leave()
	b, err := s.readPageAsset(ctx, a.PageID, a.PublicID, a.Size)
	if err != nil {
		s.logger.Printf("pages: page %d: read asset %s for its preview: %v", a.PageID, loggedID(a.PublicID), err)
		return pages.MP4{}, false, errPreviewVideoUnread
	}
	m, err = pages.ReadMP4(b)
	return m, err == nil, nil
}

// pagePreviewVideo is the video id (CleanPreviewVideo's) names, checked: an
// asset of c's page, an MP4 of at most pages.MaxPreviewVideoBytes, H.264, and
// its size as read from the file. nil keeps the page's, "" removes it. notes
// are what may keep it from playing well. An error is a sentence for the
// caller.
func (s *Server) pagePreviewVideo(ctx context.Context, c pages.Creator, page int64, id *string) (v *pages.PreviewVideo, notes []string, err error) {
	if id == nil {
		return nil, nil, nil
	}
	if *id == "" {
		return &pages.PreviewVideo{}, nil, nil
	}
	refuse := func(err error) (*pages.PreviewVideo, []string, error) {
		return nil, nil, errors.New(strings.TrimPrefix(err.Error(), pages.ErrInvalid.Error()+": "))
	}
	a, err := s.ext.Pages.AssetFor(ctx, c, page, *id)
	switch {
	case errors.Is(err, pages.ErrNotFound):
		return refuse(pages.NotThisPagesAsset(*id))
	case err != nil || s.ext.Uploads == nil:
		s.logger.Printf("pages: page %d: read asset %s for its preview: %v", page, loggedID(*id), err)
		return nil, nil, errPreviewVideoUnread
	}
	if err := pages.CheckPreviewVideo(a); err != nil {
		return refuse(err)
	}
	m, ok, err := s.readPreviewVideo(ctx, a)
	switch {
	case err != nil:
		return nil, nil, err
	case !ok:
		return nil, nil, errors.New("the preview video " + a.Ref() + " cannot be read as an MP4 with a video in it, or was cut short: attach it again, or export it again as an MP4 (H.264)")
	case !m.H264():
		return nil, nil, errors.New("the preview video is " + m.CodecName() + ", and must be H.264, which chat apps play: export it as an MP4 with H.264 video")
	}
	if !m.CommonProfile() {
		notes = append(notes, "The video keeps more colour than most browsers and phones play, so it may not play in a chat: export it with yuv420p colour (ffmpeg: -pix_fmt yuv420p).")
	}
	if m.IndexLast {
		notes = append(notes, "The video's index is at the end of the file, so it starts slowly, and a chat app may give up on it: export it for the web (ffmpeg: -movflags +faststart).")
	}
	return &pages.PreviewVideo{ID: a.PublicID, Width: m.Width, Height: m.Height}, notes, nil
}
