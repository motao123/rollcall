package store

import (
	"testing"

	"github.com/motao123/rollcall/internal/model"
)

// TestStatusExtraPagesPersistenceAndSanitize 锁定附加状态页的存储语义：
// 旧键不存在时为空；保存时归一化/清洗文本；读取时丢弃非法与重复 slug 条目；
// 损坏 JSON 按空列表处理而不是 panic。
func TestStatusExtraPagesPersistenceAndSanitize(t *testing.T) {
	st := New(t.TempDir())
	if got := st.StatusExtraPages(); len(got) != 0 {
		t.Fatalf("初始不应有附加页，实际 %d 条", len(got))
	}

	on := true
	st.SetStatusExtraPages([]model.StatusExtraPage{
		{Slug: "customer-a", StatusPage: model.StatusPage{
			Enabled: &on, Title: "客户 A", HistoryDays: 999, // 非法天数应归一化为 90
			Announcement: model.StatusAnnouncement{Enabled: true, Level: "bogus", Text: "维护"},
			Sections:     []string{"history", "unknown", "nodes"},
		}},
		{Slug: "bad title", StatusPage: model.StatusPage{Enabled: &on, Title: "x"}}, // 非法 slug：读取时丢弃
		{Slug: "customer-a", StatusPage: model.StatusPage{Title: "dup"}},            // 重复 slug：保留第一条
		{Slug: "empty-ann", StatusPage: model.StatusPage{
			Enabled: &on, Title: "空公告", Announcement: model.StatusAnnouncement{Enabled: true, Text: "   "},
		}},
	})

	got := st.StatusExtraPages()
	if len(got) != 2 {
		t.Fatalf("应只保留 2 条有效附加页（非法 slug 与重复 slug 被丢弃），实际 %d: %+v", len(got), got)
	}
	a := got[0]
	if a.Slug != "customer-a" || a.Title != "客户 A" || !a.IsEnabled() {
		t.Fatalf("第一条附加页异常: %+v", a)
	}
	if a.HistoryDays != 90 {
		t.Fatalf("非法 historyDays 应归一化为 90，实际 %d", a.HistoryDays)
	}
	if a.Announcement.Level != model.LevelInfo {
		t.Fatalf("非法公告级别应退回 info，实际 %q", a.Announcement.Level)
	}
	if len(a.Sections) != len(model.StatusSectionKeys) {
		t.Fatalf("sections 应补齐为全部区块，实际 %v", a.Sections)
	}
	if got[1].Slug != "empty-ann" || got[1].Announcement.Enabled {
		t.Fatalf("空公告文本必须整体关闭公告: %+v", got[1].Announcement)
	}
	if p, ok := st.StatusExtraPageBySlug("customer-a"); !ok || p.Title != "客户 A" {
		t.Fatalf("按 slug 查找失败: %+v", p)
	}
	if _, ok := st.StatusExtraPageBySlug("bad title"); ok {
		t.Fatalf("非法 slug 不应能被查到")
	}

	// 损坏的 JSON：按空列表处理，不影响主页面
	st.SetSetting("status_pages", "{not json")
	if got := st.StatusExtraPages(); len(got) != 0 {
		t.Fatalf("损坏配置应按空列表处理，实际 %d 条", len(got))
	}
	if !st.StatusPage().IsEnabled() {
		t.Fatalf("主页面配置不应受附加页损坏影响")
	}
}
