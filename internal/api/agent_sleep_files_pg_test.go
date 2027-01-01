package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/agentoutcome"
	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/ccfailover"
	"github.com/ZacxDev/muster/internal/podstate"
	"github.com/ZacxDev/muster/internal/podstate/podstatetest"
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
	// stays: neither a stop nor a start touches the container.
	stays    bool
	restores int
	// before is the container before this one; the next `ending` restores still
	// find it.
	before podstate.Place
	ending int
}

func newRealPod(t *testing.T) *realPod {
	t.Helper()
	podstatetest.NeedPerl(t)
	r := &realPod{t: t, base: t.TempDir()}
	r.start()
	return r
}

// start makes a new container: its own first process, on one node.
func (r *realPod) start() {
	if r.stays {
		return
	}
	r.n++
	r.before = r.place
	root := filepath.Join(r.base, fmt.Sprintf("root%d", r.n))
	proc := root + "-proc"
	for p, text := range map[string]string{
		root + "/tmp/.keep":                 "",
		proc + "/uptime":                    "1060.00 9.9\n",
		proc + "/stat":                      fmt.Sprintf("btime %d\n", time.Now().Unix()-1060),
		proc + "/1/stat":                    fmt.Sprintf("1 (ccd) S %s%d 5\n", strings.Repeat("0 ", 18), 100_000+r.n),
		proc + "/sys/kernel/random/boot_id": "0123abcd-0000-0000-0000-000000000000\n",
	} {
		r.write(p, text)
	}
	r.place = podstate.Place{Root: root, Proc: proc, Home: "/home/node", Dir: filepath.Join(r.base, "kept")}
}

func (r *realPod) stop() {
	if r.stays {
		return
	}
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

func (r *realPod) keep() (podstate.Kept, error) {
	out, err := r.run(podstate.KeepCommand(r.place, 1<<20, 1000))
	if err != nil {
		return podstate.Kept{}, err
	}
	return podstate.ReadKept(out)
}

func (r *realPod) restore(what podstate.Restore) (podstate.Restored, error) {
	r.restores++
	in := r.place
	if r.ending > 0 { // the pod before is still there, and the new one is not
		r.ending--
		in = r.before
	}
	out, err := r.run(podstate.RestoreCommand(in, what))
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
	f.sleeps(t, a)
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
	f.sleeps(t, f.idleAgain(t, a))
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

// goesOnWithout has a sleep with one file kept and wake without it: the agent
// goes on in its second container, the first one's archive still on the volume.
func (f *sleepFixture) goesOnWithout(t *testing.T, a agents.Agent, r *realPod) {
	t.Helper()
	r.file("tmp/r/f", "first", 24*time.Hour)
	r.file("tmp/r/.git/only-first", "x", 24*time.Hour)
	f.sleeps(t, a)
	r.deaf = true
	f.say(t, a, "one")
	f.wake()
	f.wake()
	f.restoringFor(t, a, wakeRestoreWithin+podstate.RestoreTimeout)
	f.wake()
	f.wake()
	if len(f.pod.sent(a.ID)) != 1 || f.get(t, a.ID).AwaitsWake() || r.n != 2 {
		t.Fatalf("control: it did not go on: sent %q in container %d", f.pod.sent(a.ID), r.n)
	}
	r.deaf = false
	time.Sleep(1100 * time.Millisecond) // an archive is named by its second
}

// TestAWakeOfARunningAgentPutsNothingBack: a message lands between a sleep's
// mark and its look, the agent stays awake, and the wake finds it running: its
// files are live, whatever archive is on its volume and however old they are.
func TestAWakeOfARunningAgentPutsNothingBack(t *testing.T) {
	f := newSleepFixture(t)
	a, r := f.realAgent(t)
	f.goesOnWithout(t, a, r)
	r.file("tmp/r/f", "live", 48*time.Hour)
	f.prov.in(a.ID, func(p *podFake) { p.left = []podstate.Proc{{PID: 9, Comm: "make"}} })
	f.srv.sleepMarked = func(a agents.Agent) { f.say(t, a, "two") }
	f.staysUp(t, f.idleAgain(t, a))
	f.srv.sleepMarked = nil
	asked := r.restores
	if got := f.get(t, a.ID); got.Status != agents.StatusRunning || !got.Waking() {
		t.Fatalf("control: %s, waking %v; want a wake of a running agent", got.Status, got.Waking())
	}
	f.wake()
	f.wake()
	if r.read("tmp/r/f") != "live" || r.read("tmp/r/.git/only-first") != "(none)" {
		t.Errorf("live files were replaced: f is %q, .git/only-first %q", r.read("tmp/r/f"), r.read("tmp/r/.git/only-first"))
	}
	if r.restores != asked {
		t.Error("a restore ran in a container that no start made")
	}
	if got := f.pod.sent(a.ID); len(got) != 2 {
		t.Errorf("sent %q, want both messages", got)
	}
}

// TestARestoreCutOffBetweenTwoArchivesMixesNothing: the newest was put back when
// the restore ended, before an older one was unpacked apart. The next try does
// not take that one for the newest.
func TestARestoreCutOffBetweenTwoArchivesMixesNothing(t *testing.T) {
	f := newSleepFixture(t)
	a, r := f.realAgent(t)
	f.goesOnWithout(t, a, r)
	r.file("tmp/r/f", "second", 48*time.Hour)
	f.sleeps(t, f.idleAgain(t, a))
	tar, err := exec.LookPath("tar")
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "tar"), []byte("#!/bin/sh\ncase \"$*\" in *.older*) [ -e '"+bin+"/cut' ] || { : > '"+bin+
		"/cut'; kill -9 $PPID; exit 1; };; esac\nexec "+tar+" \"$@\"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	f.say(t, a, "two")
	f.wake()
	f.wake()
	if _, err := os.Stat(bin + "/cut"); err != nil || len(f.pod.sent(a.ID)) != 1 {
		t.Fatalf("control: the restore was not cut off: %v, sent %q", err, f.pod.sent(a.ID))
	}
	f.wake()
	f.wake()
	if r.read("tmp/r/f") != "second" || r.read("tmp/r/.git/only-first") != "(none)" {
		t.Errorf("the older archive went over the newer files: f is %q, .git/only-first %q", r.read("tmp/r/f"), r.read("tmp/r/.git/only-first"))
	}
	side, _ := filepath.Glob(r.place.Dir + "/older-*")
	if len(side) != 1 || r.read(side[0]+"/tmp/r/f") != "first" {
		t.Errorf("the older files are not apart: %v", side)
	}
	if got := f.pod.sent(a.ID); len(got) != 2 {
		t.Errorf("sent %q, want both messages", got)
	}
}

// TestTheNameOfAnArchiveIsForgottenOnceItIsBack: the next start has nothing to
// put back. A sleep that was called off keeps its name: the archive is the best
// there is of a container that is stopped later.
func TestTheNameOfAnArchiveIsForgottenOnceItIsBack(t *testing.T) {
	f := newSleepFixture(t)
	a, r := f.realAgent(t)
	r.file("tmp/f", "kept", time.Hour)
	name := func() (n string) {
		if err := f.pool.QueryRow(f.sys, `SELECT kept_name FROM agents WHERE id=$1`, a.ID).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	f.prov.stopErr = errors.New("no answer")
	f.staysUp(t, a)
	f.prov.stopErr = nil
	f.srv.AgentSleepPass(f.sys)
	f.exec(t, `UPDATE agents SET wake_wanted_at=now() WHERE id=$1`, a.ID)
	f.wake()
	f.wake()
	if got := f.get(t, a.ID); got.AwaitsWake() || got.Status != agents.StatusRunning || name() == "" {
		t.Fatalf("called off: %s, waking %v, archive %q; want it running and the name kept%s", got.Status, got.Waking(), name(), f.log.about(a))
	}
	f.stop(t, a)
	if err := f.srv.runLifecycleStep(f.asOwner, a.ID, lifecycleStart); err != nil {
		t.Fatal(err)
	}
	f.wake()
	if r.read("tmp/f") != "kept" || name() != "" {
		t.Errorf("after the next start the file is %q and the name %q", r.read("tmp/f"), name())
	}
}

// TestAnEndingContainerDoesNotEndTheWake: right after the Stop, the restore still
// finds the container that made the archive. The new one gets the files, and the
// message only then.
func TestAnEndingContainerDoesNotEndTheWake(t *testing.T) {
	f := newSleepFixture(t)
	a, r := f.realAgent(t)
	r.file("tmp/f", "mine", time.Hour)
	f.sleeps(t, a)
	f.prov.onStart = func(int64) { r.ending = 1 }
	f.say(t, a, "hello")
	f.wake()
	f.wake()
	if r.ending != 0 || len(f.pod.sent(a.ID)) != 0 {
		t.Fatalf("control: the ending container was not asked, or the message went: %q", f.pod.sent(a.ID))
	}
	f.wake()
	f.wake()
	if got := f.pod.sent(a.ID); r.read("tmp/f") != "mine" || len(got) != 1 {
		t.Errorf("the file is %q and %q was sent; want the file back and the message once", r.read("tmp/f"), got)
	}
}

// TestAnArchiveOlderThanTheAgentsWorkGoesApart: the Stop failed after the files
// were kept, and the agent worked on for days until a person stopped it. Its
// start puts nothing over what is there, and the chat says from when the copy is.
func TestAnArchiveOlderThanTheAgentsWorkGoesApart(t *testing.T) {
	for _, how := range []string{"a turn", "a message that waited"} {
		t.Run(how, func(t *testing.T) {
			f := newSleepFixture(t)
			a, r := f.realAgent(t)
			r.file("tmp/f", "days old", time.Hour)
			f.prov.stopErr = errors.New("no answer")
			f.staysUp(t, a)
			f.prov.stopErr = nil
			if how == "a message that waited" {
				f.say(t, a, "hello")
			}
			f.srv.AgentSleepPass(f.sys)
			f.exec(t, `UPDATE agents SET kept_on='2020-01-02 15:04:00+00', activity_at=activity_at-interval '20 years' WHERE id=$1`, a.ID)
			if how == "a turn" {
				f.exec(t, `UPDATE agents SET activity_at='2020-01-03 00:00:00+00' WHERE id=$1`, a.ID)
			}
			f.wake()
			f.wake()
			f.stop(t, a)
			if err := f.srv.runLifecycleStep(f.asOwner, a.ID, lifecycleStart); err != nil {
				t.Fatal(err)
			}
			f.wake()
			if r.read("tmp/f") != "(none)" {
				t.Errorf("the old copy is at its real path: %q", r.read("tmp/f"))
			}
			side, _ := filepath.Glob(r.place.Dir + "/older-*")
			if len(side) != 1 || r.read(side[0]+"/tmp/f") != "days old" {
				t.Fatalf("the old copy is not apart: %v", side)
			}
			if n := f.chatHas(t, a, "made on 2 January 2020, 15:04 UTC, was not put back%"+filepath.Base(side[0])); n != 1 {
				t.Errorf("the chat says %d times from when it is and where, want once", n)
			}
			if f.get(t, a.ID).AwaitsWake() {
				t.Error("the wake did not end")
			}
		})
	}
}

// TestAContainerThatNeverEndedKeepsItsFiles: a Start came right after the Stop,
// and the container lived through both. A minute later its files are taken for
// live, the message goes, and the chat says nothing of files.
func TestAContainerThatNeverEndedKeepsItsFiles(t *testing.T) {
	f := newSleepFixture(t)
	a, r := f.realAgent(t)
	r.file("tmp/f", "live", time.Hour)
	r.stays = true
	f.sleeps(t, a)
	f.say(t, a, "hello")
	f.wake()
	f.wake()
	if len(f.pod.sent(a.ID)) != 0 {
		t.Fatal("the message went while the container may still be ending")
	}
	f.exec(t, `UPDATE agents SET restore_at=restore_at-interval '61 seconds' WHERE id=$1`, a.ID)
	f.wake()
	f.wake()
	if got := f.pod.sent(a.ID); len(got) != 1 || r.read("tmp/f") != "live" || f.chatHas(t, a, "outside its workspace") != 0 {
		t.Errorf("sent %q, the file is %q, and the chat speaks of files %d times", got, r.read("tmp/f"), f.chatHas(t, a, "outside its workspace"))
	}
}

// TestAPersonsStopThatFailsCallsTheSleepOff: it met a sleep whose files were
// kept, and failed; the agent worked on. The copy is old at the next start.
func TestAPersonsStopThatFailsCallsTheSleepOff(t *testing.T) {
	f := newSleepFixture(t)
	a, r := f.realAgent(t)
	r.file("tmp/f", "old", time.Hour)
	f.prov.stopErr = errors.New("no answer")
	f.staysUp(t, a)
	if err := f.srv.runLifecycleStep(f.asOwner, a.ID, lifecycleStop); err == nil {
		t.Fatal("control: the person's Stop worked")
	}
	f.prov.stopErr = nil
	f.exec(t, `UPDATE agents SET activity_at=now()+interval '1 hour' WHERE id=$1`, a.ID)
	f.stop(t, a)
	if err := f.srv.runLifecycleStep(f.asOwner, a.ID, lifecycleStart); err != nil {
		t.Fatal(err)
	}
	f.wake()
	if r.read("tmp/f") != "(none)" || f.chatHas(t, a, "went on working") != 1 {
		t.Errorf("the file is %q, and the chat says %d times that the copy is old", r.read("tmp/f"), f.chatHas(t, a, "went on working"))
	}
}

// TestAWakeEndsOnlyItsOwnStart: the agent was started again while the files of
// the start before were seen to. That one's end is not the new one's.
func TestAWakeEndsOnlyItsOwnStart(t *testing.T) {
	f := newSleepFixture(t)
	a, r := f.realAgent(t)
	r.file("tmp/f", "mine", time.Hour)
	f.sleeps(t, a)
	f.say(t, a, "hello")
	f.wake()
	due, is, err := f.store.BeginRestore(f.sys, a.ID)
	if err != nil || !is || due.Name == "" {
		t.Fatalf("control: %+v %v %v", due, is, err)
	}
	f.exec(t, `UPDATE agents SET restore_at=restore_at+interval '1 second' WHERE id=$1`, a.ID)
	if ended, err := f.store.EndWake(f.sys, a.ID, &due.At); ended || err != nil {
		t.Errorf("the start before ended this one's wake: %v %v", ended, err)
	}
	if again, is, _ := f.store.BeginRestore(f.sys, a.ID); !is || again.Name != due.Name {
		t.Errorf("the archive's name is %q, want %q", again.Name, due.Name)
	}
}

// TestAReplacedContainerGetsTheFilesToo: the container that was given the files
// was gone before muster could tell it that it is recorded.
func TestAReplacedContainerGetsTheFilesToo(t *testing.T) {
	f := newSleepFixture(t)
	a, r := f.realAgent(t)
	r.file("tmp/f", "mine", time.Hour)
	f.sleeps(t, a)
	f.prov.in(a.ID, func(p *podFake) { p.onRecord = func() { p.onRecord = nil; r.start() } })
	f.say(t, a, "hello")
	for range 4 {
		f.wake()
	}
	if got := f.pod.sent(a.ID); r.n != 3 || r.read("tmp/f") != "mine" || len(got) != 1 {
		t.Errorf("container %d has the file %q, sent %q; want it back in the third", r.n, r.read("tmp/f"), got)
	}
}

// TestAFileNotPutBackIntoAnOlderContainerIsWordedSo: not as files of an earlier
// time.
func TestAFileNotPutBackIntoAnOlderContainerIsWordedSo(t *testing.T) {
	f := newSleepFixture(t)
	a, r := f.realAgent(t)
	r.file("tmp/f", "mine", time.Hour)
	f.sleeps(t, a)
	f.prov.onStart = func(int64) { r.write(r.place.Proc+"/uptime", "900000.00 1\n") }
	f.say(t, a, "hello")
	f.wake()
	f.prov.onStart = nil
	f.wake()
	if n, m := f.chatHas(t, a, wakeRefusedFilesText), f.chatHas(t, a, wakeOlderText); n != 1 || m != 0 || r.read("tmp/f") != "(none)" {
		t.Errorf("said %d times why it was not put back and %d times that it is from an earlier time; the file is %q", n, m, r.read("tmp/f"))
	}
}

// TestTheRestoreWindowIsCountedFromItsFirstTry: a start that took ten minutes
// leaves the restore all its time; and past the last try the message still waits
// until that try cannot be writing any more.
func TestTheRestoreWindowIsCountedFromItsFirstTry(t *testing.T) {
	f := newSleepFixture(t)
	a, r := f.realAgent(t)
	r.file("tmp/f", "mine", time.Hour)
	f.sleeps(t, a)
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
	f.sleeps(t, f.idleAgain(t, a))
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
	podstatetest.NeedPerl(t)
	hourAgo := func(f *sleepFixture, a agents.Agent) {
		f.exec(t, `UPDATE agents SET restore_since=restore_since-interval '1 hour' WHERE id=$1`, a.ID)
	}
	f := newSleepFixture(t)
	a := f.agent(t, 3*time.Hour, nil, "")
	for range 2 {
		f.exec(t, `UPDATE agents SET wake_wanted_at=now(), restore_at=now() WHERE id=$1`, a.ID)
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
	f.sleeps(t, b)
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
			f.staysUp(t, a)
			f.prov.stopErr, r.lost = nil, false
			if l, _ := filepath.Glob(r.place.Dir + "/*.tar"); len(l) != 1 {
				t.Fatalf("control: the archives are %v, want one", l)
			}
			f.exec(t, `UPDATE agents SET kickoff_claim_owner='', kickoff_claim_expires_at=NULL WHERE id=$1`, a.ID)
			r.file("tmp/f", "after", 2*time.Hour)
			f.say(t, a, "hello")
			f.srv.AgentSleepPass(f.sys) // settles the mark
			f.exec(t, `UPDATE agents SET wake_wanted_at=now() WHERE id=$1`, a.ID)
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
	f.sleeps(t, a)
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

// movedFailover is the account failover once it moved the agent.
type movedFailover struct {
	AccountFailover
	res ccfailover.Result
}

func (m *movedFailover) Rebinding(int64) (ccfailover.Result, bool) { return m.res, m.res.Moved }

// TestAMessageThatWakesASignedOutAgentGoesToItsNewAccount: the account the agent
// slept on was signed out meanwhile. Its first turn fails for that alone, it is
// moved to another account and gets a new container: the files go along, the
// message is answered there, in its order, and nothing is called a failure.
func TestAMessageThatWakesASignedOutAgentGoesToItsNewAccount(t *testing.T) {
	signedOut := &agents.RuntimeError{Status: http.StatusBadGateway, Type: "auth_failed", Message: "signed out"}
	for name, tc := range map[string]struct {
		moved, acts bool
		sent        string
	}{
		"moved":                       {moved: true, sent: "one,two"},
		"no other account":            {sent: "two"},
		"it had called a tool before": {moved: true, acts: true, sent: "two"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newSleepFixture(t)
			a, r := f.realAgent(t)
			f.exec(t, `UPDATE agents SET outcome='done' WHERE id=$1`, a.ID)
			r.file("tmp/f", "mine", time.Hour)
			f.sleeps(t, a)
			fo := &movedFailover{}
			f.srv.ext.AccountFailover, f.srv.ext.Outcomes = fo, agentoutcome.NewPG(f.pool)
			f.pod.acts = tc.acts
			f.pod.onTurn = func(a agents.Agent) error {
				f.pod.onTurn = func(agents.Agent) error {
					if got := r.read("tmp/f"); got != "mine" {
						t.Errorf("a message reached container %d before its files: %q", r.n, got)
					}
					return nil
				}
				if tc.moved { // the gateway's, before the turn returns
					fo.res = ccfailover.Result{Moved: true, From: a.CCAccount, To: "other"}
					if err := f.srv.failoverPrepare(f.sys, a); err != nil {
						t.Error(err)
					}
					r.stop()
					r.start()
				}
				return signedOut
			}
			f.say(t, a, "one")
			f.say(t, a, "two")
			for range 8 {
				f.wake()
				f.exec(t, `UPDATE agents SET wake_tried_at=now()-interval '2 minutes' WHERE id=$1 AND status='error'`, a.ID)
			}
			if got := strings.Join(f.pod.sent(a.ID), ","); got != tc.sent {
				t.Errorf("answered %q, want %q", got, tc.sent)
			}
			if failed := strings.Contains(f.log.about(a), "failed: a turn failed"); failed != (tc.sent == "two") {
				t.Errorf("it is called failed: %v%s", failed, f.log.about(a))
			}
			if got := r.read("tmp/f"); got != "mine" {
				t.Errorf("in container %d the file is %q", r.n, got)
			}
		})
	}
}

// TestAStopBeforeTheFilesAreBackDoesNotMakeThemOld: a person stops an agent whose
// files are not back yet, with its terminal open or right after a turn, and
// starts it. The archive is still the newest there is of them.
func TestAStopBeforeTheFilesAreBackDoesNotMakeThemOld(t *testing.T) {
	stopAndStart := func(t *testing.T, f *sleepFixture, a agents.Agent, r *realPod) {
		t.Helper()
		if !f.get(t, a.ID).Waking() {
			t.Fatal("control: its files are not due")
		}
		f.stop(t, a)
		r.deaf = false
		if err := f.srv.runLifecycleStep(f.asOwner, a.ID, lifecycleStart); err != nil {
			t.Fatal(err)
		}
		f.wake()
		if got := r.read("tmp/f"); got != "mine" || f.chatHas(t, a, "went on working") != 0 {
			t.Errorf("the file is %q, and the chat says %d times that it is old%s", got, f.chatHas(t, a, "went on working"), f.log.about(a))
		}
	}
	terminal := func(t *testing.T, f *sleepFixture, a agents.Agent) {
		t.Helper()
		if ok, err := f.store.TouchTerminal(f.asOwner, a.ID); err != nil || !ok {
			t.Fatal(ok, err)
		}
	}
	t.Run("it was moved to another account", func(t *testing.T) {
		f := newSleepFixture(t)
		a, r := f.realAgent(t)
		r.file("tmp/f", "mine", time.Hour)
		kept, err := r.keep()
		if err != nil {
			t.Fatal(err)
		}
		f.exec(t, `UPDATE agents SET message_at=now(), activity_at=now() WHERE id=$1`, a.ID) // the turn that failed
		if err := f.store.MarkMoved(f.asOwner, a.ID, kept.Name); err != nil {
			t.Fatal(err)
		}
		r.stop()
		r.start()
		stopAndStart(t, f, a, r)
	})
	t.Run("it was waking", func(t *testing.T) {
		f := newSleepFixture(t)
		a, r := f.realAgent(t)
		r.file("tmp/f", "mine", time.Hour)
		f.sleeps(t, a)
		r.deaf = true
		f.say(t, a, "hello")
		f.wake()
		f.wake()
		terminal(t, f, a)
		stopAndStart(t, f, a, r)
	})
	for name, passes := range map[string]int{"it was started after a sleep that was called off": 1, "the same, before its first try": 0} {
		t.Run(name, func(t *testing.T) {
			f := newSleepFixture(t)
			a, r := f.realAgent(t)
			r.file("tmp/f", "mine", time.Hour)
			f.prov.stopErr = errors.New("no answer")
			f.staysUp(t, a)
			f.prov.stopErr = nil
			f.srv.AgentSleepPass(f.sys)
			f.stop(t, a)
			r.deaf = true
			if err := f.srv.runLifecycleStep(f.asOwner, a.ID, lifecycleStart); err != nil {
				t.Fatal(err)
			}
			for range passes {
				f.wake()
			}
			terminal(t, f, a)
			stopAndStart(t, f, a, r)
		})
	}
	t.Run("a sleep that is let go late meets the start after a Stop", func(t *testing.T) {
		f := newSleepFixture(t)
		a, r := f.realAgent(t)
		r.file("tmp/f", "mine", time.Hour)
		f.sleeps(t, a)
		r.deaf = true
		f.say(t, a, "hello")
		f.wake()
		f.wake()
		if _, err := f.store.AbortSleep(f.asOwner, a.ID); err != nil {
			t.Fatal(err)
		}
		terminal(t, f, a)
		stopAndStart(t, f, a, r)
	})
}

// TestTheFirstOfTwoChatsDoesNotLeaveTheOthersFiles: two chats of a woken agent
// are delivered to; the first's turn is over when the second's fails on the
// account and the agent is moved.
func TestTheFirstOfTwoChatsDoesNotLeaveTheOthersFiles(t *testing.T) {
	f := newSleepFixture(t)
	a, r := f.realAgent(t)
	r.file("tmp/f", "mine", time.Hour)
	one, err := f.store.CreateSession(f.asOwner, a.ID, a.Name)
	if err != nil {
		t.Fatal(err)
	}
	two, err := f.store.CreateSession(f.asOwner, a.ID, a.Name)
	if err != nil {
		t.Fatal(err)
	}
	f.sleeps(t, a)
	fo := &movedFailover{}
	f.srv.ext.AccountFailover = fo
	delivering := func() int {
		f.srv.wakeDeliveries.mu.Lock()
		defer f.srv.wakeDeliveries.mu.Unlock()
		return len(f.srv.wakeDeliveries.m)
	}
	var turns atomic.Int32
	f.pod.onTurn = func(a agents.Agent) error {
		switch turns.Add(1) {
		case 1: // the other chat's begins during this one, and has its turn after it
			f.exec(t, `UPDATE agent_wake_queue SET claimed_at=NULL WHERE session_id=$1`, two.ID)
			eventuallyAPI(t, "the second chat's turn", func() bool {
				f.srv.AgentWakePass(f.sys)
				return f.srv.sessionTurns.inFlight(two.SessionKey)
			})
		case 2:
			eventuallyAPI(t, "the first chat's turn to end", func() bool { return delivering() == 1 })
			fo.res = ccfailover.Result{Moved: true, From: a.CCAccount, To: "other"}
			if err := f.srv.failoverPrepare(f.sys, a); err != nil {
				t.Error(err)
			}
			r.stop()
			r.start()
			return &agents.RuntimeError{Status: http.StatusBadGateway, Type: "auth_failed"}
		}
		return nil
	}
	f.sayIn(t, a, one, "one")
	f.sayIn(t, a, two, "two")
	f.exec(t, `UPDATE agent_wake_queue SET claimed_at=now()+interval '1 day' WHERE session_id=$1`, two.ID) // not yet
	// Not f.wake: it waits on the group its passes add to, and the first turn
	// above runs passes of its own meanwhile.
	busy := func(k *keyedWork) int {
		k.mu.Lock()
		defer k.mu.Unlock()
		return len(k.busy)
	}
	for range 5 {
		f.exec(t, `UPDATE agent_wake_queue SET claimed_at=claimed_at-interval '10 minutes' WHERE owner_id=$1 AND state='waiting'`, f.owner)
		f.srv.AgentWakePass(f.sys)
		eventuallyAPI(t, "the pass and its deliveries to end", func() bool { return busy(&f.srv.wakeWork) == 0 && delivering() == 0 })
	}
	if got := f.pod.sent(a.ID); len(got) != 2 || turns.Load() != 3 || r.read("tmp/f") != "mine" {
		t.Errorf("answered %q in %d turns, and the file is %q%s", got, turns.Load(), r.read("tmp/f"), f.log.about(a))
	}
}

// TestWhyAnAgentStaysAwakeIsOneLine: the reason can hold what a container said,
// which starts no line of its own in muster's log.
func TestWhyAnAgentStaysAwakeIsOneLine(t *testing.T) {
	f := newSleepFixture(t)
	a := f.agent(t, time.Hour, nil, "outcome='done'")
	f.prov.in(a.ID, func(p *podFake) { p.unreadable = errors.New("no\nagent-sleep: " + a.Name + " forged") })
	f.staysUp(t, a)
	if got := f.log.about(a); !strings.Contains(got, "stays awake: ") || strings.Contains(got, "\n  agent-sleep: "+a.Name+" forged") {
		t.Errorf("it is not one line:%s", got)
	}
}
