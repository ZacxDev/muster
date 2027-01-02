package db_test

import (
	"bytes"
	"context"
	"errors"
	"log"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/db"
	"github.com/ZacxDev/muster/internal/dbtest"
)

// connectThrough returns Connect's error and how many pooler warnings it logged.
func connectThrough(t *testing.T, dsn string) (warnings int, err error) {
	t.Helper()
	var logs bytes.Buffer
	old := log.Writer()
	log.SetOutput(&logs)
	defer log.SetOutput(old)
	ctx, cancel := context.WithTimeout(db.AsMigratorForTest(context.Background()), 30*time.Second)
	defer cancel()
	pool, err := db.Connect(ctx, dsn)
	if err == nil {
		pool.Close()
	}
	return strings.Count(logs.String(), "make sure the pooler uses session pooling, or point DATABASE_URL directly at Postgres"), err
}

func TestConnectRefusesAPoolerThatLosesSessionSettings(t *testing.T) {
	for name, p := range map[string]*dbtest.Pooler{
		"the last used server session first": {Size: 20},
		"round robin":                        {Size: 3, RoundRobin: true},
		"one server session":                 {Size: 1},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := connectThrough(t, p.Start(t, dbtest.DSN(t)))
			if !errors.Is(err, db.ErrSessionSettingsLost) {
				t.Fatalf("Connect = %v, want ErrSessionSettingsLost", err)
			}
		})
	}
}

func TestConnectAcceptsSessionPooling(t *testing.T) {
	p := &dbtest.Pooler{Size: 20, Session: true}
	warnings, err := connectThrough(t, p.Start(t, dbtest.DSN(t)))
	if err != nil {
		t.Fatalf("Connect = %v, want a pool", err)
	}
	if warnings != 1 {
		t.Errorf("Connect warned %d times about the pooler, want once", warnings)
	}
	// The check did run: the pool's own connection and the seven it opens.
	if n := p.Clients(); n != 8 {
		t.Errorf("the pooler saw %d connections, want 8", n)
	}
}

// Session pooling with no server session to spare: the check cannot finish,
// and that is no reason to refuse.
func TestConnectAcceptsSessionPoolingWithNoSessionToSpare(t *testing.T) {
	db.ShortenPoolerProbeForTest(t, 300*time.Millisecond)
	for _, size := range []int{1, 3} {
		warnings, err := connectThrough(t, (&dbtest.Pooler{Size: size, Session: true}).Start(t, dbtest.DSN(t)))
		if err != nil || warnings != 1 {
			t.Errorf("%d server sessions: Connect = %v with %d warnings, want a pool and one", size, err, warnings)
		}
	}
}

// A direct connection is recognised as one: no check, and no warning.
func TestConnectRecognisesADirectConnection(t *testing.T) {
	if warnings, err := connectThrough(t, dbtest.DSN(t)); err != nil || warnings != 0 {
		t.Errorf("Connect = %v with %d warnings, want a pool and none", err, warnings)
	}
	ctx, cancel := context.WithTimeout(db.AsMigratorForTest(context.Background()), 30*time.Second)
	defer cancel()
	pool, err := db.Connect(ctx, dbtest.DSN(t))
	if err != nil {
		t.Fatalf("Connect = %v, want a pool", err)
	}
	defer pool.Close()
	direct, err := db.ConnectedDirectlyForTest(ctx, pool)
	if err != nil || !direct {
		t.Errorf("connectedDirectly = %v, %v; want true", direct, err)
	}
}
