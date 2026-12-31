package officership

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
)

// The reads and writes only the Lander makes (internal/lander;
// docs/design/lander.md), on the same client the officers' gates use. They are
// methods of [REST] and not part of [GitHub]: no officer has them.

// WorkflowRun is one GitHub Actions run.
type WorkflowRun struct {
	ID         int64
	Path       string // the workflow file, .github/workflows/x.yml
	Event      string // push, pull_request, …
	Branch     string
	SHA        string
	Status     string // queued, in_progress, completed, …
	Conclusion string // success, failure, cancelled, … ("" until completed)
	Attempt    int
	URL        string
	CreatedAt  time.Time
}

// WorkflowJob is one job of a run's latest attempt.
type WorkflowJob struct {
	Name       string
	Status     string
	Conclusion string
	URL        string
}

// WorkflowRuns is every run of workflow file path for commit sha started by
// event, newest first. The filters are GitHub's AND checked again here: an
// answer about another commit is never returned.
func (g *REST) WorkflowRuns(ctx context.Context, path, sha, event string) ([]WorkflowRun, error) {
	var r struct {
		TotalCount int `json:"total_count"`
		Runs       []struct {
			ID         int64     `json:"id"`
			Path       string    `json:"path"`
			Event      string    `json:"event"`
			HeadBranch string    `json:"head_branch"`
			HeadSHA    string    `json:"head_sha"`
			Status     string    `json:"status"`
			Conclusion string    `json:"conclusion"`
			RunAttempt int       `json:"run_attempt"`
			HTMLURL    string    `json:"html_url"`
			CreatedAt  time.Time `json:"created_at"`
		} `json:"workflow_runs"`
	}
	q := url.Values{"head_sha": {sha}, "event": {event}, "per_page": {"100"}}
	if err := g.do(ctx, http.MethodGet, g.repoPath()+"/actions/runs?"+q.Encode(), "", nil, &r, "reading the workflow runs of "+short(sha)); err != nil {
		return nil, err
	}
	if r.TotalCount > len(r.Runs) {
		return nil, fmt.Errorf("commit %s has %d workflow runs, more than one answer lists", short(sha), r.TotalCount)
	}
	var out []WorkflowRun
	for _, x := range r.Runs {
		// GitHub writes some paths with the ref they ran from (…/ci.yml@main).
		file, _, _ := strings.Cut(x.Path, "@")
		if file != path || x.HeadSHA != sha || x.Event != event {
			continue
		}
		w := WorkflowRun{ID: x.ID, Path: file, Event: x.Event, Branch: x.HeadBranch, SHA: x.HeadSHA, Status: x.Status,
			Conclusion: x.Conclusion, Attempt: x.RunAttempt, URL: x.HTMLURL, CreatedAt: x.CreatedAt}
		at := len(out)
		for at > 0 && out[at-1].ID < w.ID {
			at--
		}
		out = append(out[:at], append([]WorkflowRun{w}, out[at:]...)...)
	}
	return out, nil
}

// RunJobs is every job of run id's latest attempt.
func (g *REST) RunJobs(ctx context.Context, id int64) ([]WorkflowJob, error) {
	var out []WorkflowJob
	for page := 1; page <= maxPages; page++ {
		var r struct {
			Jobs []struct {
				Name       string `json:"name"`
				Status     string `json:"status"`
				Conclusion string `json:"conclusion"`
				HTMLURL    string `json:"html_url"`
			} `json:"jobs"`
		}
		if err := g.do(ctx, http.MethodGet, fmt.Sprintf("%s/actions/runs/%d/jobs?filter=latest&per_page=100&page=%d", g.repoPath(), id, page),
			"", nil, &r, "reading the jobs of run "+strconv.FormatInt(id, 10)); err != nil {
			return nil, err
		}
		for _, j := range r.Jobs {
			out = append(out, WorkflowJob{Name: j.Name, Status: j.Status, Conclusion: j.Conclusion, URL: j.HTMLURL})
		}
		if len(r.Jobs) < 100 {
			return out, nil
		}
	}
	return nil, fmt.Errorf("run %d has more jobs than muster reads", id)
}

// RerunFailedJobs runs a finished run's failed jobs again, as a new attempt.
func (g *REST) RerunFailedJobs(ctx context.Context, id int64) error {
	return g.do(ctx, http.MethodPost, fmt.Sprintf("%s/actions/runs/%d/rerun-failed-jobs", g.repoPath(), id), "", nil, nil,
		"running the failed jobs of run "+strconv.FormatInt(id, 10)+" again")
}

// CancelRun stops a run nobody waits for any more. One that already finished
// (409) is not an error.
func (g *REST) CancelRun(ctx context.Context, id int64) error {
	err := g.do(ctx, http.MethodPost, fmt.Sprintf("%s/actions/runs/%d/cancel", g.repoPath(), id), "", nil, nil,
		"cancelling run "+strconv.FormatInt(id, 10))
	if statusOf(err) == http.StatusConflict {
		return nil
	}
	return err
}

// CommitDetail is a commit's parents and message.
type CommitDetail struct {
	SHA     string
	Parents []string
	Message string
	At      time.Time
}

// CommitDetail reads one commit.
func (g *REST) CommitDetail(ctx context.Context, sha string) (CommitDetail, error) {
	var r struct {
		SHA       string `json:"sha"`
		Message   string `json:"message"`
		Committer struct {
			Date time.Time `json:"date"`
		} `json:"committer"`
		Parents []struct {
			SHA string `json:"sha"`
		} `json:"parents"`
	}
	if err := g.do(ctx, http.MethodGet, g.repoPath()+"/git/commits/"+url.PathEscape(sha), "", nil, &r, "reading commit "+short(sha)); err != nil {
		return CommitDetail{}, err
	}
	if r.SHA != sha {
		return CommitDetail{}, fmt.Errorf("GitHub answered commit %q when asked for %s", short(r.SHA), short(sha))
	}
	c := CommitDetail{SHA: r.SHA, Message: r.Message, At: r.Committer.Date}
	for _, p := range r.Parents {
		c.Parents = append(c.Parents, p.SHA)
	}
	return c, nil
}

// PRCommits is every commit of pull request n (GitHub lists at most 250).
func (g *REST) PRCommits(ctx context.Context, n int) ([]CommitDetail, error) {
	var out []CommitDetail
	for page := 1; page <= 3; page++ {
		var r []struct {
			SHA    string `json:"sha"`
			Commit struct {
				Message string `json:"message"`
			} `json:"commit"`
		}
		if err := g.do(ctx, http.MethodGet, fmt.Sprintf("%s/pulls/%d/commits?per_page=100&page=%d", g.repoPath(), n, page), "", nil, &r,
			"reading the commits of pull request #"+strconv.Itoa(n)); err != nil {
			return nil, err
		}
		for _, c := range r {
			out = append(out, CommitDetail{SHA: c.SHA, Message: c.Commit.Message})
		}
		if len(r) < 100 {
			break
		}
	}
	return out, nil
}

// Ruleset is one repository ruleset as the App may read it.
type Ruleset struct {
	ID          int64
	Name        string
	Target      string // branch, tag, push
	Enforcement string // active, evaluate, disabled
	Include     []string
	Exclude     []string
	// Rules are the rules' types and parameters, as GitHub sent them.
	Rules map[string]string
	// CanBypass is current_user_can_bypass: how THIS App may pass the rule
	// ("always", "never", …; "" when GitHub did not say).
	CanBypass string
	// Bypass is who may pass it, and BypassSeen whether GitHub showed it: it
	// is returned only to a caller who may edit the ruleset.
	Bypass     []BypassActor
	BypassSeen bool
	UpdatedAt  time.Time
}

// BypassActor is one entry of a ruleset's bypass list.
type BypassActor struct {
	Type string // Integration, RepositoryRole, User, …
	ID   int64
	Mode string // always, pull_request, exempt
}

// Rulesets is every ruleset of the repository, each read whole.
func (g *REST) Rulesets(ctx context.Context) ([]Ruleset, error) {
	var list []struct {
		ID int64 `json:"id"`
	}
	if err := g.do(ctx, http.MethodGet, g.repoPath()+"/rulesets?per_page=100", "", nil, &list, "listing the rulesets"); err != nil {
		return nil, err
	}
	if len(list) >= 100 {
		return nil, errors.New("the repository has more rulesets than one answer lists")
	}
	out := make([]Ruleset, 0, len(list))
	for _, l := range list {
		var r struct {
			ID          int64  `json:"id"`
			Name        string `json:"name"`
			Target      string `json:"target"`
			Enforcement string `json:"enforcement"`
			Conditions  struct {
				RefName struct {
					Include []string `json:"include"`
					Exclude []string `json:"exclude"`
				} `json:"ref_name"`
			} `json:"conditions"`
			Rules []struct {
				Type       string          `json:"type"`
				Parameters json.RawMessage `json:"parameters"`
			} `json:"rules"`
			CanBypass    string `json:"current_user_can_bypass"`
			BypassActors *[]struct {
				ActorID   *int64 `json:"actor_id"`
				ActorType string `json:"actor_type"`
				Mode      string `json:"bypass_mode"`
			} `json:"bypass_actors"`
			UpdatedAt time.Time `json:"updated_at"`
		}
		if err := g.do(ctx, http.MethodGet, fmt.Sprintf("%s/rulesets/%d", g.repoPath(), l.ID), "", nil, &r,
			"reading ruleset "+strconv.FormatInt(l.ID, 10)); err != nil {
			return nil, err
		}
		rs := Ruleset{ID: r.ID, Name: r.Name, Target: r.Target, Enforcement: r.Enforcement, Include: r.Conditions.RefName.Include,
			Exclude: r.Conditions.RefName.Exclude, Rules: map[string]string{}, CanBypass: r.CanBypass, UpdatedAt: r.UpdatedAt}
		for _, x := range r.Rules {
			rs.Rules[x.Type] = string(x.Parameters)
		}
		if r.BypassActors != nil {
			rs.BypassSeen = true
			for _, a := range *r.BypassActors {
				b := BypassActor{Type: a.ActorType, Mode: a.Mode}
				if a.ActorID != nil {
					b.ID = *a.ActorID
				}
				rs.Bypass = append(rs.Bypass, b)
			}
		}
		out = append(out, rs)
	}
	return out, nil
}

// HoldComments is the comments that say /hold, a bot's never counted.
func HoldComments(comments []Comment) []Comment {
	var out []Comment
	for _, c := range comments {
		if c.AuthorType != "Bot" && holdRE.MatchString(c.Body) {
			out = append(out, c)
		}
	}
	return out
}

// HeldBy is who wrote a /hold on a pull request, "" for nobody: the one
// reading of the hold comment, shared by the officers' merge gate and the
// Lander.
func HeldBy(comments []Comment) string {
	for _, c := range HoldComments(comments) {
		if c.Author == "" {
			return "someone" // a deleted account's comment has no author
		}
		return c.Author
	}
	return ""
}

// CommentTrail is what is left of a pull request's comments besides what they
// say now.
type CommentTrail struct {
	// Deleted is the ids of the events that say a comment of the repository's
	// owner, or of nobody GitHub knows any more, was deleted. What it said is
	// gone.
	Deleted []string
	// EditedHolds is the keys (Comment.Key) of people's comments that held in
	// an earlier version of their text.
	EditedHolds []string
}

// 🔴 ASKED FOR EVERY WAITING CHANGE EVERY MINUTE, so its price counts: 1 point of
// the App's 5000 an hour. With the edits in the same question it is 27.
const commentTrailQuery = `query($owner: String!, $name: String!, $n: Int!, $gone: String, $talk: String, $said: String) { repository(owner: $owner, name: $name) { pullRequest(number: $n) {
	timelineItems(itemTypes: [COMMENT_DELETED_EVENT], first: 100, after: $gone) { pageInfo { hasNextPage endCursor }
		nodes { ... on CommentDeletedEvent { id deletedCommentAuthor { login } } } }
	comments(first: 100, after: $talk) { pageInfo { hasNextPage endCursor } nodes { id databaseId lastEditedAt author { __typename } } }
	reviews(first: 50, after: $said) { pageInfo { hasNextPage endCursor }
		nodes { id databaseId lastEditedAt author { __typename } comments(first: 50) { pageInfo { hasNextPage endCursor } nodes { id databaseId lastEditedAt author { __typename } } } } } } } }`

const reviewCommentsQuery = `query($id: ID!, $after: String) { node(id: $id) { ... on PullRequestReview { comments(first: 100, after: $after) {
	pageInfo { hasNextPage endCursor } nodes { id databaseId lastEditedAt author { __typename } } } } } }`

const commentEditsQuery = `query($ids: [ID!]!) { nodes(ids: $ids) { id
	... on IssueComment { userContentEdits(first: 100) { pageInfo { hasNextPage } nodes { diff } } }
	... on PullRequestReview { userContentEdits(first: 100) { pageInfo { hasNextPage } nodes { diff } } }
	... on PullRequestReviewComment { userContentEdits(first: 100) { pageInfo { hasNextPage } nodes { diff } } } } }`

type trailTalk struct {
	Page  trailPage      `json:"pageInfo"`
	Nodes []trailComment `json:"nodes"`
}

type trailPage struct {
	HasNextPage bool   `json:"hasNextPage"`
	EndCursor   string `json:"endCursor"`
}

type trailComment struct {
	Node   string  `json:"id"`
	ID     int64   `json:"databaseId"`
	Edited *string `json:"lastEditedAt"`
	Author *struct {
		Type string `json:"__typename"`
	} `json:"author"`
}

// editedHolds is which of comments (by node id) held in some version of their
// text. 🔴 ONE THAT CANNOT BE READ TO ITS BEGINNING MAY HAVE, so it counts as one
// that did: a version GitHub does not show, one its writer deleted, more versions
// than are read, or no answer about the comment at all.
func (g *REST) editedHolds(ctx context.Context, ids []string) (map[string]bool, error) {
	out := map[string]bool{}
	for part := range slices.Chunk(ids, 50) {
		var r struct {
			Data struct {
				Nodes []*struct {
					ID    string `json:"id"`
					Edits *struct {
						Page  lookPage `json:"pageInfo"`
						Nodes []struct {
							// Diff is the whole text as it was after that edit,
							// null to one who may not see it.
							Diff *string `json:"diff"`
						} `json:"nodes"`
					} `json:"userContentEdits"`
				} `json:"nodes"`
			} `json:"data"`
			Errors []struct {
				Message string `json:"message"`
			} `json:"errors"`
		}
		if err := g.doURL(ctx, http.MethodPost, g.graphqlURL(), "", map[string]any{"query": commentEditsQuery, "variables": map[string]any{"ids": part}}, &r, "reading how comments were edited"); err != nil {
			return nil, err
		}
		if len(r.Errors) > 0 {
			return nil, fmt.Errorf("GitHub refused to say how comments were edited: %s", truncate(r.Errors[0].Message, 300))
		}
		for _, id := range part {
			out[id] = true
		}
		for _, n := range r.Data.Nodes {
			if n == nil || n.Edits == nil || n.Edits.Page.More || len(n.Edits.Nodes) == 0 {
				continue
			}
			out[n.ID] = false
			for _, e := range n.Edits.Nodes {
				out[n.ID] = out[n.ID] || e.Diff == nil || holdRE.MatchString(*e.Diff)
			}
		}
	}
	return out, nil
}

// reviewComments is the comments of review id past the page at.
func (g *REST) reviewComments(ctx context.Context, id string, at trailPage) (out []trailComment, err error) {
	for range maxPages {
		if !at.HasNextPage {
			return out, nil
		}
		var r struct {
			Data struct {
				Node *struct {
					Comments trailTalk `json:"comments"`
				} `json:"node"`
			} `json:"data"`
		}
		if err := g.doURL(ctx, http.MethodPost, g.graphqlURL(), "", map[string]any{"query": reviewCommentsQuery, "variables": map[string]any{"id": id, "after": at.EndCursor}}, &r, "reading a review's comments"); err != nil {
			return nil, err
		}
		if r.Data.Node == nil {
			return nil, errors.New("GitHub answered no review while reading its comments")
		}
		out, at = append(out, r.Data.Node.Comments.Nodes...), r.Data.Node.Comments.Page
	}
	return nil, errors.New("a review has more comments than muster reads")
}

// CommentTrail reads it, by GraphQL: the REST API has neither. (A connection's
// totalCount counts every event of a timeline, so only the nodes are read.)
func (g *REST) CommentTrail(ctx context.Context, n int) (CommentTrail, error) {
	owner, name, _ := strings.Cut(g.Repo, "/")
	var out CommentTrail
	edited := map[string]editedComment{} // of people, by node id
	after := map[string]*string{"gone": nil, "talk": nil, "said": nil}
	for range maxPages {
		var r struct {
			Data struct {
				Repository *struct {
					PullRequest *struct {
						Gone struct {
							Page  trailPage `json:"pageInfo"`
							Nodes []struct {
								ID     string `json:"id"`
								Author *struct {
									Login string `json:"login"`
								} `json:"deletedCommentAuthor"`
							} `json:"nodes"`
						} `json:"timelineItems"`
						Talk struct {
							Page  trailPage      `json:"pageInfo"`
							Nodes []trailComment `json:"nodes"`
						} `json:"comments"`
						Said struct {
							Page  trailPage `json:"pageInfo"`
							Nodes []struct {
								trailComment
								Comments trailTalk `json:"comments"`
							} `json:"nodes"`
						} `json:"reviews"`
					} `json:"pullRequest"`
				} `json:"repository"`
			} `json:"data"`
			Errors []struct {
				Message string `json:"message"`
			} `json:"errors"`
		}
		if err := g.doURL(ctx, http.MethodPost, g.graphqlURL(), "", map[string]any{"query": commentTrailQuery,
			"variables": map[string]any{"owner": owner, "name": name, "n": n, "gone": after["gone"], "talk": after["talk"], "said": after["said"]}}, &r, "reading what became of comments"); err != nil {
			return out, err
		}
		if len(r.Errors) > 0 {
			return out, fmt.Errorf("GitHub refused to say what became of the comments: %s", truncate(r.Errors[0].Message, 300))
		}
		if r.Data.Repository == nil || r.Data.Repository.PullRequest == nil {
			return out, fmt.Errorf("GitHub answered no pull request #%d while reading what became of comments", n)
		}
		pr := r.Data.Repository.PullRequest
		for _, e := range pr.Gone.Nodes {
			if e.ID != "" && (e.Author == nil || g.owns(e.Author.Login)) {
				out.Deleted = append(out.Deleted, e.ID)
			}
		}
		add := func(kind string, c trailComment) {
			if c.Edited != nil && c.Node != "" && (c.Author == nil || c.Author.Type != "Bot") {
				edited[c.Node] = editedComment{key: fmt.Sprintf(kind, n) + "/" + strconv.FormatInt(c.ID, 10), at: *c.Edited}
			}
		}
		for _, c := range pr.Talk.Nodes {
			add("/issues/%d/comments", c)
		}
		for _, v := range pr.Said.Nodes {
			add("/pulls/%d/reviews", v.trailComment)
			for _, c := range v.Comments.Nodes {
				add("/pulls/%d/comments", c)
			}
			rest, err := g.reviewComments(ctx, v.Node, v.Comments.Page)
			if err != nil {
				return out, err
			}
			for _, c := range rest {
				add("/pulls/%d/comments", c)
			}
		}
		more := false
		for k, p := range map[string]trailPage{"gone": pr.Gone.Page, "talk": pr.Talk.Page, "said": pr.Said.Page} {
			if p.EndCursor != "" {
				after[k] = &p.EndCursor // past the end when there is no more
			}
			more = more || p.HasNextPage
		}
		if !more {
			held, err := g.everHeld(ctx, edited)
			if err != nil {
				return out, err
			}
			for id, c := range edited {
				if held[id] {
					out.EditedHolds = append(out.EditedHolds, c.key)
				}
			}
			slices.Sort(out.EditedHolds)
			out.Deleted = dedupe(out.Deleted)
			return out, nil
		}
	}
	return out, fmt.Errorf("pull request #%d has more comments than muster reads", n)
}

func dedupe(in []string) (out []string) {
	for _, x := range in {
		if !slices.Contains(out, x) {
			out = append(out, x)
		}
	}
	return out
}

// RepoOwner is the account a repository belongs to.
type RepoOwner struct {
	Login        string
	Organization bool
}

// Access is whose the repository is, read as this App.
func (g *REST) Access(ctx context.Context) (RepoOwner, error) {
	var r struct {
		ID    int64 `json:"id"`
		Owner struct {
			Login string `json:"login"`
			Type  string `json:"type"`
		} `json:"owner"`
	}
	if err := g.do(ctx, http.MethodGet, g.repoPath(), "", nil, &r, "looking at the repository"); err != nil {
		return RepoOwner{}, err
	}
	if r.ID == 0 || r.Owner.Login == "" {
		return RepoOwner{}, fmt.Errorf("GitHub answered no repository %s", g.Repo)
	}
	return RepoOwner{Login: r.Owner.Login, Organization: r.Owner.Type != "User"}, nil
}

// owns reports whether login is one of the owner's accounts.
func (g *REST) owns(login string) bool {
	if len(g.Owners) == 0 {
		owner, _, _ := strings.Cut(g.Repo, "/")
		return strings.EqualFold(login, owner)
	}
	return slices.ContainsFunc(g.Owners, func(o string) bool { return strings.EqualFold(login, o) })
}

// Tree is every file of commit sha: path to mode and content id. Unlike a
// comparison it has no limit of 300 files; a tree GitHub cuts short is an error.
func (g *REST) Tree(ctx context.Context, sha string) (map[string]string, error) {
	var r struct {
		Truncated bool `json:"truncated"`
		Tree      []struct {
			Path string `json:"path"`
			Mode string `json:"mode"`
			Type string `json:"type"`
			SHA  string `json:"sha"`
		} `json:"tree"`
	}
	if err := g.do(ctx, http.MethodGet, g.repoPath()+"/git/trees/"+url.PathEscape(sha)+"?recursive=1", "", nil, &r, "listing the files of "+short(sha)); err != nil {
		return nil, err
	}
	if r.Truncated || len(r.Tree) == 0 {
		return nil, fmt.Errorf("GitHub did not list every file of %s", short(sha))
	}
	out := make(map[string]string, len(r.Tree))
	for _, f := range r.Tree {
		if f.Type != "tree" {
			out[f.Path] = f.Mode + " " + f.SHA
		}
	}
	return out, nil
}
