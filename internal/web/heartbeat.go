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
//	GET|POST /api/ping/{token}          公开上报端点（脚本/设备定期调用）
//
// 安全：ping 端点只接受 token 一项输入（不存在枚举、不返回条目列表），
// 响应不回显 LastMsg 以外的任何配置；token 48 位十六进制随机数，不可猜测。

type heartbeatCreateReq struct {
	Name        string  `json:"name"`
	Note        string  `json:"note"`
	Schedule    *string `json:"schedule"`
	IntervalSec *int    `json:"intervalSec"`
	GraceSec    *int    `json:"graceSec"`
}

type heartbeatUpdateReq struct {
	Name        *string `json:"name"`
	Note        *string `json:"note"`
	Schedule    *string `json:"schedule"`
	IntervalSec *int    `json:"intervalSec"`
	GraceSec    *int    `json:"graceSec"`
	Enabled     *bool   `json:"enabled"`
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
		it, err := s.heartbeats.Create(req.Name, req.Note, sch, iv, gv)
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
		it, err := s.heartbeats.Update(id, req.Name, req.Note, req.Schedule, req.IntervalSec, req.GraceSec, req.Enabled)
		if errors.Is(err, os.ErrNotExist) {
			fail(w, http.StatusNotFound, "心跳项不存在")
			return
		}
		if err != nil {
			fail(w, http.StatusBadRequest, err.Error())
			return
		}
		s.events.Publish()
		writeJSON(w, http.StatusOK, it)
	case http.MethodDelete:
		found, err := s.heartbeats.Delete(id)
		if err != nil {
			fail(w, http.StatusInternalServerError, err.Error())
			return
		}
		if !found {
			fail(w, http.StatusNotFound, "心跳项不存在")
			return
		}
		// 关闭该心跳项名下所有 heartbeat_missed 告警：条目已删除，不应再挂着
		// 一条永远无人恢复的「进行中」告警。
		for _, rule := range s.st.Rules() {
			if rule.Metric == "heartbeat_missed" {
				s.st.ResolveAlert(rule.ID, id)
			}
		}
		s.events.Publish()
		writeJSON(w, http.StatusOK, map[string]any{"deleted": true, "id": id})
	default:
		fail(w, http.StatusMethodNotAllowed, "不支持的方法")
	}
}

// handlePing 是公开心跳上报端点。
//
// token 为路径最后一段；查询参数 msg（或 POST 文本正文，≤200 字）作为
// 最后一次心跳的备注展示在面板上。无论 token 是否有效都返回 no-store，
// 且不存在与停用返回同样的 404（不泄露「这个 token 存在但被停用了」）。
func (s *Server) handlePing(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodPost {
		fail(w, http.StatusMethodNotAllowed, "不支持的方法")
		return
	}
	token := strings.TrimPrefix(r.URL.Path, "/api/ping/")
	token = strings.TrimSuffix(token, "/")
	if token == "" || strings.Contains(token, "/") {
		http.NotFound(w, r)
		return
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
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, http.StatusNotFound, map[string]any{"ok": false})
		return
	}
	it, ok := s.heartbeats.Ping(token, clientIP(r, s.trustedProxies), msg)
	w.Header().Set("Cache-Control", "no-store")
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]any{"ok": false})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "id": it.ID, "lastAt": it.LastAt})
}
