package monitor

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/xpzouying/xiaohongshu-mcp/xiaohongshu"
)

type dingMock func(*http.Request) (*http.Response, error)

func (f dingMock) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestFailureAlertAndPriorityRetry(t *testing.T) {
	s := testStore(t, ":memory:")
	require.NoError(t, s.Import([]string{link(1)}))
	require.NoError(t, s.Configure(60, true))
	require.NoError(t, s.ConfigureDing(dingEndpoint+"?access_token=fake-token", "SECtest", true))
	var messages []string
	s.transport = dingMock(func(r *http.Request) (*http.Response, error) {
		var msg struct{ Text struct{ Content string } }
		require.NoError(t, json.NewDecoder(r.Body).Decode(&msg))
		messages = append(messages, msg.Text.Content)
		require.NotContains(t, msg.Text.Content, "test_-1")
		require.NotContains(t, msg.Text.Content, "SECtest")
		require.NotContains(t, msg.Text.Content, "fake-token")
		return &http.Response{StatusCode: 503, Body: io.NopCloser(strings.NewReader(""))}, nil
	})
	j := claim(t, s, start)
	require.NoError(t, s.finish(j, &xiaohongshu.FeedDetailResponse{Note: xiaohongshu.FeedDetail{NoteID: j.id, Title: "周末旅行"}}, nil, start+100))
	j = claim(t, s, start+3600000)
	failedAt := j.start + 1234
	require.NoError(t, s.finish(j, nil, context.DeadlineExceeded, failedAt))
	require.Len(t, messages, 1)
	require.Contains(t, messages[0], "【笔记检查失败】")
	require.Contains(t, messages[0], "周末旅行")
	require.Contains(t, messages[0], j.id)
	require.Contains(t, messages[0], "超时")
	require.Contains(t, messages[0], time.UnixMilli(failedAt+60000).Format(time.DateTime)+" 起优先重试")
	require.Contains(t, snapshot(t, s, Filter{}).DingStatus, "HTTP 503")
	require.Zero(t, claim(t, s, failedAt+59999).seq)
	retry := claim(t, s, failedAt+60000)
	require.True(t, retry.priority)
	require.NoError(t, s.finish(retry, nil, context.DeadlineExceeded, retry.start+100))
	require.Len(t, messages, 2)
	require.Contains(t, messages[1], "【笔记重试失败】")
	require.Contains(t, messages[1], "正常间隔")
	require.Zero(t, claim(t, s, retry.start+61000).seq)

	j = claim(t, s, retry.start+3600000)
	require.NoError(t, s.finish(j, nil, fmt.Errorf("fake-token: %w", ErrLogin), j.start+100))
	require.Len(t, messages, 3)
	require.Contains(t, messages[2], "监控已暂停")
	state := snapshot(t, s, Filter{})
	require.False(t, state.Enabled)
	require.Zero(t, state.Notes[0].RetryAt)
	require.NoError(t, s.ConfigureDing("", "", false))
	require.NoError(t, s.Configure(60, true))
	j = claim(t, s, j.start+3600000)
	require.NoError(t, s.finish(j, nil, context.DeadlineExceeded, j.start+100))
	require.Len(t, messages, 3)
	require.NotZero(t, snapshot(t, s, Filter{}).Notes[0].RetryAt)
}

func TestDingNotification(t *testing.T) {
	s := testStore(t, ":memory:")
	require.Error(t, s.ConfigureDing("", "", true))
	require.Error(t, s.ConfigureDing("https://example.org/robot/send?access_token=fake", "SECtest", true))
	require.NoError(t, s.ConfigureDing(dingEndpoint+"?access_token=fake-token", "SECtest", false))
	st := snapshot(t, s, Filter{})
	require.True(t, st.DingConfigured)
	require.False(t, st.DingEnabled)
	raw, _ := json.Marshal(st)
	require.NotContains(t, string(raw), "fake-token")
	require.NotContains(t, string(raw), "SECtest")
	calls := 0
	s.transport = dingMock(func(r *http.Request) (*http.Response, error) {
		calls++
		q := r.URL.Query()
		require.Equal(t, "fake-token", q.Get("access_token"))
		mac := hmac.New(sha256.New, []byte("SECtest"))
		mac.Write([]byte(q.Get("timestamp") + "\nSECtest"))
		require.Equal(t, base64.StdEncoding.EncodeToString(mac.Sum(nil)), q.Get("sign"))
		body, _ := io.ReadAll(r.Body)
		require.Contains(t, string(body), "新增甲")
		require.Contains(t, string(body), "新增乙")
		require.NotContains(t, string(body), "历史")
		var message struct{ Text struct{ Content string } }
		require.NoError(t, json.Unmarshal(body, &message))
		_, linkText, ok := strings.Cut(message.Text.Content, "\n链接🔗 https://")
		require.True(t, ok)
		id, noteToken, err := parseLink("https://" + linkText)
		require.NoError(t, err)
		require.Equal(t, "000000000000000000000001", id)
		require.Equal(t, "test_-1=", noteToken)
		require.Contains(t, linkText, "&xsec_source=app_share")
		require.NotContains(t, message.Text.Content, "fake-token")
		require.NotContains(t, message.Text.Content, "SECtest")
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"errcode":0}`))}, nil
	})
	require.NoError(t, s.ConfigureDing("", "", true))
	require.NoError(t, s.Import([]string{link(1)}))
	require.NoError(t, s.Configure(1, true))
	detail := new(xiaohongshu.FeedDetailResponse)
	check := func(i int64, texts ...string) {
		now := start + i*60000
		j := claim(t, s, now)
		detail.Note.NoteID = j.id
		for _, v := range texts {
			detail.Comments.List = append(detail.Comments.List, xiaohongshu.Comment{ID: v, Content: v, CreateTime: now + 1})
		}
		require.NoError(t, s.finish(j, detail, nil, now+100))
	}
	check(0, "历史")
	require.Zero(t, calls)
	check(1, "新增甲", "新增乙")
	require.Equal(t, 1, calls)
	require.Contains(t, snapshot(t, s, Filter{}).DingStatus, "已发送")
	check(2)
	require.NoError(t, s.ConfigureDing("", "", false))
	check(3, "关闭期间")
	require.NoError(t, s.ConfigureDing("", "", true))
	check(4)
	require.Equal(t, 1, calls)
}

func TestDingMessageLayout(t *testing.T) {
	checked := time.Date(2026, 12, 17, 10, 5, 6, 0, time.Local)
	link := "https://www.xiaohongshu.com/explore/example"
	footer := "\n\n检索推送时间：2026-12-17 10:05:06\n链接🔗 " + link
	tmpl := DefaultDingTemplate()
	comments := []dingComment{{user: "小林", body: "好美"}, {user: "小云", body: "在哪拍的？"}}
	require.Equal(t, "【新消息1条】\n【周末旅行】\n【小林：好美】"+footer, tmpl.render("周末旅行", "", comments[:1], checked, link))
	require.Equal(t, "【新消息2条】\n【周末旅行】\n【小林：好美】\n【小云：在哪拍的？】"+footer, tmpl.render("周末旅行", "", comments, checked, link))
	comments[0].body = strings.Repeat("长", 1500)
	require.True(t, strings.HasSuffix(tmpl.render("周末旅行", "", comments, checked, link), footer))
}

func TestCustomDingTemplate(t *testing.T) {
	path := filepath.Join(t.TempDir(), "template.db")
	s := testStore(t, path)
	require.NoError(t, s.ConfigureDing(dingEndpoint+"?access_token=fake", "SECtest", true))
	tmpl := DingTemplate{"{笔记作者} | {笔记名称} +{新消息数}\n{评论列表}", "{评论时间} {评论用户}说：{评论内容}"}
	preview, err := tmpl.Preview()
	require.NoError(t, err)
	require.Equal(t, "小夏 | 周末旅行 +2\n2026-12-17 10:03:06 小林说：好美！\n2026-12-17 10:04:06 小云说：在哪拍的？", preview)
	require.NoError(t, s.SaveDingTemplate(tmpl))
	for _, bad := range []DingTemplate{
		{" ", ""}, {"{笔记链接}{笔记链接}", ""}, {"{无效}", ""}, {"{评论内容}", ""},
		{"{评论列表}", ""}, {"{评论列表}", "{评论内容"}, {"{评论列表}", "{笔记链接}"},
		{strings.Repeat("长", 501), ""}, {"{评论列表}", strings.Repeat("长", 121)},
	} {
		require.Error(t, s.SaveDingTemplate(bad))
		_, err := bad.Preview()
		require.Error(t, err)
	}
	require.NoError(t, s.Close())
	s = testStore(t, path)
	saved, err := s.DingTemplate()
	require.NoError(t, err)
	require.Equal(t, tmpl, saved)
	require.True(t, snapshot(t, s, Filter{}).DingEnabled)
	var sent string
	s.transport = dingMock(func(r *http.Request) (*http.Response, error) {
		var msg struct{ Text struct{ Content string } }
		require.NoError(t, json.NewDecoder(r.Body).Decode(&msg))
		sent = msg.Text.Content
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"errcode":0}`))}, nil
	})
	now := time.Date(2026, 12, 17, 10, 5, 6, 0, time.Local)
	s.notifyDing("example", "secret-token", "周末旅行", "小夏", []dingComment{{"用户", "{笔记链接}：你好", now.UnixMilli()}}, now)
	require.Equal(t, "小夏 | 周末旅行 +1\n2026-12-17 10:05:06 用户说：{笔记链接}：你好", sent)
	require.NoError(t, s.SaveDingTemplate(DefaultDingTemplate()))
	require.True(t, snapshot(t, s, Filter{}).DingEnabled)
}
