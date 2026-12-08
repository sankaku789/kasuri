package daemon

import (
	"encoding/json"
	"kasuri/internal/store"
	"time"
)

func (d *Daemon) thread(id string) (store.Thread, error) {
	return store.ReadThread(d.db.QueryRow(`SELECT `+store.Columns+` FROM threads WHERE id=?`, id))
}
func (d *Daemon) appendLocked(thread, run string, key any, kind string, payload any, state string) (store.Item, error) {
	b, err := json.Marshal(payload)
	if err != nil {
		return store.Item{}, err
	}
	i := store.Item{Thread: thread, Run: run, Kind: kind, Payload: b, Created: time.Now().UnixMilli()}
	tx, err := d.db.Begin()
	if err != nil {
		return i, err
	}
	defer tx.Rollback()
	r, err := tx.Exec(`INSERT INTO timeline_items(thread_id,run_id,client_msg_id,kind,payload_json,created_at) VALUES(?,?,?,?,?,?)`, thread, run, key, kind, string(b), i.Created)
	if err != nil {
		return i, err
	}
	i.Seq, err = r.LastInsertId()
	if err != nil {
		return i, err
	}
	if _, err = tx.Exec(`UPDATE threads SET last_seq=?,state=COALESCE(NULLIF(?,''),state) WHERE id=?`, i.Seq, state, thread); err != nil {
		return i, err
	}
	if err = tx.Commit(); err != nil {
		return i, err
	}
	d.emitLocked(thread, "event.item", i)
	return i, nil
}
