package monitor

import (
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

type DingTemplate struct {
	Message string `json:"message"`
	Comment string `json:"comment"`
}

type dingComment struct {
	user, body string
	created    int64
}

var MessageFields = []string{"新消息数", "笔记名称", "笔记作者", "评论列表", "推送时间", "笔记链接"}
var CommentFields = []string{"评论用户", "评论内容", "评论时间"}
var dingField = regexp.MustCompile(`\{([^{}\n]+)\}`)

func DefaultDingTemplate() DingTemplate {
	return DingTemplate{
		Message: "【新消息{新消息数}条】\n【{笔记名称}】\n{评论列表}\n\n检索推送时间：{推送时间}\n链接🔗 {笔记链接}",
		Comment: "【{评论用户}：{评论内容}】",
	}
}

func (s *Store) DingTemplate() (DingTemplate, error) {
	var tmpl DingTemplate
	err := s.db.QueryRow("SELECT message,comment FROM ding_template WHERE id=1").Scan(&tmpl.Message, &tmpl.Comment)
	if errors.Is(err, sql.ErrNoRows) {
		return DefaultDingTemplate(), nil
	}
	return tmpl, err
}

func validateDingFields(text string, fields []string, limit int) error {
	if strings.TrimSpace(text) == "" || utf8.RuneCountInString(text) > limit {
		return fmt.Errorf("模板不能为空，最多 %d 个字符", limit)
	}
	if strings.ContainsAny(dingField.ReplaceAllString(text, ""), "{}") {
		return errors.New("请检查模板中的花括号")
	}
	for _, match := range dingField.FindAllStringSubmatch(text, -1) {
		if !slices.Contains(fields, match[1]) {
			return fmt.Errorf("不支持的模板变量 %s，请点击下方变量插入", match[0])
		}
	}
	return nil
}

func (tmpl DingTemplate) validate() error {
	if err := validateDingFields(tmpl.Message, MessageFields, 500); err != nil {
		return fmt.Errorf("消息模板：%w", err)
	}
	if strings.Count(tmpl.Message, "{评论列表}") > 1 || strings.Count(tmpl.Message, "{笔记链接}") > 1 {
		return errors.New("评论列表和笔记链接各最多插入一次")
	}
	if strings.Contains(tmpl.Message, "{评论列表}") || tmpl.Comment != "" {
		if err := validateDingFields(tmpl.Comment, CommentFields, 120); err != nil {
			return fmt.Errorf("单条评论：%w", err)
		}
	}
	return nil
}

func (s *Store) SaveDingTemplate(tmpl DingTemplate) error {
	if err := tmpl.validate(); err != nil {
		return err
	}
	_, err := s.db.Exec(`INSERT INTO ding_template(id,message,comment) VALUES(1,?,?)
 ON CONFLICT(id) DO UPDATE SET message=excluded.message,comment=excluded.comment`, tmpl.Message, tmpl.Comment)
	return err
}

func (tmpl DingTemplate) Preview() (string, error) {
	if err := tmpl.validate(); err != nil {
		return "", err
	}
	now := time.Date(2026, 12, 17, 10, 5, 6, 0, time.Local)
	comments := []dingComment{
		{"小林", "好美！", now.Add(-2 * time.Minute).UnixMilli()},
		{"小云", "在哪拍的？", now.Add(-time.Minute).UnixMilli()},
	}
	return tmpl.render("周末旅行", "小夏", comments, now, "https://www.xiaohongshu.com/explore/example"), nil
}

// 只替换模板本身的变量，避免把评论中的花括号再次解析成链接等字段。
func (tmpl DingTemplate) render(title, author string, comments []dingComment, checked time.Time, link string) string {
	line := func(s string) string { return strings.Join(strings.Fields(s), " ") }
	var list strings.Builder
	if strings.Contains(tmpl.Message, "{评论列表}") {
		for i, c := range comments {
			if i > 0 {
				list.WriteByte('\n')
			}
			created := "时间未知"
			if c.created > 0 {
				created = time.UnixMilli(c.created).Format(time.DateTime)
			}
			r := strings.NewReplacer("{评论用户}", line(c.user), "{评论内容}", line(c.body), "{评论时间}", created)
			list.WriteString(r.Replace(tmpl.Comment))
			if list.Len() > 4800 {
				break
			}
		}
	}
	// 只截断评论列表，保留模板其余部分及完整分享链接。
	body := list.String()
	if chars := []rune(body); len(chars) > 1200 {
		body = string(chars[:1200]) + "…（更多请查看工作台）"
	}
	return strings.NewReplacer(
		"{新消息数}", strconv.Itoa(len(comments)), "{笔记名称}", line(title), "{笔记作者}", line(author),
		"{评论列表}", body, "{推送时间}", checked.Format(time.DateTime), "{笔记链接}", link,
	).Replace(tmpl.Message)
}
