package githubapp

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// TestBotUserIDReadsTheBotAccountWithNoCredential: GET /users/<slug>[bot]
// (escaped), with NO Authorization header (an App's JWT cannot read /users),
// answers the bot's id; an answer that is not that bot account — another
// login, a User, no id — and a non-2xx are errors.
func TestBotUserIDReadsTheBotAccountWithNoCredential(t *testing.T) {
	var gotPath, gotAuth string
	answer := `{"id":4242,"login":"fixture-app[bot]","type":"Bot"}`
	status := http.StatusOK
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotAuth = r.URL.EscapedPath(), r.Header.Get("Authorization")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, answer)
	}))
	defer srv.Close()
	app, err := New(Config{AppID: 12345, PrivateKey: key(t), BaseURL: srv.URL, Accounts: []Account{{Login: "example-org", ID: 4200}}})
	if err != nil {
		t.Fatal(err)
	}
	id, err := app.BotUserID(context.Background(), "fixture-app")
	if err != nil || id != 4242 {
		t.Fatalf("BotUserID = %d, %v; want 4242", id, err)
	}
	if gotPath != "/users/fixture-app%5Bbot%5D" || gotAuth != "" {
		t.Fatalf("request path %q, Authorization %q; want the escaped bot login and no credential", gotPath, gotAuth)
	}
	for name, c := range map[string]struct {
		body   string
		status int
	}{
		"another login": {`{"id":4242,"login":"other-app[bot]","type":"Bot"}`, http.StatusOK},
		"a user":        {`{"id":4242,"login":"fixture-app[bot]","type":"User"}`, http.StatusOK},
		"no id":         {`{"login":"fixture-app[bot]","type":"Bot"}`, http.StatusOK},
		"a 404":         {`{"message":"Not Found"}`, http.StatusNotFound},
	} {
		answer, status = c.body, c.status
		if id, err := app.BotUserID(context.Background(), "fixture-app"); err == nil || id != 0 {
			t.Errorf("%s: BotUserID = %d, %v; want an error", name, id, err)
		} else if !strings.Contains(err.Error(), "fixture-app") {
			t.Errorf("%s: the error does not name the bot: %v", name, err)
		}
	}
}
