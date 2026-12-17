package main

import (
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
)

//go:embed web
var workbench embed.FS

func localOnly(c *gin.Context) {
	host, _, _ := net.SplitHostPort(c.Request.RemoteAddr)
	name, _, err := net.SplitHostPort(c.Request.Host)
	if err != nil {
		name = c.Request.Host
	}
	origin := c.GetHeader("Origin")
	if !net.ParseIP(host).IsLoopback() || !(name == "localhost" || net.ParseIP(name).IsLoopback()) ||
		(origin != "" && origin != "http://"+c.Request.Host && origin != "https://"+c.Request.Host) || c.GetHeader("Sec-Fetch-Site") == "cross-site" {
		c.AbortWithStatus(http.StatusForbidden)
		return
	}
	c.Next()
}

func registerWorkbench(router *gin.Engine, api *gin.RouterGroup, s *AppServer) {
	local := router.Group("/", localOnly)
	local.GET("/", func(c *gin.Context) {
		c.Header("X-Frame-Options", "DENY")
		c.Header("Referrer-Policy", "no-referrer")
		page, _ := workbench.ReadFile("web/index.html")
		c.Data(200, "text/html; charset=utf-8", page)
	})
	assets, _ := fs.Sub(workbench, "web")
	local.StaticFS("/web", http.FS(assets))
	ui := api.Group("", localOnly)
	s.registerMonitor(ui)
	ui.GET("/stats/creator", func(c *gin.Context) {
		days, _ := strconv.Atoi(c.DefaultQuery("days", "7"))
		if days != 7 && days != 30 {
			respondError(c, 400, "INVALID_DAYS", "请选择 7 天或 30 天", nil)
			return
		}
		result, err := s.xiaohongshuService.GetCreatorStats(c.Request.Context(), days)
		workbenchResult(c, result, err)
	})
	ui.GET("/stats/note", func(c *gin.Context) {
		id := strings.TrimSpace(c.Query("note_id"))
		if id == "" {
			respondError(c, 400, "INVALID_NOTE", "缺少笔记 ID", nil)
			return
		}
		result, err := s.xiaohongshuService.GetNoteStats(c.Request.Context(), id)
		workbenchResult(c, result, err)
	})
	ui.POST("/publish/local", s.publishLocal)
}

func workbenchResult(c *gin.Context, result any, err error) {
	if err != nil {
		respondError(c, 500, "OPERATION_FAILED", err.Error(), nil)
		return
	}
	respondSuccess(c, result, "操作完成")
}

// 文件和发布请求同生命周期，客户端不能指定服务器文件路径。
func (s *AppServer) publishLocal(c *gin.Context) {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 512<<20)
	if err := c.Request.ParseMultipartForm(8 << 20); err != nil {
		respondError(c, 400, "INVALID_UPLOAD", "请检查文件格式，请求总大小不能超过 512 MB", nil)
		return
	}
	form := c.Request.MultipartForm
	defer form.RemoveAll()
	files := form.File["media"]
	kind := c.PostForm("kind")
	video := kind == "video"
	var req PublishRequest
	if json.Unmarshal([]byte(c.PostForm("note")), &req) != nil ||
		strings.TrimSpace(req.Title) == "" || strings.TrimSpace(req.Content) == "" ||
		(!video && kind != "image") || len(files) == 0 || (video && len(files) != 1) {
		respondError(c, 400, "INVALID_NOTE", "请检查标题、正文和附件", nil)
		return
	}
	dir, err := os.MkdirTemp("", "xhs-media-*")
	if err != nil {
		workbenchResult(c, nil, err)
		return
	}
	defer os.RemoveAll(dir)
	req.Images = nil
	for i, file := range files {
		ext := strings.ToLower(filepath.Ext(file.Filename))
		if !(video && (ext == ".mp4" || ext == ".mov") || !video && (ext == ".jpg" || ext == ".jpeg" || ext == ".png" || ext == ".webp")) {
			respondError(c, 400, "INVALID_MEDIA", "附件类型不支持", nil)
			return
		}
		path := filepath.Join(dir, fmt.Sprintf("%d%s", i, ext))
		if err := c.SaveUploadedFile(file, path); err != nil {
			workbenchResult(c, nil, err)
			return
		}
		req.Images = append(req.Images, path)
	}
	if video {
		result, err := s.xiaohongshuService.PublishVideo(c.Request.Context(), &PublishVideoRequest{
			Title: req.Title, Content: req.Content, Video: req.Images[0],
			Tags: req.Tags, ScheduleAt: req.ScheduleAt, Visibility: req.Visibility,
			IsOriginal: req.IsOriginal, IsAIGenerated: req.IsAIGenerated, Products: req.Products,
		})
		workbenchResult(c, result, err)
		return
	}
	result, err := s.xiaohongshuService.PublishContent(c.Request.Context(), &req)
	workbenchResult(c, result, err)
}
