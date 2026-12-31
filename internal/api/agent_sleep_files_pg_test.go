package api

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/podstate"
)

// THE SEAM BETWEEN A WAKE AND THE REAL SCRIPTS (internal/podstate): an agent
// whose container is a directory on this machine, made new by every start and
// gone at every stop, with a volume that stays. Its files are kept and put back
// by the commands a pod runs.

// realPod is that agent's container and volume.
type realPod struct {
	t     *testing.T
	base  string
	n     int            // containers so far
	place podstate.Place // this one's
	// deaf: the container does not answer, and nothing runs in it. lost: what
	// runs in it does its work, and its answer is lost.
	deaf, lost bool
	restores   int
}

func newRealPod(t *testing.T) *realPod {
	t.Helper()
	r := &realPod{t: t, base: t.TempDir()}
	r.start()
	return r
}

// start makes a new container: its own first process, on one node.
func (r *realPod) start() {
	r.n++
	root := filepath.Join(r.base, fmt.Sprintf("root%d", r.n))
	proc := root + "-proc"
	for p, text := range map[string]string{
		root + "/tmp/.keep":                 "",
		proc + "/stat":                      fmt.Sprintf("btime %d\n", time.Now().Unix()-1060),
		proc + "/1/stat":                    fmt.Sprintf("1 (ccd) S %s%d 5\n", strings.Repeat("0 ", 18), 100_000+r.n),
		proc + "/sys/kernel/random/boot_id": "0123abcd-0000-0000-0000-000000000000\n",
	} {
		r.write(p, text)
	}
	r.place = podstate.Place{Root: root, Proc: proc, Home: "/home/node", Dir: filepath.Join(r.base, "kept")}
}

func (r *realPod) stop() {
	if err := os.RemoveAll(r.place.Root); err != nil {
		r.t.Error(err)
	}
}

func (r *realPod) write(p, text string) {
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		r.t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
		r.t.Fatal(err)
	}
}

// file writes text at p in the container, last changed ago.
func (r *realPod) file(p, text string, ago time.Duration) {
	p = filepath.Join(r.place.Root, p)
	r.write(p, text)
	at := time.Now().Add(-ago)
	if err := os.Chtimes(p, at, at); err != nil {
		r.t.Fatal(err)
	}
}

func (r *realPod) read(p string) string {
	if !filepath.IsAbs(p) {
		p = filepath.Join(r.place.Root, p)
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return "(none)"
	}
	return string(b)
}

func (r *realPod) run(cmd []string) (string, error) {
	if r.deaf {
		return "", context.DeadlineExceeded
	}
	out, err := exec.Command(cmd[0], cmd[1:]...).Output()
	if r.lost {
		return "", context.DeadlineExceeded
	}
	return string(out), err
}

func (r *realPod) keep() (files, size int64, err error) {
	out, err := r.run(podstate.KeepCommand(r.place, 1<<20, 1000))
	if err != nil {
		return 0, 0, err
	}
	return podstate.Kept(out)
}

func (r *realPod) restore() (podstate.Restored, error) {
	r.restores++
	out, err := r.run(podstate.RestoreCommand(r.place))
	if err != nil {
		return podstate.Restored{}, err
	}
	return podstate.ReadRestored(out)
}

// realAgent is an agent asleep-able with a real container.
func (f *sleepFixture) realAgent(t *testing.T) (agents.Agent, *realPod) {
	t.Helper()
	a, r := f.agent(t, 3*time.Hour, nil, ""), newRealPod(t)
	f.prov.in(a.ID, func(p *podFake) { p.real = r })
	return a, r
}

// restoringFor moves the first try to put a's files back into the past.
func (f *sleepFixture) restoringFor(t *testing.T, a agents.Agent, d time.Duration) {
	t.Helper()
	f.exec(t, `UPDATE agents SET restore_since=now()-make_interval(secs => $2) WHERE id=$1`, a.ID, d.Seconds())
}

// idleAgain makes a as idle as a new f.agent.
func (f *sleepFixture) idleAgain(t *testing.T, a agents.Agent) agents.Agent {
	t.Helper()
	f.exec(t, `UPDATE agents SET activity_at=now()-interval '3 hours', updated_at=now()-interval '3 hours', message_at=NULL WHERE id=$1`, a.ID)
	return f.get(t, a.ID)
}

func (f *sleepFixture) chatHas(t *testing.T, a agents.Agent, like string) (n int) {
	t.Helper()
	if err := f.pool.QueryRow(f.sys, `SELECT count(*) FROM chat_messages WHERE agent_id=$1 AND content LIKE $2`, a.ID, "%"+like+"%").Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// TestAWakeThatWentOnWithoutItsFilesMixesNothing: the restore never answers, the
// agent goes on, clones the same path again and sleeps. The next wake puts back
// that one, and the earlier files are apart, whole, and the chat says where.
func TestAWakeThatWentOnWithoutItsFilesMixesNothing(t *testing.T) {
	f := newSleepFixture(t)
	a, r := f.realAgent(t)
	r.file("tmp/r/f", "first", 24*time.Hour)
	r.file("tmp/r/.git/only-first", "x", 24*time.Hour)
	if !f.srv.putToSleep(f.sys, a, "test") {
		t.Fatal("not asleep")
	}
	r.deaf = true
	f.say(t, a, "one")
	f.wake()
	f.wake()
	f.restoringFor(t, a, wakeRestoreWithin+podstate.RestoreTimeout)
	f.wake()
	f.wake()
	if got := f.pod.sent(a.ID); len(got) != 1 || f.chatHas(t, a, wakeKeptText) != 1 {
		t.Fatalf("control: the agent did not go on without its files: sent %q, said %d times", got, f.chatHas(t, a, wakeKeptText))
	}
	r.deaf = false
	time.Sleep(1100 * time.Millisecond) // an archive is named by its second
	r.file("tmp/r/f", "second", 48*time.Hour)
	if !f.srv.putToSleep(f.sys, f.idleAgain(t, a), "test") {
		t.Fatal("not asleep again")
	}
	f.say(t, a, "two")
	f.wake()
	f.wake()
	if got := f.pod.sent(a.ID); len(got) != 2 {
		t.Fatalf("sent %q, want both messages", got)
	}
	if r.read("tmp/r/f") != "second" || r.read("tmp/r/.git/only-first") != "(none)" {
		t.Errorf("the newer files were mixed with the earlier ones: f is %q, .git/only-first %q", r.read("tmp/r/f"), r.read("tmp/r/.git/only-first"))
	}
	side, _ := filepath.Glob(r.place.Dir + "/older-*")
	if len(side) != 1 || r.read(side[0]+"/tmp/r/f") != "first" || r.read(side[0]+"/tmp/r/.git/only-first") != "x" {
		t.Fatalf("the earlier files are not whole in one folder of their own: %v", side)
	}
	if n := f.chatHas(t, a, podstate.KeepDir+"/"+filepath.Base(side[0])); n != 1 {
		t.Errorf("the chat says %d times where the earlier files are, want once", n)
	}
}

// TestTheRestoreWindowIsCountedFromItsFirstTry: a start that took ten minutes
// leaves the restore all its time; and past the last try the message still waits
// until that try cannot be writing any more.
func TestTheRestoreWindowIsCountedFromItsFirstTry(t *testing.T) {
	f := newSleepFixture(t)
	a, r := f.realAgent(t)
	r.file("tmp/f", "mine", time.Hour)
	f.srv.putToSleep(f.sys, a, "test")
	r.deaf = true
	f.say(t, a, "hello")
	f.wake()
	f.exec(t, `UPDATE agents SET wake_tried_at=now()-interval '10 minutes' WHERE id=$1`, a.ID)
	f.wake()
	f.wake()
	waits := func(when string) {
		t.Helper()
		if got := f.pod.sent(a.ID); len(got) != 0 || !f.get(t, a.ID).Waking() || f.chatHas(t, a, wakeKeptText) != 0 {
			t.Fatalf("%s: sent %q, want the message to wait", when, got)
		}
	}
	waits("after a start of ten minutes")
	if r.restores < 2 {
		t.Fatalf("control: %d tries", r.restores)
	}
	tries := r.restores
	f.restoringFor(t, a, wakeRestoreWithin+time.Second)
	f.wake()
	waits("while the last try may still be writing")
	if r.restores != tries {
		t.Error("a new try began after the time for tries")
	}
	// Within its time, the next try works.
	r.deaf = false
	f.restoringFor(t, a, wakeRestoreWithin-time.Minute)
	f.wake()
	f.wake()
	if got := f.pod.sent(a.ID); len(got) != 1 || r.read("tmp/f") != "mine" {
		t.Fatalf("sent %q with the file %q; want the message once and the file back", got, r.read("tmp/f"))
	}
	// Another start begins its own count.
	f.srv.putToSleep(f.sys, f.idleAgain(t, a), "test")
	r.deaf = true
	f.say(t, a, "again")
	f.wake()
	f.wake()
	if got := f.pod.sent(a.ID); len(got) != 1 {
		t.Fatalf("sent %q: the second wake counted from the first one's try", got)
	}
}

// TestEachWakeHasItsOwnTimeForTheRestore: a try of an hour ago counts neither
// for a wake that found the agent running, nor for a start after a Stop that cut
// the last wake short.
func TestEachWakeHasItsOwnTimeForTheRestore(t *testing.T) {
	hourAgo := func(f *sleepFixture, a agents.Agent) {
		f.exec(t, `UPDATE agents SET restore_since=restore_since-interval '1 hour' WHERE id=$1`, a.ID)
	}
	f := newSleepFixture(t)
	a := f.agent(t, 3*time.Hour, nil, "")
	for range 2 {
		f.exec(t, `UPDATE agents SET wake_wanted_at=now() WHERE id=$1`, a.ID)
		f.wake()
		if f.get(t, a.ID).AwaitsWake() {
			t.Fatal("control: the wake did not end")
		}
		hourAgo(f, a)
	}
	if n := f.chatHas(t, a, wakeKeptText); n != 0 {
		t.Error("the second wake of a running agent gave up on its files at once")
	}

	b, r := f.realAgent(t)
	r.file("tmp/f", "mine", time.Hour)
	f.srv.putToSleep(f.sys, b, "test")
	r.deaf = true
	f.say(t, b, "hello")
	f.wake()
	f.wake()
	f.stop(t, b)
	hourAgo(f, b)
	r.deaf = false
	if err := f.srv.runLifecycleStep(f.asOwner, b.ID, lifecycleStart); err != nil {
		t.Fatal(err)
	}
	f.wake()
	if r.read("tmp/f") != "mine" || f.chatHas(t, b, wakeKeptText) != 0 {
		t.Error("a start after a Stop gave up on the files at once")
	}
}

// TestASleepCalledOffAfterItsFilesWereKeptRevertsNothing: the Stop failed or the
// keep's answer was lost, the agent works on in the same container, and a wake
// asked for meanwhile finds it running.
func TestASleepCalledOffAfterItsFilesWereKeptRevertsNothing(t *testing.T) {
	for _, how := range []string{"the Stop failed", "the answer was lost"} {
		t.Run(how, func(t *testing.T) {
			f := newSleepFixture(t)
			a, r := f.realAgent(t)
			r.file("tmp/f", "before", time.Hour)
			f.prov.stopErr = errors.New("no answer")
			r.lost = how == "the answer was lost"
			if f.srv.putToSleep(f.sys, a, "test") {
				t.Fatal("control: it is asleep")
			}
			f.prov.stopErr, r.lost = nil, false
			if l, _ := filepath.Glob(r.place.Dir + "/*.tar"); len(l) != 1 {
				t.Fatalf("control: the archives are %v, want one", l)
			}
			f.exec(t, `UPDATE agents SET kickoff_claim_owner='', kickoff_claim_expires_at=NULL WHERE id=$1`, a.ID)
			r.file("tmp/f", "after", 2*time.Hour)
			f.say(t, a, "hello")
			f.srv.AgentSleepPass(f.sys) // settles the mark
			f.exec(t, `UPDATE agents SET wake_wanted_at=now(), kept_at=now() WHERE id=$1`, a.ID)
			f.wake()
			f.wake()
			if got := r.read("tmp/f"); got != "after" {
				t.Errorf("a live file is %q again", got)
			}
			if f.get(t, a.ID).AwaitsWake() {
				t.Error("the wake did not end")
			}
		})
	}
}

// TestARestoresAnswerThatWasLostIsSaid: the files were put back, one beside a
// newer one, and the answer never came. The next try says so, once.
func TestARestoresAnswerThatWasLostIsSaid(t *testing.T) {
	f := newSleepFixture(t)
	a, r := f.realAgent(t)
	r.file("tmp/f", "the agent's", time.Hour)
	f.srv.putToSleep(f.sys, a, "test")
	f.say(t, a, "hello")
	f.prov.onStart = func(int64) { r.file("tmp/f", "the container's", 0); r.lost = true }
	f.wake()
	f.prov.onStart = nil
	f.wake()
	if len(f.pod.sent(a.ID)) != 0 || r.read("tmp/f.kept") != "the agent's" {
		t.Fatalf("control: want the files back and no answer; sent %q, f.kept %q", f.pod.sent(a.ID), r.read("tmp/f.kept"))
	}
	r.lost = false
	for range 3 {
		f.wake()
	}
	if n := f.chatHas(t, a, wakeBesideText); n != 1 {
		t.Errorf("the chat says %d times that a file is beside a newer one, want once", n)
	}
	if got := f.pod.sent(a.ID); len(got) != 1 {
		t.Errorf("sent %q, want the message", got)
	}
	if r.read(r.place.Dir+"/.result") != "(none)" {
		t.Error("the answer is still kept though it was recorded")
	}
}

// TestSilenceAboutItsFilesIsARefusal: a container that never answers is asked
// three times, told to the chief once, and then left alone until it worked.
func TestSilenceAboutItsFilesIsARefusal(t *testing.T) {
	f := newSleepFixture(t)
	a := f.agent(t, 3*time.Hour, nil, fmt.Sprintf("dispatched_by=%d", f.chief.ID))
	f.prov.in(a.ID, func(p *podFake) { p.outside, p.keepErr = "work", context.DeadlineExceeded })
	asked := func() (n int) { f.prov.in(a.ID, func(p *podFake) { n = p.asked }); return n }
	for i := range keepMaxFails {
		if n := f.chatHas(t, f.chief, "takes too long"); n != 0 {
			t.Fatalf("told after %d tries", i)
		}
		f.srv.sleepAsked = askAgain{} // as after a restart: the count is not in memory
		f.srv.AgentSleepPass(f.sys)
	}
	if asked() != keepMaxFails || f.chatHas(t, f.chief, "takes too long") != 1 {
		t.Fatalf("after %d tries the chief was told %d times, want once after %d", asked(), f.chatHas(t, f.chief, "takes too long"), keepMaxFails)
	}
	f.srv.sleepAsked = askAgain{}
	f.srv.AgentSleepPass(f.sys)
	if asked() != keepMaxFails {
		t.Error("it is asked again at every pass")
	}
	f.exec(t, `UPDATE agents SET keep_tried_at=now()-interval '7 hours' WHERE id=$1`, a.ID)
	f.prov.in(a.ID, func(p *podFake) { p.keepErr = nil })
	f.srv.AgentSleepPass(f.sys)
	if got := f.get(t, a.ID); !got.Asleep() || got.KeepFails != 0 {
		t.Errorf("once it answers: asleep %v, %d fails counted", got.Asleep(), got.KeepFails)
	}
}
