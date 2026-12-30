package web

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/motao123/rollcall/internal/alert"
	"github.com/motao123/rollcall/internal/model"
	"github.com/motao123/rollcall/internal/notify"
	"github.com/motao123/rollcall/internal/store"
)

// ---------- 告警规则管理 API ----------

// ruleMetrics 是可作为规则依据的指标清单，前端据此渲染下拉框。
type ruleMetric struct {
	Value string  `json:"value"`
	Label string  `json:"label"`
	Unit  string  `json:"unit"`
	Min   float64 `json:"min"`
	Max   float64 `json:"max"`
	Step  float64 `json:"step"`
	Hint  string  `json:"hint"`
	// Op 为可用比较符；offline 类规则不需要阈值，由后端固定
	Op    string `json:"op"`
	NoVal bool   `json:"noVal"`
}

// handleRuleMeta 下发规则表单的元数据。虽为静态字典，仍与同前缀管理路由保持一致要求令牌。
func (s *Server) handleRuleMeta(w http.ResponseWriter, r *http.Request) {
	services := s.st.Services()
	type serviceOption struct {
		ID     string `json:"id"`
		Name   string `json:"name"`
		NodeID string `json:"nodeId"`
	}
	svcOpts := make([]serviceOption, 0, len(services))
	for _, sv := range services {
		svcOpts = append(svcOpts, serviceOption{ID: sv.ID, Name: sv.Name, NodeID: sv.NodeID})
	}
	// 模板的「已应用」状态按下发时刻的规则列表计算：
	// 面板可能被多个浏览器同时操作，静态标记会过期。
	applied := make(map[string]bool, 8)
	for _, r := range s.st.Rules() {
		applied[r.ID] = true
	}
	templates := alert.RuleTemplates()
	for i := range templates {
		templates[i].Applied = applied[templates[i].ID]
	}
	writeJSON(w, 200, map[string]any{
		"templates": templates,
		"metrics": []ruleMetric{
			{Value: "offline", Label: "节点失联", Unit: "秒", Op: "gt", NoVal: true,
				Hint: "超过指定时长未上报即触发；阈值固定为 1，无需填写"},
			{Value: "cpu", Label: "CPU 使用率", Unit: "%", Op: "gt", Min: 1, Max: 100, Step: 1,
				Hint: "常用阈值 85–95"},
			{Value: "mem", Label: "内存使用率", Unit: "%", Op: "gt", Min: 1, Max: 100, Step: 1,
				Hint: "常用阈值 85–90"},
			{Value: "disk", Label: "磁盘使用率", Unit: "%", Op: "gt", Min: 1, Max: 100, Step: 1,
				Hint: "常用阈值 80–90"},
			{Value: "swap", Label: "Swap 使用率", Unit: "%", Op: "gt", Min: 1, Max: 100, Step: 1,
				Hint: "Swap 持续占用通常意味着内存不足"},
			{Value: "load", Label: "1 分钟负载", Unit: "", Op: "gt", Min: 0.1, Max: 10000, Step: 0.1,
				Hint: "建议设为 CPU 核心数的 1–2 倍"},
			{Value: "load5", Label: "5 分钟负载", Unit: "", Op: "gt", Min: 0.1, Max: 10000, Step: 0.1,
				Hint: "用于识别持续性负载"},
			{Value: "load15", Label: "15 分钟负载", Unit: "", Op: "gt", Min: 0.1, Max: 10000, Step: 0.1,
				Hint: "用于识别长期过载"},
			{Value: "tcp_conn", Label: "TCP 连接数", Unit: "个", Op: "gt", Min: 1, Max: 1000000, Step: 1,
				Hint: "可发现连接泄漏或异常扫描"},
			{Value: "procs", Label: "进程数", Unit: "个", Op: "gt", Min: 1, Max: 1000000, Step: 1,
				Hint: "进程暴涨可能是 fork 风暴"},
			{Value: "temp", Label: "温度", Unit: "℃", Op: "gt", Min: 30, Max: 150, Step: 1,
				Hint: "取 hwmon 传感器的最高温；常用阈值 70–90。没有温度传感器的节点不会触发"},
			{Value: "steal", Label: "CPU steal", Unit: "%", Op: "gt", Min: 1, Max: 100, Step: 1,
				Hint: "宿主机偷走 CPU 时间片的占比（VPS 超售信号）；常用阈值 5–20"},
			{Value: "iowait", Label: "CPU iowait", Unit: "%", Op: "gt", Min: 1, Max: 100, Step: 1,
				Hint: "CPU 等待磁盘 I/O 的占比；常用阈值 10–30"},
			{Value: "conntrack", Label: "连接跟踪表使用率", Unit: "%", Op: "gt", Min: 1, Max: 100, Step: 1,
				Hint: "nf_conntrack_count / nf_conntrack_max；未加载模块的节点不会触发，常用阈值 80–90"},
			{Value: "disk_health", Label: "磁盘健康（SMART）", Unit: "", Op: "gt", Min: 0, Max: 2, Step: 1,
				Hint: "0=正常，1=警告，2=严重；阈值填 0 表示警告及以上即触发，填 1 表示仅严重时触发；未上报 SMART 的节点不参与评估"},
			{Value: "inode", Label: "inode 使用率", Unit: "%", Op: "gt", Min: 1, Max: 100, Step: 1,
				Hint: "根分区 inode 使用率；磁盘块未满但 inode 耗尽同样无法写入，常用阈值 85–95。不提供 inode 计数的文件系统不参与评估"},
			{Value: "raid_degraded", Label: "RAID 降级阵列数", Unit: "个", Op: "gt", Min: 0, Max: 64, Step: 1,
				Hint: "mdadm 软 RAID 中降级或非 active 的阵列数量；阈值填 0 表示只要出现异常阵列即触发；未使用 mdadm 的节点不参与评估"},
			{Value: "psi_cpu", Label: "CPU 压力（PSI）", Unit: "%", Op: "gt", Min: 1, Max: 100, Step: 1,
				Hint: "近 10 秒至少一个任务因等待 CPU 而停顿的时间占比（内核 ≥4.20）；比 CPU 使用率更直接反映「卡」；常用阈值 20–50，内核不支持 PSI 的节点不参与评估"},
			{Value: "psi_mem", Label: "内存压力（PSI）", Unit: "%", Op: "gt", Min: 1, Max: 100, Step: 1,
				Hint: "近 10 秒至少一个任务因等待内存回收/换页而停顿的时间占比；常用阈值 10–30，内核不支持 PSI 的节点不参与评估"},
			{Value: "psi_io", Label: "I/O 压力（PSI）", Unit: "%", Op: "gt", Min: 1, Max: 100, Step: 1,
				Hint: "近 10 秒至少一个任务因等待磁盘 I/O 而停顿的时间占比；比 iowait 更能反映任务真实卡顿；常用阈值 10–30，内核不支持 PSI 的节点不参与评估"},
			{Value: "disk_io", Label: "磁盘 I/O 利用率", Unit: "%", Op: "gt", Min: 1, Max: 100, Step: 1,
				Hint: "所有整盘中繁忙度最高的一块（io_ticks 增量占墙钟比例）；常用阈值 80–95，首轮采样后才有数据"},
			{Value: "disk_await", Label: "磁盘平均等待", Unit: "ms", Op: "gt", Min: 0.1, Max: 60000, Step: 0.1,
				Hint: "本轮有 IO 的磁盘中最高的平均单次 IO 等待时间（毫秒）；云盘限速或磁盘瓶颈时升高，常用阈值 20–100"},
			{Value: "cpu_core", Label: "单核最高 CPU 使用率", Unit: "%", Op: "gt", Min: 1, Max: 100, Step: 1,
				Hint: "所有核心中使用率最高的那一个（100=单核跑满）；多核机器总 CPU 不高时单核跑满同样会卡，常用阈值 90–95"},
			{Value: "traffic_quota", Label: "流量配额使用率", Unit: "%", Op: "gt", Min: 1, Max: 1000, Step: 1,
				Hint: "按节点设置的月度配额计算；常用阈值 90–100"},
			{Value: "service_down", Label: "服务探测失败", Unit: "", Op: "gt", NoVal: true,
				Hint: "HTTP/TCP/DNS 探测失败即触发；阈值固定为 1"},
			{Value: "heartbeat_missed", Label: "心跳超时未上报", Unit: "秒", Op: "gt", NoVal: true,
				Hint: "按每条心跳项自己的「间隔 + 宽限」判定；不作用于节点或服务，无心跳项时不触发"},
			{Value: "heartbeat_failed", Label: "心跳任务失败", Unit: "", Op: "gt", NoVal: true,
				Hint: "任务以非零退出码、命中失败关键字或显式 /fail 上报失败时触发；阈值无需填写，持续时长表示失败后额外延迟（0 立即）；不作用于节点或服务，无心跳项时不触发"},
			// 容器生命周期 / 主机重启（v1.81.0）：按节点评估，可定向节点/分组；
			// 值为最近 15 分钟事件窗口内的计数，事件过期后归零并自动恢复，无需阈值。
			{Value: "container_missing", Label: "容器消失", Unit: "个", Op: "gt", NoVal: true,
				Hint: "最近 15 分钟内消失的容器数（按节点评估，可定向节点/分组）；仅在运行总数下降时判定，容器较多时只报数量不点名；空列表视为重置不误报；事件过期自动恢复，无需填写阈值"},
			{Value: "container_restart", Label: "容器重启", Unit: "次", Op: "gt", NoVal: true,
				Hint: "最近 15 分钟内重启的容器次数（同一容器启动时间更新或累计重启次数增加）；按节点评估，可定向节点/分组；事件过期自动恢复，无需填写阈值"},
			{Value: "container_oom", Label: "容器发生 OOM", Unit: "次", Op: "gt", NoVal: true,
				Hint: "最近 15 分钟内 OOM kill 次数增加的容器数（旧 Agent 也上报累计 OOM，可触发）；按节点评估，可定向节点/分组；事件过期自动恢复，无需填写阈值"},
			{Value: "host_reboot", Label: "主机重启", Unit: "次", Op: "gt", NoVal: true,
				Hint: "最近 15 分钟内主机运行时长（Uptime）回退超过 60 秒的次数；首次上报或旧 Agent 缺 Uptime 不误报；按节点评估，可定向节点/分组；过期自动恢复，无需填写阈值"},
			{Value: "latency", Label: "服务延迟", Unit: "ms", Op: "gt", Min: 1, Max: 600000, Step: 10,
				Hint: "作用于服务探测；常用阈值 1000–3000"},
			{Value: "loss", Label: "服务丢包率", Unit: "%", Op: "gt", Min: 1, Max: 100, Step: 1,
				Hint: "最近 1 小时探测失败占比"},
			{Value: "jitter", Label: "服务抖动", Unit: "ms", Op: "gt", Min: 1, Max: 600000, Step: 1,
				Hint: "最近 1 小时相邻成功探测的延迟差均值"},
			{Value: "cert_days", Label: "证书剩余天数", Unit: "天", Op: "lt", Min: 1, Max: 3650, Step: 1,
				Hint: "仅作用于 HTTPS 服务；常用阈值 7–30"},
			{Value: "domain_days", Label: "域名剩余天数", Unit: "天", Op: "lt", Min: 1, Max: 3650, Step: 1,
				Hint: "仅作用于 domain 探测（RDAP 查询）；域名到期后 DNS 会被停用，常用阈值 15–30"},
			// 容量趋势预测（pred_*）：样本不足/趋势不增长时不触发，仅作提前提示。
			{Value: "pred_disk_days", Label: "预测磁盘写满天数", Unit: "天", Op: "lt", Min: 1, Max: 3650, Step: 1,
				Hint: "按最近 7 天磁盘用量线性外推；样本不足或趋势持平/下降时不触发，常用阈值 3–7"},
			{Value: "pred_traffic_days", Label: "预测流量配额耗尽天数", Unit: "天", Op: "lt", Min: 1, Max: 3650, Step: 1,
				Hint: "按当前计费周期消耗速度外推；仅对设置月度配额的节点生效，常用阈值 1–3"},
			// 控制面自检指标（self_*）：不作用于节点或服务，由控制端自身状态评估。
			{Value: "self_disk_free", Label: "控制面数据盘剩余", Unit: "%", Op: "lt", Min: 1, Max: 100, Step: 1,
				Hint: "控制端数据目录所在磁盘的剩余空间百分比；常用阈值 10–15"},
			{Value: "self_save_age", Label: "控制面快照停滞秒数", Unit: "秒", Op: "gt", Min: 1, Max: 86400, Step: 1,
				Hint: "距上一次状态快照成功落盘的秒数；常用阈值 300"},
			{Value: "self_backup_failed", Label: "控制面自动备份失败", Unit: "", Op: "gt", Min: 0, Max: 1, Step: 1,
				Hint: "最近一次自动备份失败（本地或异地）时为 1；阈值填 0 表示大于 0 即触发；未启用自动备份时不参与评估"},
			{Value: "self_notify_failed", Label: "通知队列失败任务数", Unit: "条", Op: "gt", Min: 0, Max: 100000, Step: 1,
				Hint: "重试耗尽仍未送达的通知任务数；阈值填 0 表示大于 0 即触发"},
		},
		"services": svcOpts,
		// 规则可以限定通知渠道；这里给出可选项（不含 channel 的 options 凭据）。
		"channelList": s.ruleChannelChoices(),
		"severities": []map[string]string{
			{"value": "critical", "label": "严重"},
			{"value": "warn", "label": "警告"},
			{"value": "info", "label": "信息"},
		},
		"durations": []map[string]any{
			{"value": 0, "label": "立即"},
			{"value": 60, "label": "1 分钟"},
			{"value": 120, "label": "2 分钟"},
			{"value": 300, "label": "5 分钟"},
			{"value": 600, "label": "10 分钟"},
			{"value": 1800, "label": "30 分钟"},
		},
	})
}

// handleAdminRules 列出 / 创建告警规则。
func (s *Server) handleAdminRules(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, 200, s.st.Rules())

	case http.MethodPost:
		body := http.MaxBytesReader(w, r.Body, 16<<10)
		// Enabled 用指针接收，区分"未提供"（默认启用）与"显式 false"
		var req struct {
			ID         string   `json:"id"`
			Name       string   `json:"name"`
			Metric     string   `json:"metric"`
			Op         string   `json:"op"`
			Threshold  *float64 `json:"threshold"`
			Duration   int      `json:"duration"`
			Severity   string   `json:"severity"`
			Enabled    *bool    `json:"enabled"`
			NodeIDs    []string `json:"nodeIds"`
			Groups     []string `json:"groups"`
			ServiceIDs []string `json:"serviceIds"`
			Channels   []string `json:"channels"`
		}
		dec := json.NewDecoder(body)
		dec.DisallowUnknownFields()
		if err := dec.Decode(&req); err != nil {
			fail(w, 400, "bad json: "+err.Error())
			return
		}
		if strings.TrimSpace(req.Name) == "" {
			fail(w, 400, "name 不能为空")
			return
		}
		if !validMetric(req.Metric) {
			fail(w, 400, "metric 无效")
			return
		}
		severity := strings.TrimSpace(req.Severity)
		if severity == "" {
			severity = "warn"
		}
		if !validSeverity(severity) {
			fail(w, 400, "severity 无效，可选 info/warn/critical")
			return
		}

		// offline / service_down / 心跳类规则不需要阈值；其余指标必须提供且在合理区间
		threshold := 0.0
		if !isNoThresholdMetric(req.Metric) {
			if req.Threshold == nil {
				fail(w, 400, "该指标必须提供 threshold")
				return
			}
			threshold = *req.Threshold
			lo, hi := thresholdRange(req.Metric)
			if threshold < lo || threshold > hi {
				fail(w, 400, fmt.Sprintf("threshold 必须在 %v – %v 之间", lo, hi))
				return
			}
		}

		duration := req.Duration
		if duration < 0 {
			fail(w, 400, "duration 不能为负")
			return
		}
		if duration > 86400 {
			fail(w, 400, "duration 不能超过 86400 秒")
			return
		}

		channels := normalizeScope(req.Channels)
		if msg := s.validateRuleChannels(channels); msg != "" {
			fail(w, 400, msg)
			return
		}

		rule := &model.AlertRule{
			ID:         req.ID,
			Name:       strings.TrimSpace(req.Name),
			Metric:     req.Metric,
			Op:         normalizeOp(req.Op, req.Metric),
			Threshold:  threshold,
			Duration:   duration,
			Severity:   severity,
			Enabled:    true,
			NodeIDs:    normalizeScope(req.NodeIDs),
			Groups:     normalizeScope(req.Groups),
			ServiceIDs: normalizeScope(req.ServiceIDs),
			Channels:   channels,
		}
		if req.Enabled != nil {
			rule.Enabled = *req.Enabled
		}
		if isControlMetric(rule.Metric) || isScopelessMetric(rule.Metric) {
			// 控制面自检 / 心跳规则不作用于任何节点/服务：定向字段一律忽略。
			rule.NodeIDs, rule.Groups, rule.ServiceIDs = nil, nil, nil
		}
		if rule.ID == "" {
			rule.ID = store.NewID("r")
		} else if _, exists := s.ruleByID(rule.ID); exists {
			// 与节点/服务的创建路径保持一致：带 ID 的 POST 只允许新建。
			// 静默覆盖会让"创建"实际变成"改配置"，而调用方以为多了一条规则。
			fail(w, 409, "规则 ID 已存在，更新请使用 PUT /api/admin/rules/"+rule.ID)
			return
		}
		s.st.UpsertRule(rule)
		writeJSON(w, 201, rule)

	default:
		fail(w, 405, "method not allowed")
	}
}

// handleAdminRuleByID 修改 / 删除单条规则。
func (s *Server) handleAdminRuleByID(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimPrefix(r.URL.Path, "/api/admin/rules/")
	if id == "" {
		fail(w, 400, "missing rule id")
		return
	}

	existing, ok := s.ruleByID(id)
	if !ok {
		fail(w, 404, "rule not found")
		return
	}

	switch r.Method {
	case http.MethodGet:
		writeJSON(w, 200, existing)

	case http.MethodPut, http.MethodPost:
		body := http.MaxBytesReader(w, r.Body, 16<<10)
		var req struct {
			Name       string    `json:"name"`
			Metric     string    `json:"metric"`
			Op         string    `json:"op"`
			Threshold  *float64  `json:"threshold"`
			Duration   *int      `json:"duration"`
			Severity   string    `json:"severity"`
			Enabled    *bool     `json:"enabled"`
			NodeIDs    *[]string `json:"nodeIds"`
			Groups     *[]string `json:"groups"`
			ServiceIDs *[]string `json:"serviceIds"`
			Channels   *[]string `json:"channels"`
		}
		dec := json.NewDecoder(body)
		dec.DisallowUnknownFields()
		if err := dec.Decode(&req); err != nil {
			fail(w, 400, "bad json: "+err.Error())
			return
		}

		// 逐字段覆盖，未提供的保持原值
		updated := *existing
		if strings.TrimSpace(req.Name) != "" {
			updated.Name = strings.TrimSpace(req.Name)
		}
		if req.Metric != "" {
			if !validMetric(req.Metric) {
				fail(w, 400, "metric 无效")
				return
			}
			updated.Metric = req.Metric
		}
		if req.Severity != "" {
			if !validSeverity(req.Severity) {
				fail(w, 400, "severity 无效")
				return
			}
			updated.Severity = req.Severity
		}
		if req.Op != "" {
			if req.Op != "gt" && req.Op != "lt" {
				fail(w, 400, "op 必须是 gt 或 lt")
				return
			}
			updated.Op = req.Op
		} else if req.Metric != "" && req.Metric != existing.Metric {
			// 换指标时必须显式给方向：cpu 用 gt、cert_days 用 lt，
			// 沿用旧指标的 op 会得到一个语义相反的规则（例如"证书剩余天数 > 7 告警"）。
			fail(w, 400, "切换 metric 时必须同时提供 op（gt / lt）")
			return
		}
		if req.Threshold != nil {
			// offline 规则的阈值是「失联多少秒」，与 cpu/mem 的量纲无关。
			// 原来这里借道 thresholdRange 拿到 (0,0)，导致前端整体回传规则时
			// 被 400 拒绝；改为按秒数区间单独校验，并归一化为 0。
			if isNoThresholdMetric(updated.Metric) {
				if *req.Threshold != 0 && *req.Threshold != 1 {
					fail(w, 400, "该指标的阈值固定为 1，无需填写")
					return
				}
				updated.Threshold = 0
			} else {
				lo, hi := thresholdRange(updated.Metric)
				if *req.Threshold < lo || *req.Threshold > hi {
					fail(w, 400, fmt.Sprintf("threshold 必须在 %v – %v 之间", lo, hi))
					return
				}
				updated.Threshold = *req.Threshold
			}
		}
		if req.Duration != nil {
			if *req.Duration < 0 || *req.Duration > 86400 {
				fail(w, 400, "duration 必须在 0 – 86400 秒之间")
				return
			}
			updated.Duration = *req.Duration
		}
		if req.Enabled != nil {
			updated.Enabled = *req.Enabled
		}
		if req.NodeIDs != nil {
			updated.NodeIDs = normalizeScope(*req.NodeIDs)
		}
		if req.Groups != nil {
			updated.Groups = normalizeScope(*req.Groups)
		}
		if req.ServiceIDs != nil {
			updated.ServiceIDs = normalizeScope(*req.ServiceIDs)
		}
		if req.Channels != nil {
			chans := normalizeScope(*req.Channels)
			if msg := s.validateRuleChannels(chans); msg != "" {
				fail(w, 400, msg)
				return
			}
			updated.Channels = chans
		}
		if isNoThresholdMetric(updated.Metric) {
			updated.Threshold = 0
			updated.Op = "gt"
		} else {
			// 只改 metric 时也要用最终合并后的规则重新校验阈值。
			// 否则 offline（阈值 0）切到 cpu/mem/disk 后会保留 0，
			// 变成“所有采样都越界”的持续误报。
			lo, hi := thresholdRange(updated.Metric)
			if updated.Threshold < lo || updated.Threshold > hi {
				fail(w, 400, fmt.Sprintf("切换 metric 后 threshold %v 超出范围 %v – %v，请同时提供新的 threshold", updated.Threshold, lo, hi))
				return
			}
		}

		if isControlMetric(updated.Metric) || isScopelessMetric(updated.Metric) {
			updated.NodeIDs, updated.Groups, updated.ServiceIDs = nil, nil, nil
		}
		metricChanged := updated.Metric != existing.Metric
		s.st.UpsertRule(&updated)
		if metricChanged && s.engine != nil {
			// ★ 换指标类别（节点类 ↔ 服务类）后，旧告警的键语义整体变了
			// （节点类键是 rule|node，服务类键是 rule|service）：引擎不再评估
			// 旧键，那些告警既不会自愈、也不该自愈 —— "CPU 高"的告警在规则
			// 改成"磁盘高"之后没有"恢复"可言。整条规则的告警与跟踪状态
			// 一并关闭，理由写明是规则被改，而不是伪装成恢复。
			closed := s.st.ResolveRuleAlerts(id)
			if len(closed) > 0 {
				s.engine.RecoverRuleClosed(id, closed, "规则指标已修改")
			}
		}
		writeJSON(w, 200, updated)

	case http.MethodDelete:
		active := s.st.ActiveAlertsByRule(id)
		if !s.st.DeleteRule(id) {
			fail(w, 404, "rule not found")
			return
		}
		if s.engine != nil {
			// 传 ruleID：快照与 DeleteRule 之间新开的告警也属于已删除规则，
			// 只按快照清会留下永不自愈的幽灵条目。
			s.engine.RecoverRuleClosed(id, active, "规则已删除")
		}
		writeJSON(w, 200, map[string]any{"deleted": id})

	default:
		fail(w, 405, "method not allowed")
	}
}

func (s *Server) ruleByID(id string) (*model.AlertRule, bool) {
	for _, r := range s.st.Rules() {
		if r.ID == id {
			return r, true
		}
	}
	return nil, false
}

// normalizeScope 清理规则定向范围：去空白、去重、丢弃空值。
// ruleChannelChoices 读取已保存的通知配置并给出可选渠道。
func (s *Server) ruleChannelChoices() []map[string]any {
	cfg, err := notify.Parse(s.st.GetSetting("notify"))
	if err != nil || cfg == nil {
		return []map[string]any{}
	}
	return channelChoices(cfg)
}

// channelChoices 是给"规则选择渠道"用的精简列表。
func channelChoices(cfg *notify.Config) []map[string]any {
	out := make([]map[string]any, 0, len(cfg.Channels))
	for _, ch := range cfg.Channels {
		name := ch.Name
		if name == "" {
			name = ch.Type
		}
		out = append(out, map[string]any{
			"id":      ch.ID,
			"name":    name,
			"type":    ch.Type,
			"enabled": ch.Enabled,
		})
	}
	return out
}

// validateRuleChannels 校验规则引用的通知渠道 ID 是否存在。
//
// 在编辑时校验，是因为"渠道 ID 打错"只会在告警真的发出那一刻暴露，
// 而那时人已经离开设置页了。已保存的通知配置损坏时放行 —— 不能因为
// 通知配置坏了就连规则都改不了。
func (s *Server) validateRuleChannels(ids []string) string {
	if len(ids) == 0 {
		return ""
	}
	cfg, err := notify.Parse(s.st.GetSetting("notify"))
	if err != nil || cfg == nil {
		return ""
	}
	known := make(map[string]struct{}, len(cfg.Channels))
	for _, ch := range cfg.Channels {
		known[ch.ID] = struct{}{}
	}
	var bad []string
	for _, id := range ids {
		if _, ok := known[id]; !ok {
			bad = append(bad, id)
		}
	}
	if len(bad) > 0 {
		return "未知的通知渠道：" + strings.Join(bad, ", ") + "（先到「设置 → 通知」里添加渠道）"
	}
	return ""
}

func normalizeScope(values []string) []string {
	if len(values) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(values))
	out := make([]string, 0, len(values))
	for _, v := range values {
		v = strings.TrimSpace(v)
		if v == "" {
			continue
		}
		if _, ok := seen[v]; ok {
			continue
		}
		seen[v] = struct{}{}
		out = append(out, v)
		if len(out) >= 200 {
			break
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// isControlMetric 判断是否控制面自检指标（不作用于节点/服务）。
func isControlMetric(m string) bool { return strings.HasPrefix(m, "self_") }

// isHeartbeatRuleMetric 判断是否心跳/被动监测类指标（按心跳项评估，不按节点/服务）。
func isHeartbeatRuleMetric(m string) bool {
	return m == "heartbeat_missed" || m == "heartbeat_failed"
}

// isContainerLifecycleRuleMetric 判断是否容器生命周期/主机重启事件类指标：
// 按节点评估（可定向节点/分组），值为最近事件窗口内的计数，无需阈值。
func isContainerLifecycleRuleMetric(m string) bool {
	return m == model.ContainerEventMissing || m == model.ContainerEventRestart ||
		m == model.ContainerEventOOM || m == model.ContainerEventHostReboot
}

// isNoThresholdMetric 判断无需阈值的指标：offline / service_down / 心跳类 / 容器生命周期类。
func isNoThresholdMetric(m string) bool {
	return m == "offline" || m == "service_down" || isHeartbeatRuleMetric(m) || isContainerLifecycleRuleMetric(m)
}

// isScopelessMetric 判断是否不按节点/服务作用域评估的指标（心跳）。
func isScopelessMetric(m string) bool { return isHeartbeatRuleMetric(m) }

func validMetric(m string) bool {
	switch m {
	case "offline", "cpu", "mem", "disk", "swap", "load", "load5", "load15",
		"tcp_conn", "procs", "traffic_quota", "temp", "steal", "iowait", "conntrack", "disk_health",
		"inode", "raid_degraded", "psi_cpu", "psi_mem", "psi_io", "disk_io", "disk_await", "cpu_core",
		"service_down", "latency", "loss", "jitter", "cert_days", "domain_days", "heartbeat_missed", "heartbeat_failed",
		"container_missing", "container_restart", "container_oom", "host_reboot",
		"pred_disk_days", "pred_traffic_days",
		"self_disk_free", "self_save_age", "self_backup_failed", "self_notify_failed":
		return true
	}
	return false
}

func validSeverity(sv string) bool {
	switch sv {
	case "info", "warn", "critical":
		return true
	}
	return false
}

// thresholdRange 返回各指标的合法阈值区间。
func thresholdRange(metric string) (float64, float64) {
	switch metric {
	case "cpu", "mem", "disk", "swap", "loss", "steal", "iowait", "conntrack", "inode",
		"psi_cpu", "psi_mem", "psi_io", "disk_io", "cpu_core":
		return 1, 100
	case "disk_await":
		return 0.1, 60000
	case "disk_health":
		return 0, 2
	case "raid_degraded":
		return 0, 64
	case "load", "load5", "load15":
		return 0.1, 10000
	case "tcp_conn":
		return 1, 1000000
	case "procs":
		return 1, 1000000
	case "latency", "jitter":
		return 1, 600000
	case "cert_days", "domain_days":
		return 1, 3650
	case "traffic_quota":
		return 1, 1000
	case "temp":
		// hwmon 的合理区间：30 以下几乎不存在，150 以上必然是读数错误
		return 30, 150
	case "self_disk_free":
		return 1, 100
	case "self_save_age":
		return 1, 86400
	case "self_backup_failed":
		return 0, 1
	case "self_notify_failed":
		return 0, 100000
	case "pred_disk_days", "pred_traffic_days":
		return 1, 3650
	case "offline", "service_down":
		return 0, 0
	case "heartbeat_missed", "heartbeat_failed":
		return 0, 0
	case "container_missing", "container_restart", "container_oom", "host_reboot":
		return 0, 0
	}
	return 0, 0
}

// normalizeOp 归一化比较符：offline / service_down / 心跳 / 容器生命周期固定 gt；
// 证书剩余天数默认 lt；其余默认 gt。
func normalizeOp(op, metric string) string {
	if metric == "offline" || metric == "service_down" || isHeartbeatRuleMetric(metric) || isContainerLifecycleRuleMetric(metric) {
		return "gt"
	}
	if op == "lt" || op == "gt" {
		return op
	}
	if metric == "cert_days" || metric == "domain_days" || metric == "self_disk_free" || metric == "pred_disk_days" || metric == "pred_traffic_days" {
		return "lt"
	}
	return "gt"
}
