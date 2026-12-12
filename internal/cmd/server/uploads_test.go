package server

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ZacxDev/muster/internal/api"
	"github.com/ZacxDev/muster/internal/uploads"
	"github.com/ZacxDev/muster/internal/uploads/uploadstest"
)

// uploadEnv is a complete, valid upload configuration.
func uploadEnv() map[string]string {
	return map[string]string{
		envDatabase:         "postgres://x/y",
		envUIPassword:       strings.Repeat("p", 40),
		envPublicURL:        "https://muster.example.test",
		envS3Endpoint:       "http://minio.example.invalid:9000",
		envS3Bucket:         "muster-uploads",
		envS3AccessKey:      "access-fixture",
		envS3SecretKey:      "secret-fixture",
		envUploadSigningKey: strings.Repeat("k", 40),
	}
}

func uploadCfg(t *testing.T, env map[string]string) config {
	t.Helper()
	cfg, err := loadConfig(func(k string) string { return env[k] })
	if err != nil {
		t.Fatalf("loadConfig REFUSED to boot (%v); a bad upload configuration must turn the feature off, never the server", err)
	}
	return cfg
}

// TestUploadsAreOnOnlyWithTheWholeSet: the full set builds a service with the
// defaults (25 MiB, 24h) or the configured knobs.
func TestUploadsAreOnOnlyWithTheWholeSet(t *testing.T) {
	cfg := uploadCfg(t, uploadEnv())
	svc := buildUploads(cfg, &pgxpool.Pool{}, log.New(&bytes.Buffer{}, "", 0))
	if svc == nil {
		t.Fatalf("the full set left uploads off: %s", parseUploads(cfg, true).off)
	}
	if svc.MaxBytes != uploads.DefaultMaxBytes || svc.LinkTTL != uploads.DefaultLinkTTL || svc.PublicURL != "https://muster.example.test" {
		t.Errorf("defaults: max %d ttl %v url %q", svc.MaxBytes, svc.LinkTTL, svc.PublicURL)
	}
	env := uploadEnv()
	env[envUploadMaxBytes], env[envUploadLinkTTL] = "1048576", "2h"
	svc = buildUploads(uploadCfg(t, env), &pgxpool.Pool{}, log.New(&bytes.Buffer{}, "", 0))
	if svc == nil || svc.MaxBytes != 1<<20 || svc.LinkTTL.Hours() != 2 {
		t.Errorf("the knobs were not applied: %+v", svc)
	}
	// Unset entirely: plain OFF, not MISCONFIGURED.
	off := parseUploads(uploadCfg(t, map[string]string{envDatabase: "postgres://x/y", envUIPassword: strings.Repeat("p", 40)}), true)
	if off.off == "" || off.misconfigured {
		t.Errorf("nothing set: %+v; want off and not misconfigured", off)
	}
}

// TestAMisconfiguredSetIsOffNotARefusal: each half-configuration boots, builds
// NO service, and says MISCONFIGURED naming the thing to fix.
func TestAMisconfiguredSetIsOffNotARefusal(t *testing.T) {
	for name, tc := range map[string]struct {
		mut  func(map[string]string)
		db   bool
		name string // what the reason must name
	}{
		"no signing key":     {func(e map[string]string) { delete(e, envUploadSigningKey) }, true, envUploadSigningKey},
		"short signing key":  {func(e map[string]string) { e[envUploadSigningKey] = "short" }, true, envUploadSigningKey},
		"no secret key":      {func(e map[string]string) { delete(e, envS3SecretKey) }, true, envS3SecretKey},
		"no bucket":          {func(e map[string]string) { delete(e, envS3Bucket) }, true, envS3Bucket},
		"bad bucket":         {func(e map[string]string) { e[envS3Bucket] = "Not_A_Bucket" }, true, envS3Bucket},
		"bad endpoint":       {func(e map[string]string) { e[envS3Endpoint] = "minio:9000" }, true, envS3Endpoint},
		"no public url":      {func(e map[string]string) { delete(e, envPublicURL) }, true, envPublicURL},
		"no database":        {func(map[string]string) {}, false, envDatabase},
		"max bytes not a no": {func(e map[string]string) { e[envUploadMaxBytes] = "25MB" }, true, envUploadMaxBytes},
		"max bytes too big":  {func(e map[string]string) { e[envUploadMaxBytes] = "999999999999" }, true, envUploadMaxBytes},
		"ttl too long":       {func(e map[string]string) { e[envUploadLinkTTL] = "720h" }, true, envUploadLinkTTL},
		"ttl not a duration": {func(e map[string]string) { e[envUploadLinkTTL] = "a day" }, true, envUploadLinkTTL},
	} {
		env := uploadEnv()
		tc.mut(env)
		cfg := uploadCfg(t, env)
		var pool *pgxpool.Pool
		if tc.db {
			pool = &pgxpool.Pool{}
		}
		if svc := buildUploads(cfg, pool, log.New(&bytes.Buffer{}, "", 0)); svc != nil {
			t.Errorf("%s: a service was built", name)
		}
		s := parseUploads(cfg, tc.db)
		if !s.misconfigured || !strings.Contains(s.off, tc.name) {
			t.Errorf("%s: %+v; want MISCONFIGURED naming %s", name, s, tc.name)
		}
		var buf bytes.Buffer
		a := &app{cfg: cfg, logger: log.New(&buf, "", 0), pool: pool}
		a.logUploadsBanner(api.Extensions{})
		if line := buf.String(); !strings.Contains(line, "file attachments: OFF (MISCONFIGURED)") || !strings.Contains(line, tc.name) {
			t.Errorf("%s: banner %q", name, line)
		}
	}
}

// TestTheUploadBannerNeverPrintsAKey: neither S3 key nor the signing key is in
// the ON line.
func TestTheUploadBannerNeverPrintsAKey(t *testing.T) {
	env := uploadEnv()
	cfg := uploadCfg(t, env)
	var buf bytes.Buffer
	a := &app{cfg: cfg, logger: log.New(&buf, "", 0), pool: &pgxpool.Pool{}}
	a.logUploadsBanner(api.Extensions{Uploads: buildUploads(cfg, a.pool, a.logger)})
	line := buf.String()
	if !strings.Contains(line, "file attachments: ON") {
		t.Fatalf("banner = %q", line)
	}
	for _, secret := range []string{env[envS3SecretKey], env[envUploadSigningKey], env[envS3AccessKey]} {
		if strings.Contains(line, secret) {
			t.Errorf("the banner prints a credential (%q): %s", secret, line)
		}
	}
}

// TestTheBootCheckWarnsWhenNothingExpiresTheUploads: a bucket with no rule
// expiring uploads/ grows for ever (an expired link leaves its file behind),
// and one with no rule aborting incomplete uploads keeps a killed upload's
// parts — the boot log says each; a key that may not read the lifecycle says
// THAT, rather than claiming either answer.
func TestTheBootCheckWarnsWhenNothingExpiresTheUploads(t *testing.T) {
	expire := "NO lifecycle rule expiring uploads/"
	abort := "NO lifecycle rule aborting incomplete multipart uploads"
	for name, tc := range map[string]struct {
		cov     uploads.LifecycleCoverage
		err     error
		want    []string
		wantNot []string
	}{
		"no rule":     {uploads.LifecycleCoverage{}, nil, []string{expire, abort}, nil},
		"expiry only": {uploads.LifecycleCoverage{Expire: 1}, nil, []string{abort}, []string{expire}},
		"abort only":  {uploads.LifecycleCoverage{AbortIncomplete: 1}, nil, []string{expire}, []string{abort}},
		"both":        {uploads.LifecycleCoverage{Expire: 1, AbortIncomplete: 1}, nil, []string{"expires uploads/ objects (1 rule(s)) and aborts incomplete uploads (1 rule(s))"}, []string{expire, abort}},
		"unreadable":  {uploads.LifecycleCoverage{}, uploads.ErrLifecycleUnreadable, []string{"could NOT be read with this key"}, []string{expire, abort}},
	} {
		var buf bytes.Buffer
		logUploadBucketCheck(context.Background(), &uploadstest.Objects{Coverage: tc.cov, RulesErr: tc.err}, false, log.New(&buf, "", 0))
		for _, w := range tc.want {
			if !strings.Contains(buf.String(), w) {
				t.Errorf("%s: logged %q; want %q", name, buf.String(), w)
			}
		}
		for _, w := range tc.wantNot {
			if strings.Contains(buf.String(), w) {
				t.Errorf("%s: logged %q, which it should not", name, w)
			}
		}
	}
}

// TestTheBootCheckWarnsWhenARuleExpiresPagesFiles: with shareable pages on, a
// lifecycle rule that would expire objects under pages/ (Coverage counts a
// rule with no prefix too) is a WARNING naming the prefix; with pages off it
// is not, and with no such rule there is none.
func TestTheBootCheckWarnsWhenARuleExpiresPagesFiles(t *testing.T) {
	warn := "expire objects under pages/"
	for name, tc := range map[string]struct {
		cov     uploads.LifecycleCoverage
		pagesOn bool
		want    bool
	}{
		"a rule, pages on":  {uploads.LifecycleCoverage{Expire: 1, AbortIncomplete: 1, PagesExpire: 1}, true, true},
		"a rule, pages off": {uploads.LifecycleCoverage{Expire: 1, AbortIncomplete: 1, PagesExpire: 1}, false, false},
		"no rule, pages on": {uploads.LifecycleCoverage{Expire: 1, AbortIncomplete: 1}, true, false},
	} {
		var buf bytes.Buffer
		logUploadBucketCheck(context.Background(), &uploadstest.Objects{Coverage: tc.cov}, tc.pagesOn, log.New(&buf, "", 0))
		if got := strings.Contains(buf.String(), warn); got != tc.want {
			t.Errorf("%s: warned=%v, want %v: %s", name, got, tc.want, buf.String())
		}
	}
}

// TestTheBootRefusesPagesWhoseStoreCannotWritePages: with shareable pages
// and attachments on, a credential that cannot write (or delete) under
// pages/ refuses the boot with a sentence naming what to grant; pages off or
// no attachments probe nothing; a credential that can is no error.
func TestTheBootRefusesPagesWhoseStoreCannotWritePages(t *testing.T) {
	svc := func(o *uploadstest.Objects) *uploads.Service {
		return &uploads.Service{Store: &uploadstest.Store{}, Objects: o, MaxBytes: 1 << 20}
	}
	if err := probePagesStore(context.Background(), true, svc(&uploadstest.Objects{})); err != nil {
		t.Fatalf("control: a credential that can: %v", err)
	}
	for name, o := range map[string]*uploadstest.Objects{
		"cannot write":  {FailPut: errors.New("AccessDenied")},
		"cannot delete": {FailDelete: errors.New("AccessDenied")},
	} {
		err := probePagesStore(context.Background(), true, svc(o))
		if err == nil || !strings.Contains(err.Error(), "pages/*") || !strings.Contains(err.Error(), envPages) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if err := probePagesStore(context.Background(), false, svc(&uploadstest.Objects{FailPut: errors.New("AccessDenied")})); err != nil {
		t.Errorf("pages off probed: %v", err)
	}
	if err := probePagesStore(context.Background(), true, nil); err != nil {
		t.Errorf("no attachments probed: %v", err)
	}
}

// TestTheBootRefusesARuleThatExpiresContentMedia: with plugins and
// attachments on, a lifecycle rule READ from the bucket that would expire
// objects under plugin-content/ (Coverage counts a rule with no prefix too)
// REFUSES the boot, naming the prefix and the fix — such a rule is what
// deleted every medium of a set bound more than 8 days before its posts.
// Plugins off or no attachments check nothing; a clean bucket is no error.
func TestTheBootRefusesARuleThatExpiresContentMedia(t *testing.T) {
	quiet := log.New(io.Discard, "", 0)
	if err := checkContentMediaStore(context.Background(), true, contentSvc(&uploadstest.Objects{Coverage: uploads.LifecycleCoverage{Expire: 1}}), quiet); err != nil {
		t.Fatalf("control: an uploads/ rule only, a credential that can: %v", err)
	}
	err := checkContentMediaStore(context.Background(), true, contentSvc(&uploadstest.Objects{Coverage: uploads.LifecycleCoverage{Expire: 1, ContentExpire: 2}}), quiet)
	if err == nil || !strings.Contains(err.Error(), "2 lifecycle rule(s)") || !strings.Contains(err.Error(), "expire objects under plugin-content/") ||
		!strings.Contains(err.Error(), "Narrow the rule to uploads/") {
		t.Errorf("a rule expiring plugin-content/: %v; want the boot refused naming it", err)
	}
	bad := &uploadstest.Objects{Coverage: uploads.LifecycleCoverage{ContentExpire: 1}, FailPut: errors.New("AccessDenied")}
	if err := checkContentMediaStore(context.Background(), false, contentSvc(bad), quiet); err != nil {
		t.Errorf("plugins off checked: %v", err)
	}
	if err := checkContentMediaStore(context.Background(), true, nil, quiet); err != nil {
		t.Errorf("no attachments checked: %v", err)
	}
}

// TestAStoreProblemAtBootIsAWarningNotARefusal: content sets are on whenever
// plugins are, so a bucket that does not answer, a lifecycle the key may not
// read, or a key that cannot write or delete under plugin-content/ must BOOT
// (the uploads contract: a store problem turns a feature off, never the
// server) — with a WARNING naming what is wrong and the grant to add. CI's
// e2e fixture points at a store that refuses connections, and the earlier
// refusal took that server down.
func TestAStoreProblemAtBootIsAWarningNotARefusal(t *testing.T) {
	refused := errors.New(`dial tcp 127.0.0.1:18572: connect: connection refused`)
	for name, tc := range map[string]struct {
		o    *uploadstest.Objects
		want []string
	}{
		"unreachable": {&uploadstest.Objects{RulesErr: refused, FailPut: refused, FailDelete: refused},
			[]string{"lifecycle could not be read at boot", "UNKNOWN", "plugin-content/"}},
		"lifecycle unreadable": {&uploadstest.Objects{RulesErr: uploads.ErrLifecycleUnreadable},
			[]string{"UNKNOWN", "plugin-content/"}},
		"cannot write": {&uploadstest.Objects{FailPut: errors.New("AccessDenied")},
			[]string{"could not write and delete there at boot", "arn:aws:s3:::<bucket>/plugin-content/*"}},
		"cannot delete": {&uploadstest.Objects{FailDelete: errors.New("AccessDenied")},
			[]string{"could not write and delete there at boot", "arn:aws:s3:::<bucket>/plugin-content/*"}},
	} {
		var buf bytes.Buffer
		if err := checkContentMediaStore(context.Background(), true, contentSvc(tc.o), log.New(&buf, "", 0)); err != nil {
			t.Errorf("%s: the boot was refused: %v", name, err)
		}
		for _, w := range tc.want {
			if !strings.Contains(buf.String(), w) {
				t.Errorf("%s: logged %q; want %q", name, buf.String(), w)
			}
		}
		if !strings.Contains(buf.String(), "WARNING") {
			t.Errorf("%s: nothing logged as a WARNING: %q", name, buf.String())
		}
	}
	// the control: a clean bucket logs nothing at all
	var buf bytes.Buffer
	if err := checkContentMediaStore(context.Background(), true, contentSvc(&uploadstest.Objects{}), log.New(&buf, "", 0)); err != nil || buf.Len() != 0 {
		t.Errorf("a clean bucket: %v, logged %q", err, buf.String())
	}
}

func contentSvc(o *uploadstest.Objects) *uploads.Service {
	return &uploads.Service{Store: &uploadstest.Store{}, Objects: o, MaxBytes: 1 << 20}
}
