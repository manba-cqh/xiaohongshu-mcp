// Package monitor 保存本机的监控名单和已见过的一级评论。
package monitor

import (
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync/atomic"

	_ "modernc.org/sqlite"
)

const schema = `
PRAGMA foreign_keys=ON;
PRAGMA busy_timeout=5000;
CREATE TABLE IF NOT EXISTS settings(
 id INTEGER PRIMARY KEY CHECK(id=1), enabled INTEGER NOT NULL DEFAULT 0,
 minutes INTEGER NOT NULL DEFAULT 60, last_start INTEGER NOT NULL DEFAULT 0,
 warning TEXT NOT NULL DEFAULT '', failures INTEGER NOT NULL DEFAULT 0
);
INSERT OR IGNORE INTO settings(id) VALUES(1);
CREATE TABLE IF NOT EXISTS dingtalk(
 id INTEGER PRIMARY KEY CHECK(id=1), enabled INTEGER NOT NULL DEFAULT 0,
 token TEXT NOT NULL DEFAULT '', secret TEXT NOT NULL DEFAULT '', status TEXT NOT NULL DEFAULT ''
);
INSERT OR IGNORE INTO dingtalk(id) VALUES(1);
CREATE TABLE IF NOT EXISTS notes(
 seq INTEGER PRIMARY KEY AUTOINCREMENT, id TEXT NOT NULL UNIQUE, token TEXT NOT NULL,
 title TEXT NOT NULL DEFAULT '', author TEXT NOT NULL DEFAULT '', paused INTEGER NOT NULL DEFAULT 0,
 attempted INTEGER NOT NULL DEFAULT 0, baseline INTEGER NOT NULL DEFAULT 0,
 checked INTEGER NOT NULL DEFAULT 0, problem TEXT NOT NULL DEFAULT ''
);
CREATE TABLE IF NOT EXISTS comments(
 seq INTEGER PRIMARY KEY AUTOINCREMENT, note TEXT NOT NULL REFERENCES notes(id) ON DELETE CASCADE,
 id TEXT NOT NULL, nickname TEXT NOT NULL, body TEXT NOT NULL, created INTEGER NOT NULL,
 unread INTEGER NOT NULL, UNIQUE(note,id)
);
CREATE INDEX IF NOT EXISTS by_time ON comments(created DESC,seq DESC);
`

type Store struct {
	db        *sql.DB
	checking  atomic.Bool
	transport http.RoundTripper
}

func Open(path string) (*Store, error) {
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if _, err = db.Exec(schema); err != nil {
		db.Close()
		return nil, err
	}
	return &Store{db: db}, nil
}

func (s *Store) Close() error { return s.db.Close() }

var notePath = regexp.MustCompile(`^/(?:explore|discovery/item|search_result)/([a-fA-F0-9]{24})/?$`)
var tokenPattern = regexp.MustCompile(`^[A-Za-z0-9_+=/-]+$`)

func parseLink(link string) (string, string, error) {
	u, err := url.Parse(strings.TrimSpace(link))
	if err != nil || u.Scheme != "https" || u.User != nil || (u.Host != "www.xiaohongshu.com" && u.Host != "xiaohongshu.com") {
		return "", "", errors.New("请使用小红书网页版完整链接，短链接请先在浏览器中打开")
	}
	match := notePath.FindStringSubmatch(u.Path)
	if match == nil {
		return "", "", errors.New("无法识别笔记 ID")
	}
	token := strings.ReplaceAll(u.Query().Get("xsec_token"), " ", "+")
	if len(token) > 1024 || !tokenPattern.MatchString(token) {
		return "", "", errors.New("缺少有效 xsec_token，请复制完整链接或从笔记详情加入")
	}
	return strings.ToLower(match[1]), token, nil
}

func (s *Store) Import(links []string) error {
	if len(links) == 0 {
		return errors.New("请添加笔记链接")
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for i, link := range links {
		id, token, err := parseLink(link)
		if err != nil {
			return fmt.Errorf("第 %d 行：%w", i+1, err)
		}
		// 更新访问参数不改变原来的检查进度及已读状态。
		if _, err = tx.Exec(`INSERT INTO notes(id,token) VALUES(?,?)
 ON CONFLICT(id) DO UPDATE SET token=excluded.token`, id, token); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) Configure(minutes int, enabled bool) error {
	if minutes < 1 || minutes > 525600 {
		return errors.New("检查间隔需为 1 至 525600 分钟")
	}
	_, err := s.db.Exec("UPDATE settings SET minutes=?,enabled=?,warning='',failures=0", minutes, enabled)
	return err
}

func (s *Store) SetPaused(id string, paused bool) error {
	_, err := s.db.Exec("UPDATE notes SET paused=? WHERE id=?", paused, id)
	return err
}

func (s *Store) Remove(id string) error {
	_, err := s.db.Exec("DELETE FROM notes WHERE id=?", id)
	return err
}

func (s *Store) MarkRead(seq int64) error {
	if seq <= 0 {
		return errors.New("缺少评论编号")
	}
	_, err := s.db.Exec("UPDATE comments SET unread=0 WHERE seq=?", seq)
	return err
}

type Note struct {
	ID      string `json:"id"`
	Title   string `json:"title"`
	Author  string `json:"author"`
	Paused  bool   `json:"paused"`
	Checked int64  `json:"checked"`
	Problem string `json:"problem"`
	Unread  int    `json:"unread"`
}

type Comment struct {
	Seq      int64  `json:"seq"`
	Note     string `json:"note"`
	Nickname string `json:"nickname"`
	Body     string `json:"body"`
	Created  int64  `json:"created"`
	Unread   bool   `json:"unread"`
}

type State struct {
	DingEnabled    bool      `json:"ding_enabled"`
	DingConfigured bool      `json:"ding_configured"`
	DingStatus     string    `json:"ding_status"`
	Enabled        bool      `json:"enabled"`
	Minutes        int       `json:"minutes"`
	Warning        string    `json:"warning"`
	Notes          []Note    `json:"notes"`
	Comments       []Comment `json:"comments"`
	Unread         int       `json:"unread"`
	Total          int       `json:"total"`
	Through        int64     `json:"through"`
}

type Filter struct {
	Note    string
	Keyword string
	Unread  bool
	Offset  int
}

func (f Filter) condition() (string, []any) {
	where := " WHERE 1=1"
	var args []any
	if f.Note != "" {
		where += " AND note=?"
		args = append(args, f.Note)
	}
	if f.Keyword != "" {
		where += " AND instr(lower(body),lower(?))>0"
		args = append(args, f.Keyword)
	}
	if f.Unread {
		where += " AND unread=1"
	}
	return where, args
}

func (s *Store) MarkMatchingRead(f Filter, through int64) error {
	where, args := f.condition()
	_, err := s.db.Exec("UPDATE comments SET unread=0"+where+" AND seq<=?", append(args, through)...)
	return err
}

func (s *Store) Snapshot(f Filter) (State, error) {
	st := State{Notes: []Note{}, Comments: []Comment{}}
	tx, err := s.db.Begin()
	if err != nil {
		return st, err
	}
	defer tx.Rollback()
	if err := tx.QueryRow("SELECT enabled,minutes,warning FROM settings").Scan(&st.Enabled, &st.Minutes, &st.Warning); err != nil {
		return st, err
	}
	if err := tx.QueryRow("SELECT enabled,token!='' AND secret!='',status FROM dingtalk").Scan(&st.DingEnabled, &st.DingConfigured, &st.DingStatus); err != nil {
		return st, err
	}
	rows, err := tx.Query(`SELECT id,title,author,paused,checked,problem,
 (SELECT count(*) FROM comments WHERE note=notes.id AND unread=1)
 FROM notes ORDER BY seq DESC`)
	if err != nil {
		return st, err
	}
	defer rows.Close()
	for rows.Next() {
		var n Note
		if err := rows.Scan(&n.ID, &n.Title, &n.Author, &n.Paused, &n.Checked, &n.Problem, &n.Unread); err != nil {
			return st, err
		}
		st.Notes = append(st.Notes, n)
		st.Unread += n.Unread
	}
	if err := rows.Err(); err != nil {
		return st, err
	}
	where, args := f.condition()
	if err = tx.QueryRow("SELECT count(*),coalesce(max(seq),0) FROM comments"+where, args...).Scan(&st.Total, &st.Through); err != nil {
		return st, err
	}
	rows, err = tx.Query("SELECT seq,note,nickname,body,created,unread FROM comments"+where+" ORDER BY created DESC,seq DESC LIMIT 50 OFFSET ?", append(args, f.Offset)...)
	if err != nil {
		return st, err
	}
	defer rows.Close()
	for rows.Next() {
		var c Comment
		if err := rows.Scan(&c.Seq, &c.Note, &c.Nickname, &c.Body, &c.Created, &c.Unread); err != nil {
			return st, err
		}
		st.Comments = append(st.Comments, c)
	}
	return st, rows.Err()
}
