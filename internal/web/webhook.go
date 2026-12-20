package web

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/motao123/rollcall/internal/eventsub"
)

// 事件订阅（Webhook）的 HTTP 接口。
//
//	GET    /api/admin/webhooks                 列表（不含密钥）+ 事件目录 + 最近投递记录
//	POST   /api/admin/webhooks                 新建（响应含密钥；留空则自动生成 48 位随机密钥）
//	POST   /api/admin/webhooks/test            向指定订阅同步发送测试事件（body: {"id": "..."}）
//	PUT    /api/admin/webhooks/{id}            修改（未提供字段保持不变；rotateSecret / secret 改密钥）
//	DELETE /api/admin/webhooks/{id}            删除
//	POST   /api/admin/webhooks/{id}/secret     显式读取签名密钥（管理台「复制密钥」用）
//
// 列表接口不下发密钥，与通知配置的脱敏策略一致；创建/修改响应会带回密钥，
// 需要时也可以再走 /secret 端点显式读取。

func (s *Server) handleAdminWebhooks(w http.ResponseWriter, r *http.Request) {
	if s.webhooks == nil {
		fail(w, http.StatusServiceUnavailable, "事件订阅未启用")
		return
	}
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, http.StatusOK, map[string]any{
			"subs":       s.webhooks.RedactedList(),
			"catalog":    eventsub.Catalog(),
			"deliveries": s.webhooks.Deliveries(),
		})
	case http.MethodPost:
		var in eventsub.SubInput
		body := http.MaxBytesReader(w, r.Body, 16<<10)
		if err := json.NewDecoder(body).Decode(&in); err != nil {
			fail(w, http.StatusBadRequest, "请求体不是合法 JSON")
			return
		}
		sub, err := s.webhooks.Create(in)
		if err != nil {
			fail(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, http.StatusCreated, sub)
	default:
		fail(w, http.StatusMethodNotAllowed, "不支持的方法")
	}
}

// handleAdminWebhookTest：同步发一条测试事件并返回本次尝试结果。
func (s *Server) handleAdminWebhookTest(w http.ResponseWriter, r *http.Request) {
	if s.webhooks == nil {
		fail(w, http.StatusServiceUnavailable, "事件订阅未启用")
		return
	}
	if r.Method != http.MethodPost {
		fail(w, http.StatusMethodNotAllowed, "不支持的方法")
		return
	}
	var req struct {
		ID string `json:"id"`
	}
	body := http.MaxBytesReader(w, r.Body, 4<<10)
	if err := json.NewDecoder(body).Decode(&req); err != nil || strings.TrimSpace(req.ID) == "" {
		fail(w, http.StatusBadRequest, "请求体需要包含订阅 id")
		return
	}
	rec, err := s.webhooks.Test(r.Context(), strings.TrimSpace(req.ID))
	if errors.Is(err, eventsub.ErrNotFound) {
		fail(w, http.StatusNotFound, err.Error())
		return
	}
	if err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, rec)
}

// handleAdminWebhookByID：单条 PUT / DELETE，以及 /{id}/secret 读取密钥。
func (s *Server) handleAdminWebhookByID(w http.ResponseWriter, r *http.Request) {
	if s.webhooks == nil {
		fail(w, http.StatusServiceUnavailable, "事件订阅未启用")
		return
	}
	rest := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/admin/webhooks/"), "/")
	if rest == "" {
		fail(w, http.StatusNotFound, "订阅不存在")
		return
	}
	parts := strings.Split(rest, "/")
	id := parts[0]
	if len(parts) == 2 && parts[1] == "secret" {
		if r.Method != http.MethodPost {
			fail(w, http.StatusMethodNotAllowed, "不支持的方法")
			return
		}
		secret, err := s.webhooks.Secret(id)
		if errors.Is(err, eventsub.ErrNotFound) {
			fail(w, http.StatusNotFound, err.Error())
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, http.StatusOK, map[string]any{"secret": secret})
		return
	}
	if len(parts) != 1 {
		fail(w, http.StatusNotFound, "订阅不存在")
		return
	}
	switch r.Method {
	case http.MethodPut, http.MethodPatch:
		var in eventsub.SubUpdate
		body := http.MaxBytesReader(w, r.Body, 16<<10)
		if err := json.NewDecoder(body).Decode(&in); err != nil {
			fail(w, http.StatusBadRequest, "请求体不是合法 JSON")
			return
		}
		sub, err := s.webhooks.Update(id, in)
		if errors.Is(err, eventsub.ErrNotFound) {
			fail(w, http.StatusNotFound, err.Error())
			return
		}
		if err != nil {
			fail(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, sub)
	case http.MethodDelete:
		found, err := s.webhooks.Delete(id)
		if err != nil {
			fail(w, http.StatusInternalServerError, err.Error())
			return
		}
		if !found {
			fail(w, http.StatusNotFound, "订阅不存在")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"deleted": true})
	default:
		fail(w, http.StatusMethodNotAllowed, "不支持的方法")
	}
}
