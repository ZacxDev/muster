package usageping

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// TestPayloadKeysArePinned: the JSON key set of a server's and a mirror's
// heartbeat, as literals. A new field is a deliberate edit here AND in
// docs/usage-ping.md, never an accident.
func TestPayloadKeysArePinned(t *testing.T) {
	keys := func(p Payload) []string {
		b, err := json.Marshal(p)
		if err != nil {
			t.Fatal(err)
		}
		var m map[string]any
		if err := json.Unmarshal(b, &m); err != nil {
			t.Fatal(err)
		}
		var out []string
		for k := range m {
			out = append(out, k)
		}
		sort.Strings(out)
		return out
	}
	server := Payload{InstallID: strings.Repeat("a", 32), Kind: KindServer, Version: "1.2.3", Deploy: DeployCompose,
		OS: "linux", Arch: "amd64", Hosts: "2-5", Agents: "6+"}
	if got, want := keys(server), []string{"agents", "arch", "deploy", "hosts", "install_id", "kind", "os", "version"}; !reflect.DeepEqual(got, want) {
		t.Errorf("server payload keys = %v, want %v", got, want)
	}
	mirror := Payload{InstallID: strings.Repeat("b", 32), Kind: KindMirror, Version: "1.2.3", Deploy: DeployBinary, OS: "darwin", Arch: "arm64"}
	if got, want := keys(mirror), []string{"arch", "deploy", "install_id", "kind", "os", "version"}; !reflect.DeepEqual(got, want) {
		t.Errorf("mirror payload keys = %v, want %v", got, want)
	}
	// The struct's own JSON names, whatever a fixture fills in: an omitempty
	// field the literals above leave empty is invisible to them.
	var tags []string
	rt := reflect.TypeOf(Payload{})
	for i := range rt.NumField() {
		name, _, _ := strings.Cut(rt.Field(i).Tag.Get("json"), ",")
		tags = append(tags, name)
	}
	sort.Strings(tags)
	if want := []string{"agents", "arch", "deploy", "hosts", "install_id", "kind", "os", "version"}; !reflect.DeepEqual(tags, want) {
		t.Errorf("Payload's JSON fields = %v, want %v", tags, want)
	}
	// The whole server payload, byte for byte: docs/usage-ping.md shows it.
	b, _ := json.Marshal(Payload{InstallID: "3f9c2a7e5b1d4c8e9a0f6b2d7c4e1a95", Kind: KindServer, Version: "0.301.0",
		Deploy: DeployCompose, OS: "linux", Arch: "amd64", Hosts: "2-5", Agents: "6+"})
	const want = `{"install_id":"3f9c2a7e5b1d4c8e9a0f6b2d7c4e1a95","kind":"server","version":"0.301.0","deploy":"compose","os":"linux","arch":"amd64","hosts":"2-5","agents":"6+"}`
	if string(b) != want {
		t.Errorf("payload = %s\nwant      %s", b, want)
	}
	doc, err := os.ReadFile("../../docs/usage-ping.md")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(doc), want) {
		t.Errorf("docs/usage-ping.md does not show the server payload exactly as it is sent:\n%s", want)
	}
}

func TestBandBoundaries(t *testing.T) {
	for _, c := range []struct {
		n    int
		want string
	}{{-3, "0"}, {0, "0"}, {1, "1"}, {2, "2-5"}, {3, "2-5"}, {5, "2-5"}, {6, "6+"}, {7, "6+"}, {1 << 30, "6+"}} {
		if got := Band(c.n); got != c.want {
			t.Errorf("Band(%d) = %q, want %q", c.n, got, c.want)
		}
	}
}

func TestValidate(t *testing.T) {
	ok := Payload{InstallID: NewInstallID(), Kind: KindServer, Version: "0.301.0", Deploy: DeployKubernetes, OS: "linux", Arch: "arm64", Hosts: "0", Agents: "1"}
	if err := ok.Validate(); err != nil {
		t.Fatalf("a valid payload: %v", err)
	}
	for name, mut := range map[string]func(*Payload){
		"short id":         func(p *Payload) { p.InstallID = "abc" },
		"uppercase id":     func(p *Payload) { p.InstallID = strings.Repeat("A", 32) },
		"kind":             func(p *Payload) { p.Kind = "desktop" },
		"version space":    func(p *Payload) { p.Version = "1.0 beta" },
		"version empty":    func(p *Payload) { p.Version = "" },
		"version long":     func(p *Payload) { p.Version = strings.Repeat("1", 65) },
		"deploy":           func(p *Payload) { p.Deploy = "nomad" },
		"os path":          func(p *Payload) { p.OS = "/home/someone" },
		"arch":             func(p *Payload) { p.Arch = "" },
		"server no band":   func(p *Payload) { p.Hosts = "" },
		"server raw count": func(p *Payload) { p.Agents = "17" },
		"mirror with band": func(p *Payload) { p.Kind = KindMirror },
	} {
		p := ok
		mut(&p)
		if p.Validate() == nil {
			t.Errorf("%s: accepted %+v", name, p)
		}
	}
}

func TestDecide(t *testing.T) {
	for _, c := range []struct {
		sw, dnt string
		on      bool
		why     string
	}{
		{"", "", true, ""},
		{"", "0", true, ""},
		{"", "false", true, ""},
		{"", "1", false, "DO_NOT_TRACK is set"},
		{"", "true", false, "DO_NOT_TRACK is set"},
		{"off", "", false, "MUSTER_X=off"},
		{"OFF", "", false, "MUSTER_X=off"},
		{"0", "", false, "MUSTER_X=off"},
		{"on", "1", false, "DO_NOT_TRACK is set"}, // DO_NOT_TRACK wins over an explicit on
		{"on", "", true, ""},
		{"off", "1", false, "MUSTER_X=off"},
	} {
		d, err := Decide("MUSTER_X", c.sw, c.dnt)
		if err != nil || d.On != c.on || d.Why != c.why {
			t.Errorf("Decide(%q, DNT=%q) = %+v, %v; want on=%v why=%q", c.sw, c.dnt, d, err, c.on, c.why)
		}
	}
	if _, err := Decide("MUSTER_X", "maybe", ""); err == nil {
		t.Error("a malformed setting was accepted")
	}
	for _, c := range []struct {
		on   bool
		dnt  string
		want Decision
	}{
		{true, "", Decision{On: true}},
		{true, "1", Decision{Why: "DO_NOT_TRACK is set"}}, // the flag cannot override it either
		{false, "", Decision{Why: "-x=false"}},
	} {
		if got := DecideFlag("-x", c.on, c.dnt); got != c.want {
			t.Errorf("DecideFlag(%v, DNT=%q) = %+v, want %+v", c.on, c.dnt, got, c.want)
		}
	}
}

func TestDeploy(t *testing.T) {
	env := func(kv map[string]string) func(string) string { return func(k string) string { return kv[k] } }
	for _, c := range []struct {
		kv     map[string]string
		marked bool
		want   string
	}{
		{map[string]string{}, false, DeployBinary},
		{map[string]string{}, true, DeployCompose},
		{map[string]string{"KUBERNETES_SERVICE_HOST": "192.0.2.10"}, false, DeployKubernetes},
		// Kubernetes wins: the chart's pod is Kubernetes whatever else is set.
		{map[string]string{"KUBERNETES_SERVICE_HOST": "192.0.2.10"}, true, DeployKubernetes},
	} {
		if got := Deploy(env(c.kv), c.marked); got != c.want {
			t.Errorf("Deploy(%v, compose marked %v) = %q, want %q", c.kv, c.marked, got, c.want)
		}
	}
}

func TestNewInstallIDIsRandomHex(t *testing.T) {
	a, b := NewInstallID(), NewInstallID()
	if !ValidInstallID(a) || !ValidInstallID(b) || a == b {
		t.Fatalf("ids %q %q", a, b)
	}
}

// TestFileKeepsTheIDAcrossRestarts: one file, one id, across new File
// values (a restart); another file, another id; a corrupt file starts over.
func TestFileKeepsTheIDAcrossRestarts(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	path := filepath.Join(dir, "nested", "usage-ping.json")
	first, err := (&File{Path: path}).Load(ctx)
	if err != nil || !ValidInstallID(first.InstallID) || !first.LastSent.IsZero() {
		t.Fatalf("first load: %+v %v", first, err)
	}
	when := time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC)
	if err := (&File{Path: path}).MarkSent(ctx, when); err != nil {
		t.Fatal(err)
	}
	again, err := (&File{Path: path}).Load(ctx)
	if err != nil || again.InstallID != first.InstallID || !again.LastSent.Equal(when) {
		t.Fatalf("after a restart: %+v %v; want id %s, last sent %s", again, err, first.InstallID, when)
	}
	other, err := (&File{Path: filepath.Join(dir, "other.json")}).Load(ctx)
	if err != nil || other.InstallID == first.InstallID {
		t.Fatalf("another file has the same id: %+v %v", other, err)
	}
	if err := writeFile(path, "not json"); err != nil {
		t.Fatal(err)
	}
	fresh, err := (&File{Path: path}).Load(ctx)
	if err != nil || !ValidInstallID(fresh.InstallID) || fresh.InstallID == first.InstallID {
		t.Fatalf("corrupt file: %+v %v; want a new valid id", fresh, err)
	}
}

// memStore is a Store in memory.
type memStore struct {
	mu sync.Mutex
	st State
}

func (m *memStore) Load(context.Context) (State, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.st.InstallID == "" {
		m.st.InstallID = NewInstallID()
	}
	return m.st, nil
}

func (m *memStore) MarkSent(_ context.Context, t time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.st.LastSent = t
	return nil
}

// stub is an httptest collector counting what it received.
func stub(t *testing.T) (*httptest.Server, *atomic.Int32, *atomic.Value) {
	var n atomic.Int32
	var last atomic.Value
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		last.Store(string(b))
		n.Add(1)
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(srv.Close)
	return srv, &n, &last
}

func mirrorPayload(context.Context) Payload {
	return Payload{Kind: KindMirror, Version: "1.0.0", Deploy: DeployBinary, OS: "linux", Arch: "amd64"}
}

func TestSendOnceSendsTheInstallIDAndRecordsTheAttempt(t *testing.T) {
	srv, n, last := stub(t)
	st := &memStore{}
	now := time.Date(2030, 5, 6, 7, 8, 9, 0, time.UTC)
	p := &Pinger{Endpoint: srv.URL, Store: st, Build: mirrorPayload, Now: func() time.Time { return now }}
	if err := p.SendOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	if n.Load() != 1 {
		t.Fatalf("requests = %d, want 1", n.Load())
	}
	var got Payload
	if err := json.Unmarshal([]byte(last.Load().(string)), &got); err != nil || got.InstallID != st.st.InstallID || got.Kind != KindMirror {
		t.Fatalf("sent %v (%v); want install id %s", last.Load(), err, st.st.InstallID)
	}
	if !st.st.LastSent.Equal(now) {
		t.Fatalf("last sent = %s, want %s", st.st.LastSent, now)
	}
}

// TestATestBinaryNeverSendsToTheRealCollector: under `go test`, a Pinger with
// the default endpoint refuses, before reading anything.
func TestATestBinaryNeverSendsToTheRealCollector(t *testing.T) {
	st := &memStore{}
	err := (&Pinger{Store: st, Build: mirrorPayload}).SendOnce(context.Background())
	if err != errTestBinary {
		t.Fatalf("err = %v, want errTestBinary", err)
	}
	if st.st.InstallID != "" {
		t.Fatal("the store was read")
	}
}

// TestRunSendsOnceSoonThenWaitsADay: a fresh install sends after the start
// delay; one that sent an hour ago sends nothing in the same window.
func TestRunSendsOnceSoonThenWaitsADay(t *testing.T) {
	for _, c := range []struct {
		name     string
		lastSent time.Duration // before now; 0 = never
		want     int32
	}{{"fresh install", 0, 1}, {"sent a day and a half ago", 36 * time.Hour, 1}, {"sent an hour ago", time.Hour, 0}} {
		t.Run(c.name, func(t *testing.T) {
			srv, n, _ := stub(t)
			now := time.Now()
			st := &memStore{}
			if c.lastSent > 0 {
				st.st = State{InstallID: NewInstallID(), LastSent: now.Add(-c.lastSent)}
			}
			ctx, cancel := context.WithCancel(context.Background())
			done := make(chan struct{})
			p := &Pinger{Endpoint: srv.URL, Store: st, Build: mirrorPayload, Delay: func() time.Duration { return time.Millisecond }}
			go func() { p.Run(ctx); close(done) }()
			deadline := time.Now().Add(2 * time.Second)
			for n.Load() < c.want && time.Now().Before(deadline) {
				time.Sleep(5 * time.Millisecond)
			}
			time.Sleep(50 * time.Millisecond) // room for a wrong second send
			cancel()
			<-done
			if got := n.Load(); got != c.want {
				t.Fatalf("requests = %d, want %d", got, c.want)
			}
		})
	}
}

// TestAFailureIsLoggedOnceAndNeverRetried: a collector answering 500 gets
// one request, and the logger one line.
func TestAFailureIsLoggedOnce(t *testing.T) {
	var n atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()
	var buf syncBuf
	p := &Pinger{Endpoint: srv.URL, Store: &memStore{}, Build: mirrorPayload, Logger: newLogger(&buf),
		Delay: func() time.Duration { return time.Millisecond }}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { p.Run(ctx); close(done) }()
	deadline := time.Now().Add(2 * time.Second)
	for n.Load() < 1 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	time.Sleep(50 * time.Millisecond)
	cancel()
	<-done
	if n.Load() != 1 {
		t.Fatalf("requests = %d, want 1 (no retry)", n.Load())
	}
	if lines := strings.Count(buf.String(), "\n"); lines != 1 || !strings.Contains(buf.String(), "usage ping: not sent") {
		t.Fatalf("log = %q, want one line", buf.String())
	}
}
