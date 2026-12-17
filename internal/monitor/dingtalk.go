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

func (s *Store) notifyDing(id, noteToken, title, author string, comments []dingComment, checked time.Time) {
	link := "https://www.xiaohongshu.com/explore/" + id + "?xsec_token=" + url.QueryEscape(noteToken) + "&xsec_source=app_share"
	if strings.TrimSpace(title) == "" {
		title = "无标题笔记 " + id
	}
	tmpl, err := s.DingTemplate()
	var text string
	if err == nil {
		text = tmpl.render(title, author, comments, checked, link)
	}
	s.deliverDing("新评论", text)
}

func (s *Store) notifyDingFailure(j job, title, problem, warning string, now, retryAt int64) {
	kind := "笔记检查失败"
	if j.priority || j.manual {
		kind = "笔记重试失败"
	}
	note := j.id
	if name := strings.Join(strings.Fields(title), " "); name != "" {
		note = name + "（" + j.id + "）"
	}
	next := "监控已暂停，请处理后手动恢复"
	switch {
	case retryAt > 0:
		next = time.UnixMilli(retryAt).Format(time.DateTime) + " 起优先重试"
	case warning != "" && warning != problem:
		next = warning
	case j.priority && warning == "":
		next = "本次优先重试已结束，后续按正常间隔检查"
	}
	text := fmt.Sprintf("【%s】\n笔记：%s\n原因：%s\n检查时间：%s\n%s",
		kind, note, problem, time.UnixMilli(now).Format(time.DateTime), next)
	s.deliverDing(kind, text)
}

func (s *Store) deliverDing(kind, text string) {
	var token, secret string
	if err := s.db.QueryRow("SELECT token,secret FROM dingtalk WHERE enabled=1").Scan(&token, &secret); err != nil {
		return
	}
	status := "模板读取失败，未发送"
	if text != "" {
		status = sendDing(s.transport, token, secret, text)
	}
	_, _ = s.db.Exec("UPDATE dingtalk SET status=? WHERE token=? AND secret=?", time.Now().Format(time.DateTime)+" · "+kind+" · "+status, token, secret)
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
