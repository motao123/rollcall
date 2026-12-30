package notify

import (
	"strings"
	"testing"
)

// TestLocalizeContainerLifecycleMessages 锁定容器生命周期/主机重启告警的英文
// 通知文案：中文句式由 alert.describeContainerEvent 生成，英文由 localizeRules
// 按同句式改写；节点名/容器名保留，窗口与运行时长单位替换为 min / s。
func TestLocalizeContainerLifecycleMessages(t *testing.T) {
	cases := []struct{ in, want string }{
		{
			"web-1：容器 db 消失（最近 15 分钟 1 次事件）",
			"web-1: container db disappeared (1 event in the last 15 min)",
		},
		{
			"web-1：检测到 5 个容器消失：a、b、c 等（最近 15 分钟）",
			"web-1: 5 container(s) disappeared: a, b, c and others (last 15 min)",
		},
		{
			"web-1：检测到 3 个容器消失：a、b、c（最近 15 分钟）",
			"web-1: 3 container(s) disappeared: a, b, c (last 15 min)",
		},
		{
			"web-1：检测到 4 个容器消失：c01（另有 3 个未在列表中，最近 15 分钟）",
			"web-1: 4 container(s) disappeared: c01 (3 more not in the tracked list, last 15 min)",
		},
		{
			"web-1：检测到 1 个容器消失（未在内存前 12 列表中，最近 15 分钟）",
			"web-1: 1 container(s) disappeared (not in the top 12 by memory, last 15 min)",
		},
		{
			"web-1：容器 web 重启（累计重启 6 次；最近 15 分钟 1 次事件）",
			"web-1: container web restarted (6 restarts in total; 1 event in the last 15 min)",
		},
		{
			"web-1：容器 web 重启（最近 15 分钟 1 次事件）",
			"web-1: container web restarted (1 event in the last 15 min)",
		},
		{
			"web-1：检测到 3 次容器重启：app1、app2、app3（最近 15 分钟）",
			"web-1: 3 container restart(s): app1, app2, app3 (last 15 min)",
		},
		{
			"web-1：容器 cache 发生 OOM（累计 OOM 2 次；最近 15 分钟 1 次事件）",
			"web-1: container cache hit OOM (2 OOM kills in total; 1 event in the last 15 min)",
		},
		{
			"web-1：检测到 3 次容器 OOM：app1、app2、app3（最近 15 分钟）",
			"web-1: 3 container OOM event(s): app1, app2, app3 (last 15 min)",
		},
		{
			"web-1 发生重启（运行时长重置，当前运行 20 秒；最近 15 分钟 1 次事件）",
			"web-1 rebooted (uptime reset, currently up 20 s; 1 event in the last 15 min)",
		},
		{
			"web-1 发生重启（运行时长重置；最近 15 分钟 2 次事件）",
			"web-1 rebooted (uptime reset; 2 events in the last 15 min)",
		},
		{
			"web-1 发生重启（运行时长重置）",
			"web-1 rebooted (uptime reset)",
		},
	}
	for _, c := range cases {
		got := localizeText(c.in)
		if got != c.want {
			t.Errorf("英文通知文案不符:\n  in: %s\n got: %s\nwant: %s", c.in, got, c.want)
		}
	}
	// 节点/容器名里的中文（用户自定义）应原样保留。
	m := LocalizeMessage(Message{Title: "容器消失", Body: "节点一：容器 我的服务 消失（最近 15 分钟 1 次事件）"}, "en")
	if !strings.Contains(m.Body, "container 我的服务 disappeared") || !strings.Contains(m.Body, "节点一") {
		t.Errorf("用户自定义节点/容器名不应被翻译或吞掉: %q", m.Body)
	}
	// 默认规则名（标题 / RuleName）也要有英文，避免英文通知里夹杂中文规则名。
	for _, c := range []struct{ in, want string }{
		{"容器消失", "Container disappeared"},
		{"容器重启", "Container restarted"},
		{"容器发生 OOM", "Container OOM"},
		{"主机重启", "Host reboot"},
	} {
		got := LocalizeMessage(Message{Title: c.in, RuleName: c.in, Body: "web-1 发生重启（运行时长重置）"}, "en")
		if got.Title != c.want || got.RuleName != c.want {
			t.Errorf("规则名本地化不符: %q → title=%q rule=%q, want %q", c.in, got.Title, got.RuleName, c.want)
		}
	}
}
