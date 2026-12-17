package monitor

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/sirupsen/logrus"
	xhserrors "github.com/xpzouying/xiaohongshu-mcp/errors"
	"github.com/xpzouying/xiaohongshu-mcp/xiaohongshu"
)

type Fetch func(context.Context, string, string) (*xiaohongshu.FeedDetailResponse, error)

var ErrLogin = errors.New("请在账号登录中检查登录状态或完成平台验证，再恢复监控")
var errBrowser = errors.New("浏览器启动或页面导航失败，请检查浏览器和网络连接")

const priorityRetryDelay = time.Minute

// 原始浏览器错误可能带有完整笔记链接，不直接写入记录或返回前端。
func failureReason(err error) string {
	var field *json.UnmarshalTypeError
	switch {
	case err == nil:
		return "返回的笔记与监控 ID 不匹配，请更新完整链接"
	case errors.Is(err, ErrLogin):
		return ErrLogin.Error()
	case errors.Is(err, errBrowser):
		return errBrowser.Error()
	case errors.Is(err, xhserrors.ErrVerificationRequired):
		return "小红书要求安全验证，请先在平台完成验证"
	case errors.Is(err, xhserrors.ErrLoginRequired):
		return "已跳转到登录页，请在账号登录中重新登录"
	case strings.Contains(err.Error(), "net::ERR_ABORTED"):
		return "浏览器中止了首批评论请求（ERR_ABORTED），请稍后重试"
	case strings.Contains(err.Error(), "首屏评论请求失败"):
		return "笔记已打开，但平台未成功返回评论，请稍后再试"
	case strings.Contains(err.Error(), "评论区未就绪"), strings.Contains(err.Error(), "未能读取已有评论"):
		return "笔记已打开，但首批评论未加载完成，请稍后重试"
	case errors.Is(err, context.DeadlineExceeded):
		return "笔记加载超时，请检查网络后重试"
	case errors.As(err, &field):
		return "笔记数据字段格式不兼容：" + field.Field
	case strings.Contains(err.Error(), "笔记不可访问"):
		return "平台提示笔记不可访问，请确认可见范围或更新完整链接"
	default:
		return "未获取到笔记详情，请稍后重试或重新导入完整链接"
	}
}

type job struct {
	seq       int64
	id, token string
	start     int64
	manual    bool
	priority  bool
}

// 在打开浏览器前记录检查时间，重启或积压时也不集中补跑。
func (s *Store) reserve(now int64, retryID string) (job, error) {
	var j job
	tx, err := s.db.Begin()
	if err != nil {
		return j, err
	}
	defer tx.Rollback()
	lastAllowed := now - minIntervalSeconds*1000
	if retryID != "" {
		j.manual = true
		err = tx.QueryRow(`SELECT seq,notes.id,token FROM notes CROSS JOIN settings
 WHERE NOT enabled AND NOT paused AND problem!='' AND notes.id=? AND last_start<=?`, retryID, lastAllowed).Scan(&j.seq, &j.id, &j.token)
	} else {
		// 等待重试时不参与普通轮询，到期后按失败先后优先领取。
		err = tx.QueryRow(`SELECT seq,notes.id,token,retry_at IS NOT NULL
 FROM notes LEFT JOIN note_retries ON note_retries.note=notes.id CROSS JOIN settings
 WHERE enabled AND NOT paused AND last_start<=? AND
 (retry_at<=? OR (retry_at IS NULL AND (attempted=0 OR attempted+interval_seconds*1000<=?)))
 ORDER BY retry_at IS NOT NULL DESC,retry_at,attempted,seq LIMIT 1`, lastAllowed, now, now).Scan(&j.seq, &j.id, &j.token, &j.priority)
	}
	if errors.Is(err, sql.ErrNoRows) {
		return job{}, nil
	}
	if err != nil {
		return j, err
	}
	j.start = now
	if _, err = tx.Exec("UPDATE settings SET last_start=?", now); err != nil {
		return j, err
	}
	if _, err = tx.Exec("UPDATE notes SET attempted=? WHERE seq=?", now, j.seq); err != nil {
		return j, err
	}
	if j.priority || j.manual {
		if _, err = tx.Exec("DELETE FROM note_retries WHERE note=?", j.id); err != nil {
			return j, err
		}
	}
	return j, tx.Commit()
}

func (s *Store) finish(j job, result *xiaohongshu.FeedDetailResponse, fetchErr error, now int64) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var baseline int64
	var title string
	// 已移除、重新添加或暂停的笔记不接收旧任务的结果。
	err = tx.QueryRow(`SELECT baseline,title FROM notes CROSS JOIN settings WHERE seq=? AND token=? AND attempted=? AND (enabled OR ?) AND NOT paused`, j.seq, j.token, j.start, j.manual).Scan(&baseline, &title)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if fetchErr != nil || result == nil || result.Note.NoteID != j.id {
		problem := failureReason(fetchErr)
		logrus.Warnf("监控笔记 %s 检查失败: %s", j.id, problem)
		if _, err = tx.Exec("UPDATE notes SET problem=? WHERE seq=?", problem, j.seq); err != nil {
			return err
		}
		if errors.Is(fetchErr, ErrLogin) || errors.Is(fetchErr, xhserrors.ErrLoginRequired) || errors.Is(fetchErr, xhserrors.ErrVerificationRequired) {
			_, err = tx.Exec("UPDATE settings SET enabled=0,warning=?", problem)
		} else {
			_, err = tx.Exec(`UPDATE settings SET failures=failures+1,
 enabled=CASE WHEN failures>=2 THEN 0 ELSE enabled END,
 warning=CASE WHEN failures>=2 THEN '连续三次检查失败，已暂停。请在监控名单中查看原因并单次重试。' ELSE warning END`)
		}
		if err != nil {
			return err
		}
		var enabled bool
		var warning string
		if err = tx.QueryRow("SELECT enabled,warning FROM settings").Scan(&enabled, &warning); err != nil {
			return err
		}
		var retryAt int64
		if enabled && !j.manual && !j.priority {
			retryAt = now + priorityRetryDelay.Milliseconds()
			if _, err = tx.Exec("INSERT INTO note_retries(note,retry_at) VALUES(?,?)", j.id, retryAt); err != nil {
				return err
			}
		}
		if err = tx.Commit(); err != nil {
			return err
		}
		s.notifyDingFailure(j, title, problem, warning, now, retryAt)
		return nil
	}
	var fresh []dingComment
	for _, c := range result.Comments.List {
		if c.ID == "" {
			continue
		}
		created := c.CreateTime
		if created > 0 && created < 1e12 {
			created *= 1000
		}
		nickname := c.UserInfo.Nickname
		if nickname == "" {
			nickname = c.UserInfo.NickName
		}
		// 平台可能重新排序热门评论。基线前的旧评论即使首次露出也不能算新增。
		unread := baseline > 0 && created > baseline
		inserted, err := tx.Exec(`INSERT INTO comments(note,id,nickname,body,created,unread)
 VALUES(?,?,?,?,?,?) ON CONFLICT(note,id) DO NOTHING`, j.id, c.ID, nickname, c.Content, created, unread)
		if err != nil {
			return err
		}
		if unread {
			count, err := inserted.RowsAffected()
			if err != nil {
				return err
			}
			if count == 1 {
				fresh = append(fresh, dingComment{nickname, c.Content, created})
			}
		}
	}
	if baseline == 0 {
		baseline = j.start
	}
	author := result.Note.User.Nickname
	if author == "" {
		author = result.Note.User.NickName
	}
	_, err = tx.Exec("UPDATE notes SET title=?,author=?,checked=?,baseline=?,problem='' WHERE seq=?", result.Note.Title, author, now, baseline, j.seq)
	if err != nil {
		return err
	}
	if _, err = tx.Exec("UPDATE settings SET failures=0,warning=''"); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if len(fresh) > 0 {
		s.notifyDing(j.id, j.token, result.Note.Title, author, fresh, time.UnixMilli(now))
	}
	return nil
}

func fetchOne(ctx context.Context, fetch Fetch, j job) (result *xiaohongshu.FeedDetailResponse, err error) {
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	// go-rod 的 Must 方法可能因单页超时 panic，隔离到当前任务。
	defer func() {
		if recover() != nil {
			err = errBrowser
			if ctx.Err() != nil {
				err = ctx.Err()
			}
		}
	}()
	return fetch(ctx, j.id, j.token)
}

func (s *Store) Retry(ctx context.Context, id string, fetch Fetch) error {
	if id == "" {
		return errors.New("缺少笔记 ID")
	}
	return s.check(ctx, fetch, id)
}

func (s *Store) check(ctx context.Context, fetch Fetch, id string) error {
	if !s.checking.CompareAndSwap(false, true) {
		if id != "" {
			return errors.New("已有检查正在进行")
		}
		return nil
	}
	defer s.checking.Store(false)
	j, err := s.reserve(time.Now().UnixMilli(), id)
	if err != nil {
		return err
	}
	if j.seq == 0 {
		if id != "" {
			return errors.New("仅支持在全局暂停时重试失败的笔记，距上次检查需满 10 秒")
		}
		return nil
	}
	result, fetchErr := fetchOne(ctx, fetch, j)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return s.finish(j, result, fetchErr, time.Now().UnixMilli())
}

func (s *Store) Run(ctx context.Context, fetch Fetch) {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := s.check(ctx, fetch, ""); err != nil && ctx.Err() == nil {
				logrus.Errorf("执行监控任务失败: %v", err)
			}
		}
	}
}
