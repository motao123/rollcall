package web

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"strings"

	"github.com/motao123/rollcall/internal/model"
	"github.com/motao123/rollcall/internal/vantage"
)

// 多视角探测接口。
//
// 管理端（会话 / 管理令牌）：
//
//	GET    /api/admin/vantages          worker 列表 + 按服务的汇总
//	POST   /api/admin/vantages          创建 worker（返回含 token 的条目）
//	PUT    /api/admin/vantages/{id}     改名/区域/启停
//	DELETE /api/admin/vantages/{id}     删除 worker 及其结果
//
// worker 端（独立令牌 X-Vantage-Token，不与管理会话/令牌互通）：
//
//	GET  /api/vantage/targets           拉取启用中的服务探测目标
//	POST /api/vantage/report            上报探测结果

type vantageCreateReq struct {
	Name   string `json:"name"`
	Region string `json:"region"`
}

type vantageUpdateReq struct {
	Name    *string `json:"name"`
	Region  *string `json:"region"`
	Enabled *bool   `json:"enabled"`
}

func (s *Server) handleAdminVantages(w http.ResponseWriter, r *http.Request) {
	if s.vantages == nil {
		fail(w, http.StatusServiceUnavailable, "多视角探测未启用")
		return
	}
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, http.StatusOK, map[string]any{
			"workers": s.vantages.List(),
			"summary": s.vantages.Summary(),
			"now":     s.vantages.Now(),
		})
	case http.MethodPost:
		var req vantageCreateReq
		dec := json.NewDecoder(io.LimitReader(r.Body, 8<<10))
		if err := dec.Decode(&req); err != nil {
			fail(w, http.StatusBadRequest, "请求体不是合法 JSON")
			return
		}
		wk, err := s.vantages.Create(req.Name, req.Region)
		if err != nil {
			fail(w, http.StatusBadRequest, err.Error())
			return
		}
		s.events.Publish()
		writeJSON(w, http.StatusCreated, wk)
	default:
		fail(w, http.StatusMethodNotAllowed, "不支持的方法")
	}
}

func (s *Server) handleAdminVantageByID(w http.ResponseWriter, r *http.Request) {
	if s.vantages == nil {
		fail(w, http.StatusServiceUnavailable, "多视角探测未启用")
		return
	}
	id := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/api/admin/vantages/"), "/")
	if id == "" || strings.Contains(id, "/") {
		fail(w, http.StatusNotFound, "探测 worker 不存在")
		return
	}
	switch r.Method {
	case http.MethodPut, http.MethodPatch:
		var req vantageUpdateReq
		dec := json.NewDecoder(io.LimitReader(r.Body, 8<<10))
		if err := dec.Decode(&req); err != nil {
			fail(w, http.StatusBadRequest, "请求体不是合法 JSON")
			return
		}
		wk, err := s.vantages.Update(id, req.Name, req.Region, req.Enabled)
		if errors.Is(err, os.ErrNotExist) {
			fail(w, http.StatusNotFound, "探测 worker 不存在")
			return
		}
		if err != nil {
			fail(w, http.StatusBadRequest, err.Error())
			return
		}
		s.events.Publish()
		writeJSON(w, http.StatusOK, wk)
	case http.MethodDelete:
		found, err := s.vantages.Delete(id)
		if err != nil {
			fail(w, http.StatusInternalServerError, err.Error())
			return
		}
		if !found {
			fail(w, http.StatusNotFound, "探测 worker 不存在")
			return
		}
		s.events.Publish()
		writeJSON(w, http.StatusOK, map[string]any{"deleted": true, "id": id})
	default:
		fail(w, http.StatusMethodNotAllowed, "不支持的方法")
	}
}

// vantageAuth 校验 X-Vantage-Token 并刷新最近活跃时间。
func (s *Server) vantageAuth(r *http.Request) (vantage.Worker, bool) {
	if s.vantages == nil {
		return vantage.Worker{}, false
	}
	return s.vantages.Touch(r.Header.Get("X-Vantage-Token"), clientIP(r, s.trustedProxies))
}

func (s *Server) handleVantageTargets(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		fail(w, http.StatusMethodNotAllowed, "不支持的方法")
		return
	}
	wk, ok := s.vantageAuth(r)
	if !ok {
		fail(w, http.StatusUnauthorized, "探测令牌无效或已停用")
		return
	}
	list := make([]model.Service, 0)
	for _, sv := range s.st.Services() {
		if sv.Enabled {
			list = append(list, *sv)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"worker":   map[string]any{"id": wk.ID, "name": wk.Name, "region": wk.Region},
		"services": list,
		"ts":       s.vantages.Now(),
	})
}

type vantageReportReq struct {
	Results []struct {
		ServiceID string `json:"serviceId"`
		OK        bool   `json:"ok"`
		LatencyMs int    `json:"latencyMs"`
		Status    int    `json:"status"`
		CertDays  int    `json:"certDays"`
		Detail    string `json:"detail"`
	} `json:"results"`
}

func (s *Server) handleVantageReport(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		fail(w, http.StatusMethodNotAllowed, "不支持的方法")
		return
	}
	wk, ok := s.vantageAuth(r)
	if !ok {
		fail(w, http.StatusUnauthorized, "探测令牌无效或已停用")
		return
	}
	var req vantageReportReq
	dec := json.NewDecoder(io.LimitReader(r.Body, 1<<20))
	if err := dec.Decode(&req); err != nil {
		fail(w, http.StatusBadRequest, "请求体不是合法 JSON")
		return
	}
	if len(req.Results) > 500 {
		req.Results = req.Results[:500]
	}
	valid := make(map[string]bool)
	for _, sv := range s.st.Services() {
		valid[sv.ID] = true
	}
	out := make([]vantage.Result, 0, len(req.Results))
	for _, r := range req.Results {
		if !valid[r.ServiceID] {
			continue
		}
		out = append(out, vantage.Result{
			ServiceID: r.ServiceID, OK: r.OK, LatencyMs: r.LatencyMs,
			Status: r.Status, CertDays: r.CertDays, Detail: r.Detail,
		})
	}
	n := s.vantages.Report(wk.ID, out)
	s.events.Publish()
	writeJSON(w, http.StatusOK, map[string]any{"accepted": n, "ts": s.vantages.Now()})
}
