package ui

import (
	"strconv"

	g "maragu.dev/gomponents"
	. "maragu.dev/gomponents/html" //nolint:revive // the html DSL, as the rest of this package
)

// TaskStartRepoMax bounds the GitHub projects the Start agent form lists for
// a task that names none.
const TaskStartRepoMax = 50

// TaskStartTarget is one place an agent can start, as the form offers it.
type TaskStartTarget struct {
	// Value is the target the server takes (pod/claude-code, pod/gateway,
	// host/<host>/claude); Label is it in plain words.
	Value, Label string
	// NeedsModel: this target runs the AI model named in the form's model field.
	NeedsModel bool
}

// TaskStartAgentView is a task page's "Start agent" form (internal/api
// task_start_agent.go): drawn on the task's detail page, for its owner, while
// no agent is on it and it can take one.
type TaskStartAgentView struct {
	// Path is the form's POST route.
	Path string
	// Targets is where it can start now, the first the default.
	Targets []TaskStartTarget
	// Repo is the task's own GitHub project ("" for none); Repos, when it has
	// none, the connected ones to pick from.
	Repo  string
	Repos []string
	// Model is the task's own AI model, the model field's default.
	Model string
	// Problem, when set, is why the last press started nothing, in plain
	// words; ProblemDetail is the server's own sentence, under "Details".
	Problem, ProblemDetail string
	// Open draws the form already open (after a refused press).
	Open bool
}

// Plain words of the Start agent form.
const (
	TaskStartAgentLabel  = "Start agent"
	TaskStartWhereLabel  = "Where it runs"
	TaskStartModelLabel  = "AI model"
	TaskStartModelHint   = "Only for \"Another AI model\"."
	TaskStartRepoLabel   = "GitHub project"
	TaskStartRepoNone    = "No project"
	TaskStartSubmitLabel = "Start"
)

// taskStartAgentBlock is the Start agent disclosure under the card's action
// row: a button that opens a small form (where it runs, the AI model, the
// GitHub project when the task names none). The form is marked
// data-step-up-form, so a stale sign-in is asked to confirm before it posts
// (the server refuses a stale one regardless). nil unless drawn.
func taskStartAgentBlock(v TaskCardView) g.Node {
	sa := v.StartAgent
	if !v.Detail || v.Agent != nil || sa == nil {
		return nil
	}
	ids := strconv.FormatInt(v.Note.ID, 10)
	field := "mt-1 block w-full rounded-lg border border-line bg-s1 px-3 py-2 text-sm text-fg"
	var targets []g.Node
	for i, t := range sa.Targets {
		targets = append(targets, Option(Value(t.Value), g.If(i == 0, Selected()), g.Text(t.Label)))
	}
	var repo g.Node
	switch {
	case sa.Repo != "":
		repo = P(Class("text-sm text-muted"), g.Text(TaskStartRepoLabel+": "), Span(Class("text-fg"), g.Text(sa.Repo)))
	case len(sa.Repos) > 0:
		opts := []g.Node{Option(Value(""), g.Text(TaskStartRepoNone))}
		for _, r := range sa.Repos {
			opts = append(opts, Option(Value(r), g.Text(r)))
		}
		repo = Label(Class("block text-sm text-muted"), g.Text(TaskStartRepoLabel),
			Select(Name("repo"), Class(field), g.Group(opts)))
	}
	var problem g.Node
	if sa.Problem != "" {
		problem = Div(Role("alert"), g.Attr("data-task-start-problem", ""), Class("rounded-lg bg-st-error-bg px-3 py-2 text-sm text-st-error-fg"),
			P(g.Text(sa.Problem)),
			g.If(sa.ProblemDetail != "", Details(Class("mt-1 text-xs text-muted"), Summary(g.Text("Details")), P(Class("mt-1 break-words"), g.Text(sa.ProblemDetail)))),
		)
	}
	var form g.Node
	if len(sa.Targets) > 0 {
		form = FormEl(
			g.Attr("data-task-start-form", ids),
			g.Attr("data-step-up-form", ""),
			hx("hx-post", sa.Path),
			hx("hx-target", "#task-"+ids),
			hx("hx-swap", "morph:outerHTML"),
			hx("hx-disabled-elt", "find button[type=submit]"),
			Class("flex flex-col gap-3"),
			Label(Class("block text-sm text-muted"), g.Text(TaskStartWhereLabel),
				Select(Name("target"), Class(field), g.Group(targets))),
			Label(Class("block text-sm text-muted"), g.Text(TaskStartModelLabel),
				Input(Type("text"), Name("model"), Value(sa.Model), Class(field), g.Attr("autocomplete", "off")),
				Span(Class("mt-1 block text-xs text-muted"), g.Text(TaskStartModelHint))),
			repo,
			Div(Class("flex justify-end"),
				Button(Type("submit"), Class("press min-h-[44px] rounded-lg bg-accent px-4 text-sm font-semibold text-on-accent disabled:opacity-60"),
					g.Text(TaskStartSubmitLabel))),
		)
	}
	return Details(
		g.Attr("data-task-start", ids),
		g.If(sa.Open, g.Attr("open", "")),
		Class("relative z-10 border-t border-line px-4 py-2"),
		Summary(Class("press inline-flex min-h-[44px] cursor-pointer items-center rounded-lg px-3 text-sm font-semibold text-accent hover:bg-s2"),
			g.Text(TaskStartAgentLabel)),
		Div(Class("mt-2 flex flex-col gap-3"), problem, form),
	)
}
