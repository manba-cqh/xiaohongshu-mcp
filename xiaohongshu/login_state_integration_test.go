//go:build integration

package xiaohongshu

import (
	"encoding/base64"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/xpzouying/xiaohongshu-mcp/browser"
)

func TestWaitLoginState(t *testing.T) {
	b := browser.NewBrowser(true)
	defer b.Close()
	for _, tc := range []struct {
		name, html        string
		loggedIn, unknown bool
	}{
		{"账号入口", `<div class="main-container"><div class="user"><a class="link-wrapper"><span class="channel">我</span></a></div></div>`, true, false},
		{"扫码入口", `<div class="login-container"><img class="qrcode-img"></div>`, false, false},
		{"未渲染", `<main>加载中</main>`, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := b.NewPage()
			defer p.MustClose()
			p.MustNavigate("data:text/html;base64," + base64.StdEncoding.EncodeToString([]byte(tc.html))).MustWaitLoad()
			loggedIn, err := waitLoginState(p.Timeout(time.Second))
			if tc.unknown {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
			}
			require.Equal(t, tc.loggedIn, loggedIn)
		})
	}
}
