// Command askstepupfix is the ask-page-stepup browser spec's fixture
// (e2e/tests/ask-page-stepup.spec.ts): a chief's dispatch APPROVAL card for
// the owner — an owner card with the approval card's options and its card hold
// (door "card", approval), the rows internal/api dispatch_approval.go files —
// so the card's answer needs a fresh sign-in (approvalSurfaceRefusal) and its
// page draws the answer form data-step-up-form (cardStepUpWhy). What the page
// does with it, and the answer, are muster-server's own.
//
//	DATABASE_URL=…_e2e go run ./e2e/askstepupfix card <owner>
//	DATABASE_URL=…_e2e go run ./e2e/askstepupfix ask <owner> <ask-id>
//	DATABASE_URL=…_e2e go run ./e2e/askstepupfix clear <owner> <ask-id>
//
// card prints the new card's id; ask prints its status and answer as JSON;
// clear deletes it.
//
// 🔴 IT REFUSES ANY DATABASE WHOSE NAME DOES NOT END IN "_e2e" (e2edb.Check).
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"time"

	"github.com/ZacxDev/muster/e2e/internal/e2edb"
	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/db"
	"github.com/ZacxDev/muster/internal/plugins"
)

// The approval card's two options (internal/api dispatch_approval.go
// approveLabel, declineLabel): "Don't start" is what marks an owner card as
// one that may be an approval card.
const (
	approveLabel = "Approve and start"
	declineLabel = "Don't start"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "askstepupfix:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	dsn := os.Getenv("DATABASE_URL")
	if err := e2edb.Check(dsn); err != nil {
		return err
	}
	if len(args) < 2 {
		return fmt.Errorf("usage: askstepupfix card <owner> | ask|clear <owner> <ask-id>")
	}
	owner, err := strconv.ParseInt(args[1], 10, 64)
	if err != nil || owner <= 0 {
		return fmt.Errorf("owner %q is not a user id", args[1])
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	pool, err := db.Connect(ctx, dsn)
	if err != nil {
		return err
	}
	defer pool.Close()
	role := authz.RoleMember
	if owner == authz.OperatorUserID {
		role = authz.RoleAdmin
	}
	as := authz.WithPrincipal(ctx, authz.Principal{UserID: owner, Role: role, Via: authz.ViaSession})
	att := attention.NewPG(pool)
	switch args[0] {
	case "card":
		if len(args) != 2 {
			return fmt.Errorf("usage: askstepupfix card <owner>")
		}
		hold, err := plugins.NewHoldObject()
		if err != nil {
			return err
		}
		a, err := att.Create(as, attention.New{Asker: attention.Asker{System: true, Label: attention.SystemAskerLabel},
			Question: "Start this agent?", Options: []string{approveLabel, declineLabel}, OwnerCard: true,
			With: &attention.WithAudit{Action: plugins.ActionDispatchHeld, Object: hold, Detail: func(id int64) map[string]any {
				return map[string]any{"door": plugins.CardHoldDoor, "ask_id": id, "approval": true}
			}}})
		if err != nil {
			return err
		}
		// The positive control: the hold reads back as this card's.
		if _, err := plugins.NewPG(pool).CardHoldByAsk(as, a.ID); err != nil {
			return fmt.Errorf("the card's hold does not read back: %w", err)
		}
		fmt.Println(a.ID)
		return nil
	case "ask", "clear":
		if len(args) != 3 {
			return fmt.Errorf("usage: askstepupfix %s <owner> <ask-id>", args[0])
		}
		id, err := strconv.ParseInt(args[2], 10, 64)
		if err != nil {
			return err
		}
		if args[0] == "clear" {
			_, err := pool.Exec(ctx, `DELETE FROM attention_asks WHERE id = $1`, id)
			return err
		}
		a, err := att.Get(as, id)
		if err != nil {
			return err
		}
		return json.NewEncoder(os.Stdout).Encode(map[string]any{"status": a.Status, "answer": a.Answer})
	}
	return fmt.Errorf("unknown command %q", args[0])
}
