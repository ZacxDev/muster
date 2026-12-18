package plugins

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

// answer builds a PostMetricAnswer from a JSON body, as the answer route
// decodes it.
func answer(t *testing.T, body string) PostMetricAnswer {
	t.Helper()
	var a PostMetricAnswer
	if err := json.Unmarshal([]byte(body), &a); err != nil {
		t.Fatalf("decode %s: %v", body, err)
	}
	return a
}

var pmNow = time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC)

// TestAMeasuredAnswerStoresEveryKeyNullWhereNotReported: the stored counters
// are the WHOLE closed key set, the reported values as given (a reported 0
// stays 0) and null for every key the plugin did not report — never 0. The
// pinned string is literal, not derived from PostMetricCounterKeys.
func TestAMeasuredAnswerStoresEveryKeyNullWhereNotReported(t *testing.T) {
	v, err := ValidatePostMetricAnswer(answer(t, `{"status":"measured","counters":{"reach":167,"likes":0,"views":null},"source":"graph_insights"}`), pmNow)
	if err != nil {
		t.Fatalf("a valid answer: %v", err)
	}
	const want = `{"comments":null,"interactions":null,"likes":0,"reach":167,"replies":null,"saves":null,"shares":null,"views":null}`
	if string(v.counters) != want {
		t.Fatalf("stored counters\n%s\nwant\n%s", v.counters, want)
	}
	if v.state != PostMetricAnswered || v.observedAt == nil || !v.observedAt.Equal(pmNow) || v.source == nil || *v.source != "graph_insights" {
		t.Fatalf("answer = state %q observed %v source %v; want answered at now from graph_insights", v.state, v.observedAt, v.source)
	}
}

// TestAnUnavailableAnswerCarriesNoCounters is the NEGATIVE CONTROL's guard: a
// plugin that cannot read the post answers unavailable, and an unavailable
// answer with any counter — zeros included — is refused, so a lost post can
// never be stored as zeros. The plain unavailable answer is the control.
func TestAnUnavailableAnswerCarriesNoCounters(t *testing.T) {
	v, err := ValidatePostMetricAnswer(answer(t, `{"status":"unavailable","detail":"no such media"}`), pmNow)
	if err != nil || v.state != PostMetricUnavailable || v.counters != nil || v.observedAt != nil || v.detail != "no such media" {
		t.Fatalf("CONTROL: a plain unavailable answer: %+v, %v", v, err)
	}
	// All-null counters say nothing, so they are not refused.
	if _, err := ValidatePostMetricAnswer(answer(t, `{"status":"unavailable","counters":{"likes":null}}`), pmNow); err != nil {
		t.Fatalf("an unavailable answer with only nulls: %v", err)
	}
	for _, body := range []string{
		`{"status":"unavailable","counters":{"likes":0,"reach":0}}`,
		`{"status":"unavailable","counters":{"reach":12}}`,
	} {
		_, err := ValidatePostMetricAnswer(answer(t, body), pmNow)
		if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "an unavailable answer carries no counters") {
			t.Errorf("%s: %v; want the no-counters refusal", body, err)
		}
	}
}

// TestAMeasuredAnswerReportsAtLeastOneNumber: measured with nothing in it is
// not a measurement (it is unavailable), so it is refused.
func TestAMeasuredAnswerReportsAtLeastOneNumber(t *testing.T) {
	for _, body := range []string{`{"status":"measured"}`, `{"status":"measured","counters":{"likes":null,"reach":null}}`} {
		_, err := ValidatePostMetricAnswer(answer(t, body), pmNow)
		if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "reports at least one counter") {
			t.Errorf("%s: %v; want the at-least-one refusal", body, err)
		}
	}
}

// TestACounterIsANonNegativeIntegerOfTheClosedSet: an unknown key, a
// negative, a fraction, an exponent, a string and an object are each refused
// with their own message; the one-key control passes.
func TestACounterIsANonNegativeIntegerOfTheClosedSet(t *testing.T) {
	if _, err := ValidatePostMetricAnswer(answer(t, `{"status":"measured","counters":{"saves":3}}`), pmNow); err != nil {
		t.Fatalf("CONTROL: one integer counter: %v", err)
	}
	for body, want := range map[string]string{
		`{"status":"measured","counters":{"impressions":3}}`: `counters has "impressions"`,
		`{"status":"measured","counters":{"likes":-1}}`:      "counters.likes is a non-negative integer",
		`{"status":"measured","counters":{"likes":1.5}}`:     "counters.likes is a non-negative integer",
		`{"status":"measured","counters":{"likes":1e3}}`:     "counters.likes is a non-negative integer",
		`{"status":"measured","counters":{"likes":"4"}}`:     "counters.likes is a non-negative integer",
		`{"status":"measured","counters":{"likes":{}}}`:      "counters.likes is a non-negative integer",
	} {
		_, err := ValidatePostMetricAnswer(answer(t, body), pmNow)
		if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v; want %q", body, err, want)
		}
	}
}

// TestObservedAtIsWithinTheAnswersMinutes: a plugin may say when it read the
// counters, but only within the lease's minutes before now and a small skew
// after — so a read made at +7d cannot be reported as made at its due time.
// Boundaries measured on both sides of each bound.
func TestObservedAtIsWithinTheAnswersMinutes(t *testing.T) {
	at := func(d time.Duration) string {
		return `{"status":"measured","counters":{"likes":1},"observed_at":"` + pmNow.Add(d).Format(time.RFC3339) + `"}`
	}
	for _, d := range []time.Duration{-PostMetricObservedMaxAge, -time.Minute, 0, PostMetricObservedSkew} {
		v, err := ValidatePostMetricAnswer(answer(t, at(d)), pmNow)
		if err != nil || !v.observedAt.Equal(pmNow.Add(d)) {
			t.Errorf("observed_at now%+v: %v, %v; want kept as given", d, v.observedAt, err)
		}
	}
	for _, d := range []time.Duration{-PostMetricObservedMaxAge - time.Second, -24 * time.Hour, PostMetricObservedSkew + time.Second} {
		_, err := ValidatePostMetricAnswer(answer(t, at(d)), pmNow)
		if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "observed_at is when you read") {
			t.Errorf("observed_at now%+v: %v; want refused", d, err)
		}
	}
	_, err := ValidatePostMetricAnswer(answer(t, `{"status":"unavailable","observed_at":"`+pmNow.Format(time.RFC3339)+`"}`), pmNow)
	if !errors.Is(err, ErrInvalid) {
		t.Errorf("observed_at on an unavailable answer: %v; want refused", err)
	}
}

// TestTheAnswersOtherFields: status, source and detail are bounded.
func TestTheAnswersOtherFields(t *testing.T) {
	for body, want := range map[string]string{
		`{"status":"found"}`:                                                    "status is measured or unavailable",
		`{"status":"unavailable","source":"Graph API"}`:                         "source is 1-64",
		`{"status":"unavailable","detail":"` + strings.Repeat("x", 1001) + `"}`: "detail is at most 1000 bytes",
	} {
		_, err := ValidatePostMetricAnswer(answer(t, body), pmNow)
		if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), want) {
			t.Errorf("%.60s: %v; want %q", body, err, want)
		}
	}
	if _, err := ValidatePostMetricAnswer(answer(t, `{"status":"unavailable","detail":"`+strings.Repeat("x", 1000)+`"}`), pmNow); err != nil {
		t.Errorf("a 1000-byte detail: %v; want kept", err)
	}
}

// TestTheScheduleIsThreeReads pins the offsets as literals; the schedule is
// a copy, so a caller cannot move it.
func TestTheScheduleIsThreeReads(t *testing.T) {
	render := func(os []PostMetricOffset) string {
		var b []string
		for _, o := range os {
			b = append(b, o.Label+"="+o.After.String())
		}
		return strings.Join(b, ",")
	}
	if got := render(PostMetricOffsets()); got != "24h=24h0m0s,72h=72h0m0s,7d=168h0m0s" {
		t.Errorf("the schedule: %s", got)
	}
	PostMetricOffsets()[0].After = time.Second
	if got := render(PostMetricOffsets()); got != "24h=24h0m0s,72h=72h0m0s,7d=168h0m0s" {
		t.Errorf("the schedule moved under a caller's write: %s", got)
	}
}

// TestAPostIDComesOnlyWithASendAndIsAnID: a draft result's post_id (what a
// post_metrics plugin reads by) is optional, comes with ok: true only, and
// is an id — never a URL or text with spaces. The plain id is the control.
func TestAPostIDComesOnlyWithASendAndIsAnID(t *testing.T) {
	for _, ok := range []DraftResult{
		{OK: true, ExternalRef: "https://social.example/p/ABC/", PostID: "17900000000000001"},
		{OK: true, ExternalRef: "https://social.example/posts/1/", PostID: "100000000000001_200000000000002"},
		{OK: true, ExternalRef: "https://social.example/p/ABC/"},
	} {
		if err := ok.Validate(); err != nil {
			t.Errorf("CONTROL %+v: %v", ok, err)
		}
	}
	for r, want := range map[DraftResult]string{
		{OK: false, PostID: "17900000000000001"}:            "post_id goes with ok: true only",
		{OK: true, PostID: "https://social.example/p/ABC/"}: "post_id is the venue's id of the post",
		{OK: true, PostID: "1790 0001"}:                     "post_id is the venue's id of the post",
		{OK: true, PostID: strings.Repeat("1", 201)}:        "post_id is the venue's id of the post",
	} {
		if err := r.Validate(); !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), want) {
			t.Errorf("%+v: %v; want %q", r, err, want)
		}
	}
}
