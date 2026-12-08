package harness

import (
	"kasuri/internal/store"
	"os/exec"
	"path/filepath"
	"runtime"
	"syscall"
	"testing"
	"time"
)

func TestOrphanRecoveryValidatesProcessIdentity(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux proc identity")
	}
	db, err := store.Open(filepath.Join(t.TempDir(), "db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	proc := exec.Command("sleep", "30")
	proc.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err = proc.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- proc.Wait(); close(done) }()
	defer func() { _ = proc.Process.Kill(); <-done }()
	l := ProcessLedger{db}
	if _, err = db.Exec(`INSERT INTO managed_processes(owner_id,pid,proc_start_time) VALUES(?,?,?)`, "stale", proc.Process.Pid, "different identity"); err != nil {
		t.Fatal(err)
	}
	if err = l.Recover(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
		t.Fatal("stale process record killed live unrelated process")
	default:
	}
	if _, err = l.Register("orphan", proc); err != nil {
		t.Fatal(err)
	}
	if err = l.Recover(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("managed orphan still running")
	}
}
