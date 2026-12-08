package daemon

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"kasuri/internal/harness"
	"kasuri/internal/store"
)

func TestHelloAndDiffContract(t *testing.T) {
	dir := t.TempDir()
	repo := filepath.Join(dir, "repo")
	if err := os.Mkdir(repo, 0700); err != nil {
		t.Fatal(err)
	}
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", repo}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %s %v", args, out, err)
		}
	}
	git("init", "-q")
	file := "two words.txt"
	write := func(text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(repo, file), []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("before\n")
	git("add", "--", file)
	git("-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid", "commit", "-qm", "fixture")
	write("after\n")
	db, err := store.Open(filepath.Join(dir, "db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	d := newDaemon(context.Background(), db)
	invoke := func(method string, p harness.Object) (any, error) {
		b, _ := json.Marshal(p)
		return d.dispatch(nil, method, b)
	}
	if _, err = invoke("daemon.hello", harness.Object{"client_version": "1.0.0"}); err == nil {
		t.Fatal("incompatible client accepted")
	}
	if _, err = invoke("daemon.hello", harness.Object{"client_version": "0.1.0"}); err != nil {
		t.Fatal(err)
	}
	created, err := invoke("thread.create", harness.Object{"harness": "pi", "cwd": repo})
	if err != nil {
		t.Fatal(err)
	}
	result, err := invoke("diff.get", harness.Object{"thread_id": created.(store.Thread).ID})
	if err != nil {
		t.Fatal(err)
	}
	diff := result.(harness.Object)
	paths := diff["files"].([]string)
	if len(paths) != 1 || paths[0] != file || diff["diff"] == "" {
		t.Fatalf("diff result: %+v", diff)
	}
	if len(d.actors) != 0 {
		t.Fatal("diff woke a dormant thread")
	}
	shRes, err := invoke("shell.exec", harness.Object{"thread_id": created.(store.Thread).ID, "command": "pwd && echo hello"})
	if err != nil {
		t.Fatal(err)
	}
	sh := shRes.(harness.Object)
	if sh["exit_code"].(int) != 0 || sh["cwd"].(string) != repo || !strings.Contains(sh["output"].(string), "hello") {
		t.Fatalf("shell.exec result: %+v", sh)
	}
	shFail, err := invoke("shell.exec", harness.Object{"thread_id": created.(store.Thread).ID, "command": "exit 7"})
	if err != nil {
		t.Fatal(err)
	}
	if shFail.(harness.Object)["exit_code"].(int) != 7 {
		t.Fatalf("expected exit_code 7, got %+v", shFail)
	}
	if len(d.actors) != 0 {
		t.Fatal("shell.exec woke a dormant thread")
	}
	t.Setenv("HOME", filepath.Dir(repo))
	tildeCreated, err := invoke("thread.create", harness.Object{"harness": "pi", "cwd": "~/" + filepath.Base(repo)})
	if err != nil {
		t.Fatal(err)
	}
	if tildeCreated.(store.Thread).Cwd != repo {
		t.Fatalf("expected expanded cwd %q, got %q", repo, tildeCreated.(store.Thread).Cwd)
	}
}
