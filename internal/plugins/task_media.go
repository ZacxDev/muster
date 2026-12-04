package plugins

import (
	"regexp"
	"strconv"
	"strings"
)

// A TASK'S FILES AS AN OUTBOUND DRAFT'S MEDIA (internal/api
// officer_task_media.go; docs/plugins.md "A task's images as media").
//
// A builtin officer files tasks (officer_task_create); a person attaches the
// images or videos it asked for to the task. The officer may then name one in
// officer_post_draft's media by its TASK MEDIA REF, task-<task id>/<attachment
// id> — a valid media ref (ValidMediaRef) — and at the draft's check the
// draft's own plugin reads the bytes from muster (TaskMediaPath) and uploads
// them like any medium. The owner approves the draft as ever.

// taskMediaRefPrefix begins a task media ref's angle.
const taskMediaRefPrefix = "task-"

// TaskMediaRef is the media ref of attachment att of task task:
// "task-<task>/<att>".
func TaskMediaRef(task, att int64) string {
	return taskMediaRefPrefix + strconv.FormatInt(task, 10) + "/" + strconv.FormatInt(att, 10)
}

// ParseTaskMediaRef reads a task media ref back: ok false for any other ref
// (a plugin-resolved one, or a malformed task ref).
func ParseTaskMediaRef(ref string) (task, att int64, ok bool) {
	angle, id, found := strings.Cut(ref, "/")
	digits, isTask := strings.CutPrefix(angle, taskMediaRefPrefix)
	if !found || !isTask {
		return 0, 0, false
	}
	t, err1 := strconv.ParseInt(digits, 10, 64)
	a, err2 := strconv.ParseInt(id, 10, 64)
	if err1 != nil || err2 != nil || t <= 0 || a <= 0 || TaskMediaRef(t, a) != ref {
		return 0, 0, false
	}
	return t, a, true
}

// taskMediaAngleRE is a task media ref's angle: "task-" and digits, then the
// slash. Any other angle ("task-launch/…") stays the plugin's own.
var taskMediaAngleRE = regexp.MustCompile(`^task-[0-9]+/`)

// IsTaskMediaRef reports whether ref is in a task media ref's angle
// ("task-<digits>/…"), well-formed or not: such a ref is muster's to check,
// never the plugin's to resolve.
func IsTaskMediaRef(ref string) bool { return taskMediaAngleRE.MatchString(ref) }

// TaskMediaPath is the plugin route the bytes of task media ref task/att of
// outbound draft draft are read from (internal/api registers it).
func TaskMediaPath(draft, task, att int64) string {
	return "/plugin/v1/drafts/" + strconv.FormatInt(draft, 10) + "/task-media/" + strconv.FormatInt(task, 10) + "/" + strconv.FormatInt(att, 10)
}
