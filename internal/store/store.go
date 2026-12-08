package store

import (
	"database/sql"
	"encoding/json"

	_ "modernc.org/sqlite"
)

type Thread struct {
	ID                  string `json:"id"`
	Harness             string `json:"harness"`
	Cwd                 string `json:"cwd"`
	Title               string `json:"title"`
	Native              string `json:"-"`
	Token               string `json:"-"`
	MCPDir              string `json:"-"`
	MCPNative           string `json:"-"`
	State               string `json:"state"`
	Recoverable         bool   `json:"recoverable"`
	PendingInteractions int    `json:"pending_interactions"`
	Archived            bool   `json:"archived"`
	LastSeq             int64  `json:"last_seq"`
	Parent              string `json:"parent_id,omitempty"`
	Depth               int    `json:"depth"`
	HandoffDelivered    bool   `json:"handoff_delivered,omitempty"`
	Model               string `json:"model"`
	Reasoning           string `json:"reasoning"`
	Permission          string `json:"permission_mode"`
}

type Item struct {
	Seq     int64           `json:"seq"`
	Thread  string          `json:"thread_id"`
	Run     string          `json:"run_id"`
	Kind    string          `json:"kind"`
	Payload json.RawMessage `json:"payload"`
	Created int64           `json:"created_at"`
}

const Columns = `id,harness,cwd,title,native_session_id,state,archived,last_seq,parent_id,depth,handoff_delivered,model,reasoning,permission_mode,
 CASE WHEN state='failed' THEN COALESCE((SELECT json_extract(payload_json,'$.recoverable') FROM timeline_items WHERE seq=threads.last_seq AND kind='error'),1) ELSE 1 END`

func Open(path string) (*sql.DB, error) {
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	_, err = db.Exec(`PRAGMA journal_mode=WAL;
 PRAGMA foreign_keys=ON;
 CREATE TABLE IF NOT EXISTS threads (
 id TEXT PRIMARY KEY,harness TEXT NOT NULL,cwd TEXT NOT NULL,title TEXT NOT NULL,
 native_session_id TEXT NOT NULL DEFAULT '', state TEXT NOT NULL DEFAULT 'dormant',
 archived INTEGER NOT NULL DEFAULT 0,last_seq INTEGER NOT NULL DEFAULT 0,
 parent_id TEXT NOT NULL DEFAULT '',depth INTEGER NOT NULL DEFAULT 0,handoff_delivered INTEGER NOT NULL DEFAULT 0);
 CREATE TABLE IF NOT EXISTS timeline_items (
 seq INTEGER PRIMARY KEY AUTOINCREMENT,thread_id TEXT NOT NULL REFERENCES threads(id),
 run_id TEXT NOT NULL,client_msg_id TEXT,kind TEXT NOT NULL,payload_json TEXT NOT NULL,created_at INTEGER NOT NULL,
 UNIQUE(thread_id,client_msg_id));
 CREATE INDEX IF NOT EXISTS timeline_thread ON timeline_items(thread_id,seq);
 CREATE TABLE IF NOT EXISTS managed_processes (
 owner_id TEXT PRIMARY KEY,pid INTEGER NOT NULL,proc_start_time TEXT NOT NULL);
 UPDATE threads SET state='failed' WHERE state NOT IN ('dormant','failed');`)
	if err != nil {
		db.Close()
		return nil, err
	}
	if err = migrateThreadSettings(db); err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}
func migrateThreadSettings(db *sql.DB) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var version int
	if err = tx.QueryRow("PRAGMA user_version").Scan(&version); err != nil {
		return err
	}
	if version == 0 {
		_, err = tx.Exec(`ALTER TABLE threads ADD COLUMN model TEXT NOT NULL DEFAULT '';
   ALTER TABLE threads ADD COLUMN reasoning TEXT NOT NULL DEFAULT '';
   ALTER TABLE threads ADD COLUMN permission_mode TEXT NOT NULL DEFAULT 'default';
   PRAGMA user_version=1;`)
		if err != nil {
			return err
		}
	}
	return tx.Commit()
}

type scanner interface{ Scan(...any) error }

func ReadThread(row scanner) (t Thread, err error) {
	err = row.Scan(&t.ID, &t.Harness, &t.Cwd, &t.Title, &t.Native, &t.State, &t.Archived, &t.LastSeq, &t.Parent, &t.Depth, &t.HandoffDelivered, &t.Model, &t.Reasoning, &t.Permission, &t.Recoverable)
	return
}
