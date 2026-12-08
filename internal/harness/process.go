package harness

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"syscall"
	"time"
)

type ProcessLedger struct{ db *sql.DB }

func NewProcessLedger(db *sql.DB) ProcessLedger { return ProcessLedger{db: db} }

// Linux's start tick plus boot ID distinguish a process from PID reuse and reboot.
func processIdentity(pid int) (string, error) {
	stat, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return "", err
	}
	end := strings.LastIndexByte(string(stat), ')')
	if end < 0 {
		return "", errors.New("invalid proc stat")
	}
	fields := strings.Fields(string(stat[end+1:]))
	if len(fields) <= 19 {
		return "", errors.New("short proc stat")
	}
	boot, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(boot)) + ":" + fields[19], nil
}
func (l ProcessLedger) Register(owner string, cmd *exec.Cmd) (func(), error) {
	if l.db == nil || runtime.GOOS != "linux" {
		return func() {}, nil
	}
	pid := cmd.Process.Pid
	identity, err := processIdentity(pid)
	if err != nil {
		return nil, err
	}
	if _, err = l.db.Exec(`INSERT INTO managed_processes(owner_id,pid,proc_start_time) VALUES(?,?,?)`, owner, pid, identity); err != nil {
		return nil, err
	}
	return func() {
		_, _ = l.db.Exec(`DELETE FROM managed_processes WHERE owner_id=? AND pid=? AND proc_start_time=?`, owner, pid, identity)
	}, nil
}
func (l ProcessLedger) Recover() error {
	if runtime.GOOS != "linux" {
		return nil
	}
	rows, err := l.db.Query(`SELECT owner_id,pid,proc_start_time FROM managed_processes`)
	if err != nil {
		return err
	}
	type orphan struct {
		owner, identity string
		pid             int
	}
	var records []orphan
	for rows.Next() {
		var r orphan
		if err = rows.Scan(&r.owner, &r.pid, &r.identity); err != nil {
			rows.Close()
			return err
		}
		records = append(records, r)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	for _, r := range records {
		sameGroup := func() bool {
			if r.pid <= 1 {
				return false
			}
			pgid, e := syscall.Getpgid(r.pid)
			if e != nil || pgid != r.pid {
				return false
			}
			identity, e := processIdentity(r.pid)
			return e == nil && identity == r.identity
		}
		if sameGroup() {
			if e := syscall.Kill(-r.pid, syscall.SIGTERM); e != nil && !errors.Is(e, syscall.ESRCH) {
				return e
			}
			deadline := time.Now().Add(2 * time.Second)
			for sameGroup() && time.Now().Before(deadline) {
				time.Sleep(25 * time.Millisecond)
			}
			if sameGroup() {
				if e := syscall.Kill(-r.pid, syscall.SIGKILL); e != nil && !errors.Is(e, syscall.ESRCH) {
					return e
				}
			}
		}
		if _, err = l.db.Exec(`DELETE FROM managed_processes WHERE owner_id=?`, r.owner); err != nil {
			return err
		}
	}
	return nil
}
