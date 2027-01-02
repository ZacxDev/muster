package officership

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// READING MANY PULL REQUESTS OFTEN, within what GitHub allows an App in an hour:
// 5000 requests, and 5000 points of GraphQL. Two things keep it small.
//
//   - Looks asks for every waiting pull request, its comments, reviews and
//     deletions in one question: 25 of them for 13 points.
//   - Thrift remembers answers by their ETag and asks "has it changed?". An
//     answer that has not (304) is free.
//
// And Thrift counts what is left, so the caller can slow down in time, and stops
// asking at all once GitHub says to wait.

// Allowance is what is left of one of GitHub's hourly limits.
type Allowance struct {
	Name        string // core, graphql
	Limit, Left int
	Reset       time.Time
}

// ErrResting: GitHub said to wait, so it was not asked.
var ErrResting = errors.New("GitHub's limit is reached: not asking until it allows it again")

// Thrift is a REST client's memory of answers and limits. Safe for concurrent
// use.
type Thrift struct {
	Now func() time.Time // nil: time.Now

	mu      sync.Mutex
	answers map[string]*remembered
	size    int
	tick    int
	left    map[string]Allowance
	rest    time.Time
	held    map[string]bool // an edited comment, at one edit, to whether it ever held
}

type remembered struct {
	etag string
	body []byte
	used int
}

const (
	// thriftBytes is how much is remembered, answerBytes the longest answer that
	// is.
	thriftBytes = 32 << 20
	answerBytes = 1 << 20
	// restDefault is how long to wait when GitHub does not say.
	restDefault = time.Minute
)

func (t *Thrift) now() time.Time {
	if t.Now != nil {
		return t.Now()
	}
	return time.Now()
}

// before is ErrResting, or the ETag to ask with, "" for none.
func (t *Thrift) before(key string) (string, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.now().Before(t.rest) {
		return "", ErrResting
	}
	if a := t.answers[key]; a != nil {
		return a.etag, nil
	}
	return "", nil
}

// after takes up an answer: what is left, whether to rest, and its body. It
// answers the body to read, the remembered one for a 304.
func (t *Thrift) after(key string, r *http.Response, body []byte) []byte {
	t.mu.Lock()
	defer t.mu.Unlock()
	num := func(h string) int { n, _ := strconv.Atoi(r.Header.Get(h)); return n }
	if limit, name := num("X-RateLimit-Limit"), r.Header.Get("X-RateLimit-Resource"); limit > 0 && name != "" {
		if t.left == nil {
			t.left = map[string]Allowance{}
		}
		t.left[name] = Allowance{Name: name, Limit: limit, Left: num("X-RateLimit-Remaining"), Reset: time.Unix(int64(num("X-RateLimit-Reset")), 0)}
	}
	switch r.StatusCode {
	case http.StatusForbidden, http.StatusTooManyRequests:
		until := time.Time{}
		if s := num("Retry-After"); s > 0 {
			until = t.now().Add(time.Duration(s) * time.Second)
		} else if r.Header.Get("X-RateLimit-Remaining") == "0" {
			until = time.Unix(int64(num("X-RateLimit-Reset")), 0)
		} else if r.StatusCode == http.StatusTooManyRequests || strings.Contains(string(body), "rate limit") {
			until = t.now().Add(restDefault)
		}
		if until.After(t.rest) {
			t.rest = until
		}
	case http.StatusNotModified:
		if a := t.answers[key]; a != nil {
			t.tick++
			a.used = t.tick
			return a.body
		}
	case http.StatusOK:
		etag := r.Header.Get("ETag")
		if key == "" || etag == "" || len(body) > answerBytes {
			break
		}
		if t.answers == nil {
			t.answers = map[string]*remembered{}
		}
		if old := t.answers[key]; old != nil {
			t.size -= len(old.body)
		}
		t.tick++
		t.answers[key] = &remembered{etag: etag, body: body, used: t.tick}
		for t.size += len(body); t.size > thriftBytes; {
			oldest := ""
			for k, a := range t.answers {
				if oldest == "" || a.used < t.answers[oldest].used {
					oldest = k
				}
			}
			t.size -= len(t.answers[oldest].body)
			delete(t.answers, oldest)
		}
	}
	return body
}

// Allowances is what is left of each limit GitHub has told of.
func (g *REST) Allowances() []Allowance {
	if g.Thrift == nil {
		return nil
	}
	g.Thrift.mu.Lock()
	defer g.Thrift.mu.Unlock()
	return slices.Collect(maps.Values(g.Thrift.left))
}

// Look is a pull request as it is now, with its comments and what became of
// them, or why it could not be read.
type Look struct {
	PR       PR
	Comments []Comment
	Trail    CommentTrail
	Err      error
}

const (
	// looksAtOnce is how many pull requests one question is about.
	looksAtOnce = 25
	// looksExtra is how many more questions may be asked to find the ones that
	// spoil an answer.
	looksExtra = 40
)

const lookFragment = ` fragment talk on Comment { id lastEditedAt body author { __typename login } }
fragment look on PullRequest { number state merged isDraft title headRefOid headRefName mergeable baseRefName headRepository { nameWithOwner } baseRepository { nameWithOwner }
	timelineItems(itemTypes: [COMMENT_DELETED_EVENT], first: 100) { pageInfo { hasNextPage } nodes { ... on CommentDeletedEvent { id deletedCommentAuthor { login } } } }
	comments(first: 100) { pageInfo { hasNextPage } nodes { databaseId ...talk } }
	reviews(first: 50) { pageInfo { hasNextPage } nodes { databaseId ...talk comments(first: 50) { pageInfo { hasNextPage } nodes { databaseId ...talk } } } } }`

type lookComment struct {
	Node   string  `json:"id"`
	ID     int64   `json:"databaseId"`
	Edited *string `json:"lastEditedAt"`
	Body   string  `json:"body"`
	Author *struct {
		Type  string `json:"__typename"`
		Login string `json:"login"`
	} `json:"author"`
}

type lookPage struct {
	More bool `json:"hasNextPage"`
}

type lookPR struct {
	Number    int    `json:"number"`
	State     string `json:"state"`
	Merged    bool   `json:"merged"`
	Draft     bool   `json:"isDraft"`
	Title     string `json:"title"`
	HeadSHA   string `json:"headRefOid"`
	HeadRef   string `json:"headRefName"`
	Mergeable string `json:"mergeable"`
	BaseRef   string `json:"baseRefName"`
	HeadRepo  *struct {
		Name string `json:"nameWithOwner"`
	} `json:"headRepository"`
	BaseRepo *struct {
		Name string `json:"nameWithOwner"`
	} `json:"baseRepository"`
	Gone struct {
		Page  lookPage `json:"pageInfo"`
		Nodes []struct {
			ID     string `json:"id"`
			Author *struct {
				Login string `json:"login"`
			} `json:"deletedCommentAuthor"`
		} `json:"nodes"`
	} `json:"timelineItems"`
	Talk struct {
		Page  lookPage      `json:"pageInfo"`
		Nodes []lookComment `json:"nodes"`
	} `json:"comments"`
	Said struct {
		Page  lookPage `json:"pageInfo"`
		Nodes []struct {
			lookComment
			Comments struct {
				Page  lookPage      `json:"pageInfo"`
				Nodes []lookComment `json:"nodes"`
			} `json:"comments"`
		} `json:"nodes"`
	} `json:"reviews"`
}

// Looks reads pull requests ns. Every one has an answer; one that cannot be read
// has its own Err, and spoils no other's.
func (g *REST) Looks(ctx context.Context, ns []int) map[int]Look {
	out := map[int]Look{}
	edited := map[int]map[string]editedComment{}
	extra := looksExtra
	var ask func(part []int)
	ask = func(part []int) {
		got, err := g.looks(ctx, part)
		if err != nil {
			extra--
			// A question with one bad pull request in it is asked again in
			// halves. When GitHub is not there or says to wait, asking more
			// makes nothing better.
			long := errors.Is(err, ErrTooLong)
			if len(part) > 1 && extra > 0 && ctx.Err() == nil && !errors.Is(err, ErrResting) && (statusOf(err) != 0 || long) {
				ask(part[:len(part)/2])
				ask(part[len(part)/2:])
				return
			}
			if long && len(part) == 1 {
				out[part[0]] = g.look(ctx, part[0])
				return
			}
			for _, n := range part {
				out[n] = Look{Err: err}
			}
			return
		}
		for _, n := range part {
			pr := got[n]
			if pr == nil || pr.long() {
				out[n] = g.look(ctx, n) // by itself, page by page
				continue
			}
			out[n], edited[n] = pr.look(n, g.owns)
		}
	}
	for part := range slices.Chunk(ns, looksAtOnce) {
		ask(part)
	}
	all := map[string]editedComment{}
	for _, m := range edited {
		maps.Copy(all, m)
	}
	held, err := g.everHeld(ctx, all)
	for n, m := range edited {
		l := out[n]
		if len(m) > 0 && err != nil {
			l.Err = err
		}
		for id, c := range m {
			if held[id] {
				l.Trail.EditedHolds = append(l.Trail.EditedHolds, c.key)
			}
		}
		slices.Sort(l.Trail.EditedHolds)
		out[n] = l
	}
	return out
}

// looks is one question about ns. A pull request GitHub does not know is
// missing from the answer.
func (g *REST) looks(ctx context.Context, ns []int) (map[int]*lookPR, error) {
	owner, name, _ := strings.Cut(g.Repo, "/")
	var q strings.Builder
	q.WriteString("query($owner: String!, $name: String!) { repository(owner: $owner, name: $name) {")
	for _, n := range ns {
		fmt.Fprintf(&q, " p%d: pullRequest(number: %d) { ...look }", n, n)
	}
	q.WriteString(" } }" + lookFragment)
	var r struct {
		Data struct {
			Repository map[string]*lookPR `json:"repository"`
		} `json:"data"`
		Errors []struct {
			Message string `json:"message"`
		} `json:"errors"`
	}
	if err := g.doURL(ctx, http.MethodPost, g.graphqlURL(), "", map[string]any{"query": q.String(), "variables": map[string]any{"owner": owner, "name": name}}, &r, "looking at pull requests"); err != nil {
		return nil, err
	}
	if r.Data.Repository == nil {
		msg := "no repository"
		if len(r.Errors) > 0 {
			msg = r.Errors[0].Message
		}
		// Like an answer of 502: smaller questions may do.
		return nil, &httpError{status: http.StatusBadGateway, body: msg, op: "looking at pull requests"}
	}
	out := map[int]*lookPR{}
	for _, n := range ns {
		if pr := r.Data.Repository["p"+strconv.Itoa(n)]; pr != nil && pr.Number == n {
			out[n] = pr
		}
	}
	return out, nil
}

// long reports whether pr has more than one answer holds.
func (p *lookPR) long() bool {
	if p.Gone.Page.More || p.Talk.Page.More || p.Said.Page.More {
		return true
	}
	for _, v := range p.Said.Nodes {
		if v.Comments.Page.More {
			return true
		}
	}
	return false
}

func (p *lookPR) look(n int, owns func(login string) bool) (Look, map[string]editedComment) {
	l := Look{PR: PR{Number: n, State: "closed", Draft: p.Draft, Merged: p.Merged, HeadRef: p.HeadRef, HeadSHA: p.HeadSHA, BaseRef: p.BaseRef, Title: p.Title}}
	if p.State == "OPEN" {
		l.PR.State = "open"
	}
	if p.HeadRepo != nil {
		l.PR.HeadRepo = p.HeadRepo.Name
	}
	if p.BaseRepo != nil {
		l.PR.BaseRepo = p.BaseRepo.Name
	}
	if ok := p.Mergeable == "MERGEABLE"; ok || p.Mergeable == "CONFLICTING" {
		l.PR.Mergeable = &ok
	}
	edited := map[string]editedComment{}
	add := func(kind string, c lookComment) {
		x := Comment{Key: fmt.Sprintf(kind, n) + "/" + strconv.FormatInt(c.ID, 10), Body: c.Body}
		if c.Author != nil {
			x.Author, x.AuthorType = c.Author.Login, c.Author.Type
		}
		l.Comments = append(l.Comments, x)
		if c.Edited != nil && c.Node != "" && x.AuthorType != "Bot" {
			edited[c.Node] = editedComment{key: x.Key, at: *c.Edited}
		}
	}
	for _, c := range p.Talk.Nodes {
		add("/issues/%d/comments", c)
	}
	for _, v := range p.Said.Nodes {
		add("/pulls/%d/reviews", v.lookComment)
		for _, c := range v.Comments.Nodes {
			add("/pulls/%d/comments", c)
		}
	}
	for _, e := range p.Gone.Nodes {
		if e.ID != "" && (e.Author == nil || owns(e.Author.Login)) {
			l.Trail.Deleted = append(l.Trail.Deleted, e.ID)
		}
	}
	return l, edited
}

// look is one pull request by the calls that read any number of comments. 🔴 The
// trail before the comments: one deleted between the two is then missing from
// the second, and told by the next look.
func (g *REST) look(ctx context.Context, n int) (l Look) {
	if l.PR, l.Err = g.PR(ctx, n); l.Err != nil {
		return l
	}
	if l.Trail, l.Err = g.CommentTrail(ctx, n); l.Err != nil {
		return l
	}
	l.Comments, l.Err = g.PRComments(ctx, n)
	return l
}

type editedComment struct {
	key string // Comment.Key
	at  string // when it was last edited
}

// everHeld is which edited comments (by node id) held in some version of their
// text. What a comment said up to one edit does not change, so it is asked once.
func (g *REST) everHeld(ctx context.Context, cs map[string]editedComment) (map[string]bool, error) {
	out := map[string]bool{}
	var ask []string
	for id, c := range cs {
		if g.Thrift != nil {
			g.Thrift.mu.Lock()
			held, known := g.Thrift.held[id+" "+c.at]
			g.Thrift.mu.Unlock()
			if known {
				out[id] = held
				continue
			}
		}
		ask = append(ask, id)
	}
	slices.Sort(ask)
	got, err := g.editedHolds(ctx, ask)
	if err != nil {
		return nil, err
	}
	for _, id := range ask {
		out[id] = got[id]
	}
	if g.Thrift != nil && len(ask) > 0 {
		g.Thrift.mu.Lock()
		defer g.Thrift.mu.Unlock()
		if g.Thrift.held == nil || len(g.Thrift.held) > 10_000 {
			g.Thrift.held = map[string]bool{}
		}
		for _, id := range ask {
			g.Thrift.held[id+" "+cs[id].at] = got[id]
		}
	}
	return out, nil
}
