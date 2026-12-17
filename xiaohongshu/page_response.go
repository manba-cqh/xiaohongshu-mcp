package xiaohongshu

import (
	"encoding/base64"
	"errors"
	"fmt"

	"github.com/go-rod/rod"
	"github.com/go-rod/rod/lib/proto"
)

var errRequestAborted = errors.New("浏览器已中止请求（net::ERR_ABORTED）")

type pageResponse struct {
	path string
	body []byte
	err  error
}

// watchPageResponses 跟踪页面发出的请求，包括尚未收到响应就失败的请求。
func watchPageResponses(page *rod.Page, match func(string) string) (<-chan pageResponse, func()) {
	p, cancel := page.WithCancel()
	responses := make(chan pageResponse, 32)
	requests := make(map[proto.NetworkRequestID]string)
	send := func(response pageResponse) {
		select {
		case responses <- response:
		case <-p.GetContext().Done():
		}
	}

	wait := p.EachEvent(func(e *proto.NetworkRequestWillBeSent) {
		// 重定向会复用请求 ID，按新地址重新匹配。
		path := match(e.Request.URL)
		if path == "" || e.Request.Method == "OPTIONS" {
			delete(requests, e.RequestID)
			return
		}
		requests[e.RequestID] = path
	}, func(e *proto.NetworkResponseReceived) {
		if path := requests[e.RequestID]; path != "" && e.Response.Status != 200 {
			delete(requests, e.RequestID)
			send(pageResponse{path: path, err: fmt.Errorf("HTTP %d", e.Response.Status)})
		}
	}, func(e *proto.NetworkLoadingFinished) {
		if path := requests[e.RequestID]; path != "" {
			delete(requests, e.RequestID)
			body, err := readPageResponse(p, e.RequestID)
			send(pageResponse{path: path, body: body, err: err})
		}
	}, func(e *proto.NetworkLoadingFailed) {
		if path := requests[e.RequestID]; path != "" {
			delete(requests, e.RequestID)
			err := fmt.Errorf("请求未完成: %s", e.ErrorText)
			if e.ErrorText == "net::ERR_ABORTED" {
				err = errRequestAborted
			}
			send(pageResponse{path: path, err: err})
		}
	})
	done := make(chan struct{})
	go func() {
		defer close(done)
		wait()
	}()
	return responses, func() { cancel(); <-done }
}

func readPageResponse(page *rod.Page, requestID proto.NetworkRequestID) ([]byte, error) {
	response, err := (proto.NetworkGetResponseBody{RequestID: requestID}).Call(page)
	if err != nil {
		return nil, fmt.Errorf("读取页面响应失败: %w", err)
	}
	if !response.Base64Encoded {
		return []byte(response.Body), nil
	}
	body, err := base64.StdEncoding.DecodeString(response.Body)
	if err != nil {
		return nil, fmt.Errorf("解码页面响应失败: %w", err)
	}
	return body, nil
}
