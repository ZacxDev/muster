package officership

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// hub is GitHub over HTTP with some pull requests, in both its languages.
type hub struct {
	*httptest.Server
	asked  []string     // "graphql 25", "edits", "GET /path", with " 304" when free
	long   map[int]bool // has more comments than one answer holds
	poison map[int]bool // any question about it is a 502
	wordy  map[int]int  // bytes more its answer has
	limit  func(w http.ResponseWriter) bool
	text   string
}

const lookNode = `{"number":%d,"state":"OPEN","merged":false,"isDraft":%[2]v,"title":"T%[1]d","headRefOid":"sha%[1]d","headRefName":"b%[1]d","mergeable":"CONFLICTING","baseRefName":"main",
	"headRepository":{"nameWithOwner":"o/r"},"baseRepository":{"nameWithOwner":"o/r"},
	"timelineItems":{"pageInfo":{"hasNextPage":false},"nodes":[{"id":"E%[1]d","deletedCommentAuthor":{"login":"O"}},{"id":"X","deletedCommentAuthor":{"login":"other"}}]},
	"comments":{"pageInfo":{"hasNextPage":%[3]v},"nodes":[{"id":"C%[1]d","databaseId":1,"lastEditedAt":"2000-01-01","body":"now","author":{"__typename":"User","login":"u"}},{"id":"B","databaseId":2,"lastEditedAt":"2000-01-01","body":"bot","author":{"__typename":"Bot","login":"b"}}]},
	"reviews":{"pageInfo":{"hasNextPage":false},"nodes":[{"id":"R%[1]d","databaseId":3,"lastEditedAt":null,"body":"","author":{"__typename":"User","login":"u"},"comments":{"pageInfo":{"hasNextPage":false},"nodes":[{"id":"L%[1]d","databaseId":4,"lastEditedAt":null,"body":"/hold","author":null}]}}]}}`

func newHub(t *testing.T) (*hub, *REST) {
	h := &hub{long: map[int]bool{}, wordy: map[int]int{}, poison: map[int]bool{}, text: "v1"}
	alias := regexp.MustCompile(`p(\d+): pullRequest`)
	h.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if h.limit != nil && h.limit(w) {
			h.asked = append(h.asked, "refused")
			return
		}
		b, _ := io.ReadAll(r.Body)
		q := string(b)
		switch {
		case strings.HasSuffix(r.URL.Path, "/graphql") && alias.MatchString(q):
			var out []string
			ms := alias.FindAllStringSubmatch(q, -1)
			h.asked = append(h.asked, "graphql "+strconv.Itoa(len(ms)))
			for _, m := range ms {
				n, _ := strconv.Atoi(m[1])
				if h.poison[n] {
					w.WriteHeader(http.StatusBadGateway)
					return
				}
				if n == 404 {
					out = append(out, `"p404":null`)
					continue
				}
				out = append(out, `"p`+m[1]+`":`+strings.Repeat(" ", h.wordy[n])+fmt.Sprintf(lookNode, n, n == 9, h.long[n]))
			}
			_, _ = io.WriteString(w, `{"data":{"repository":{`+strings.Join(out, ",")+`}}}`)
		case strings.Contains(q, "userContentEdits"):
			h.asked = append(h.asked, "edits")
			var out []string
			for _, m := range regexp.MustCompile(`"(C\d+)"`).FindAllStringSubmatch(q, -1) {
				was := "a typo"
				if m[1] == "C1" {
					was = "/hold"
				}
				out = append(out, `{"id":"`+m[1]+`","userContentEdits":{"nodes":[{"diff":"`+was+`"}]}}`)
			}
			_, _ = io.WriteString(w, `{"data":{"nodes":[`+strings.Join(out, ",")+`]}}`)
		case strings.HasSuffix(r.URL.Path, "/graphql"):
			h.asked = append(h.asked, "trail")
			_, _ = io.WriteString(w, `{"data":{"repository":{"pullRequest":{}}}}`)
		default:
			etag := `"` + h.text + `"`
			w.Header().Set("ETag", etag)
			if r.Header.Get("If-None-Match") == etag {
				h.asked = append(h.asked, "GET "+r.URL.Path+" 304")
				w.WriteHeader(http.StatusNotModified)
				return
			}
			h.asked = append(h.asked, "GET "+r.URL.Path)
			switch {
			case strings.HasSuffix(r.URL.Path, "/comments"), strings.HasSuffix(r.URL.Path, "/reviews"):
				_, _ = io.WriteString(w, `[]`)
			case strings.Contains(r.URL.Path, "/pulls/404"), strings.Contains(r.URL.Path, "/pulls/13"):
				w.WriteHeader(http.StatusNotFound)
			default:
				_, _ = io.WriteString(w, `{"number":`+r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]+`,"state":"open","title":"`+h.text+`"}`)
			}
		}
	}))
	t.Cleanup(h.Close)
	return h, &REST{Base: h.URL, Repo: "o/r", Token: func(context.Context) (string, error) { return "t", nil }, Thrift: &Thrift{}}
}

func upTo(n int) (out []int) {
	for i := range n {
		out = append(out, i+1)
	}
	return out
}

// TestFiftyPullRequestsAreTwoQuestions, and one about the edits, asked once.
func TestFiftyPullRequestsAreTwoQuestions(t *testing.T) {
	h, g := newHub(t)
	got := g.Looks(context.Background(), upTo(50))
	if !slices.Equal(h.asked, []string{"graphql 25", "graphql 25", "edits"}) {
		t.Fatalf("asked %v", h.asked)
	}
	no := false
	want := Look{PR: PR{Number: 1, State: "open", Title: "T1", HeadSHA: "sha1", HeadRef: "b1", BaseRef: "main", HeadRepo: "o/r", BaseRepo: "o/r", Mergeable: &no},
		Comments: []Comment{{Key: "/issues/1/comments/1", Author: "u", AuthorType: "User", Body: "now"}, {Key: "/issues/1/comments/2", Author: "b", AuthorType: "Bot", Body: "bot"},
			{Key: "/pulls/1/reviews/3", Author: "u", AuthorType: "User"}, {Key: "/pulls/1/comments/4", Body: "/hold"}},
		Trail: CommentTrail{Deleted: []string{"E1"}, EditedHolds: []string{"/issues/1/comments/1"}}}
	if !reflect.DeepEqual(got[1], want) {
		a, _ := json.Marshal(got[1])
		b, _ := json.Marshal(want)
		t.Errorf("got  %s\nwant %s", a, b)
	}
	if len(got) != 50 || !got[9].PR.Draft || got[50].Err != nil || len(got[50].Trail.EditedHolds) != 0 {
		t.Errorf("%d answers, #9 %+v, #50 %+v", len(got), got[9], got[50])
	}
	h.asked = nil
	g.Looks(context.Background(), upTo(50))
	if !slices.Equal(h.asked, []string{"graphql 25", "graphql 25"}) {
		t.Fatalf("the second time it asked %v", h.asked)
	}
}

// TestOneBadPullRequestSpoilsNoOther: found by halves, within a bound.
func TestOneBadPullRequestSpoilsNoOther(t *testing.T) {
	h, g := newHub(t)
	h.poison[13], h.poison[3] = true, true
	got := g.Looks(context.Background(), append(upTo(25), 404))
	for n, l := range got {
		if bad := n == 13 || n == 3 || n == 404; bad != (l.Err != nil) {
			t.Errorf("#%d: %v", n, l.Err)
		}
	}
	if len(got) != 26 || len(h.asked) > looksExtra+5 {
		t.Errorf("%d answers for %d questions", len(got), len(h.asked))
	}
	// GitHub not there at all: not asked over and over.
	h.Close()
	h.asked = nil
	at := time.Now()
	if got := g.Looks(context.Background(), upTo(50)); len(got) != 50 || got[7].Err == nil || time.Since(at) > 5*time.Second {
		t.Fatalf("%d answers in %s", len(got), time.Since(at))
	}
}

// TestAnAnswerTooLongToReadIsAskedInParts: many words on three pull requests
// stop none of the others, nor themselves.
func TestAnAnswerTooLongToReadIsAskedInParts(t *testing.T) {
	h, g := newHub(t)
	h.wordy[2], h.wordy[3], h.wordy[20] = maxGitHubBody/2, maxGitHubBody/2, maxGitHubBody // #20 is too long by itself
	for n, l := range g.Looks(context.Background(), upTo(25)) {
		if l.Err != nil {
			t.Errorf("#%d: %v", n, l.Err)
		}
	}
}

// TestALongPullRequestIsReadPageByPage.
func TestALongPullRequestIsReadPageByPage(t *testing.T) {
	h, g := newHub(t)
	h.long[2] = true
	got := g.Looks(context.Background(), upTo(3))
	if got[2].Err != nil || got[2].PR.Title != "v1" || !slices.Contains(h.asked, "GET /repos/o/r/issues/2/comments") || slices.Contains(h.asked, "GET /repos/o/r/issues/1/comments") {
		t.Fatalf("%+v; asked %v", got[2], h.asked)
	}
}

// TestAnAnswerThatHasNotChangedIsFree, and one that has is read.
func TestAnAnswerThatHasNotChangedIsFree(t *testing.T) {
	h, g := newHub(t)
	read := func() string {
		pr, err := g.PR(context.Background(), 5)
		if err != nil {
			t.Fatal(err)
		}
		return pr.Title
	}
	if a, b := read(), read(); a != "v1" || b != "v1" || !slices.Equal(h.asked, []string{"GET /repos/o/r/pulls/5", "GET /repos/o/r/pulls/5 304"}) {
		t.Fatalf("%q %q: %v", a, b, h.asked)
	}
	h.text = "v2"
	if got := read(); got != "v2" {
		t.Fatalf("read %q after it changed", got)
	}
	// Without a memory every question is asked, as before.
	g.Thrift = nil
	h.asked = nil
	read()
	if !slices.Equal(h.asked, []string{"GET /repos/o/r/pulls/5"}) {
		t.Fatalf("%v", h.asked)
	}
}

// TestWhatIsRememberedIsBounded.
func TestWhatIsRememberedIsBounded(t *testing.T) {
	th := &Thrift{}
	r := &http.Response{StatusCode: 200, Header: http.Header{"Etag": {"x"}}}
	big := make([]byte, answerBytes)
	for i := range 100 {
		th.after(fmt.Sprint(i), r, big)
	}
	th.after("huge", r, make([]byte, answerBytes+1))
	if th.size > thriftBytes || len(th.answers) != thriftBytes/answerBytes || th.answers["99"] == nil || th.answers["huge"] != nil {
		t.Fatalf("%d bytes in %d answers", th.size, len(th.answers))
	}
}

// TestItStopsAskingWhenToldTo: until the time GitHub names, then goes on.
func TestItStopsAskingWhenToldTo(t *testing.T) {
	now := time.Unix(1_000_000, 0)
	for name, x := range map[string]struct {
		header map[string]string
		code   int
		body   string
		wait   time.Duration
	}{
		"a wait it names":       {map[string]string{"Retry-After": "90"}, 403, "", 90 * time.Second},
		"the hour is used up":   {map[string]string{"X-RateLimit-Remaining": "0", "X-RateLimit-Reset": fmt.Sprint(now.Add(20 * time.Minute).Unix())}, 403, "", 20 * time.Minute},
		"it does not say":       {nil, 429, "", time.Minute},
		"only in words":         {nil, 403, "You have exceeded a secondary rate limit", time.Minute},
		"another kind of a 403": {nil, 403, "Resource not accessible by integration", 0},
	} {
		t.Run(name, func(t *testing.T) {
			h, g := newHub(t)
			at := now
			g.Thrift.Now = func() time.Time { return at }
			h.limit = func(w http.ResponseWriter) bool {
				for k, v := range x.header {
					w.Header().Set(k, v)
				}
				w.WriteHeader(x.code)
				_, _ = io.WriteString(w, x.body)
				return true
			}
			if _, err := g.PR(context.Background(), 5); err == nil {
				t.Fatal("control")
			}
			h.limit = nil
			h.asked = nil
			if x.wait == 0 {
				if _, err := g.PR(context.Background(), 5); err != nil {
					t.Fatalf("it rests: %v", err)
				}
				return
			}
			at = now.Add(x.wait - time.Second)
			if _, err := g.PR(context.Background(), 5); !errors.Is(err, ErrResting) || len(h.asked) != 0 {
				t.Fatalf("%v; asked %v", err, h.asked)
			}
			if got := g.Looks(context.Background(), upTo(50)); !errors.Is(got[9].Err, ErrResting) || len(h.asked) != 0 {
				t.Fatalf("%v; asked %v", got[9].Err, h.asked)
			}
			at = now.Add(x.wait)
			if _, err := g.PR(context.Background(), 5); err != nil {
				t.Fatalf("after the wait: %v", err)
			}
		})
	}
}

// TestWhatIsLeftIsCounted from every answer, the free ones too.
func TestWhatIsLeftIsCounted(t *testing.T) {
	h, g := newHub(t)
	left := 4000
	h.limit = func(w http.ResponseWriter) bool {
		left--
		for k, v := range map[string]string{"Resource": "core", "Limit": "5000", "Remaining": strconv.Itoa(left), "Reset": "1000"} {
			w.Header().Set("X-RateLimit-"+k, v)
		}
		return false
	}
	_, _ = g.PR(context.Background(), 5)
	_, _ = g.PR(context.Background(), 5)
	if got := g.Allowances(); len(got) != 1 || got[0] != (Allowance{"core", 5000, 3998, time.Unix(1000, 0)}) {
		t.Fatalf("%+v", got)
	}
}
