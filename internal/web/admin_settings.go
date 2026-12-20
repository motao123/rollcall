package web

import (
	"encoding/json"
	"io"
	"log"
	"math"
	"net/http"
	"strconv"
	"time"

	"github.com/motao123/rollcall/internal/notify"
	"github.com/motao123/rollcall/internal/version"
)

// ---------- 通知设置 API ----------

func (s *Server) handleAdminSettings(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		cfg, err := notify.Parse(s.st.GetSetting("notify"))
		warn := ""
		if err != nil {
			// 已保存的配置损坏时不能把设置页锁死：GET 一直 500，
			// 管理员既看不到表单也无法保存新配置，只能去改数据库文件。
			// 返回空白配置并附上提示，让「重新填写并保存」成为可走的恢复路径。
			cfg = &notify.Config{}
			warn = "已保存的通知配置损坏，已回退为空白配置：" + err.Error()
			log.Printf("通知配置解析失败，返回空白配置: %v", err)
		}
		out := map[string]any{
			"notify":   cfg.Redacted(),
			"channels": cfg.EnabledChannels(),
			// 规则编辑要按 ID 选渠道；只给 id/名称/类型/启用态，
			// 不带 options（里面是 webhook 地址、机器人 token 之类的凭据）。
			"channelList": channelChoices(cfg),
			"defs":        notify.Defs(),
			"panelLink":   s.PanelLink(),
			// 时区：日报/免打扰/流量周期都按它算。显示出来是因为服务器是 UTC 时
			// 用户看不出"9 点日报"其实在另一个时刻触发。
			"timezone": time.Local.String(),
			// 名称可能是 "Local"（TZ 未设置时的占位），单看它无法判断到底是哪个时区；
			// 带上当前偏移，前端就能显示 "Local (UTC+0)" 这种一眼能懂的形式。
			"timezoneOffsetMin": func() int { _, off := time.Now().Zone(); return off / 60 }(),
			"version":           version.Version,
		}
		if warn != "" {
			out["warning"] = warn
		}
		writeJSON(w, 200, out)

	case http.MethodPost:
		body := http.MaxBytesReader(w, r.Body, 32<<10)
		var in notify.Config
		dec := json.NewDecoder(body)
		if err := dec.Decode(&in); err != nil {
			fail(w, 400, "bad json: "+err.Error())
			return
		}
		in.Normalize()
		if err := in.Validate(); err != nil {
			fail(w, 400, err.Error())
			return
		}
		// 读取旧配置、还原脱敏占位符、落盘与生效必须整体串行：
		// 否则两个并发保存会各自基于同一份旧配置还原密钥，后写入者
		// 把前一次刚保存的新密钥覆盖回旧值。
		s.notifySaveMu.Lock()
		// 旧配置损坏时按「首次配置」处理，否则上面那条 500/409
		// 会把损坏状态永久固化，再也无法覆盖。
		old, err := notify.Parse(s.st.GetSetting("notify"))
		if err != nil {
			log.Printf("已保存的通知配置损坏，按首次配置覆盖: %v", err)
			old = nil
		}
		in.MergeSecrets(old)
		raw, merr := json.Marshal(&in)
		if merr == nil {
			s.st.SetSetting("notify", string(raw))
			s.applyNotifyConfig(&in)
		}
		s.notifySaveMu.Unlock()
		if merr != nil {
			fail(w, 500, "序列化失败")
			return
		}
		writeJSON(w, 200, map[string]any{"saved": true, "channels": in.EnabledChannels()})

	default:
		fail(w, 405, "method not allowed")
	}
}

// handleTestNotify 发一条测试通知，验证通道配置是否正确。
func (s *Server) handleTestNotify(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		fail(w, 405, "method not allowed")
		return
	}
	// 测试通知会真实外发，限制频率避免被拿来当扫描器或刷屏。
	// 注意这里只做检查、不记账：配额要在请求体与配置都解析通过后再扣，
	// 否则一次畸形请求就能让真正的测试在三秒内被 429 挡回。
	s.testMu.Lock()
	if wait := 3*time.Second - time.Since(s.lastTest); wait > 0 && !s.lastTest.IsZero() {
		s.testMu.Unlock()
		w.Header().Set("Retry-After", strconv.Itoa(int(math.Ceil(wait.Seconds()))))
		fail(w, 429, "测试通知过于频繁，请稍后再试")
		return
	}
	s.testMu.Unlock()

	// 可选：只测某个通道（body 里带 channelId）
	var req struct {
		ChannelID string `json:"channelId"`
	}
	body := http.MaxBytesReader(w, r.Body, 4<<10)
	if err := json.NewDecoder(body).Decode(&req); err != nil && err != io.EOF {
		// 空 body 合法（测全部通道）；语法错误必须拒绝，
		// 否则畸形请求会被当成「无 channelId」并向所有通道群发。
		fail(w, 400, "请求体不是合法 JSON")
		return
	}

	cfg, err := notify.Parse(s.st.GetSetting("notify"))
	if err != nil {
		fail(w, 500, "配置解析失败: "+err.Error())
		return
	}
	// 测试消息无视开关与严重度阈值，强制投递
	testCfg := &notify.Config{
		Enabled:     true,
		MinSeverity: "info",
		// 测试通知必须带上已保存的模板，否则用户无法在面板里验证
		// 自定义标题/正文是否符合预期。
		TitleFormat: cfg.TitleFormat,
		BodyFormat:  cfg.BodyFormat,
		Channels:    make([]notify.ChannelConfig, 0, len(cfg.Channels)),
	}
	for _, ch := range cfg.Channels {
		c := ch
		if req.ChannelID != "" && c.ID != req.ChannelID {
			continue
		}
		c.Enabled = true // 未启用的也测，便于配置阶段验证
		testCfg.Channels = append(testCfg.Channels, c)
	}
	if len(testCfg.Channels) == 0 {
		fail(w, 400, "没有可测试的通道，请先添加通道配置")
		return
	}
	// 所有校验都通过，才扣减这 3 秒一次的配额。
	// 这里必须再次检查并与写入放在同一临界区：上面的快速失败不占配额，
	// 两个并发请求可能同时通过快速检查，只有这里能保证只放行一个。
	s.testMu.Lock()
	if wait := 3*time.Second - time.Since(s.lastTest); wait > 0 && !s.lastTest.IsZero() {
		s.testMu.Unlock()
		w.Header().Set("Retry-After", strconv.Itoa(int(math.Ceil(wait.Seconds()))))
		fail(w, 429, "测试通知过于频繁，请稍后再试")
		return
	}
	s.lastTest = time.Now()
	s.testMu.Unlock()

	results := notify.Send(testCfg, notify.Message{
		Title:    "测试通知",
		Body:     "这是一条来自 Rollcall 的测试通知，收到即表示通道配置正确。",
		Severity: "info",
		NodeName: "Rollcall 控制端",
		RuleName: "连通性自检",
		TS:       time.Now().Unix(),
		Link:     s.PanelLink(),
	})
	writeJSON(w, 200, map[string]any{"results": results})
}
