package main

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/xpzouying/xiaohongshu-mcp/cookies"
	"github.com/xpzouying/xiaohongshu-mcp/internal/monitor"
	"github.com/xpzouying/xiaohongshu-mcp/xiaohongshu"
)

func fetchMonitorNote(ctx context.Context, id, token string) (*xiaohongshu.FeedDetailResponse, error) {
	data, err := cookies.NewLoadCookie(cookies.GetCookiesFilePath()).LoadCookies()
	if err != nil || len(data) <= 2 {
		return nil, monitor.ErrLogin
	}
	b := newBrowser()
	defer b.Close()
	page := b.NewPage().Context(ctx)
	// 只读当前展示的首批评论，不展开楼中楼，也不滚动加载全量历史。
	result, err := xiaohongshu.NewFeedDetailAction(page).GetCommentSnapshot(ctx, id, url.QueryEscape(token))
	if blocked := xiaohongshu.CheckPageBlocked(page); blocked != nil {
		return nil, blocked
	}
	if found, _, _ := page.Has(".login-container .qrcode-img, .captcha-container, .verify-container"); found {
		return nil, monitor.ErrLogin
	}
	if err != nil && strings.Contains(err.Error(), "验证") {
		return nil, monitor.ErrLogin
	}
	return result, err
}

func monitorFilter(c *gin.Context) monitor.Filter {
	offset, _ := strconv.Atoi(c.Query("offset"))
	return monitor.Filter{Note: c.Query("note"), Keyword: strings.TrimSpace(c.Query("keyword")), Unread: c.Query("unread") == "1", Offset: max(0, offset)}
}

func (s *AppServer) registerMonitor(ui *gin.RouterGroup) {
	group := ui.Group("/monitor", func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		if s.monitor == nil {
			respondError(c, 503, "MONITOR_DISABLED", "无法打开本机监控数据库，请检查目录权限", nil)
			c.Abort()
			return
		}
		c.Next()
	})
	group.GET("", func(c *gin.Context) {
		state, err := s.monitor.Snapshot(monitorFilter(c))
		workbenchResult(c, state, err)
	})
	group.GET("/dingtalk-template", func(c *gin.Context) {
		current, err := s.monitor.DingTemplate()
		workbenchResult(c, gin.H{
			"current": current, "defaults": monitor.DefaultDingTemplate(),
			"message_fields": monitor.MessageFields, "comment_fields": monitor.CommentFields,
		}, err)
	})
	group.POST("/:action", func(c *gin.Context) {
		var req struct {
			Template monitor.DingTemplate `json:"template"`
			Webhook  string               `json:"webhook"`
			Secret   string               `json:"secret"`
			Links    []string             `json:"links"`
			Minutes  int                  `json:"minutes"`
			Seconds  *int                 `json:"seconds"`
			Enabled  bool                 `json:"enabled"`
			Paused   bool                 `json:"paused"`
			ID       string               `json:"id"`
			Seq      int64                `json:"seq"`
		}
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 1<<20)
		if c.ContentType() != "application/json" || c.ShouldBindJSON(&req) != nil {
			respondError(c, 400, "INVALID_REQUEST", "请检查监控参数", nil)
			return
		}
		var err error
		switch c.Param("action") {
		case "dingtalk":
			err = s.monitor.ConfigureDing(req.Webhook, req.Secret, req.Enabled)
		case "dingtalk-template":
			err = s.monitor.SaveDingTemplate(req.Template)
		case "dingtalk-preview":
			var preview string
			preview, err = req.Template.Preview()
			if err == nil {
				respondSuccess(c, preview, "示例预览")
				return
			}
		case "retry":
			err = s.monitor.Retry(c.Request.Context(), req.ID, fetchMonitorNote)
		case "import":
			err = s.monitor.Import(req.Links)
		case "settings":
			if req.Seconds != nil {
				err = s.monitor.ConfigureSeconds(*req.Seconds, req.Enabled)
			} else {
				err = s.monitor.Configure(req.Minutes, req.Enabled)
			}
		case "pause":
			err = s.monitor.SetPaused(req.ID, req.Paused)
		case "remove":
			err = s.monitor.Remove(req.ID)
		case "read":
			err = s.monitor.MarkRead(req.Seq)
		case "read-matching":
			err = s.monitor.MarkMatchingRead(monitorFilter(c), req.Seq)
		default:
			c.AbortWithStatus(404)
			return
		}
		if err != nil {
			respondError(c, 400, "MONITOR_UPDATE", err.Error(), nil)
			return
		}
		respondSuccess(c, true, "已保存")
	})
}
