package xiaohongshu

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestMatchFirstComments(t *testing.T) {
	const path = "/api/sns/web/v2/comment/page"
	const link = "https://edith.xiaohongshu.com" + path + "?note_id=abc"
	require.Equal(t, path, matchFirstComments(link+"&cursor=", "abc"))
	for _, other := range []string{link + "&cursor=next", link + "d", "https://example.org" + path + "?note_id=abc", "https://edith.xiaohongshu.com/api/sns/web/v2/comment/sub/page?note_id=abc"} {
		require.Empty(t, matchFirstComments(other, "abc"))
	}
}

func TestFirstComments(t *testing.T) {
	raw := []byte(`{"success":true,"code":0,"data":{"comments":[
 {"note_id":"abc","id":"ok","user_info":{"nickname":"甲"},"content":"一级评论","create_time":1800000000000,"sub_comments":[{"id":"reply"}]},
 {"note_id":"def","id":"other"},{"note_id":"abc","id":""}]}}`)
	comments, err := firstComments(raw, "abc")
	require.NoError(t, err)
	require.Len(t, comments, 1)
	require.Equal(t, "ok", comments[0].ID)
	require.Equal(t, "甲", comments[0].UserInfo.Nickname)
	require.Equal(t, int64(1800000000000), comments[0].CreateTime)
	require.Equal(t, "一级评论", comments[0].Content)
	_, err = firstComments([]byte(`{"success":false,"code":-1}`), "abc")
	require.Error(t, err)
}
