package monitor

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/xpzouying/xiaohongshu-mcp/xiaohongshu"
)

const start int64 = 1800000000000

func link(i int) string {
	return fmt.Sprintf("https://www.xiaohongshu.com/explore/%024x?xsec_token=test_-%d%%3D", i, i)
}
func testStore(t *testing.T, path string) *Store {
	t.Helper()
	s, err := Open(path)
	require.NoError(t, err)
	t.Cleanup(func() { s.Close() })
	return s
}
func claim(t *testing.T, s *Store, now int64) job {
	t.Helper()
	j, err := s.reserve(now, "")
	require.NoError(t, err)
	return j
}

func TestRetryPausedFailureOnce(t *testing.T) {
	s := testStore(t, ":memory:")
	require.NoError(t, s.Import([]string{link(1)}))
	require.NoError(t, s.Configure(1, true))
	j := claim(t, s, 100000)
	require.NoError(t, s.finish(j, nil, ErrLogin, 101000))
	calls := 0
	fetch := func(ctx context.Context, id, token string) (*xiaohongshu.FeedDetailResponse, error) {
		calls++
		return &xiaohongshu.FeedDetailResponse{Note: xiaohongshu.FeedDetail{NoteID: id}, Comments: xiaohongshu.CommentList{List: []xiaohongshu.Comment{{ID: "first", Content: "历史评论"}}}}, nil
	}
	require.Error(t, s.Retry(context.Background(), "", fetch))
	require.NoError(t, s.Retry(context.Background(), j.id, fetch))
	state := snapshot(t, s, Filter{})
	require.False(t, state.Enabled)
	require.Equal(t, 1, state.Total)
	require.Zero(t, state.Unread)
	require.Empty(t, state.Warning)
	require.Empty(t, state.Notes[0].Problem)
	require.Error(t, s.Retry(context.Background(), j.id, fetch))
	require.Equal(t, 1, calls)
}
func snapshot(t *testing.T, s *Store, f Filter) State {
	t.Helper()
	state, err := s.Snapshot(f)
	require.NoError(t, err)
	return state
}

func TestQueueSpacingAndRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "test.db")
	s := testStore(t, path)
	links := []string{}
	for i := range 40 {
		links = append(links, link(i))
	}
	require.NoError(t, s.Import(links))
	require.Zero(t, claim(t, s, start).seq)
	require.Error(t, s.Configure(0, true))
	require.NoError(t, s.Configure(60, true))
	for i := range 40 {
		now := start + int64(i)*10000
		j := claim(t, s, now)
		require.Equal(t, fmt.Sprintf("%024x", i), j.id)
		require.Zero(t, claim(t, s, now+9999).seq)
	}
	require.NoError(t, s.Close())
	s = testStore(t, path)
	require.Zero(t, claim(t, s, start+59*60000).seq)
	require.Equal(t, int64(1), claim(t, s, start+60*60000).seq)
	require.NoError(t, s.Configure(10, true))
	require.Equal(t, int64(2), claim(t, s, start+61*60000).seq)
}

func TestSecondsAndLegacyInterval(t *testing.T) {
	path := filepath.Join(t.TempDir(), "legacy.db")
	db, err := sql.Open("sqlite", path)
	require.NoError(t, err)
	_, err = db.Exec(`CREATE TABLE settings(id INTEGER PRIMARY KEY, enabled INTEGER, minutes INTEGER,
 last_start INTEGER, warning TEXT, failures INTEGER);
 INSERT INTO settings VALUES(1,1,7,0,'',0)`)
	require.NoError(t, err)
	require.NoError(t, db.Close())

	s := testStore(t, path)
	state := snapshot(t, s, Filter{})
	require.Equal(t, 420, state.Seconds)
	require.True(t, state.Enabled)
	require.Error(t, s.ConfigureSeconds(9, true))
	require.Error(t, s.ConfigureSeconds(31536001, true))
	require.NoError(t, s.ConfigureSeconds(10, true))
	require.NoError(t, s.Import([]string{link(1)}))
	j := claim(t, s, start)
	require.NotZero(t, j.seq)
	require.NoError(t, s.Close())

	s = testStore(t, path)
	require.Equal(t, 10, snapshot(t, s, Filter{}).Seconds)
	require.Zero(t, claim(t, s, start+9999).seq)
	require.Equal(t, j.seq, claim(t, s, start+10000).seq)
	require.NoError(t, s.ConfigureSeconds(73, true))
	require.Zero(t, claim(t, s, start+82999).seq)
	j = claim(t, s, start+83000)
	require.NotZero(t, j.seq)
	require.NoError(t, s.finish(j, nil, ErrLogin, j.start+1))
	retry, err := s.reserve(j.start+9999, j.id)
	require.NoError(t, err)
	require.Zero(t, retry.seq)
	retry, err = s.reserve(j.start+10000, j.id)
	require.NoError(t, err)
	require.Equal(t, j.seq, retry.seq)
}

func TestBaselineAndReadState(t *testing.T) {
	s := testStore(t, ":memory:")
	require.Error(t, s.Import([]string{link(1), "https://example.org/explore/2"}))
	require.Empty(t, snapshot(t, s, Filter{}).Notes)
	require.NoError(t, s.Import([]string{link(1), link(1)}))
	require.NoError(t, s.Configure(1, true))
	j := claim(t, s, start)
	require.Equal(t, "test_-1=", j.token)
	detail := &xiaohongshu.FeedDetailResponse{Note: xiaohongshu.FeedDetail{NoteID: j.id, Title: "示例"}}
	detail.Comments.List = []xiaohongshu.Comment{{ID: "old", Content: "旧评论", CreateTime: start - 500, SubComments: []xiaohongshu.Comment{{ID: "reply"}}}}
	require.NoError(t, s.finish(j, detail, nil, start+100))
	state := snapshot(t, s, Filter{})
	require.Equal(t, 1, state.Total)
	require.Zero(t, state.Unread)
	detail.Comments.List = append(detail.Comments.List, xiaohongshu.Comment{ID: "new", Content: "新评论", CreateTime: start/1000 + 2}, xiaohongshu.Comment{ID: "later", Content: "历史", CreateTime: start - 200})
	require.NoError(t, s.finish(claim(t, s, start+60000), detail, nil, start+61000))
	state = snapshot(t, s, Filter{Note: j.id, Keyword: "新", Unread: true})
	require.Equal(t, 1, state.Total)
	require.Equal(t, start+2000, state.Comments[0].Created)
	detail.Comments.List = append(detail.Comments.List, xiaohongshu.Comment{ID: "second", Content: "更新", CreateTime: start + 100000})
	require.NoError(t, s.finish(claim(t, s, start+120000), detail, nil, start+121000))
	require.NoError(t, s.MarkMatchingRead(Filter{Keyword: "新"}, state.Through))
	state = snapshot(t, s, Filter{})
	require.Equal(t, 4, state.Total)
	require.Equal(t, 1, state.Unread)
	require.Equal(t, "更新", state.Comments[0].Body)
	require.NoError(t, s.MarkRead(state.Comments[0].Seq))
	require.NoError(t, s.finish(claim(t, s, start+180000), detail, nil, start+181000))
	require.Zero(t, snapshot(t, s, Filter{}).Unread)
	require.NoError(t, s.Remove(j.id))
	require.Zero(t, snapshot(t, s, Filter{}).Total)
}

func TestPauseAndFailureHandling(t *testing.T) {
	s := testStore(t, ":memory:")
	require.NoError(t, s.Import([]string{link(1)}))
	require.NoError(t, s.Configure(1, true))
	j := claim(t, s, start)
	require.NoError(t, s.SetPaused(j.id, true))
	require.NoError(t, s.finish(j, nil, ErrLogin, start+500))
	require.True(t, snapshot(t, s, Filter{}).Enabled)
	require.Zero(t, claim(t, s, start+60000).seq)
	require.NoError(t, s.SetPaused(j.id, false))
	require.NoError(t, s.finish(claim(t, s, start+60000), nil, ErrLogin, start+61000))
	require.False(t, snapshot(t, s, Filter{}).Enabled)
	require.NoError(t, s.Configure(1, true))
	for i := int64(2); i < 5; i++ {
		now := start + i*60100
		j := claim(t, s, now)
		require.NotZero(t, j.seq)
		require.NoError(t, s.finish(j, nil, errors.New("测试错误"), now+100))
	}
	state := snapshot(t, s, Filter{})
	require.False(t, state.Enabled)
	require.NotEmpty(t, state.Warning)
	require.Zero(t, state.Notes[0].RetryAt)
	require.Zero(t, claim(t, s, start+3600000).seq)
}

func TestPriorityRetryQueue(t *testing.T) {
	path := filepath.Join(t.TempDir(), "retries.db")
	s := testStore(t, path)
	require.NoError(t, s.Import([]string{link(1), link(2), link(3), link(4), link(5)}))
	require.NoError(t, s.Configure(60, true))
	first := claim(t, s, start)
	require.NoError(t, s.finish(first, nil, context.DeadlineExceeded, start+500))
	second := claim(t, s, start+10000)
	require.Equal(t, int64(2), second.seq)
	require.NoError(t, s.finish(second, nil, context.DeadlineExceeded, start+10500))
	require.NoError(t, s.Close())
	s = testStore(t, path)
	notes := snapshot(t, s, Filter{}).Notes
	require.Equal(t, start+60500, notes[4].RetryAt)
	require.Equal(t, start+70500, notes[3].RetryAt)

	// 到期前仍检查普通笔记，到期后也要满足两次启动间隔。
	third := claim(t, s, start+60499)
	require.Equal(t, int64(3), third.seq)
	require.NoError(t, s.finish(third, &xiaohongshu.FeedDetailResponse{Note: xiaohongshu.FeedDetail{NoteID: third.id}}, nil, start+61000))
	require.Zero(t, claim(t, s, start+70498).seq)
	retry := claim(t, s, start+71500)
	require.True(t, retry.priority)
	require.Equal(t, first.id, retry.id)
	require.NoError(t, s.finish(retry, nil, context.DeadlineExceeded, start+71600))
	retry = claim(t, s, start+81500)
	require.True(t, retry.priority)
	require.Equal(t, second.id, retry.id)
	require.NoError(t, s.finish(retry, &xiaohongshu.FeedDetailResponse{Note: xiaohongshu.FeedDetail{NoteID: second.id}}, nil, start+81600))
	notes = snapshot(t, s, Filter{}).Notes
	require.NotEmpty(t, notes[4].Problem)
	require.Empty(t, notes[3].Problem)
	require.Zero(t, notes[4].RetryAt)
	require.Zero(t, notes[3].RetryAt)
	require.Equal(t, int64(4), claim(t, s, start+150000).seq)
}

func TestRetryRespectsPauseAndRemoval(t *testing.T) {
	s := testStore(t, ":memory:")
	require.NoError(t, s.Import([]string{link(1)}))
	require.NoError(t, s.ConfigureSeconds(10, true))
	j := claim(t, s, start)
	require.NoError(t, s.finish(j, nil, context.DeadlineExceeded, start+100))
	require.Zero(t, claim(t, s, start+60099).seq)
	require.NoError(t, s.SetPaused(j.id, true))
	require.Zero(t, claim(t, s, start+60100).seq)
	require.NoError(t, s.SetPaused(j.id, false))
	require.NoError(t, s.ConfigureSeconds(10, false))
	require.Zero(t, claim(t, s, start+70100).seq)
	require.NoError(t, s.Remove(j.id))
	require.NoError(t, s.Import([]string{link(1)}))
	require.NoError(t, s.ConfigureSeconds(10, true))
	newJob := claim(t, s, start+80000)
	require.NotZero(t, newJob.seq)
	require.False(t, newJob.priority)
}
