package server

import (
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/ZacxDev/muster/internal/push"
)

// --- the server's own secrets, generated at boot -----------------------------
//
// With MUSTER_STATE_DIR set (the Compose stack sets it to its `secrets`
// volume), the server makes what muster-init used to make, before it reads its
// configuration: each of these that the environment does not set, and that
// its _FILE does not already hold, is generated ONCE into a file and kept
// there on every later boot.
//
//	the sign-in password   MUSTER_UI_PASSWORD        ui_password
//	the hook token         MUSTER_HOOK_TOKEN         hook_token
//	the Web Push keys      MUSTER_VAPID_*_KEY        vapid_public_key, vapid_private_key
//
// A secret's file is its _FILE when that is set, else <MUSTER_STATE_DIR>/<name>
// (so the server and `show-secret` read the same file either way). Without
// MUSTER_STATE_DIR nothing is generated and nothing changes: Kubernetes and
// every other deployment supply their values themselves.
//
// 🔴 VALIDATE FIRST, WRITE SECOND. The whole configuration (loadConfig,
// validate, and the sign-in password's floor) is checked against the files AS
// THIS BOOT WOULD LEAVE THEM, before anything is written. A refusal writes
// nothing, so fixing .env and starting again starts from exactly the state
// before. It is checked on every boot with MUSTER_STATE_DIR, not only on one
// that generates, so whether a setting is refused never depends on whether
// this boot happened to make a file (muster-init's rule, kept).
//
// 🔴 THE LOCK ONLY WHEN WRITING. On a boot that has every file already (every
// boot after the first, and every install upgraded from muster-init) nothing
// is written and the lock file is never opened: muster-init left it owned by
// root, and this process is not root. A boot that must write takes an
// exclusive flock on <dir>/.lock (lockSecrets, secretfiles.go) and plans
// again under it, so two boots at once on one volume make ONE set: the second
// finds the first's files and writes nothing.
//
// 🔴 A DIRECTORY THIS PROCESS CANNOT WRITE, WITH A VALUE MISSING, IS A REFUSAL
// NAMING THE VARIABLE. Booting without it would mean no sign-in (no password),
// an unarmed machine API (no hook token), or push silently off.
//
// 🔴 THE PASSWORD IS NEVER PRINTED. The log names the command that shows it
// (show-secret), so the sign-in password is not left in a container log that
// may be shipped elsewhere (docs/quickstart-local.md). compose-init, kept for
// old compose files, still prints it as it always did.
//
// 🔴 AN .env THAT SETS POSTGRES_PASSWORD GETS NO GENERATED PUSH KEYS: that is
// an install from before generated secrets, whose push is on or off by its
// own .env (compose-init's rule, kept as written).

// bootSecretList is every secret the boot may generate. A literal of keyed
// constants, ranged over where each name is read, so internal/modulegate's env
// reader resolves every name (as withSecretFilesFrom's list is). pushKey: one
// half of the Web Push pair, which is generated as a pair or not at all.
var bootSecretList = []struct {
	env, fileEnv, name, what string
	pushKey                  bool
}{
	{env: envUIPassword, fileEnv: envUIPasswordFile, name: secretUIPassword, what: bootWhatPassword},
	{env: envHookToken, fileEnv: envHookTokenFile, name: secretHookToken, what: "the hook token"},
	{env: envVAPIDPublicKey, fileEnv: envVAPIDPublicKeyFile, name: secretVAPIDPublic, what: bootWhatPush, pushKey: true},
	{env: envVAPIDPrivateKey, fileEnv: envVAPIDPrivateKeyFile, name: secretVAPIDPrivate, what: bootWhatPush, pushKey: true},
}

const (
	bootWhatPassword = "the sign-in password"
	bootWhatPush     = "the Web Push keys"
)

// bootSecretsResult is what ensureBootSecrets did, for the boot's log.
type bootSecretsResult struct {
	// Generated names what was written ("the sign-in password", …); empty when
	// nothing was.
	Generated []string
	Dir       string
}

// ensureBootSecrets generates the missing secrets (see the header) and returns
// getenv with every _FILE twin resolved, exactly as withSecretFiles does,
// reading the files as this boot left them. Without MUSTER_STATE_DIR it is
// withSecretFiles(getenv).
func ensureBootSecrets(getenv func(string) string) (func(string) string, bootSecretsResult, error) {
	dir := strings.TrimSpace(getenv(envStateDir))
	if dir == "" {
		resolved, err := withSecretFiles(getenv)
		return resolved, bootSecretsResult{}, err
	}
	res := bootSecretsResult{Dir: dir}
	withPaths := bootSecretPaths(getenv, dir)

	// THE PLAN, unlocked: what is missing now.
	plan, err := planBootSecrets(withPaths)
	if err != nil {
		return nil, res, err
	}
	// THE CHECK, against the files as the plan would leave them.
	if err := checkBootConfig(withPaths, plan); err != nil {
		return nil, res, err
	}
	if len(plan) == 0 {
		resolved, err := withSecretFiles(withPaths)
		return resolved, res, err
	}

	// Something must be written: the directory must be ours to write.
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, res, notWritable(dir, plan, err)
	}
	unlock, err := lockSecrets(dir, func(format string, a ...any) {
		fmt.Fprintf(os.Stderr, "secrets: WARNING: "+format+"\n", a...)
	})
	if err != nil {
		return nil, res, notWritable(dir, plan, err)
	}
	defer unlock()

	// Under the lock, again: another boot may have written them meanwhile.
	plan, err = planBootSecrets(withPaths)
	if err != nil {
		return nil, res, err
	}
	if err := checkBootConfig(withPaths, plan); err != nil {
		return nil, res, err
	}
	store := secretStore{uid: -1, gid: -1}
	for _, p := range plan {
		store.dir = filepath.Dir(p.path)
		if err := store.write(filepath.Base(p.path), p.value); err != nil {
			return nil, res, notWritable(dir, plan, err)
		}
		if n := len(res.Generated); n == 0 || res.Generated[n-1] != p.what {
			res.Generated = append(res.Generated, p.what)
		}
	}
	resolved, err := withSecretFiles(withPaths)
	return resolved, res, err
}

// bootSecretPaths is getenv with each generated secret's _FILE defaulted to
// <dir>/<name> when it is unset.
func bootSecretPaths(getenv func(string) string, dir string) func(string) string {
	def := map[string]string{}
	for _, s := range bootSecretList {
		if strings.TrimSpace(getenv(s.fileEnv)) == "" {
			def[s.fileEnv] = filepath.Join(dir, s.name)
		}
	}
	through := getenv
	return func(name string) string {
		if v, ok := def[name]; ok {
			return v
		}
		return through(name)
	}
}

// plannedSecret is one file this boot would write.
type plannedSecret struct {
	env, path, value, what string
}

// planBootSecrets is every file this boot must write, with its new value.
func planBootSecrets(getenv func(string) string) ([]plannedSecret, error) {
	var plan, pushPlan []plannedSecret
	pushSet, pushMissing := false, false
	for _, s := range bootSecretList {
		path := strings.TrimSpace(getenv(s.fileEnv))
		set := getenv(s.env) != ""
		kept, err := keptSecret(s.fileEnv, path)
		if err != nil {
			return nil, err
		}
		if s.pushKey {
			pushSet = pushSet || set
			pushMissing = pushMissing || kept == ""
			pushPlan = append(pushPlan, plannedSecret{env: s.env, path: path, what: s.what})
			continue
		}
		if set || kept != "" {
			continue
		}
		value := randomSecret(18) // the sign-in password
		if s.name == secretHookToken {
			value = hex.EncodeToString(randomBytes(32))
		}
		plan = append(plan, plannedSecret{env: s.env, path: path, value: value, what: s.what})
	}
	// The Web Push pair: as a pair, unless the environment sets either key or
	// is an old install's (POSTGRES_PASSWORD; see the header).
	if !pushSet && getenv(envPostgresPassword) == "" && pushMissing {
		priv, pub, err := push.GenerateVAPIDKeys()
		if err != nil {
			return nil, fmt.Errorf("vapid: %v", err)
		}
		for _, p := range pushPlan {
			p.value = priv
			if p.env == envVAPIDPublicKey {
				p.value = pub
			}
			plan = append(plan, p)
		}
	}
	return plan, nil
}

// keptSecret is the value the file at path holds (trimmed), or "" when there
// is none: no file, or a blank one (both mean "not made yet"). A file that
// exists and cannot be read is an error naming fileEnv: a broken volume, not
// a choice.
func keptSecret(fileEnv, path string) (string, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("%s=%s: %v", fileEnv, path, err)
	}
	return strings.TrimSpace(string(b)), nil
}

// checkBootConfig is the server's whole boot check (loadConfig, validate, and
// the sign-in password's floor) against the files as plan would leave them.
func checkBootConfig(getenv func(string) string, plan []plannedSecret) error {
	planned := map[string]string{}
	for _, p := range plan {
		planned[filepath.Clean(p.path)] = p.value + "\n"
	}
	resolved, err := withSecretFilesFrom(getenv, func(path string) ([]byte, error) {
		if v, ok := planned[filepath.Clean(path)]; ok {
			return []byte(v), nil
		}
		return os.ReadFile(path)
	})
	if err != nil {
		return err
	}
	cfg, err := loadConfig(resolved)
	if err == nil {
		err = cfg.validate()
	}
	if err == nil {
		if r := cfg.browserAuthRefusal(); r != "" {
			err = errors.New(r)
		}
	}
	if err != nil {
		return fmt.Errorf("%w (nothing was generated or written)", err)
	}
	return nil
}

// notWritable is the refusal for a directory this boot must write and cannot:
// it names every variable that is missing.
func notWritable(dir string, plan []plannedSecret, cause error) error {
	var names []string
	seen := map[string]bool{}
	for _, p := range plan {
		if !seen[p.env] {
			seen[p.env] = true
			names = append(names, p.env)
		}
	}
	hint := ""
	if errors.Is(cause, fs.ErrPermission) || errors.Is(cause, syscall.EROFS) {
		hint = fmt.Sprintf(" (uid %d cannot write there)", os.Getuid())
	}
	verb, it := "is", "it"
	if len(names) > 1 {
		verb, it = "are", "them"
	}
	return fmt.Errorf("%s %s not set, and %s=%s cannot hold a generated value%s: %v. "+
		"Set %s in .env, or give muster a %s it can write",
		strings.Join(names, ", "), verb, envStateDir, dir, hint, cause, it, envStateDir)
}

// logLine is the boot's one line about what was generated, or "".
// 🔴 It names the command that shows the password, never the password.
func (r bootSecretsResult) logLine() string {
	if len(r.Generated) == 0 {
		return ""
	}
	line := fmt.Sprintf("secrets: generated %s into %s (kept on every later start)", strings.Join(r.Generated, ", "), r.Dir)
	for _, g := range r.Generated {
		if g == bootWhatPassword {
			line += "; show the sign-in password: " + showSecretHint + " ui-password"
			break
		}
	}
	return line
}
