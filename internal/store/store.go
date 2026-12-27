// Package store persists API keys, message history and settings in SQLite.
package store

import (
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite"
)

const timeFormat = "2006-01-02 15:04:05"

// APIKey is the public representation of an API key. The plaintext key is
// never stored; only its SHA-256 digest and a short hint for the UI.
type APIKey struct {
	ID         int64  `json:"id"`
	Name       string `json:"name"`
	KeyHint    string `json:"key_hint"`
	Prefix     string `json:"prefix"`
	Enabled    bool   `json:"enabled"`
	RateLimit  int    `json:"rate_limit"`
	Record     bool   `json:"record"`
	Note       string `json:"note"`
	CreatedAt  string `json:"created_at"`
	LastUsedAt string `json:"last_used_at"`
}

// KeyPatch describes an editable subset of an API key.
type KeyPatch struct {
	Name      *string `json:"name"`
	Prefix    *string `json:"prefix"`
	Enabled   *bool   `json:"enabled"`
	RateLimit *int    `json:"rate_limit"`
	Record    *bool   `json:"record"`
	Note      *string `json:"note"`
}

// Settings controls message recording and defaults.
type Settings struct {
	RecordEnabled    bool   `json:"record_enabled"`
	MaxRecords       int    `json:"max_records"`
	DefaultRateLimit int    `json:"default_rate_limit"`
	PrefixSeparator  string `json:"prefix_separator"`
	WebhookPublicURL string `json:"webhook_public_url"`
	MarkdownRender   bool   `json:"markdown_render"`
}

// Message is one webhook delivery attempt.
type Message struct {
	ID         int64  `json:"id"`
	KeyID      int64  `json:"key_id"`
	KeyName    string `json:"key_name"`
	MsgType    string `json:"msgtype"`
	Content    string `json:"content"`
	SourceIP   string `json:"source_ip"`
	ErrCode    int    `json:"errcode"`
	ErrMsg     string `json:"errmsg"`
	DurationMS int64  `json:"duration_ms"`
	CreatedAt  string `json:"created_at"`
}

// Store wraps a SQLite database. Use Open to construct one.
type Store struct {
	db *sql.DB
	mu sync.Mutex // serializes writes; SQLite handles a single writer best
}

// Open opens (and migrates) the database at path.
func Open(path string) (*Store, error) {
	dsn := fmt.Sprintf("file:%s?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)", path)
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	s := &Store{db: db}
	if err := s.migrate(); err != nil {
		_ = db.Close()
		return nil, err
	}
	return s, nil
}

func (s *Store) migrate() error {
	const schema = `
CREATE TABLE IF NOT EXISTS api_keys (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  name TEXT NOT NULL,
  key_hash TEXT NOT NULL UNIQUE,
  key_hint TEXT NOT NULL,
  prefix TEXT NOT NULL DEFAULT '',
  enabled INTEGER NOT NULL DEFAULT 1,
  rate_limit INTEGER NOT NULL DEFAULT 10,
  record INTEGER NOT NULL DEFAULT 1,
  note TEXT NOT NULL DEFAULT '',
  created_at TEXT NOT NULL,
  last_used_at TEXT NOT NULL DEFAULT ''
);
CREATE TABLE IF NOT EXISTS messages (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  key_id INTEGER NOT NULL DEFAULT 0,
  key_name TEXT NOT NULL DEFAULT '',
  msgtype TEXT NOT NULL DEFAULT 'text',
  content TEXT NOT NULL,
  source_ip TEXT NOT NULL DEFAULT '',
  errcode INTEGER NOT NULL DEFAULT 0,
  errmsg TEXT NOT NULL DEFAULT '',
  duration_ms INTEGER NOT NULL DEFAULT 0,
  created_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_messages_created ON messages(created_at DESC);
CREATE INDEX IF NOT EXISTS idx_messages_key ON messages(key_id);
CREATE TABLE IF NOT EXISTS settings (k TEXT PRIMARY KEY, v TEXT NOT NULL);
`
	if _, err := s.db.Exec(schema); err != nil {
		return err
	}
	defaults := map[string]string{
		"record_enabled":     "1",
		"max_records":        "200",
		"default_rate_limit": "10",
		"prefix_separator":   "",
		"webhook_public_url": "",
	}
	for k, v := range defaults {
		if _, err := s.db.Exec(`INSERT OR IGNORE INTO settings(k,v) VALUES(?,?)`, k, v); err != nil {
			return err
		}
	}
	return nil
}

// Close closes the database.
func (s *Store) Close() error { return s.db.Close() }

func newPlainKey() (string, error) {
	var b [24]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return "wn_" + base64.RawURLEncoding.EncodeToString(b[:]), nil
}

func digest(plain string) string {
	sum := sha256.Sum256([]byte(plain))
	return hex.EncodeToString(sum[:])
}

func hint(plain string) string {
	if len(plain) <= 11 {
		return plain
	}
	return plain[:11] + "…"
}

func scanKey(scanner interface{ Scan(...any) error }) (APIKey, error) {
	var k APIKey
	var enabled, record int
	err := scanner.Scan(&k.ID, &k.Name, &k.KeyHint, &k.Prefix, &enabled,
		&k.RateLimit, &record, &k.Note, &k.CreatedAt, &k.LastUsedAt)
	k.Enabled, k.Record = enabled == 1, record == 1
	return k, err
}

const keyCols = `id, name, key_hint, prefix, enabled, rate_limit, record, note, created_at, last_used_at`

// Keys lists all API keys, newest first.
func (s *Store) Keys() ([]APIKey, error) {
	rows, err := s.db.Query(`SELECT ` + keyCols + ` FROM api_keys ORDER BY id DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []APIKey{}
	for rows.Next() {
		k, err := scanKey(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, k)
	}
	return out, rows.Err()
}

// CreateKey creates a key and returns it together with the plaintext secret
// (shown exactly once to the caller).
func (s *Store) CreateKey(name, prefix, note string, rateLimit int, record bool) (APIKey, string, error) {
	plain, err := newPlainKey()
	if err != nil {
		return APIKey{}, "", err
	}
	if strings.TrimSpace(name) == "" {
		return APIKey{}, "", errors.New("名称不能为空")
	}
	if rateLimit <= 0 {
		rateLimit = 10
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	rec := 0
	if record {
		rec = 1
	}
	res, err := s.db.Exec(`INSERT INTO api_keys(name,key_hash,key_hint,prefix,enabled,rate_limit,record,note,created_at)
		VALUES(?,?,?,?,1,?,?,?,?)`, name, digest(plain), hint(plain), prefix, rateLimit, rec, note, time.Now().Format(timeFormat))
	if err != nil {
		return APIKey{}, "", err
	}
	id, _ := res.LastInsertId()
	k, err := scanKey(s.db.QueryRow(`SELECT `+keyCols+` FROM api_keys WHERE id=?`, id))
	return k, plain, err
}

// ImportLegacyKey imports a plaintext key from an older deployment verbatim.
func (s *Store) ImportLegacyKey(plain, name string) (APIKey, error) {
	plain = strings.TrimSpace(plain)
	if plain == "" {
		return APIKey{}, errors.New("empty key")
	}
	var id int64
	err := s.db.QueryRow(`SELECT id FROM api_keys WHERE key_hash=?`, digest(plain)).Scan(&id)
	if err == nil {
		k, e := scanKey(s.db.QueryRow(`SELECT `+keyCols+` FROM api_keys WHERE id=?`, id))
		return k, e
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	res, err := s.db.Exec(`INSERT INTO api_keys(name,key_hash,key_hint,prefix,enabled,rate_limit,record,note,created_at)
		VALUES(?,?,?,'',1,10,1,?,?)`, name, digest(plain), hint(plain), "从旧版 api-key 文件导入", time.Now().Format(timeFormat))
	if err != nil {
		return APIKey{}, err
	}
	id, _ = res.LastInsertId()
	return scanKey(s.db.QueryRow(`SELECT `+keyCols+` FROM api_keys WHERE id=?`, id))
}

// UpdateKey applies a partial update.
func (s *Store) UpdateKey(id int64, p KeyPatch) (APIKey, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	sets, args := []string{}, []any{}
	if p.Name != nil {
		sets, args = append(sets, "name=?"), append(args, *p.Name)
	}
	if p.Prefix != nil {
		sets, args = append(sets, "prefix=?"), append(args, *p.Prefix)
	}
	if p.Enabled != nil {
		v := 0
		if *p.Enabled {
			v = 1
		}
		sets, args = append(sets, "enabled=?"), append(args, v)
	}
	if p.RateLimit != nil && *p.RateLimit > 0 {
		sets, args = append(sets, "rate_limit=?"), append(args, *p.RateLimit)
	}
	if p.Record != nil {
		v := 0
		if *p.Record {
			v = 1
		}
		sets, args = append(sets, "record=?"), append(args, v)
	}
	if p.Note != nil {
		sets, args = append(sets, "note=?"), append(args, *p.Note)
	}
	if len(sets) == 0 {
		return scanKey(s.db.QueryRow(`SELECT `+keyCols+` FROM api_keys WHERE id=?`, id))
	}
	args = append(args, id)
	if _, err := s.db.Exec(`UPDATE api_keys SET `+strings.Join(sets, ",")+` WHERE id=?`, args...); err != nil {
		return APIKey{}, err
	}
	return scanKey(s.db.QueryRow(`SELECT `+keyCols+` FROM api_keys WHERE id=?`, id))
}

// DeleteKey removes a key. Historical messages are kept.
func (s *Store) DeleteKey(id int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`DELETE FROM api_keys WHERE id=?`, id)
	return err
}

// RotateKey replaces the secret of an existing key.
func (s *Store) RotateKey(id int64) (APIKey, string, error) {
	plain, err := newPlainKey()
	if err != nil {
		return APIKey{}, "", err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	res, err := s.db.Exec(`UPDATE api_keys SET key_hash=?, key_hint=? WHERE id=?`, digest(plain), hint(plain), id)
	if err != nil {
		return APIKey{}, "", err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return APIKey{}, "", sql.ErrNoRows
	}
	k, err := scanKey(s.db.QueryRow(`SELECT `+keyCols+` FROM api_keys WHERE id=?`, id))
	return k, plain, err
}

// KeyByPlain resolves a presented key. Never logs the plaintext.
func (s *Store) KeyByPlain(plain string) (APIKey, error) {
	return scanKey(s.db.QueryRow(`SELECT `+keyCols+` FROM api_keys WHERE key_hash=?`, digest(plain)))
}

// TouchKey records the last use time.
func (s *Store) TouchKey(id int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, _ = s.db.Exec(`UPDATE api_keys SET last_used_at=? WHERE id=?`, time.Now().Format(timeFormat), id)
}

// Settings reads the current settings.
func (s *Store) Settings() (Settings, error) {
	// WeChat renders a Markdown subset natively (bold, inline code, links,
	// lists, quotes, code blocks), so pass Markdown through by default.
	out := Settings{MaxRecords: 200, DefaultRateLimit: 10, MarkdownRender: false}
	rows, err := s.db.Query(`SELECT k,v FROM settings`)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return out, err
		}
		switch k {
		case "record_enabled":
			out.RecordEnabled = v == "1"
		case "max_records":
			_, _ = fmt.Sscanf(v, "%d", &out.MaxRecords)
		case "default_rate_limit":
			_, _ = fmt.Sscanf(v, "%d", &out.DefaultRateLimit)
		case "prefix_separator":
			out.PrefixSeparator = v
		case "webhook_public_url":
			out.WebhookPublicURL = v
		case "markdown_render":
			out.MarkdownRender = v != "0"
		}
	}
	return out, rows.Err()
}

// SaveSettings persists settings (MaxRecords 0 disables recording).
func (s *Store) SaveSettings(st Settings) error {
	if st.MaxRecords < 0 || st.DefaultRateLimit < 0 {
		return errors.New("设置值不能为负数")
	}
	enabled := "0"
	if st.RecordEnabled {
		enabled = "1"
	}
	mdRender := "0"
	if st.MarkdownRender {
		mdRender = "1"
	}
	vals := map[string]string{
		"record_enabled":     enabled,
		"max_records":        fmt.Sprint(st.MaxRecords),
		"default_rate_limit": fmt.Sprint(st.DefaultRateLimit),
		"prefix_separator":   st.PrefixSeparator,
		"webhook_public_url": st.WebhookPublicURL,
		"markdown_render":    mdRender,
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for k, v := range vals {
		if _, err := s.db.Exec(`INSERT INTO settings(k,v) VALUES(?,?) ON CONFLICT(k) DO UPDATE SET v=excluded.v`, k, v); err != nil {
			return err
		}
	}
	return nil
}

// AddMessage records a delivery and trims history to MaxRecords.
func (s *Store) AddMessage(m Message) error {
	st, err := s.Settings()
	if err != nil {
		return err
	}
	if !st.RecordEnabled || st.MaxRecords == 0 {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if m.CreatedAt == "" {
		m.CreatedAt = time.Now().Format(timeFormat)
	}
	if _, err := s.db.Exec(`INSERT INTO messages(key_id,key_name,msgtype,content,source_ip,errcode,errmsg,duration_ms,created_at)
		VALUES(?,?,?,?,?,?,?,?,?)`, m.KeyID, m.KeyName, m.MsgType, m.Content, m.SourceIP, m.ErrCode, m.ErrMsg, m.DurationMS, m.CreatedAt); err != nil {
		return err
	}
	_, err = s.db.Exec(`DELETE FROM messages WHERE id NOT IN (SELECT id FROM messages ORDER BY id DESC LIMIT ?)`, st.MaxRecords)
	return err
}

// Messages returns a page of history and the total count.
func (s *Store) Messages(limit, offset int, keyID int64) ([]Message, int, error) {
	if limit <= 0 || limit > 500 {
		limit = 50
	}
	where, args := "", []any{}
	if keyID > 0 {
		where, args = ` WHERE key_id=?`, []any{keyID}
	}
	var total int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM messages`+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	qargs := append(append([]any{}, args...), limit, offset)
	rows, err := s.db.Query(`SELECT id,key_id,key_name,msgtype,content,source_ip,errcode,errmsg,duration_ms,created_at
		FROM messages`+where+` ORDER BY id DESC LIMIT ? OFFSET ?`, qargs...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := []Message{}
	for rows.Next() {
		var m Message
		if err := rows.Scan(&m.ID, &m.KeyID, &m.KeyName, &m.MsgType, &m.Content, &m.SourceIP,
			&m.ErrCode, &m.ErrMsg, &m.DurationMS, &m.CreatedAt); err != nil {
			return nil, 0, err
		}
		out = append(out, m)
	}
	return out, total, rows.Err()
}

// ClearMessages removes the whole history.
func (s *Store) ClearMessages() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`DELETE FROM messages`)
	return err
}
