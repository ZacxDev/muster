package api

import (
	"bytes"
	"context"
	"io"
	"log"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/notes"
	"github.com/ZacxDev/muster/internal/ui"
)

// TestAddFileIsDrawnOnlyForWhoMayAddOne: the task page's Add file is drawn
// for the task's owner and an operator of its team, never for a viewer of
// the team (whom POST /tasks/{id}/attachments refuses), and it carries its
// own long timeout, not the page's 15 s.
func TestAddFileIsDrawnOnlyForWhoMayAddOne(t *testing.T) {
	s := New(nil, AuthConfig{}, log.New(io.Discard, "", 0))
	const team = 9
	as := func(p authz.Principal) context.Context { return authz.WithPrincipal(context.Background(), p) }
	n := notes.Note{ID: 41, Title: "captures", Body: "b", Status: notes.StatusOpen, OwnerID: team}
	for _, c := range []struct {
		name string
		p    authz.Principal
		want bool
	}{
		{"the team's operator", authz.Principal{UserID: 3, Role: authz.RoleMember, Via: authz.ViaSession, Teams: authz.Memberships("9:operator")}, true},
		{"the team's viewer", authz.Principal{UserID: 4, Role: authz.RoleMember, Via: authz.ViaSession, Teams: authz.Memberships("9:viewer")}, false},
	} {
		v := s.taskCardView(as(c.p), n)
		v.Detail = true
		var buf bytes.Buffer
		if err := ui.RenderNoteCard(&buf, v); err != nil {
			t.Fatal(err)
		}
		html := buf.String()
		if got := strings.Contains(html, "data-task-attach"); got != c.want {
			t.Errorf("%s: Add file drawn %v, want %v", c.name, got, c.want)
		}
		if c.want && !strings.Contains(html, `hx-request="{&#34;timeout&#34;:180000}"`) {
			t.Errorf("%s: Add file does not carry its own 180 s timeout", c.name)
		}
	}
	own := notes.Note{ID: 42, Title: "mine", Body: "b", Status: notes.StatusOpen, OwnerID: 5}
	if v := s.taskCardView(as(authz.Principal{UserID: 5, Role: authz.RoleMember, Via: authz.ViaSession}), own); !v.CanAttach {
		t.Error("the task's owner may not attach")
	}
}

// TestAddFileNamesAnUnlabelledFileByItsBytes: a browser that does not know a
// file's type sends octet-stream or nothing; Add file then stores the sniffed
// type, so the task card draws a PDF or an image in the viewer. A real label
// is kept as given.
func TestAddFileNamesAnUnlabelledFileByItsBytes(t *testing.T) {
	pdf := []byte("%PDF-1.4\n1 0 obj\n<<>>\nendobj\n")
	for _, c := range []struct {
		label string
		data  []byte
		want  string
	}{
		{"application/octet-stream", pdf, "application/pdf"},
		{"", pdf, "application/pdf"},
		{"Application/Octet-Stream; x=1", askMediaPNG, "image/png"},
		{"application/octet-stream", []byte("<html><script>x</script>"), "application/octet-stream"},
		{"text/plain", pdf, "text/plain"},
		{"application/pdf", []byte("not a pdf"), "application/pdf"},
	} {
		if got := taskFileType(c.label, c.data); got != c.want {
			t.Errorf("taskFileType(%q, %.12q) = %q, want %q", c.label, c.data, got, c.want)
		}
	}
}
