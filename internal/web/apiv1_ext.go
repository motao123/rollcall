package web

import (
	"net/http"
	"strings"
)

// 本文件把剩余只读 legacy 接口（总览 / 趋势 / 实时 / 资产 / 续费 / 对比 /
// 服务对比 / 节点详情与序列）纳入 /api/v1。
//
// 约定与既有 v1 一致：
//   - 列表类资源统一返回分页信封 {items,total,limit,offset,hasMore}，
//     可带接口专属的附加字段（rev / summary / monthlyTotal 等）；
//   - 聚合类与单资源（总览、趋势、节点详情、节点序列）返回与 legacy 同构的对象；
//   - 数据一律来自 legacy 处理器抽取出的同一份构造函数，保证两条路由的数字一致；
//   - legacy 路由原样保留（面板前端、README 示例与外部脚本仍在用），不改变形状。

// handleV1Overview 返回机群总览（与 /api/overview 同构）。
//
//	GET /api/v1/overview
func (s *Server) handleV1Overview(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		fail(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	writeJSON(w, http.StatusOK, s.buildOverview())
}

// handleV1OverviewTrend 返回机群趋势与资源 Top N（与 /api/overview/trend 同构）。
//
//	GET /api/v1/overview/trend?range=24h|7d
func (s *Server) handleV1OverviewTrend(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		fail(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	payload, ok := s.buildOverviewTrend(r.URL.Query().Get("range"))
	if !ok {
		fail(w, http.StatusBadRequest, "未知的时间范围")
		return
	}
	writeJSON(w, http.StatusOK, payload)
}

// handleV1Live 分页列出全部节点的轻量当前态（附 rev 版本号）。
//
//	GET /api/v1/live?limit=20&offset=0&group=&q=
func (s *Server) handleV1Live(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		fail(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	limit, offset := pageParams(r, v1DefaultLimit, v1MaxLimit)
	q := r.URL.Query()
	group := strings.TrimSpace(q.Get("group"))
	kw := strings.ToLower(strings.TrimSpace(q.Get("q")))
	all := s.buildLiveNodes()
	filtered := make([]liveNode, 0, len(all))
	for _, n := range all {
		if group != "" && n.Group != group {
			continue
		}
		if kw != "" && !strings.Contains(strings.ToLower(n.Name+" "+n.ID+" "+n.Group), kw) {
			continue
		}
		filtered = append(filtered, n)
	}
	items := pageSlice(filtered, limit, offset)
	writePage(w, items, len(filtered), limit, offset, map[string]any{
		"rev": s.events.Revision(),
	})
}

// handleV1Assets 分页列出资产台账（附全部资产的月成本与剩余价值合计）。
//
//	GET /api/v1/assets?limit=20&offset=0
//
// monthlyTotal / remainingTotal 与 legacy /api/assets 同口径，始终是全部资产的
// 合计，不随分页变化。
func (s *Server) handleV1Assets(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		fail(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	limit, offset := pageParams(r, v1DefaultLimit, v1MaxLimit)
	rows, monthSum, remainingSum := s.buildAssetRows()
	items := pageSlice(rows, limit, offset)
	writePage(w, items, len(rows), limit, offset, map[string]any{
		"monthlyTotal":   monthSum,
		"remainingTotal": remainingSum,
	})
}

// handleV1Renewals 分页列出续费记录（带节点名，可按 nodeId 过滤）。
//
//	GET /api/v1/renewals?limit=20&offset=0&nodeId=
func (s *Server) handleV1Renewals(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		fail(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	limit, offset := pageParams(r, v1DefaultLimit, v1MaxLimit)
	all := s.renewalViews(strings.TrimSpace(r.URL.Query().Get("nodeId")))
	items := pageSlice(all, limit, offset)
	writePage(w, items, len(all), limit, offset, nil)
}

// handleV1Compare 分页返回跨节点对比（附按过滤后全部节点计算的 summary）。
//
//	GET /api/v1/compare?limit=20&offset=0&nodeIds=a,b&group=&favorite=1
func (s *Server) handleV1Compare(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		fail(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	limit, offset := pageParams(r, v1DefaultLimit, v1MaxLimit)
	rows, sum := s.buildCompare(compareQueryFrom(r))
	items := pageSlice(rows, limit, offset)
	writePage(w, items, len(rows), limit, offset, map[string]any{"summary": sum})
}

// handleV1ServicesCompare 分页返回按主机聚合的同目标对比（附 vantage/note 与计数）。
//
//	GET /api/v1/services/compare?limit=20&offset=0
func (s *Server) handleV1ServiceCompare(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		fail(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	limit, offset := pageParams(r, v1DefaultLimit, v1MaxLimit)
	resp := s.buildServiceCompare()
	items := pageSlice(resp.Groups, limit, offset)
	writePage(w, items, len(resp.Groups), limit, offset, map[string]any{
		"vantage":   resp.Vantage,
		"note":      resp.Note,
		"singles":   resp.Singles,
		"ungrouped": resp.Ungrouped,
	})
}

// handleV1NodeDetail 处理 /api/v1/nodes/{id} 与 /api/v1/nodes/{id}/series。
// 路由表以子树 /api/v1/nodes/ 登记（与 legacy /api/nodes/ 同构）。
func (s *Server) handleV1NodeDetail(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		fail(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	rest := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/v1/nodes/"), "/")
	if rest == "" {
		fail(w, http.StatusNotFound, "node not found")
		return
	}
	parts := strings.Split(rest, "/")
	n, ok := s.st.Node(parts[0])
	if !ok {
		fail(w, http.StatusNotFound, "node not found")
		return
	}
	switch {
	case len(parts) == 1:
		writeJSON(w, http.StatusOK, s.nodeDetailPayload(n))
	case len(parts) == 2 && parts[1] == "series":
		rng := r.URL.Query().Get("range")
		if rng == "" {
			rng = "1h"
		}
		payload, ok := s.nodeSeriesPayload(n, rng)
		if !ok {
			fail(w, http.StatusBadRequest, "unknown range: "+rng)
			return
		}
		writeJSON(w, http.StatusOK, payload)
	default:
		fail(w, http.StatusNotFound, "node not found")
	}
}
