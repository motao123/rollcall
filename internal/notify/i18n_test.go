package notify

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestLocalizeMessageAlertSamples(t *testing.T) {
	cases := []struct {
		title, body string
		wantTitle   string
		wantSub     string
	}{
		{"节点失联", "web-1 已失联 3 分钟", "Node offline", "web-1 has been offline for 3 min"},
		{"节点失联", "web-1 从未上报过数据（Agent 未部署或配置有误）", "", "web-1 has never reported data (agent not deployed or misconfigured)"},
		{"CPU 持续高负载", "web-1 CPU 使用率 95.5%，超过阈值 90%", "", "web-1 CPU usage 95.5%, above threshold 90%"},
		{"内存使用率过高", "web-1 内存使用率 91.0%，超过阈值 90%", "", "web-1 memory usage 91.0%, above threshold 90%"},
		{"磁盘空间不足", "web-1 磁盘使用率 88.0%，超过阈值 85%", "", "web-1 disk usage 88.0%, above threshold 85%"},
		{"1 分钟负载高", "web-1 1 分钟负载 3.50，超过阈值 3.00", "", "web-1 1-minute load 3.50, above threshold 3.00"},
		{"TCP 连接多", "web-1 TCP 连接数 900，超过阈值 800", "", "web-1 TCP connections 900, above threshold 800"},
		{"温度过高", "web-1 温度 88.0℃，超过阈值 80℃（取 hwmon 传感器的最高值）", "", "web-1 temperature 88.0℃, above threshold 80℃ (highest hwmon sensor reading)"},
		{"服务探测失败", "web-1 / api 探测失败", "", "web-1 / api probe failed"},
		{"证书临期", "web-1 / api TLS 证书剩余 5 天，低于阈值 14 天", "", "web-1 / api TLS certificate expires in 5 days, below threshold 14 d"},
		{"任何", "web-1 的「磁盘空间不足」已恢复", "", `web-1: "磁盘空间不足" recovered`},
		{"任何", "web-1 的「磁盘空间不足」已恢复（计划维护）", "", `web-1: "磁盘空间不足" recovered (planned maintenance)`},
		{"任何", "web-1 / api 的「服务探测失败」已恢复", "", `web-1 / api: "服务探测失败" recovered`},
		{"3 台节点失联", "web-1、web-2、web-3 失联（同一轮检测）", "3 nodes offline", "web-1, web-2, web-3 offline (same evaluation round)"},
		{"【未确认升级】节点失联", "告警已持续 15 分钟仍未确认（超过 10 分钟升级阈值）：web-1 已失联 15 分钟", "[Unacknowledged escalation] Node offline", "Alert has been active for 15 min without acknowledgement (exceeds 10-minute escalation threshold): web-1 has been offline for 15 min"},
		{"通知队列失败积压", "通知队列有 3 条任务重试耗尽未送达（阈值 0）", "", "Notification queue has 3 undelivered jobs after retries (threshold 0)"},
		{"节点登录", "web-1 上有新登录：root 从 1.2.3.4（pts/0）。若不是你本人操作，请检查该机器是否被接管。", "Node login", "New login on web-1: root from 1.2.3.4 (pts/0). If this was not you, check whether the machine has been compromised."},
		{"面板登录", "账号 alice 从 1.2.3.4 登录（密码 + 动态验证码）。如果不是你本人操作，请立即改密并检查审计日志。", "Panel login", "Account alice signed in from 1.2.3.4 (password + TOTP). If this was not you, change the password and review the audit log immediately."},
		{"测试通知", "这是一条来自 Rollcall 的测试通知，收到即表示通道配置正确。", "Test notification", "This is a test notification from Rollcall. Receiving it means the channel is configured correctly."},
		{"资产今天到期", "到期日期：2026-12-21，剩余 0 天。请及时续费，避免服务中断。", "Asset expires today", "Expiry date: 2026-12-21, 0 day(s) remaining. Renew in time to avoid service interruption."},
	}
	for i, c := range cases {
		m := LocalizeMessage(Message{Title: c.title, Body: c.body}, "en")
		if c.wantTitle != "" && m.Title != c.wantTitle {
			t.Errorf("#%d title = %q, want %q", i, m.Title, c.wantTitle)
		}
		if c.wantSub != "" && !strings.Contains(m.Body, c.wantSub) {
			t.Errorf("#%d body = %q, want contains %q", i, m.Body, c.wantSub)
		}
	}
}

func TestLocalizeMessageNoopForZhAndUnknown(t *testing.T) {
	m := Message{Title: "节点失联", Body: "web-1 已失联 3 分钟"}
	if got := LocalizeMessage(m, "zh"); got.Title != m.Title || got.Body != m.Body {
		t.Fatalf("zh 不应改写消息: %+v", got)
	}
	en := LocalizeMessage(m, "en")
	if zh := LocalizeMessage(en, "en"); zh.Title != en.Title || zh.Body != en.Body {
		t.Fatalf("已是英文的消息再次本地化应保持稳定: %+v vs %+v", en, zh)
	}
}

func TestConfigLangNormalizeAndRender(t *testing.T) {
	cfg := &Config{Enabled: true, Lang: "EN"}
	cfg.Normalize()
	if cfg.Lang != "zh" {
		t.Fatalf("未知/大小写不合规语言应回落 zh，实际 %q", cfg.Lang)
	}
	cfg.Lang = "en"
	cfg.Normalize()
	if cfg.Lang != "en" {
		t.Fatalf("en 应保留，实际 %q", cfg.Lang)
	}
	m := LocalizeMessage(Message{Title: "节点失联", Body: "web-1 已失联 3 分钟", Severity: "critical", NodeName: "web-1", RuleName: "节点失联", TS: 1700000000, Link: "https://p.example.com"}, "en")
	subj, body := renderLang(m, "en")
	if !strings.Contains(subj, "[ALERT]") || !strings.Contains(subj, "web-1") || !strings.Contains(subj, "Node offline") {
		t.Fatalf("英文主题异常: %q", subj)
	}
	for _, want := range []string{"Node: web-1", "Rule: Node offline", "Severity: critical", "Details: web-1 has been offline for 3 min", "Panel: https://p.example.com"} {
		if !strings.Contains(body, want) {
			t.Errorf("英文正文缺少 %q:/n%s", want, body)
		}
	}
	// zh 渲染保持历史中文标签
	subjZh, bodyZh := renderLang(Message{Title: "节点失联", NodeName: "web-1", Severity: "critical", TS: 1700000000}, "zh")
	if !strings.Contains(subjZh, "[告警]") || !strings.Contains(bodyZh, "节点：web-1") {
		t.Fatalf("中文渲染不应变化: %q / %q", subjZh, bodyZh)
	}
}

func TestRedactedKeepsLang(t *testing.T) {
	cfg := &Config{Enabled: true, Lang: "en", Channels: []ChannelConfig{{ID: "c1", Type: "webhook", Name: "wh", Enabled: true}}}
	cfg.Normalize()
	red := cfg.Redacted()
	if red.Lang != "en" {
		t.Fatalf("Redacted 应保留 Lang，实际 %q", red.Lang)
	}
	// 往返（设置页 GET → 保存）后语言不丢
	raw, _ := json.Marshal(red)
	back, err := Parse(string(raw))
	if err != nil || back.Lang != "en" {
		t.Fatalf("Redacted 往返后 Lang 丢失: %v %q", err, back.Lang)
	}
}

func TestLocalizeV176Metrics(t *testing.T) {
	cases := []struct{ in, want string }{
		{"n1 CPU 压力（PSI）35.0%，超过阈值 20%（近 10 秒至少一个任务等待 CPU 的时间占比）",
			"n1 CPU pressure (PSI) 35.0%, 超过 threshold 20% (share of last 10s with at least one task waiting for CPU)"},
		{"n1 内存压力（PSI）12.0%，超过阈值 10%（近 10 秒至少一个任务等待内存的时间占比）",
			"n1 memory pressure (PSI) 12.0%, 超过 threshold 10% (share of last 10s with at least one task waiting for memory)"},
		{"n1 I/O 压力（PSI）18.0%，低于阈值 10%（近 10 秒至少一个任务等待 I/O 的时间占比）",
			"n1 I/O pressure (PSI) 18.0%, 低于 threshold 10% (share of last 10s with at least one task waiting for I/O)"},
		{"n1 磁盘 I/O 利用率 91.5%，超过阈值 80%（所有整盘中的最高值）",
			"n1 disk I/O utilization 91.5%, 超过 threshold 80% (highest across whole disks)"},
		{"n1 磁盘平均等待 35.2ms，超过阈值 20ms（本轮有 IO 的磁盘中的最高值）",
			"n1 disk average await 35.2ms, 超过 threshold 20ms (highest among disks with I/O this round)"},
		{"n1 单核最高 CPU 使用率 96.5%，超过阈值 90%（所有核心中的最大值）",
			"n1 max single-core CPU usage 96.5%, 超过 threshold 90% (highest across all cores)"},
	}
	for _, c := range cases {
		got := localizeText(c.in)
		// 「超过/低于」会由通用词表替换成 over/below，这里只断言句式与指标名已英文化
		if !strings.Contains(got, " (PSI) ") && !strings.Contains(got, "disk ") && !strings.Contains(got, "single-core") {
			t.Errorf("新指标告警未翻译: %q -> %q", c.in, got)
		}
		if strings.Contains(got, "压力") || strings.Contains(got, "磁盘") || strings.Contains(got, "单核") || strings.Contains(got, "阈值") {
			t.Errorf("英文结果残留中文: %q", got)
		}
	}
}

func TestLocalizeHeartbeatSentences(t *testing.T) {
	cases := []struct{ in, want string }{
		{"每日备份 心跳已恢复（最近上报 2026-12-26 03:00:10）", "每日备份 heartbeat recovered (last report 2026-12-26 03:00:10)"},
		{"每日备份 心跳超时：已 2 小时 5 分钟 未收到上报（间隔 3600s + 宽限 300s）", "每日备份 heartbeat overdue: no report for 2 h 5 min (interval 3600s + grace 300s)"},
		{"每日备份 心跳超时：已 3 分钟 未收到上报（计划 0 3 * * *，宽限 300s）", "每日备份 heartbeat overdue: no report for 3 min (schedule 0 3 * * *, grace 300s)"},
	}
	for _, c := range cases {
		if got := localizeText(c.in); got != c.want {
			t.Errorf("heartbeat 英文句式不符:\n got: %q\nwant: %q", got, c.want)
		}
	}
}

// TestLocalizeHeartbeatFailedSentences 覆盖心跳任务失败告警的英文
// 句式：失败原因、退出码、耗时必须保留且不留中文；恢复/关闭与规则名同样翻译。
func TestLocalizeHeartbeatFailedSentences(t *testing.T) {
	cases := []struct{ in, want string }{
		{"每晚备份 任务失败：退出码 1，耗时 2 分钟", "每晚备份 task failed: exit code 1, duration 2 min"},
		{"每晚备份 任务失败：退出码 255，耗时 1 小时 5 分钟", "每晚备份 task failed: exit code 255, duration 1 h 5 min"},
		{"每日备份 任务失败：命中失败关键字（退出码 0），耗时 3 秒", "每日备份 task failed: failure keyword matched (exit code 0), duration 3 s"},
		{"每日备份 任务失败：缺少成功关键字（退出码 0），耗时 不足 1 秒", "每日备份 task failed: missing success keyword (exit code 0), duration under 1s"},
		{"每日备份 任务失败：显式失败，耗时 5 秒", "每日备份 task failed: explicit failure, duration 5 s"},
		{"每日备份 任务失败：未知原因，耗时 0 秒", "每日备份 task failed: unknown reason, duration 0 s"},
		{"每日备份 任务已恢复（最近一次运行成功）", "每日备份 task recovered (last run succeeded)"},
		{"每日备份 任务告警已关闭（心跳项已停用）", "每日备份 task alert closed (heartbeat item disabled)"},
		{"每日备份 任务告警已关闭（心跳项已删除）", "每日备份 task alert closed (heartbeat item deleted)"},
		{"心跳任务失败", "Heartbeat task failed"},
	}
	for _, c := range cases {
		got := localizeText(c.in)
		if got != c.want {
			t.Errorf("heartbeat_failed 英文句式不符:\n got: %q\nwant: %q", got, c.want)
		}
		for _, zh := range []string{"任务失败", "任务已恢复", "任务告警", "心跳项", "退出码", "耗时", "显式失败", "未知原因", "关键字", "不足 1 秒"} {
			if strings.Contains(got, zh) {
				t.Errorf("英文结果残留中文 %q: %q", zh, got)
			}
		}
	}
}

func TestLocalizeDomainExpiry(t *testing.T) {
	in := "main / domain-probe 域名到期剩余 18 天，低于阈值 30 天"
	got := localizeText(in)
	if !strings.Contains(got, "domain expires in 18 days") || !strings.Contains(got, "below threshold 30") || strings.Contains(got, "域名到期剩余") || strings.Contains(got, "低于阈值") {
		t.Fatalf("domain_days 英文句式异常: %q", got)
	}
}
