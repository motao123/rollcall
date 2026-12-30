package web

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"strings"

	"github.com/motao123/rollcall/internal/heartbeat"
)

// 心跳 / 被动监测 的 HTTP 接口。
//
//	GET    /api/admin/heartbeats        列出全部心跳项（含 token 与最近上报）
//	POST   /api/admin/heartbeats        新建（返回含 token 的条目）
//	PUT    /api/admin/heartbeats/{id}   修改（name/note/intervalSec/graceSec/enabled）
//	DELETE /api/admin/heartbeats/{id}   删除（并关闭名下活跃告警）
//	GET|POST /api/ping/{token}          公开上报端点：一次成功完成（兼容旧脚本）
//	GET|POST /api/ping/{token}/start    标记任务开始
//	GET|POST /api/ping/{token}/fail     显式标记失败（无退出码）
//	GET|POST /api/ping/{token}/{0-255}  按退出码完成：0 成功、非 0 失败
//
// 安全：ping 端点只接受 token 一项输入（不存在枚举、不返回条目列表），
// 响应不回显配置、关键字、日志或其它条目；token 48 位十六进制随机数，不可猜测。

type heartbeatCreateReq struct {
	Name           string  `json:"name"`
	Note           string  `json:"note"`
	Schedule       *string `json:"schedule"`
	SuccessKeyword *string `json:"successKeyword"`
	FailureKeyword *string `json:"failureKeyword"`
	IntervalSec    *int    `json:"intervalSec"`
	GraceSec       *int    `json:"graceSec"`
}

type heartbeatUpdateReq struct {
	Name           *string `json:"name"`
	Note           *string `json:"note"`
	Schedule       *string `json:"schedule"`
	SuccessKeyword *string `json:"successKeyword"`
	FailureKeyword *string `json:"failureKeyword"`
	IntervalSec    *int    `json:"intervalSec"`
	GraceSec       *int    `json:"graceSec"`
	Enabled        *bool   `json:"enabled"`
}

// handleAdminHeartbeats：集合端点 GET / POST。
func (s *Server) handleAdminHeartbeats(w http.ResponseWriter, r *http.Request) {
	if s.heartbeats == nil {
		fail(w, http.StatusServiceUnavailable, "心跳功能未启用")
		return
	}
	switch r.Method {
	case http.MethodGet:
		list := s.heartbeats.List()
		// 列表响应顺带下发按当前时间算好的超时截止时刻（不落盘），
		// 前端据此判定「超时」徽标 —— Cron 条目无法用固定间隔算。
		for i := range list {
			if d, ok := list[i].Deadline(); ok {
				list[i].DeadlineAt = d
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"items": list,
			"count": len(list),
			"now":   s.heartbeats.Now(),
		})
	case http.MethodPost:
		var req heartbeatCreateReq
		dec := json.NewDecoder(io.LimitReader(r.Body, 8<<10))
		if err := dec.Decode(&req); err != nil {
			fail(w, http.StatusBadRequest, "请求体不是合法 JSON")
			return
		}
		iv, gv := 0, 0
		if req.IntervalSec != nil {
			iv = *req.IntervalSec
		}
		if req.GraceSec != nil {
			gv = *req.GraceSec
		}
		// grace 显式传 0 表示「无宽限」；未提供时用默认 300。
		if req.GraceSec == nil {
			gv = heartbeat.DefaultGraceSec
		}
		sch := ""
		if req.Schedule != nil {
			sch = *req.Schedule
		}
		sk, fk := "", ""
		if req.SuccessKeyword != nil {
			sk = *req.SuccessKeyword
		}
		if req.FailureKeyword != nil {
			fk = *req.FailureKeyword
		}
		it, err := s.heartbeats.Create(req.Name, req.Note, sch, sk, fk, iv, gv)
		if err != nil {
			fail(w, http.StatusBadRequest, err.Error())
			return
		}
		s.events.Publish()
		writeJSON(w, http.StatusCreated, it)
	default:
		fail(w, http.StatusMethodNotAllowed, "不支持的方法")
	}
}

// handleAdminHeartbeatByID：单条 PUT / DELETE。
func (s *Server) handleAdminHeartbeatByID(w http.ResponseWriter, r *http.Request) {
	if s.heartbeats == nil {
		fail(w, http.StatusServiceUnavailable, "心跳功能未启用")
		return
	}
	id := strings.TrimPrefix(r.URL.Path, "/api/admin/heartbeats/")
	id = strings.TrimSuffix(id, "/")
	if id == "" || strings.Contains(id, "/") {
		fail(w, http.StatusNotFound, "心跳项不存在")
		return
	}
	switch r.Method {
	case http.MethodPut, http.MethodPatch:
		var req heartbeatUpdateReq
		dec := json.NewDecoder(io.LimitReader(r.Body, 8<<10))
		if err := dec.Decode(&req); err != nil {
			fail(w, http.StatusBadRequest, "请求体不是合法 JSON")
			return
		}
		it, err := s.heartbeats.Update(id, req.Name, req.Note, req.Schedule, req.SuccessKeyword, req.FailureKeyword, req.IntervalSec, req.GraceSec, req.Enabled)
		if errors.Is(err, os.ErrNotExist) {
			fail(w, http.StatusNotFound, "心跳项不存在")
			return
		}
		if err != nil {
			fail(w, http.StatusBadRequest, err.Error())
			return
		}
		if !it.Enabled {
			// 停用后立即关闭该条目名下的 heartbeat_failed 告警：引擎在下一轮
			// 评估时还会补发恢复通知（若有跟踪态），但管理操作不应让「进行中」
			// 的失败告警继续挂着。超时告警（heartbeat_missed）保持既有语义。
			for _, rule := range s.st.Rules() {
				if rule.Metric == "heartbeat_failed" {
					s.st.ResolveAlert(rule.ID, id)
				}
			}
		}
		s.events.Publish()
		writeJSON(w, http.StatusOK, it)
	case http.MethodDelete:
		it, _ := s.heartbeats.Get(id)
		name := id
		if it.Name != "" {
			name = it.Name
		}
		found, err := s.heartbeats.Delete(id)
		if err != nil {
			fail(w, http.StatusInternalServerError, err.Error())
			return
		}
		if !found {
			fail(w, http.StatusNotFound, "心跳项不存在")
			return
		}
		// 关闭该心跳项名下所有心跳告警（超时 / 任务失败）：条目已删除，不应再
		// 挂着一条永远无人恢复的「进行中」告警。heartbeat_failed 交由引擎统一
		// 恢复并补发恢复通知；若在这里先 ResolveAlert，引擎的删除兜底扫描将
		// 看不到活跃告警，恢复通知就发不出去。
		for _, rule := range s.st.Rules() {
			if rule.Metric == "heartbeat_missed" {
				s.st.ResolveAlert(rule.ID, id)
			}
		}
		if s.engine != nil {
			s.engine.RecoverHeartbeatDeleted(id, name)
		} else {
			for _, rule := range s.st.Rules() {
				if rule.Metric == "heartbeat_failed" {
					s.st.ResolveAlert(rule.ID, id)
				}
			}
		}
		s.events.Publish()
		writeJSON(w, http.StatusOK, map[string]any{"deleted": true, "id": id})
	default:
		fail(w, http.StatusMethodNotAllowed, "不支持的方法")
	}
}

// handlePing 是公开心跳上报端点，同时处理 /api/ping/{token} 与
// /api/ping/{token}/{start|fail|<exitcode>}。
//
// 路径解析：
//   - 1 段：token → 一次成功完成（兼容旧脚本），仍做关键字过滤；
//   - 2 段：token + start / fail / 0–255 的十进制退出码；其它内容与未知 token
//     一样返回 404（不泄露 token 是否存在）；
//   - 空 token、多段路径一律 404；非 GET/POST 一律 405。
//
// msg 取查询参数 msg（兼容 message）；POST 正文（最多读取 512 字节）非空时
// 覆盖查询参数。备注展示截断到 200 字，关键字过滤针对收到的完整内容。
//
// 所有响应都带 Cache-Control: no-store；成功接受返回 ok/status/exitCode?/
// durationMs/reason? 等，不回显关键字、配置、日志或其它条目。无论 token
// 是否有效都返回相同的 404 结构（不泄露「这个 token 存在但被停用了」）。
func (s *Server) handlePing(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodGet && r.Method != http.MethodPost {
		fail(w, http.StatusMethodNotAllowed, "不支持的方法")
		return
	}

	rest := strings.TrimPrefix(r.URL.Path, "/api/ping/")
	rest = strings.TrimSuffix(rest, "/")
	parts := strings.Split(rest, "/")
	if rest == "" || len(parts) > 2 || parts[0] == "" || (len(parts) == 2 && parts[1] == "") {
		pingNotFound(w)
		return
	}
	token := parts[0]
	action := "complete"
	exitCode := 0
	if len(parts) == 2 {
		switch parts[1] {
		case "start":
			action = "start"
		case "fail":
			action = "fail"
		default:
			code, ok := heartbeat.ParseExitCode(parts[1])
			if !ok {
				// 非整数/超范围退出码与未知 token 同样 404，避免成为探测面。
				pingNotFound(w)
				return
			}
			action = "exit"
			exitCode = code
		}
	}

	msg := r.URL.Query().Get("msg")
	if msg == "" {
		msg = r.URL.Query().Get("message")
	}
	if r.Method == http.MethodPost && r.Body != nil {
		if b, err := io.ReadAll(io.LimitReader(r.Body, 512)); err == nil {
			if t := strings.TrimSpace(string(b)); t != "" {
				msg = t
			}
		}
	}
	if s.heartbeats == nil {
		pingNotFound(w)
		return
	}

	ip := clientIP(r, s.trustedProxies)
	var res heartbeat.Result
	var ok bool
	switch action {
	case "start":
		res, ok = s.heartbeats.Start(token, ip, msg)
	case "fail":
		res, ok = s.heartbeats.Fail(token, ip, msg)
	case "exit":
		res, ok = s.heartbeats.Exit(token, ip, msg, exitCode)
	default:
		res, ok = s.heartbeats.Complete(token, ip, msg, nil)
	}
	if !ok {
		pingNotFound(w)
		return
	}
	// 只回显本次上报的结果摘要：不回显 token、关键字、间隔、日志或其它条目。
	resp := map[string]any{
		"ok":         true,
		"id":         res.Item.ID,
		"lastAt":     res.Item.LastAt,
		"status":     res.Status,
		"durationMs": res.DurationMs,
	}
	if res.Item.StartedAt > 0 {
		resp["startedAt"] = res.Item.StartedAt
	}
	if res.ExitCode != nil {
		resp["exitCode"] = *res.ExitCode
	}
	if res.Reason != "" {
		resp["reason"] = res.Reason
	}
	writeJSON(w, http.StatusOK, resp)
}

// pingNotFound 是公开上报端点的统一 404：未知 token、停用条目、非法退出码
// 路径都返回同一结构，且始终不缓存。
func pingNotFound(w http.ResponseWriter) {
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusNotFound, map[string]any{"ok": false})
}
