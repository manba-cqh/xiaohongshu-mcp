package xiaohongshu

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"
)

// 只对浏览器中止首屏请求做一次延迟重试，不重放评论接口。
func (f *FeedDetailAction) GetCommentSnapshot(ctx context.Context, feedID, token string) (*FeedDetailResponse, error) {
	result, err := f.readCommentSnapshot(ctx, feedID, token)
	if !errors.Is(err, errRequestAborted) {
		return result, err
	}
	page := f.page.Context(ctx)
	if blocked := CheckPageBlocked(page); blocked != nil {
		return nil, blocked
	}
	if found, _, checkErr := page.Has(".login-container .qrcode-img, .captcha-container, .verify-container"); found || checkErr != nil {
		return nil, err
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-time.After(10 * time.Second):
	}
	if blocked := CheckPageBlocked(page); blocked != nil {
		return nil, blocked
	}
	return f.readCommentSnapshot(ctx, feedID, token)
}

func matchFirstComments(raw, id string) string {
	u, err := url.Parse(raw)
	if err != nil || !strings.HasSuffix(u.Hostname(), ".xiaohongshu.com") || u.Scheme != "https" {
		return ""
	}
	if u.Path != "/api/sns/web/v2/comment/page" && u.Path != "/api/sns/web/v1/comment/page" {
		return ""
	}
	q := u.Query()
	if q.Get("note_id") != id || q.Get("cursor") != "" {
		return ""
	}
	return u.Path
}

// 动态评论响应使用下划线命名，区别于页面初始状态中的字段。
func firstComments(body []byte, id string) ([]Comment, error) {
	var result struct {
		Success bool `json:"success"`
		Code    int  `json:"code"`
		Data    struct {
			Comments []struct {
				ID      string `json:"id"`
				NoteID  string `json:"note_id"`
				Content string `json:"content"`
				Time    int64  `json:"create_time"`
				User    struct {
					Nickname string `json:"nickname"`
				} `json:"user_info"`
			} `json:"comments"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &result); err != nil {
		return nil, err
	}
	if !result.Success || result.Code != 0 {
		return nil, fmt.Errorf("平台未返回评论，状态码 %d", result.Code)
	}
	var items []Comment
	for _, c := range result.Data.Comments {
		if c.ID == "" || (c.NoteID != "" && c.NoteID != id) {
			continue
		}
		items = append(items, Comment{ID: c.ID, NoteID: id, Content: c.Content, CreateTime: c.Time, UserInfo: User{Nickname: c.User.Nickname}})
	}
	return items, nil
}
