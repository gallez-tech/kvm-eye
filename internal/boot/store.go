// Package boot observes a machine without issuing input or power commands.
package boot

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

type Event struct {
	ID      int64     `json:"id"`
	At      time.Time `json:"at"`
	Session string    `json:"session,omitempty"`
	Kind    string    `json:"kind"`
	Detail  string    `json:"detail"`
	Text    string    `json:"text,omitempty"`
	Image   bool      `json:"image,omitempty"`
}

type journal struct {
	db  *sql.DB
	pin *sql.Conn
}

func (j *journal) close() {
	if j.pin != nil {
		j.pin.Close()
	}
	j.db.Close()
}

func open(path string) (*journal, error) {
	dsn := "file:" + rand.Text() + "?mode=memory&cache=shared"
	if path != "" {
		abs, err := filepath.Abs(path)
		if err != nil {
			return nil, err
		}
		if err = os.MkdirAll(filepath.Dir(abs), 0700); err != nil {
			return nil, err
		}
		f, err := os.OpenFile(abs, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
		if err == nil {
			f.Close()
		} else if !os.IsExist(err) {
			return nil, err
		}
		st, err := os.Lstat(abs)
		if err != nil || !st.Mode().IsRegular() || st.Mode().Perm()&0077 != 0 {
			return nil, errors.New("unsafe event database permissions")
		}
		dsn = (&url.URL{Scheme: "file", Path: abs}).String() + "?"
	}
	db, err := sql.Open("sqlite", dsn+"&_pragma=busy_timeout(2000)&_pragma=secure_delete(ON)")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	_, err = db.Exec(`PRAGMA busy_timeout=2000;
 PRAGMA secure_delete=ON;
 CREATE TABLE IF NOT EXISTS events(id INTEGER PRIMARY KEY AUTOINCREMENT, at INTEGER NOT NULL, session TEXT NOT NULL, kind TEXT NOT NULL, detail TEXT NOT NULL, content TEXT NOT NULL, jpeg BLOB);
 CREATE INDEX IF NOT EXISTS sessions ON events(session,id);`)
	if err != nil {
		db.Close()
		return nil, err
	}
	j := &journal{db: db}
	if path == "" {
		db.SetMaxOpenConns(2)
		j.pin, err = db.Conn(context.Background())
		if err != nil {
			db.Close()
			return nil, err
		}
	}
	if err = j.prune(); err != nil {
		j.close()
		return nil, err
	}
	return j, nil
}

func (j *journal) prune() error {
	_, err := j.db.Exec(`DELETE FROM events WHERE at < ? OR id IN (
 SELECT id FROM (
 SELECT id,row_number() OVER w AS n,sum(coalesce(length(jpeg),0)+length(CAST(content AS BLOB))+length(detail)) OVER w AS bytes,
 kind='screen' AS screen FROM events WINDOW w AS (PARTITION BY kind='screen' ORDER BY id DESC)
 ) WHERE (screen AND (n>1000 OR bytes>62914560)) OR (NOT screen AND (n>1000 OR bytes>4194304)))`, time.Now().Add(-7*24*time.Hour).UnixMilli())
	return err
}

func (j *journal) add(session, kind, detail, content string, img []byte) error {
	if len(img) > 8<<20 {
		img = nil
	}
	if len(content) > 8192 {
		content = strings.ToValidUTF8(content[:8192], "")
	}
	_, err := j.db.Exec(`INSERT INTO events(at,session,kind,detail,content,jpeg) VALUES(?,?,?,?,?,?)`, time.Now().UnixMilli(), session, kind, detail, content, img)
	if err != nil {
		return err
	}
	return j.prune()
}

func (m *Monitor) Events(query string, last bool) ([]Event, error) {
	if m.j == nil {
		return nil, errors.New("event storage unavailable")
	}
	sqlText := `SELECT id,at,session,kind,detail,substr(content,1,512),jpeg IS NOT NULL FROM events WHERE instr(lower(content||' '||detail),lower(?))>0`
	if len(query) > 512 {
		return nil, errors.New("query exceeds 512 bytes")
	}
	if last {
		sqlText += ` AND session=(SELECT session FROM events WHERE session<>'' ORDER BY id DESC LIMIT 1) AND kind NOT IN ('activity','configuration')`
	}
	rows, err := m.j.db.Query(sqlText+` ORDER BY id DESC LIMIT 100`, query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	events := []Event{}
	for rows.Next() {
		var e Event
		var ms int64
		if err := rows.Scan(&e.ID, &ms, &e.Session, &e.Kind, &e.Detail, &e.Text, &e.Image); err != nil {
			return nil, err
		}
		e.At = time.UnixMilli(ms).UTC()
		events = append(events, e)
	}
	return events, rows.Err()
}

func (m *Monitor) Image(id int64) ([]byte, error) {
	var data []byte
	if m.j == nil {
		return nil, sql.ErrNoRows
	}
	err := m.j.db.QueryRow("SELECT jpeg FROM events WHERE id=? AND jpeg IS NOT NULL", id).Scan(&data)
	return data, err
}
