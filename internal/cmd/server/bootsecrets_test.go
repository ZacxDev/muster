package server

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
)

// The server's boot generation (bootsecrets.go). Every case starts from the
// Compose stack's own environment: MUSTER_STATE_DIR on a directory, the
// socket DATABASE_URL, and nothing else of .env's.

func bootEnv(dir string, extra map[string]string) map[string]string {
	env := map[string]string{
		envStateDir:   dir,
		envDatabase:   "postgres:///muster?host=/run/postgresql&user=muster&sslmode=disable",
		envStandalone: "1",
		envMirror:     "1",
	}
	for k, v := range extra {
		env[k] = v
	}
	return env
}

// dirFiles is every file in dir with its contents, the lock file included.
func dirFiles(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		b, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		out[e.Name()] = string(b)
	}
	return out
}

func names(m map[string]string) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// TestBootGeneratesEachSecretOnceAndASecondBootChangesNothing: a fresh
// directory gets the sign-in password, the hook token and the Web Push pair,
// the server reads them, and a second boot writes nothing and reads the same.
func TestBootGeneratesEachSecretOnceAndASecondBootChangesNothing(t *testing.T) {
	dir := t.TempDir()
	get, res, err := ensureBootSecrets(mapEnv(bootEnv(dir, nil)))
	if err != nil {
		t.Fatalf("first boot: %v", err)
	}
	first := dirFiles(t, dir)
	want := []string{secretsLockName, secretHookToken, secretUIPassword, secretVAPIDPrivate, secretVAPIDPublic}
	sort.Strings(want)
	if got := names(first); strings.Join(got, " ") != strings.Join(want, " ") {
		t.Fatalf("first boot wrote %v, want %v", got, want)
	}
	if pw := get(envUIPassword); len(pw) < 12 || pw+"\n" != first[secretUIPassword] {
		t.Fatalf("the server reads the sign-in password %q, the file holds %q", pw, first[secretUIPassword])
	}
	if tok := get(envHookToken); len(tok) != 64 || tok+"\n" != first[secretHookToken] {
		t.Fatalf("the server reads the hook token %q, the file holds %q", tok, first[secretHookToken])
	}
	if !strings.HasPrefix(get(envVAPIDPublicKey), "B") || get(envVAPIDPrivateKey) == "" {
		t.Fatalf("no Web Push pair read: pub %q", get(envVAPIDPublicKey))
	}
	if len(res.Generated) != 3 || !strings.Contains(res.logLine(), "show-secret ui-password") {
		t.Fatalf("first boot reported %v, line %q", res.Generated, res.logLine())
	}
	// 🔴 The log names the command, never the password.
	if strings.Contains(res.logLine(), get(envUIPassword)) {
		t.Fatalf("the boot's log line carries the password: %q", res.logLine())
	}

	get2, res2, err := ensureBootSecrets(mapEnv(bootEnv(dir, nil)))
	if err != nil {
		t.Fatalf("second boot: %v", err)
	}
	if len(res2.Generated) != 0 || res2.logLine() != "" {
		t.Fatalf("second boot generated %v", res2.Generated)
	}
	if second := dirFiles(t, dir); len(second) != len(first) {
		t.Fatalf("second boot changed the directory: %v", names(second))
	} else {
		for k, v := range first {
			if second[k] != v {
				t.Fatalf("second boot changed %s", k)
			}
		}
	}
	for _, k := range []string{envUIPassword, envHookToken, envVAPIDPublicKey, envVAPIDPrivateKey} {
		if get2(k) != get(k) {
			t.Fatalf("second boot reads a different %s", k)
		}
	}
}

// TestBootEnvironmentWins: a value the environment sets is never written and
// is the one the server reads; what it does not set is still generated (so
// this is not passed by a boot that generates nothing).
func TestBootEnvironmentWins(t *testing.T) {
	dir := t.TempDir()
	get, _, err := ensureBootSecrets(mapEnv(bootEnv(dir, map[string]string{envUIPassword: "ui-password-from-env-1234"})))
	if err != nil {
		t.Fatal(err)
	}
	files := dirFiles(t, dir)
	if _, ok := files[secretUIPassword]; ok {
		t.Fatal("a ui_password file was written although MUSTER_UI_PASSWORD is set")
	}
	if get(envUIPassword) != "ui-password-from-env-1234" {
		t.Fatalf("the server reads %q, not the environment's password", get(envUIPassword))
	}
	if files[secretHookToken] == "" {
		t.Fatal("the hook token, which the environment does not set, was not generated")
	}
}

// TestBootFileWins: a value its _FILE already holds is kept (never replaced,
// even outside MUSTER_STATE_DIR); a _FILE naming a missing file gets the
// generated value at THAT path, which is where the server reads it.
func TestBootFileWins(t *testing.T) {
	dir, elsewhere := t.TempDir(), t.TempDir()
	held := filepath.Join(elsewhere, "my-password")
	if err := os.WriteFile(held, []byte("ui-password-from-a-file-5678\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	tokenAt := filepath.Join(elsewhere, "my-token")
	get, _, err := ensureBootSecrets(mapEnv(bootEnv(dir, map[string]string{envUIPasswordFile: held, envHookTokenFile: tokenAt})))
	if err != nil {
		t.Fatal(err)
	}
	if get(envUIPassword) != "ui-password-from-a-file-5678" {
		t.Fatalf("the server reads %q, not the _FILE's password", get(envUIPassword))
	}
	if b, _ := os.ReadFile(held); string(b) != "ui-password-from-a-file-5678\n" {
		t.Fatalf("the _FILE's password was rewritten: %q", b)
	}
	if _, err := os.Stat(filepath.Join(dir, secretUIPassword)); err == nil {
		t.Fatal("a ui_password was generated into MUSTER_STATE_DIR although its _FILE holds one")
	}
	b, err := os.ReadFile(tokenAt)
	if err != nil || strings.TrimSpace(string(b)) == "" || strings.TrimSpace(string(b)) != get(envHookToken) {
		t.Fatalf("the hook token was not generated at its _FILE (%v, %q) or is not what the server reads (%q)", err, b, get(envHookToken))
	}
}

// TestBootReadOnlyDirectoryWithAMissingValueIsRefusedNamingIt: a directory
// this process cannot write, with the hook token missing, refuses the boot
// naming MUSTER_HOOK_TOKEN, and writes nothing.
func TestBootReadOnlyDirectoryWithAMissingValueIsRefusedNamingIt(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root writes a mode-0555 directory anyway")
	}
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })
	env := bootEnv(dir, map[string]string{envUIPassword: "ui-password-from-env-1234", envVAPIDPublicKey: "x", envVAPIDPrivateKey: "y"})
	delete(env, envVAPIDPublicKey)
	delete(env, envVAPIDPrivateKey)
	env[envPostgresPassword] = "an-old-env" // no push keys for it: only the hook token is missing
	_, _, err := ensureBootSecrets(mapEnv(env))
	if err == nil || !strings.Contains(err.Error(), "MUSTER_HOOK_TOKEN is not set") || !strings.Contains(err.Error(), envStateDir) {
		t.Fatalf("err = %v, want a refusal naming MUSTER_HOOK_TOKEN and %s", err, envStateDir)
	}
	if strings.Contains(err.Error(), envUIPassword) {
		t.Fatalf("the refusal names %s, which the environment sets: %v", envUIPassword, err)
	}
	if files := dirFiles(t, dir); len(files) != 0 {
		t.Fatalf("a refused boot wrote %v", names(files))
	}
	// Control: every value set, the same read-only directory boots.
	env[envHookToken] = "hook-token-from-env-0123456789"
	if _, _, err := ensureBootSecrets(mapEnv(env)); err != nil {
		t.Fatalf("with nothing missing, a read-only directory is refused: %v", err)
	}
}

// TestBootValidatesBeforeItWrites: a setting the server refuses (an http push
// subject) on a fresh directory fails the boot with the server's own reason,
// and the directory is left EMPTY: no secret, no lock file.
func TestBootValidatesBeforeItWrites(t *testing.T) {
	dir := t.TempDir()
	_, _, err := ensureBootSecrets(mapEnv(bootEnv(dir, map[string]string{envVAPIDSubject: "http://127.0.0.1:8105"})))
	if err == nil || !strings.Contains(err.Error(), envVAPIDSubject) || !strings.Contains(err.Error(), "nothing was generated") {
		t.Fatalf("err = %v, want the server's refusal naming %s", err, envVAPIDSubject)
	}
	if files := dirFiles(t, dir); len(files) != 0 {
		t.Fatalf("a refused boot wrote %v", names(files))
	}
	// The sign-in password's floor too (the server would boot and refuse
	// every browser page behind it): a placeholder is a boot refusal.
	_, _, err = ensureBootSecrets(mapEnv(bootEnv(dir, map[string]string{envUIPassword: "CHANGE-ME"})))
	if err == nil || !strings.Contains(err.Error(), envUIPassword) {
		t.Fatalf("err = %v, want a refusal naming %s", err, envUIPassword)
	}
	if files := dirFiles(t, dir); len(files) != 0 {
		t.Fatalf("a refused boot wrote %v", names(files))
	}
}

// TestBootConcurrentFirstBootsMakeOneSet: eight boots at once on one empty
// directory (each its own open of the lock file, as two containers have) all
// read the SAME password, token and keys, and those are what is on disk.
func TestBootConcurrentFirstBootsMakeOneSet(t *testing.T) {
	dir := t.TempDir()
	const n = 8
	var wg sync.WaitGroup
	got := make([][4]string, n)
	errs := make([]error, n)
	start := make(chan struct{})
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			get, _, err := ensureBootSecrets(mapEnv(bootEnv(dir, nil)))
			errs[i] = err
			if err == nil {
				got[i] = [4]string{get(envUIPassword), get(envHookToken), get(envVAPIDPublicKey), get(envVAPIDPrivateKey)}
			}
		}(i)
	}
	close(start)
	wg.Wait()
	for i := 0; i < n; i++ {
		if errs[i] != nil {
			t.Fatalf("boot %d: %v", i, errs[i])
		}
		if got[i] != got[0] {
			t.Fatalf("boot %d read a different set than boot 0: two sets were made", i)
		}
	}
	files := dirFiles(t, dir)
	if files[secretUIPassword] != got[0][0]+"\n" || files[secretHookToken] != got[0][1]+"\n" ||
		files[secretVAPIDPublic] != got[0][2]+"\n" || files[secretVAPIDPrivate] != got[0][3]+"\n" {
		t.Fatal("what every boot read is not what is on disk")
	}
}

// TestBootKeepsAnOldEnvInstallsPushSetting: an .env that sets
// POSTGRES_PASSWORD (an install from before generated secrets) gets no
// generated push keys; the password and token are still generated.
func TestBootKeepsAnOldEnvInstallsPushSetting(t *testing.T) {
	dir := t.TempDir()
	if _, _, err := ensureBootSecrets(mapEnv(bootEnv(dir, map[string]string{envPostgresPassword: "pg-from-an-old-env"}))); err != nil {
		t.Fatal(err)
	}
	files := dirFiles(t, dir)
	if _, ok := files[secretVAPIDPublic]; ok {
		t.Fatal("push keys were generated for an .env that sets POSTGRES_PASSWORD")
	}
	if files[secretUIPassword] == "" || files[secretHookToken] == "" {
		t.Fatalf("the password and token were not generated: %v", names(files))
	}
}

// TestBootWithoutStateDirGeneratesNothing: MUSTER_STATE_DIR unset (Kubernetes,
// a development run) is today's boot exactly: nothing generated, nothing
// written, the environment as withSecretFiles reads it.
func TestBootWithoutStateDirGeneratesNothing(t *testing.T) {
	dir := t.TempDir()
	env := bootEnv(dir, map[string]string{envUIPasswordFile: filepath.Join(dir, secretUIPassword)})
	delete(env, envStateDir)
	get, res, err := ensureBootSecrets(mapEnv(env))
	if err != nil || len(res.Generated) != 0 || get(envUIPassword) != "" || get(envHookToken) != "" {
		t.Fatalf("err %v, generated %v, password %q", err, res.Generated, get(envUIPassword))
	}
	if files := dirFiles(t, dir); len(files) != 0 {
		t.Fatalf("wrote %v without %s", names(files), envStateDir)
	}
}
