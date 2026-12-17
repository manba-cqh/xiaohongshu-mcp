package monitor

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"github.com/stretchr/testify/require"
	"github.com/xpzouying/xiaohongshu-mcp/xiaohongshu"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

type dingMock func(*http.Request) (*http.Response, error)

func (f dingMock) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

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
	require.Equal(t, "【新消息1条】\n【周末旅行】\n【小林：好美】"+footer, dingMessage("周末旅行", []string{"小林：好美"}, checked, link))
	require.Equal(t, "【新消息2条】\n【周末旅行】\n【小林：好美】\n【小云：在哪拍的？】"+footer, dingMessage("周末旅行", []string{"小林：好美", "小云：在哪拍的？"}, checked, link))
	require.True(t, strings.HasSuffix(dingMessage("周末旅行", []string{strings.Repeat("长", 1500)}, checked, link), footer))
}
