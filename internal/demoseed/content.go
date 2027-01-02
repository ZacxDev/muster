package demoseed

import "github.com/ZacxDev/muster/internal/notes"

// The demo's invented content. Every value here is fixture text: no real
// person, company, repository, host or date. Each user gets the same board.

// demoTask is one seeded task.
type demoTask struct {
	title, body, status string
	tags                []string
}

var demoTasks = []demoTask{
	{"Tidy the onboarding checklist", "Merge the two duplicate steps and reorder the rest so a new reader can follow it top to bottom.", notes.StatusReadyForReview, []string{"docs"}},
	{"Draft the weekly changelog", "Collect the changes merged this week into a short, plain summary.", notes.StatusInProgress, []string{"docs", "release"}},
	{"Investigate the slow search page", "Search takes several seconds on the largest list. Find out why.", notes.StatusOpen, []string{"performance"}},
	{"Archive old meeting notes", "Move notes older than three months into the archive folder.", notes.StatusComplete, nil},
	{"Add alt text to the gallery images", "", notes.StatusOpen, []string{"accessibility"}},
}

// demoAgent is one seeded agent. base is its name before the per-user suffix
// (agent names are unique across the whole server, so each user's copy is
// named base-<user id>); display is what the pages show.
type demoAgent struct {
	base, display, repo, status string
	// task is the index in demoTasks the agent works on, or -1.
	task int
	// asker: `ask` may raise questions as this agent (in-process, through
	// the server's tool dispatch). Only running agents ask.
	asker bool
	// kickoffError is an error agent's failure line.
	kickoffError string
	transcript   []turn
}

// turn is one transcript message. kind "" is plain text.
type turn struct {
	role, kind, toolID, toolName, content string
	ok                                    bool
}

// anchorBase is the agent whose presence means "this user has demo content".
// ensure creates it LAST, so a run that failed half way is finished by the
// next one.
const anchorBase = "docs-sweeper"

var demoAgents = []demoAgent{
	{base: "inbox-triage", display: "Inbox triage", repo: "example/support", status: "running", task: 2, asker: true,
		transcript: []turn{
			{role: "user", content: "Look into why search is slow on the big list."},
			{role: "assistant", content: "I'll time the query first, then look at the plan."},
			{role: "assistant", kind: "tool_call", toolID: "demo-s1", toolName: "Bash", content: `{"command":"make bench-search","description":"Time the search query"}`},
			{role: "assistant", kind: "tool_result", toolID: "demo-s1", toolName: "Bash", ok: true, content: "search/large: 3.8s per query"},
			{role: "assistant", content: "The query scans the whole table. An index on the title column should fix it; I'll ask before adding one."},
		}},
	{base: "release-helper", display: "Release helper", repo: "example/app", status: "error", task: -1,
		kickoffError: "the agent did not answer within 30s"},
	{base: "notes-tidy", display: "Notes tidy", status: "pending", task: 4},
	{base: anchorBase, display: "Docs sweeper", repo: "example/site", status: "running", task: 1, asker: true,
		transcript: []turn{
			{role: "user", content: "Draft this week's changelog from the merged changes."},
			{role: "assistant", content: "Reading the merged changes and the last changelog for tone."},
			{role: "assistant", kind: "tool_call", toolID: "demo-t1", toolName: "Bash", content: `{"command":"git log --oneline main~20..main","description":"List recent changes"}`},
			{role: "assistant", kind: "tool_call", toolID: "demo-t2", toolName: "Read", content: `{"file_path":"CHANGELOG.md"}`},
			{role: "assistant", kind: "tool_result", toolID: "demo-t1", toolName: "Bash", ok: true, content: "12 changes listed"},
			{role: "assistant", kind: "tool_result", toolID: "demo-t2", toolName: "Read", ok: true, content: "## Last week\n- Faster page loads\n- Clearer error messages"},
			{role: "assistant", content: "I have a first draft with 12 entries grouped into fixes and improvements."},
		}},
}

// demoQuestion is one question `ask` puts to a user, as one of their agents.
type demoQuestion struct {
	question, context string
	options           []string
}

var demoQuestions = []demoQuestion{
	{"The docs build found 3 broken links in the setup guide. Fix them in this change, or open a separate task?",
		"The changelog change touches the same guide; the answer decides whether this change grows.",
		[]string{"Fix them here", "Open a separate task"}},
	{"Two drafts of the changelog intro are ready. Which tone should I keep?",
		"The rest of the changelog will follow the tone you pick.",
		[]string{"Short and plain", "Friendly and detailed"}},
	{"Search is slow because of a full table scan. Add an index now, or measure on a copy first?",
		"Adding the index takes about a minute and locks writes to that table briefly.",
		[]string{"Add the index now", "Measure on a copy first", "Leave it for now"}},
	{"Archive every meeting note older than three months, or only the ones already marked done?",
		"About 40 notes match the first rule and 25 the second.",
		[]string{"Older than three months", "Only the done ones"}},
	{"The gallery has 12 images without alt text. Write all of them now, or the 5 on the front page first?",
		"Writing all 12 takes longer; the front page is what most readers see.",
		[]string{"All 12 now", "Front page first"}},
	{"The onboarding checklist is tidied. Ready to mark it for review?",
		"Nothing else depends on it; marking it lets the next task start.",
		[]string{"Mark it for review", "Make more changes", "Wait"}},
}

// demoNotice is one notify_owner push `ask` occasionally sends.
type demoNotice struct{ title, body string }

var demoNotices = []demoNotice{
	{"Changelog draft ready", "The weekly changelog draft is ready to read."},
	{"Search timing done", "Search on the large list now takes 0.2s instead of 3.8s."},
	{"Checklist tidied", "The onboarding checklist has two fewer steps."},
}
