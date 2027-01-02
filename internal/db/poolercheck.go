package db

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log"
	"strconv"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// muster needs the settings it makes on a database session to last from one
// statement to the next. A direct connection and a pooler in session mode keep
// them; a pooler in transaction or statement mode does not, and Connect says so.

// ErrSessionSettingsLost is Connect's refusal. Trying again cannot help.
var ErrSessionSettingsLost = errors.New("DATABASE_URL goes through a connection pooler that does not keep " +
	"session settings between statements (transaction or statement pooling), which muster needs: " +
	"switch the pooler to session pooling, or point DATABASE_URL directly at Postgres")

const (
	// poolerProbeMaxConns bounds the connections the check opens. It needs two
	// of them to reach the same pooler process, which is certain only when there
	// are fewer processes than connections.
	poolerProbeMaxConns = 8
	// poolerProbeRounds is how often every connection reads its setting back at
	// once, after the one-by-one pass: for a pooler that is busy meanwhile.
	poolerProbeRounds = 5
)

// poolerProbeBudget bounds each of the check's two phases (opening, reading
// back). A variable so a test can shorten it.
var poolerProbeBudget = 5 * time.Second

// checkSessionSettings returns ErrSessionSettingsLost when it has SEEN a
// session setting not survive, and nil otherwise.
//
// 🔴 ONLY A LOST SETTING REFUSES. On a direct connection or under session
// pooling a setting cannot change between two statements of one connection, so
// neither can be refused.
//
// Every other outcome behind a pooler is one warning that names the
// requirement: the check may not have finished (a slow database, no free
// connection), and one that saw nothing wrong is not proof
// (poolerProbeMaxConns).
func checkSessionSettings(ctx context.Context, cfg *pgxpool.Config) error {
	// One fewer than the pool may hold (it holds one now), so the check stays
	// inside what the operator sized the database for.
	n := min(max(int(cfg.MaxConns)-1, 2), poolerProbeMaxConns)
	lost, err := settingsLost(ctx, &cfg.ConnConfig.Config, n)
	if lost {
		return ErrSessionSettingsLost
	}
	why := "cannot be certain of that"
	if err != nil {
		why = fmt.Sprintf("did not finish (%v)", err)
	}
	log.Printf("muster: db: WARNING: DATABASE_URL goes through a connection pooler. muster needs session settings "+
		"to last between statements, and its startup check %s: make sure the pooler uses session pooling, "+
		"or point DATABASE_URL directly at Postgres.", why)
	return nil
}

// connectedDirectly: the process id the server gave at connect is the one
// running the statements. A pooler answers the connect itself, with an id of
// its own. This is all the check costs with no pooler between.
func connectedDirectly(ctx context.Context, conn *pgconn.PgConn) (bool, error) {
	pid, err := simpleValue(ctx, conn, `SELECT pg_backend_pid()`)
	return err == nil && pid == strconv.FormatUint(uint64(conn.PID()), 10), err
}

// settingsLost opens n connections, gives each its own value of one setting,
// and reports whether any of them then reads something else.
//
// Each reads its value straight back, and all read again once every value is
// set: a pooler may use its server sessions in turn or prefer the last one, and
// each way shows in one of the two. err is why the check is incomplete.
func settingsLost(ctx context.Context, cfg *pgconn.Config, n int) (lost bool, err error) {
	type probe struct {
		conn *pgconn.PgConn
		want string
	}
	var conns []*pgconn.PgConn
	var probes []probe // those whose value was set
	defer func() {
		closeCtx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		for _, c := range conns {
			_ = c.Close(closeCtx)
		}
	}()
	const read = `SELECT current_setting('muster.pooler_check', true)`

	openCtx, cancel := context.WithTimeout(ctx, poolerProbeBudget)
	defer cancel()
	for range n {
		conn, cerr := pgconn.ConnectConfig(openCtx, cfg)
		if cerr != nil {
			err = cerr
			break
		}
		conns = append(conns, conn)
		p := probe{conn, rand.Text()}
		if _, err = simpleValue(openCtx, conn, `SELECT set_config('muster.pooler_check', '`+p.want+`', false)`); err != nil {
			break
		}
		probes = append(probes, p)
		got, rerr := simpleValue(openCtx, conn, read)
		if rerr != nil {
			err = rerr
			break
		}
		if got != p.want {
			return true, nil
		}
	}

	readCtx, cancelRead := context.WithTimeout(ctx, poolerProbeBudget)
	defer cancelRead()
	for _, p := range probes {
		got, rerr := simpleValue(readCtx, p.conn, read)
		if rerr != nil {
			err = rerr
			continue
		}
		if got != p.want {
			return true, nil
		}
	}
	for range poolerProbeRounds {
		got, errs := make([]string, len(probes)), make([]error, len(probes))
		var wg sync.WaitGroup
		for i, p := range probes {
			wg.Go(func() { got[i], errs[i] = simpleValue(readCtx, p.conn, read) })
		}
		wg.Wait()
		for i, p := range probes {
			if errs[i] != nil {
				err = errs[i]
			} else if got[i] != p.want {
				return true, nil
			}
		}
	}
	return false, err
}

// simpleValue runs a one-value query with no prepared statement, which a
// pooler may lose as well.
func simpleValue(ctx context.Context, conn *pgconn.PgConn, sql string) (string, error) {
	res, err := conn.Exec(ctx, sql).ReadAll()
	if err != nil {
		return "", err
	}
	if len(res) != 1 || len(res[0].Rows) != 1 || len(res[0].Rows[0]) != 1 {
		return "", fmt.Errorf("unexpected answer to %q", sql)
	}
	return string(res[0].Rows[0][0]), nil
}

// preparedStatementLost: the ping failed on a prepared statement that exists
// already or not at all (SQLSTATE 42P05, 26000), another thing such a pooler
// does not keep. checkSessionSettings then says what is wrong, if it is that.
func preparedStatementLost(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && (pgErr.Code == "42P05" || pgErr.Code == "26000")
}
