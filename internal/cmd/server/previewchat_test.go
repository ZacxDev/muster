package server

import (
	"io/fs"
	"strings"
	"testing"
)

// TestPreviewChatConfiguration: the management key's file is the switch; a
// limit, cap or model without it is refused; with it the defaults are $5 and
// $1 and the model is stored without its openrouter/ prefix.
func TestPreviewChatConfiguration(t *testing.T) {
	env := func(kv map[string]string) func(string) string { return func(k string) string { return kv[k] } }
	var c config
	if err := c.applyPreviewChat(env(nil)); err != nil || c.PreviewChat.On {
		t.Fatalf("unset: %v, on=%v; want off", err, c.PreviewChat.On)
	}
	for _, name := range []string{envPreviewChatKeyLimitUSD, envPreviewChatDailyUSD, envPreviewChatModel} {
		var c config
		v := "2"
		if name == envPreviewChatModel {
			v = "example/model"
		}
		if err := c.applyPreviewChat(env(map[string]string{name: v})); err == nil || !strings.Contains(err.Error(), "nothing reads it") {
			t.Errorf("%s without the file: %v; want a refusal", name, err)
		}
	}
	c = config{}
	if err := c.applyPreviewChat(env(map[string]string{envPreviewChatProvisioningKeyFile: "/run/x/key"})); err != nil {
		t.Fatal(err)
	}
	if pc := c.PreviewChat; !pc.On || pc.KeyFile != "/run/x/key" || pc.LimitUSD != 5 || pc.DailyUSD != 1 || pc.Model != DefaultPreviewChatModel {
		t.Fatalf("defaults: %+v", pc)
	}
	c = config{}
	if err := c.applyPreviewChat(env(map[string]string{envPreviewChatProvisioningKeyFile: "/k", envPreviewChatModel: "openrouter/example/model",
		envPreviewChatDailyUSD: "0"})); err == nil {
		t.Fatal("a $0 daily cap was accepted")
	}
}

// TestTheManagementKeyIsReadFromItsFileAndNeverEchoed: a missing, empty,
// multi-line file, or one holding the agents' key, is refused with the path's
// reason and never the contents; a good file answers the key.
func TestTheManagementKeyIsReadFromItsFileAndNeverEchoed(t *testing.T) {
	const secret = "sk-or-mgmt-example-secret-not-real"
	cfg := config{AgentOpenRouterKey: "sk-or-v1-example-agents-not-real"}
	cfg.PreviewChat.KeyFile = "/k"
	read := func(body string, err error) func(string) ([]byte, error) {
		return func(string) ([]byte, error) { return []byte(body), err }
	}
	for name, r := range map[string]func(string) ([]byte, error){
		"missing":        read("", &fs.PathError{Op: "open", Path: "/k", Err: fs.ErrNotExist}),
		"empty":          read("\n", nil),
		"two lines":      read(secret+"\n"+secret+"\n", nil),
		"the agents key": read(cfg.AgentOpenRouterKey+"\n", nil),
	} {
		if _, err := readManagementKey(cfg, r); err == nil || strings.Contains(err.Error(), "sk-or") {
			t.Errorf("%s: %v; want a refusal that names no key", name, err)
		}
	}
	if k, err := readManagementKey(cfg, read(secret+"\n", nil)); err != nil || k != secret {
		t.Fatalf("a good file: %q %v", k, err)
	}
}
