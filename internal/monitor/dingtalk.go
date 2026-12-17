package monitor

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const dingEndpoint = "https://oapi.dingtalk.com/robot/send"

func (s *Store) ConfigureDing(webhook, secret string, enabled bool) error {
	webhook, secret = strings.TrimSpace(webhook), strings.TrimSpace(secret)
	if webhook == "" && secret == "" {
		result, err := s.db.Exec("UPDATE dingtalk SET enabled=? WHERE ?=0 OR (token!='' AND secret!='')", enabled, enabled)
		if err != nil {
			return err
		}
		if n, _ := result.RowsAffected(); n == 0 {
			return errors.New("请先配置 Webhook 和加签密钥")
		}
		return nil
	}
	u, err := url.Parse(webhook)
	if err != nil || u.Scheme != "https" || u.Host != "oapi.dingtalk.com" || u.User != nil || u.Path != "/robot/send" || u.Fragment != "" || u.Query().Get("access_token") == "" {
		return errors.New("请填写完整的钉钉群机器人 Webhook 地址")
	}
	if !strings.HasPrefix(secret, "SEC") || len(secret) <= 3 || strings.ContainsAny(secret, " \r\n\t") {
		return errors.New("请填写以 SEC 开头的加签密钥")
	}
	_, err = s.db.Exec("UPDATE dingtalk SET enabled=?,token=?,secret=?,status=''", enabled, u.Query().Get("access_token"), secret)
	return err
}

func dingURL(token, secret string, now time.Time) string {
	stamp := strconv.FormatInt(now.UnixMilli(), 10)
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(stamp + "\n" + secret))
	q := url.Values{"access_token": {token}, "timestamp": {stamp}, "sign": {base64.StdEncoding.EncodeToString(mac.Sum(nil))}}
	return dingEndpoint + "?" + q.Encode()
}

func dingMessage(title string, comments []string, checked time.Time, link string) string {
	line := func(s string) string { return strings.Join(strings.Fields(s), " ") }
	text := fmt.Sprintf("【新消息%d条】\n【%s】", len(comments), line(title))
	for _, comment := range comments {
		text += "\n【" + line(comment) + "】"
	}
	if chars := []rune(text); len(chars) > 1200 {
		text = string(chars[:1200]) + "…（更多请查看工作台）】"
	}
	return text + "\n\n检索推送时间：" + checked.Format(time.DateTime) + "\n链接🔗 " + link
}

func (s *Store) notifyDing(id, noteToken, title string, comments []string, checked time.Time) {
	var token, secret string
	if err := s.db.QueryRow("SELECT token,secret FROM dingtalk WHERE enabled=1").Scan(&token, &secret); err != nil {
		return
	}
	link := "https://www.xiaohongshu.com/explore/" + id + "?xsec_token=" + url.QueryEscape(noteToken) + "&xsec_source=app_share"
	if strings.TrimSpace(title) == "" {
		title = "无标题笔记 " + id
	}
	status := sendDing(s.transport, token, secret, dingMessage(title, comments, checked, link))
	_, _ = s.db.Exec("UPDATE dingtalk SET status=? WHERE token=? AND secret=?", time.Now().Format("2006-01-02 15:04:05")+" · "+status, token, secret)
}

// 禁止重定向，避免转发评论和签名。HTTP 错误中可能包含完整 Webhook。
func sendDing(transport http.RoundTripper, token, secret, text string) string {
	client := http.Client{Transport: transport, Timeout: 8 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	body, _ := json.Marshal(map[string]any{"msgtype": "text", "text": map[string]string{"content": text}})
	res, err := client.Post(dingURL(token, secret, time.Now()), "application/json", bytes.NewReader(body))
	if err != nil {
		return "发送失败，请检查网络"
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return fmt.Sprintf("发送失败，HTTP %d", res.StatusCode)
	}
	var reply struct {
		Code *int `json:"errcode"`
	}
	if json.NewDecoder(io.LimitReader(res.Body, 65536)).Decode(&reply) != nil || reply.Code == nil {
		return "钉钉响应异常"
	}
	if *reply.Code != 0 {
		return fmt.Sprintf("发送失败，钉钉错误码 %d", *reply.Code)
	}
	return "已发送"
}
