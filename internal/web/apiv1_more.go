package web

import (
	"net/http"
	"strings"

	"github.com/motao123/rollcall/internal/model"
)

// 本文件补齐 v1 分页接口：把主要只读资源（节点 / 服务 / 规则）纳入
// 「统一信封 + offset 分页」，与既有 v1（告警 / 归档 / 审计 / 通知队列）
// 保持同一响应形状，并配套 /api/v1/openapi.json 描述全部 v1 接口。

// pageSlice 按 limit/offset 截取分页结果；越界返回空切片（由 writePage 规整）。
func pageSlice[T any](items []T, limit, offset int) []T {
	if offset < 0 || offset >= len(items) || limit <= 0 {
		return []T{}
	}
	end := offset + limit
	if end > len(items) {
		end = len(items)
	}
	return items[offset:end]
}

// handleV1Nodes 分页列出节点台账。
//
//	GET /api/v1/nodes?limit=20&offset=0&q=关键词&group=分组
func (s *Server) handleV1Nodes(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		fail(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	limit, offset := pageParams(r, v1DefaultLimit, v1MaxLimit)
	all := s.st.Nodes()
	q := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("q")))
	group := strings.TrimSpace(r.URL.Query().Get("group"))
	filtered := make([]*model.Node, 0, len(all))
	for _, n := range all {
		if group != "" && n.Group != group {
			continue
		}
		if q != "" && !strings.Contains(strings.ToLower(n.Name+" "+n.Provider+" "+n.Region+" "+n.Group+" "+n.Note), q) {
			continue
		}
		filtered = append(filtered, n)
	}
	items := pageSlice(filtered, limit, offset)
	writePage(w, items, len(filtered), limit, offset, nil)
}

// handleV1Services 分页列出服务探测目标。
//
//	GET /api/v1/services?limit=20&offset=0&nodeId=&q=
func (s *Server) handleV1Services(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		fail(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	limit, offset := pageParams(r, v1DefaultLimit, v1MaxLimit)
	all := s.st.Services()
	nodeID := strings.TrimSpace(r.URL.Query().Get("nodeId"))
	q := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("q")))
	filtered := make([]*model.Service, 0, len(all))
	for _, sv := range all {
		if nodeID != "" && sv.NodeID != nodeID {
			continue
		}
		if q != "" && !strings.Contains(strings.ToLower(sv.Name+" "+sv.Target+" "+sv.Type), q) {
			continue
		}
		filtered = append(filtered, sv)
	}
	items := pageSlice(filtered, limit, offset)
	writePage(w, items, len(filtered), limit, offset, nil)
}

// handleV1Rules 分页列出告警规则。
//
//	GET /api/v1/rules?limit=20&offset=0
func (s *Server) handleV1Rules(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		fail(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	limit, offset := pageParams(r, v1DefaultLimit, v1MaxLimit)
	all := s.st.Rules()
	items := pageSlice(all, limit, offset)
	writePage(w, items, len(all), limit, offset, nil)
}
