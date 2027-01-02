// Command landerfix puts changes into the Lander's tables for the lander-live
// browser spec (e2e/tests/lander-live.spec.ts), whose server cannot reach
// GitHub: asking for one needs it, and nothing else in the spec does.
//
//	DATABASE_URL=…_e2e go run ./e2e/landerfix seed <n>   # the Lander's rows gone, #1 … #n wait
//	DATABASE_URL=…_e2e go run ./e2e/landerfix add <pr>   # one more waits
//	DATABASE_URL=…_e2e go run ./e2e/landerfix question <pr> <keys> <sentences>   # it needs its owner's yes; the keys are 1:0,1:1
//	DATABASE_URL=…_e2e go run ./e2e/landerfix clear
//
// 🔴 IT WRITES PAST THE SERVER, which hears nothing of it: an open page follows
// only once the server itself writes, or the page's stream is new. IT REFUSES
// ANY DATABASE WHOSE NAME DOES NOT END IN "_e2e" (e2edb.Check).
package main

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"time"

	"github.com/ZacxDev/muster/e2e/internal/e2edb"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/db"
	"github.com/ZacxDev/muster/internal/lander"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "landerfix:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	dsn := os.Getenv("DATABASE_URL")
	if err := e2edb.Check(dsn); err != nil {
		return err
	}
	if len(args) == 0 {
		return fmt.Errorf("usage: landerfix seed <n> | add <pr> | question <pr> <keys> <sentences> | clear")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	pool, err := db.Connect(ctx, dsn)
	if err != nil {
		return err
	}
	defer pool.Close()
	as := authz.Operator(ctx)
	add := func(pr int) error {
		sha := fmt.Sprintf("%040x", 0xe2e000+pr)
		c, _, err := lander.NewPG(pool).Ask(as, lander.Change{PR: pr, HeadSHA: sha, Title: fmt.Sprintf("Change number %d", pr), AskedBy: "a session", WaitingOn: "Two reviewers are reading it.",
			Paths: []string{fmt.Sprintf("dir%d/file.go", pr)}, Tokens: []string{"branch:topic-" + strconv.Itoa(pr)}, AskedAt: time.Now()})
		if err != nil {
			return err
		}
		for _, v := range []string{"claude", "codex"} {
			if _, err := pool.Exec(as, `INSERT INTO lander_reviews (change_id, vendor, head_sha, queued_at) VALUES ($1, $2, $3, now())`, c.ID, v, sha); err != nil {
				return err
			}
		}
		return nil
	}
	if args[0] == "add" && len(args) == 2 {
		pr, err := strconv.Atoi(args[1])
		if err != nil {
			return err
		}
		return add(pr)
	}
	if args[0] == "question" && len(args) == 4 {
		tag, err := pool.Exec(as, `UPDATE lander_changes SET state = 'needs_owner', kind = 'gate', waiting_on = '', gate_files = '{a}', gate_shown = string_to_array($2, ','), reason = $3
			WHERE pr = $1::int AND state IN ('waiting', 'needs_owner')`, args[1], args[2], args[3])
		if err == nil && tag.RowsAffected() != 1 {
			err = fmt.Errorf("%d changes, want 1", tag.RowsAffected())
		}
		return err
	}
	n := 0
	if args[0] == "seed" && len(args) == 2 {
		if n, err = strconv.Atoi(args[1]); err != nil {
			return err
		}
	} else if args[0] != "clear" {
		return fmt.Errorf("unknown command %q", args)
	}
	// Not lander_state: a server that runs holds its lead there.
	for _, t := range []string{"lander_reviews", "lander_matches", "lander_records", "lander_changes", "lander_batches"} {
		if _, err := pool.Exec(as, `DELETE FROM `+t); err != nil {
			return err
		}
	}
	for pr := 1; pr <= n; pr++ {
		if err := add(pr); err != nil {
			return err
		}
	}
	return nil
}
