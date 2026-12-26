package uploads

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Defaults and bounds of the deployment's knobs.
const (
	// DefaultMaxBytes caps one file (MUSTER_UPLOAD_MAX_BYTES).
	DefaultMaxBytes int64 = 25 << 20
	// MaxMaxBytes is the most MUSTER_UPLOAD_MAX_BYTES may say. A file is
	// STREAMED to the store (at most about two PartSize buffers held at once),
	// so this bounds the bucket, not memory.
	MaxMaxBytes int64 = 100 << 20
	// DefaultLinkTTL is how long a link works (MUSTER_UPLOAD_LINK_TTL).
	DefaultLinkTTL = 24 * time.Hour
	// MinLinkTTL and MaxLinkTTL bound MUSTER_UPLOAD_LINK_TTL.
	MinLinkTTL = time.Minute
	MaxLinkTTL = 7 * 24 * time.Hour
)

// Service is the upload feature: a store of rows, a bucket of bytes, and the
// key links are signed with. A nil *Service is "feature off".
type Service struct {
	Store   Store
	Objects ObjectStore
	Signer  Signer
	// PublicURL is MUSTER_PUBLIC_URL: the base every link is written on.
	PublicURL string
	MaxBytes  int64
	LinkTTL   time.Duration
	// WriteTimeout bounds one file's write to the store; 0 is
	// DefaultWriteTimeout.
	WriteTimeout time.Duration
	Logger       *log.Logger
	// Now is the clock; nil is time.Now.
	Now func() time.Time
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// Stored is an upload as the composer is told about it.
type Stored struct {
	Upload
	// Name is the SafeName the agent sees.
	Name string
	// URL is the signed link.
	URL string
	// Line is the text the message carries (AgentLine).
	Line string
}

// Link is the signed URL for u (its own expiry).
func (s *Service) Link(u Upload) string { return s.Signer.URL(s.PublicURL, u.PublicID, u.ExpiresAt) }

// Describe is u as the composer is told about it.
func (s *Service) Describe(u Upload) Stored {
	name := SafeName(u.Filename)
	link := s.Link(u)
	return Stored{Upload: u, Name: name, URL: link, Line: AgentLine(name, u.ContentType, u.Size, link)}
}

// ErrTruncated is a file whose body ended before its multipart boundary: the
// client went away mid-upload.
var ErrTruncated = errors.New("uploads: the file did not arrive whole")

// errOverCap is what capReader answers once more than its cap was read.
var errOverCap = errors.New("uploads: over the size cap")

// capReader counts what it reads and fails, with errOverCap, as soon as more
// than max bytes have come through — so a file over the cap aborts the write
// it is streamed into rather than being stored.
type capReader struct {
	r    io.Reader
	n    int64
	max  int64
	over bool
}

func (c *capReader) Read(p []byte) (int, error) {
	if c.over {
		return 0, errOverCap
	}
	if room := c.max + 1 - c.n; int64(len(p)) > room {
		p = p[:room]
	}
	n, err := c.r.Read(p)
	if errors.Is(err, io.ErrUnexpectedEOF) {
		// 🔴 A BODY THAT ENDS EARLY IS A FAILURE, NOT A SHORT FILE. A client
		// that went away mid-upload reaches the reader as io.ErrUnexpectedEOF —
		// the very error io.ReadFull (and minio-go's part reader) use to mean
		// "the last part is short". Passed through, a cut-off file would be
		// stored, truncated, as if whole.
		err = ErrTruncated
	}
	c.n += int64(n)
	if c.n > c.max {
		c.over = true
		return n, errOverCap
	}
	return n, err
}

// Put stores one file, read from r, under the caller's principal (the row's
// owner). filename is the browser's name for it.
//
// 🔴 THE FILE IS STREAMED, NEVER HELD WHOLE. Its type is sniffed from the
// first SniffBytes; then up to one PartSize is read. A file that ends within
// it is written in one request of known size; a longer one is written as a
// multipart stream (size -1), so at most about two parts are in memory
// whatever MaxBytes says. One byte over MaxBytes fails the read the store is
// consuming, which aborts the write: ErrTooLarge, and nothing is stored.
//
// The object is written FIRST and the row second; a row that cannot be written
// takes its object away again.
//
// 🔴 THE STORE IS WRITTEN UNDER ITS OWN CONTEXT, NOT THE REQUEST'S. Go cancels a
// request's context when its client goes away (and the handler's read can fail
// first, on a disconnect or the read deadline). A multipart write cancelled that
// way cannot send its own AbortMultipartUpload — the abort rides the same dead
// context — and the parts already written stay in the bucket, orphaned. So the
// write runs under context.WithoutCancel with its own bound (WriteTimeout); it
// still ends when the BODY fails, because the body is what it reads. And every
// failed write is cleaned up explicitly (abort any incomplete upload, delete
// any object) under a fresh bounded context.
func (s *Service) Put(ctx context.Context, r io.Reader, filename string) (Stored, error) {
	return s.put(ctx, r, filename, ObjectKeyFor, s.MaxBytes, nil, 0)
}

// RefusedTypeError is a file whose SNIFFED type the caller's allow refused
// (PutChecked); nothing was stored.
type RefusedTypeError struct {
	ContentType string
	// Reason is the caller's own refusal in words, when its rule gave one
	// (PutPageAsset's classify); "" otherwise.
	Reason string
}

func (e *RefusedTypeError) Error() string {
	if e.Reason != "" {
		return "uploads: " + e.Reason
	}
	return "uploads: a file of type " + e.ContentType + " is refused here"
}

// PutChecked is Put for a caller with its own, narrower rule: the file is
// refused (a *RefusedTypeError, before a byte is written to the store) unless
// allow accepts the type sniffed from its first bytes, and max (≤ MaxBytes;
// 0 or more is MaxBytes) caps it below the deployment's cap. An attention
// ask's attachment is one (askattach.Allowed, askattach.MaxBytes). ttl is how long
// the upload's row stays live (its ExpiresAt); 0 is LinkTTL. An ask's file lives
// as long as an ask can stay open.
func (s *Service) PutChecked(ctx context.Context, r io.Reader, filename string, max int64, ttl time.Duration, allow func(contentType string) bool) (Stored, error) {
	if max <= 0 || max > s.MaxBytes {
		max = s.MaxBytes
	}
	return s.put(ctx, r, filename, ObjectKeyFor, max, allow, ttl)
}

// PutForPage is Put for a file sent through shareable page pageID's link: the
// same streaming, sniffing, caps and clean-up, under the page's own prefix
// (PageObjectKeyFor), which the uploads/ lifecycle rule does not reach.
//
// max (≤ MaxBytes; 0 or more is MaxBytes) caps this file below the
// deployment's cap: what is left of its page's byte quota. One byte over is
// ErrTooLarge, and nothing is stored.
func (s *Service) PutForPage(ctx context.Context, r io.Reader, filename string, pageID, max int64) (Stored, error) {
	if pageID <= 0 {
		return Stored{}, fmt.Errorf("uploads: a page's file needs its page")
	}
	if max <= 0 || max > s.MaxBytes {
		max = s.MaxBytes
	}
	return s.put(ctx, r, filename, func(id string) string { return PageObjectKeyFor(pageID, id) }, max, nil, 0)
}

// PutPageAsset is PutForPage for an asset the page's AUTHOR attaches
// (internal/pages asset.go): the same prefix, streaming and clean-up, and
// refused (a *RefusedTypeError carrying classify's reason, before a byte is
// written to the store) unless classify names the file's type from its first
// SniffBytes — the type stored, in place of Sniff's: a page asset has types
// http.DetectContentType does not know (pages.SniffAsset).
//
// max (> 0) is the asset's own cap, which the page asset setting decides
// (MUSTER_PAGES_ASSET_MAX_BYTES), NOT MaxBytes: a page's video is not a task's
// attachment. One byte over is ErrTooLarge, and nothing is stored.
//
// 🔴 IT IS HELD TO A MINIMUM RATE, NOT A FIXED TIME (progress, required): a
// large file that keeps arriving has as long as it needs, and a body that
// stalls (progress.Idle without a byte) or trickles (below progress.MinRate
// on average, past progress.Grace) fails with ErrTooSlow — which aborts the
// store write that is reading it, so the caller's slot is freed at once. The
// store write's own bound is then DefaultWriteTimeout (WriteTimeout) PLUS the
// time the whole cap takes at the minimum rate: a backstop for a store that
// hangs, never shorter than an upload the rate allows. Only a page asset
// takes this path; every other upload (put) keeps its fixed write bound.
func (s *Service) PutPageAsset(ctx context.Context, r io.Reader, filename string, pageID, max int64, classify func(head []byte) (string, error), progress *Progress) (Stored, error) {
	if pageID <= 0 {
		return Stored{}, fmt.Errorf("uploads: a page's file needs its page")
	}
	if classify == nil || max <= 0 || progress == nil || progress.MinRate <= 0 || progress.Idle <= 0 {
		return Stored{}, fmt.Errorf("uploads: a page asset needs its type rule, its cap and its rate")
	}
	return s.putAs(ctx, progress.reader(r), filename, func(id string) string { return PageObjectKeyFor(pageID, id) }, max, classify, 0,
		s.writeTimeout()+time.Duration(max/progress.MinRate)*time.Second)
}

// ErrTooSlow is a body that stalled or arrived below its minimum rate
// (Progress). It is a timeout (Timeout() true).
var ErrTooSlow error = tooSlowError{}

type tooSlowError struct{}

func (tooSlowError) Error() string { return "uploads: the file arrived too slowly" }
func (tooSlowError) Timeout() bool { return true }

// Progress is a minimum-rate rule for a streamed body: at most Idle with no
// byte, and at least MinRate bytes a second on average once Grace has
// passed. Now is its clock (nil: time.Now); Extend, when set, is told after
// each byte when the next must have come by (the connection's read deadline,
// which is what wakes a read that waits on a silent client).
type Progress struct {
	Idle    time.Duration
	MinRate int64
	Grace   time.Duration
	Now     func() time.Time
	Extend  func(deadline time.Time)
}

func (p *Progress) now() time.Time {
	if p.Now != nil {
		return p.Now()
	}
	return time.Now()
}

// reader is r under p's rule, from now.
func (p *Progress) reader(r io.Reader) io.Reader {
	t := p.now()
	if p.Extend != nil {
		p.Extend(t.Add(p.Idle))
	}
	return &progressReader{r: r, p: p, start: t, last: t}
}

type progressReader struct {
	r           io.Reader
	p           *Progress
	start, last time.Time
	n           int64
}

func (pr *progressReader) Read(b []byte) (int, error) {
	n, err := pr.r.Read(b)
	now := pr.p.now()
	if n > 0 {
		pr.n += int64(n)
		pr.last = now
		if pr.p.Extend != nil {
			pr.p.Extend(now.Add(pr.p.Idle))
		}
	}
	if errors.Is(err, io.EOF) {
		return n, err
	}
	if now.Sub(pr.last) > pr.p.Idle {
		return n, ErrTooSlow
	}
	if el := now.Sub(pr.start); el > pr.p.Grace && float64(pr.n) < float64(pr.p.MinRate)*el.Seconds() {
		return n, ErrTooSlow
	}
	return n, err
}

// DeletePageFiles deletes every object under page pageID's prefix — by
// listing the bucket, so an object no row names (an upload that landed while
// the page was being deleted) goes too.
func (s *Service) DeletePageFiles(ctx context.Context, pageID int64) (int, error) {
	if pageID <= 0 {
		return 0, fmt.Errorf("uploads: a page's files need their page")
	}
	return s.Objects.DeletePrefix(ctx, PagePrefix+strconv.FormatInt(pageID, 10)+"/")
}

// ProbePages writes one small object under PagePrefix and deletes it again:
// that the credential may do both where a page's files go (the access key's
// policy names prefixes, and uploads/ alone is not enough).
func (s *Service) ProbePages(ctx context.Context) error { return s.probe(ctx, PagePrefix) }

// ProbeContentMedia is ProbePages for ContentMediaPrefix, where an approved
// content set's media are kept.
func (s *Service) ProbeContentMedia(ctx context.Context) error {
	return s.probe(ctx, ContentMediaPrefix)
}

// probe writes one small object under prefix and deletes it again.
func (s *Service) probe(ctx context.Context, prefix string) error {
	id, err := NewPublicID()
	if err != nil {
		return err
	}
	key := prefix + ".muster-probe-" + id
	if err := s.Objects.Put(ctx, key, strings.NewReader("probe"), 5, "text/plain"); err != nil {
		return fmt.Errorf("write %s: %w", key, err)
	}
	if err := s.Objects.Delete(ctx, key); err != nil {
		return fmt.Errorf("delete %s: %w", key, err)
	}
	return nil
}

func (s *Service) put(ctx context.Context, r io.Reader, filename string, keyFor func(string) string, max int64, allow func(string) bool, ttl time.Duration) (Stored, error) {
	return s.putAs(ctx, r, filename, keyFor, max, func(head []byte) (string, error) {
		contentType := Sniff(head)
		if allow != nil && !allow(contentType) {
			return "", &RefusedTypeError{ContentType: contentType}
		}
		return contentType, nil
	}, ttl, 0)
}

// putAs is put with the file's type named by classify from its first bytes:
// an error refuses it (a *RefusedTypeError, before anything is stored).
// writeFor bounds the store write (0: writeTimeout()).
func (s *Service) putAs(ctx context.Context, r io.Reader, filename string, keyFor func(string) string, max int64, classify func([]byte) (string, error), ttl, writeFor time.Duration) (Stored, error) {
	br := bufio.NewReaderSize(r, SniffBytes)
	head, perr := br.Peek(SniffBytes)
	if len(head) == 0 {
		if perr != nil && !errors.Is(perr, io.EOF) {
			return Stored{}, perr
		}
		return Stored{}, ErrEmpty
	}
	contentType, err := classify(head)
	if err != nil {
		var refused *RefusedTypeError
		if errors.As(err, &refused) {
			return Stored{}, refused
		}
		return Stored{}, &RefusedTypeError{ContentType: Sniff(head), Reason: err.Error()}
	}
	id, err := NewPublicID()
	if err != nil {
		return Stored{}, err
	}
	key := keyFor(id)
	cr := &capReader{r: br, max: max}
	first := make([]byte, min(int64(PartSize), max+1))
	n, rerr := io.ReadFull(cr, first)
	served := ServeAs(contentType).ContentType
	wctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), cmp.Or(writeFor, s.writeTimeout()))
	defer cancel()
	switch {
	case cr.over:
		return Stored{}, ErrTooLarge
	case errors.Is(rerr, io.EOF) || errors.Is(rerr, io.ErrUnexpectedEOF):
		err = s.Objects.Put(wctx, key, bytes.NewReader(first[:n]), int64(n), served)
	case rerr != nil:
		return Stored{}, rerr
	default:
		err = s.Objects.Put(wctx, key, io.MultiReader(bytes.NewReader(first), cr), -1, served)
	}
	if err != nil {
		s.cleanup(ctx, key)
		if cr.over {
			return Stored{}, ErrTooLarge
		}
		return Stored{}, err
	}
	u := Upload{
		PublicID:    id,
		ObjectKey:   key,
		Filename:    CleanFilename(filename),
		ContentType: contentType,
		Size:        cr.n,
		ExpiresAt:   s.now().Add(cmp.Or(ttl, s.LinkTTL)).Truncate(time.Second),
	}
	row, err := s.Store.Create(ctx, u)
	if err != nil {
		s.cleanup(ctx, key)
		return Stored{}, err
	}
	return s.Describe(row), nil
}

// cleanupTimeout bounds the clean-up of a failed write.
const cleanupTimeout = 30 * time.Second

// DefaultWriteTimeout bounds one file's write to the store.
const DefaultWriteTimeout = 10 * time.Minute

func (s *Service) writeTimeout() time.Duration {
	if s.WriteTimeout > 0 {
		return s.WriteTimeout
	}
	return DefaultWriteTimeout
}

// cleanup removes what a failed write may have left at key — an incomplete
// multipart upload, or an object — under a FRESH bounded context: ctx may be
// the cancelled context of a request whose client went away.
func (s *Service) cleanup(ctx context.Context, key string) {
	cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), cleanupTimeout)
	defer cancel()
	if err := s.Objects.Cleanup(cctx, key); err != nil && s.Logger != nil {
		s.Logger.Printf("uploads: %s could not be cleaned up after a failed write: %v", key, err)
	}
}

// Opened is a file ready to stream.
type Opened struct {
	Upload
	// Body is nil for a Stat (a HEAD).
	Body io.ReadCloser
	// Size is the object's length as the store reports it.
	Size int64
}

// linkTarget checks a signed link — the signature, its expiry, and that the
// upload exists and is not revoked — and returns its row.
func (s *Service) linkTarget(ctx context.Context, publicID string, q url.Values) (Upload, error) {
	if err := s.Signer.Verify(publicID, q, s.now()); err != nil {
		return Upload{}, err
	}
	u, err := s.Store.LinkTarget(ctx, publicID)
	if err != nil {
		return Upload{}, err
	}
	if u.Revoked() {
		return Upload{}, ErrNotFound
	}
	return u, nil
}

// OpenLink checks a signed link and opens the file. Every refusal is
// ErrNotFound, ErrBadLink, ErrBadSig or ErrLinkExpired; the handler answers
// them all alike.
func (s *Service) OpenLink(ctx context.Context, publicID string, q url.Values) (Opened, error) {
	u, err := s.linkTarget(ctx, publicID, q)
	if err != nil {
		return Opened{}, err
	}
	return s.open(ctx, u)
}

// StatLink checks a signed link exactly as OpenLink does and reports the
// file's size WITHOUT fetching its body (a HEAD).
func (s *Service) StatLink(ctx context.Context, publicID string, q url.Values) (Opened, error) {
	u, err := s.linkTarget(ctx, publicID, q)
	if err != nil {
		return Opened{}, err
	}
	size, err := s.Objects.Stat(ctx, u.ObjectKey)
	if err != nil {
		return Opened{}, err
	}
	return Opened{Upload: u, Size: size}, nil
}

// OpenOwned opens the caller's own upload (the owner's preview), until it is
// revoked.
func (s *Service) OpenOwned(ctx context.Context, publicID string) (Opened, error) {
	u, err := s.Store.Get(ctx, publicID)
	if err != nil {
		return Opened{}, err
	}
	if u.Revoked() {
		return Opened{}, ErrNotFound
	}
	return s.open(ctx, u)
}

func (s *Service) open(ctx context.Context, u Upload) (Opened, error) {
	body, size, err := s.Objects.Get(ctx, u.ObjectKey)
	if err != nil {
		return Opened{}, err
	}
	return Opened{Upload: u, Body: body, Size: size}, nil
}

// Revoke ends the caller's upload's link: the row is marked revoked (so the
// link answers 404 at once) and the object is deleted. err is a failure to
// revoke (ErrNotFound for an upload that is not the caller's); objectErr, with
// err nil, is a revocation that HAPPENED whose object could not be deleted —
// the link is dead either way, and the bytes outlive it until the bucket's
// lifecycle rule takes them.
func (s *Service) Revoke(ctx context.Context, publicID string) (objectErr, err error) {
	u, err := s.Store.Revoke(ctx, publicID)
	if err != nil {
		return nil, err
	}
	if derr := s.Objects.Delete(ctx, u.ObjectKey); derr != nil {
		return fmt.Errorf("uploads: revoked, but the object was not deleted: %w", derr), nil
	}
	return nil, nil
}

// Scope mints a credential for the upload a message's line ref names, valid
// only in scope and only while owner's: the query (exp=…&sig=…) a fetch of it
// presents (OpenScoped), and the row it names. It expires ttl from now, or
// with the upload, whichever comes first.
//
// 🔴 MINTED ONLY FOR A LINE THAT IS STILL A WORKING LINK TO OWNER's OWN FILE:
// ref's own signature and expiry must verify (Signer.Verify), and the row must
// be owner's and not revoked. Anything else is a refusal (IsRefusal), and the
// caller leaves the line as it was — no credential for a file the person
// could not themselves have sent.
func (s *Service) Scope(ctx context.Context, ref Ref, scope string, owner int64, ttl time.Duration) (Upload, string, error) {
	lu, err := url.Parse(ref.URL)
	if err != nil {
		return Upload{}, "", ErrBadLink
	}
	u, err := s.linkTarget(ctx, ref.PublicID, lu.Query())
	if err != nil {
		return Upload{}, "", err
	}
	if owner <= 0 || u.OwnerID != owner {
		return Upload{}, "", ErrNotFound
	}
	exp := s.now().Add(ttl)
	if u.ExpiresAt.Before(exp) {
		exp = u.ExpiresAt
	}
	return u, s.Signer.ScopedQuery(scope, u.PublicID, exp), nil
}

// OpenScoped checks a scoped credential (Scope) for publicID in scope and
// opens the file — only while the row is owner's, not revoked and not past its
// own expiry. Every refusal is IsRefusal's, answered alike.
func (s *Service) OpenScoped(ctx context.Context, publicID, scope string, owner int64, q url.Values) (Opened, error) {
	now := s.now()
	if err := s.Signer.VerifyScoped(scope, publicID, q, now); err != nil {
		return Opened{}, err
	}
	u, err := s.Store.LinkTarget(ctx, publicID)
	if err != nil {
		return Opened{}, err
	}
	if u.Revoked() || owner <= 0 || u.OwnerID != owner {
		return Opened{}, ErrNotFound
	}
	if !now.Before(u.ExpiresAt) {
		return Opened{}, ErrLinkExpired
	}
	return s.open(ctx, u)
}

// IsRefusal reports whether err is one of the answers a link check gives
// (every one of them is a 404 to the caller).
func IsRefusal(err error) bool {
	return errors.Is(err, ErrNotFound) || errors.Is(err, ErrBadLink) || errors.Is(err, ErrBadSig) || errors.Is(err, ErrLinkExpired)
}
