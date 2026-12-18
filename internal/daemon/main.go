package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"kasuri/internal/harness"
	"kasuri/internal/store"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

type client struct {
	conn    net.Conn
	out     chan harness.Object
	dropped bool // accessed under daemon.mu
}

func (c *client) enqueue(m harness.Object, delta bool) bool {
	if delta && len(c.out) >= cap(c.out)-2 {
		c.dropped = true
		return true
	}
	if c.dropped {
		select {
		case c.out <- harness.Object{"jsonrpc": "2.0", "method": "resync_required"}:
			c.dropped = false
		default:
			c.conn.Close()
			return false
		}
	}
	select {
	case c.out <- m:
		return true
	default:
		c.conn.Close()
		return false
	}
}
func (d *Daemon) serveConn(conn net.Conn) {
	c := &client{conn: conn, out: make(chan harness.Object, 128)}
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer conn.Close()
		e := json.NewEncoder(conn)
		for m := range c.out {
			_ = conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
			if e.Encode(m) != nil {
				return
			}
		}
	}()
	defer func() {
		d.mu.Lock()
		delete(d.clients, c)
		close(c.out)
		d.mu.Unlock()
		<-done
	}()
	s := harness.NDJSON(conn)
	for s.Scan() {
		var r struct {
			Version string          `json:"jsonrpc"`
			ID      json.RawMessage `json:"id"`
			Method  string          `json:"method"`
			Params  json.RawMessage `json:"params"`
		}
		m := harness.Object{"jsonrpc": "2.0", "id": nil}
		if err := json.Unmarshal(s.Bytes(), &r); err != nil {
			m["error"] = harness.Object{"code": -32700, "message": "parse error"}
		} else if r.Version != "2.0" || r.Method == "" {
			m["error"] = harness.Object{"code": -32600, "message": "invalid request"}
		} else {
			result, err := d.dispatch(c, r.Method, r.Params)
			if r.ID == nil {
				continue
			}
			m["id"] = r.ID
			if err != nil {
				m["error"] = harness.Object{"code": -32000, "message": err.Error()}
			} else {
				m["result"] = result
			}
		}
		d.mu.Lock()
		ok := c.enqueue(m, false)
		d.mu.Unlock()
		if !ok {
			return
		}
	}
}
func paths() (string, error) {
	if p := os.Getenv("KASURI_HOME"); p != "" {
		return filepath.Abs(p)
	}
	p, err := os.UserConfigDir()
	return filepath.Join(p, "kasuri"), err
}
func privateDir(path string) error {
	if err := os.MkdirAll(path, 0700); err != nil {
		return err
	}
	s, err := os.Lstat(path)
	if err != nil {
		return err
	}
	st, ok := s.Sys().(*syscall.Stat_t)
	if !s.IsDir() || s.Mode().Perm() != 0700 || !ok || int(st.Uid) != os.Getuid() {
		return errors.New("KASURI_HOME must be a user-owned directory with mode 0700")
	}
	return nil
}
func serve(ctx context.Context, dir string) error {
	if err := privateDir(dir); err != nil {
		return err
	}
	lock, err := os.OpenFile(filepath.Join(dir, "daemon.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err = unix.Flock(int(lock.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		return fmt.Errorf("daemon already active or lock unavailable: %w", err)
	}
	path := filepath.Join(dir, "kasuri.sock")
	if s, e := os.Lstat(path); e == nil {
		if s.Mode()&os.ModeSocket == 0 {
			return errors.New("socket path is occupied by a non-socket")
		}
		if e = os.Remove(path); e != nil {
			return e
		}
	} else if !os.IsNotExist(e) {
		return e
	}
	db, err := store.Open(filepath.Join(dir, "kasuri.sqlite"))
	if err != nil {
		return err
	}
	defer db.Close()
	if err = (harness.NewProcessLedger(db)).Recover(); err != nil {
		return err
	}
	l, err := net.Listen("unix", path)
	if err != nil {
		return err
	}
	defer l.Close()
	if err = os.Chmod(path, 0600); err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	d := newDaemon(ctx, db)
	if err = d.addACPProfiles(os.Getenv("KASURI_ACP_PROFILES")); err != nil {
		return err
	}
	d.mcpDir, err = writeMCPFile(dir)
	if err != nil {
		return err
	}
	defer os.Remove(d.mcpDir)
	var connections sync.WaitGroup
	go func() { <-ctx.Done(); l.Close() }()
	for {
		conn, e := l.Accept()
		if e != nil {
			err = e
			break
		}
		connections.Go(func() {
			done := make(chan struct{})
			stop := context.AfterFunc(ctx, func() { conn.Close(); close(done) })
			defer func() {
				if !stop() {
					<-done
				}
			}()
			d.serveConn(conn)
		})
	}
	graceful := ctx.Err() != nil
	cancel()
	connections.Wait()
	d.workers.Wait()
	if graceful {
		return nil
	}
	return err
}
func connect(ctx context.Context, dir string) (net.Conn, error) {
	if err := privateDir(dir); err != nil {
		return nil, err
	}
	socket := filepath.Join(dir, "kasuri.sock")
	if c, err := net.Dial("unix", socket); err == nil {
		return c, nil
	}
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	cmd := exec.Command(exe, "daemon")
	cmd.Env = append(os.Environ(), "KASURI_HOME="+dir)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	log, err := os.OpenFile(filepath.Join(dir, "daemon.log"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600)
	if err != nil {
		return nil, err
	}
	defer log.Close()
	cmd.Stderr = log
	if err = cmd.Start(); err != nil {
		return nil, err
	}
	go cmd.Wait()
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	tick := time.NewTicker(25 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("daemon not reachable; see %s: %w", log.Name(), ctx.Err())
		case <-tick.C:
			if c, e := net.Dial("unix", socket); e == nil {
				return c, nil
			}
		}
	}
}
func proxy(ctx context.Context, dir string) error {
	c, err := connect(ctx, dir)
	if err != nil {
		return err
	}
	defer c.Close()
	defer context.AfterFunc(ctx, func() { c.Close() })()
	go func() {
		_, _ = io.Copy(c, os.Stdin)
		if u, ok := c.(*net.UnixConn); ok {
			_ = u.CloseWrite()
		}
	}()
	_, err = io.Copy(os.Stdout, c)
	return err
}
func RunCLI() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "usage: kasuri daemon | proxy | mcp-bridge")
		os.Exit(2)
	}
	syscall.Umask(0077)
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	dir, err := paths()
	if err == nil {
		switch os.Args[1] {
		case "daemon":
			err = serve(ctx, dir)
		case "proxy":
			err = proxy(ctx, dir)
		case "mcp-bridge":
			err = mcpBridge(ctx, dir, os.Stdin, os.Stdout)
		default:
			err = errors.New("unknown kasuri command")
		}
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
