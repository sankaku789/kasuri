package daemon

import (
	"context"
	"encoding/json"
	"kasuri/internal/harness"
	"kasuri/internal/store"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestPiLifecycle(t *testing.T) {
	dir := t.TempDir()
	script := filepath.Join(dir, "fake-pi")
	body := `#!/bin/sh
while IFS= read -r line; do
 case "$line" in
 *get_state*) printf '%s\n' '{"id":"kasuri-init","type":"response","success":true,"data":{"sessionFile":"'"$PWD"'/native.jsonl"}}' ;;
 *prompt*) touch native.jsonl; printf '%s\n' '{"type":"message_update","assistantMessageEvent":{"type":"text_delta","delta":"hello"}}' '{"type":"message_end","message":{"role":"assistant","content":[{"type":"text","text":"hello"}]}}' '{"type":"agent_end"}' ;;
 esac
done
`
	if err := os.WriteFile(script, []byte(body), 0700); err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(filepath.Join(dir, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx, cancel := context.WithCancel(context.Background())
	d := newDaemon(ctx, db)
	d.adapters["pi"] = harness.PiAdapter{Command: script, Ledger: harness.NewProcessLedger(db)}
	d.idle = 30 * time.Millisecond
	defer func() { cancel(); d.workers.Wait() }()
	call := func(m string, p harness.Object) any {
		t.Helper()
		b, _ := json.Marshal(p)
		r, e := d.dispatch(nil, m, b)
		if e != nil {
			t.Fatal(e)
		}
		return r
	}
	thread := call("thread.create", harness.Object{"harness": "pi", "cwd": dir}).(store.Thread)
	if thread.State != "dormant" || len(d.actors) != 0 {
		t.Fatal("thread creation woke a session")
	}
	waitDormant := func(wantSeq int64) {
		t.Helper()
		until := time.Now().Add(5 * time.Second)
		for time.Now().Before(until) {
			current, e := d.thread(thread.ID)
			if e != nil {
				t.Fatal(e)
			}
			if current.State == "failed" {
				t.Fatalf("failed: %v", call("thread.timeline", harness.Object{"thread_id": thread.ID}))
			}
			if current.State == "dormant" && current.LastSeq == wantSeq {
				return
			}
			time.Sleep(time.Millisecond)
		}
		t.Fatal("did not become dormant")
	}
	p := harness.Object{"thread_id": thread.ID, "client_msg_id": "a", "prompt": "test"}
	first := call("run.send", p).(harness.Object)
	waitDormant(3)
	if dupe := call("run.send", p).(harness.Object); dupe["run_id"] != first["run_id"] || dupe["seq"] != first["seq"] {
		t.Fatalf("duplicate receipt: %v", dupe)
	}
	p["client_msg_id"] = "b"
	call("run.send", p)
	waitDormant(6)
	r := call("thread.timeline", harness.Object{"thread_id": thread.ID, "after_seq": 3}).(harness.Object)
	items := r["items"].([]store.Item)
	if len(items) != 3 || items[0].Seq != 4 || items[1].Kind != "assistant_message" || items[2].Kind != "status" {
		t.Fatalf("unexpected replay: %+v", items)
	}
}

func TestRPCHalfClose(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	d := newDaemon(context.Background(), db)
	path := filepath.Join(dir, "rpc.sock")
	l, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	done := make(chan struct{})
	go func() {
		defer close(done)
		conn, e := l.Accept()
		if e == nil {
			d.serveConn(conn)
		}
	}()
	c, err := net.DialUnix("unix", nil, &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(5 * time.Second))
	_, err = c.Write([]byte("{\"jsonrpc\":\"2.0\",\"id\":17,\"method\":\"daemon.hello\"}\n"))
	if err != nil {
		t.Fatal(err)
	}
	if err = c.CloseWrite(); err != nil {
		t.Fatal(err)
	}
	var reply harness.Object
	if err = json.NewDecoder(c).Decode(&reply); err != nil {
		t.Fatal(err)
	}
	if reply["id"] != float64(17) || reply["result"] == nil {
		t.Fatalf("unexpected reply: %v", reply)
	}
	<-done
}
