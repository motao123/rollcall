package web

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/motao123/rollcall/internal/store"
)

// handleV1AlertsArchive 分页查询告警历史归档。
//
//	GET /api/v1/alerts/archive?from=<unix>&to=<unix>&limit=50&offset=0
//
// 归档文件保存的是已恢复告警的最终快照（含确认时间与备注），按开始时间倒序。
// 内存里的最近 500 条仍走 /api/v1/alerts；两者在时间窗口上可能重叠，归档
// 不是"唯一真相"，而是超过内存上限后仍可追溯的补充历史。
func (s *Server) handleV1AlertsArchive(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		fail(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	limit, offset := pageParams(r, 50, 200)
	q := r.URL.Query()
	from, _ := strconv.ParseInt(q.Get("from"), 10, 64)
	to, _ := strconv.ParseInt(q.Get("to"), 10, 64)
	if from < 0 {
		from = 0
	}
	if to < 0 {
		to = 0
	}
	items, total, err := s.st.AlertArchivePage(store.AlertArchiveQuery{
		From: from, To: to, Limit: limit, Offset: offset,
	})
	if err != nil {
		fail(w, http.StatusInternalServerError, "读取告警归档失败: "+err.Error())
		return
	}
	writePage(w, items, total, limit, offset, nil)
}

// handleAdminAlertByID 处理告警资源上的动作。
//
//	POST /api/admin/alerts/{id}/ack  body: {"note":"可选备注"}
//
// 确认只抑制重复提醒与未确认升级，不把告警置为已恢复：指标回落时仍由引擎
// 正常关闭并发送恢复通知。已恢复的告警返回 409（不需要确认）。
func (s *Server) handleAdminAlertByID(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/api/admin/alerts/")
	if rest == "" || rest == r.URL.Path {
		fail(w, http.StatusBadRequest, "missing alert id")
		return
	}
	id, action, _ := strings.Cut(rest, "/")
	if action != "ack" {
		fail(w, http.StatusNotFound, "unknown alert action")
		return
	}
	if r.Method != http.MethodPost {
		fail(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	var in struct {
		Note string `json:"note"`
	}
	body := http.MaxBytesReader(w, r.Body, 4<<10)
	dec := json.NewDecoder(body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil && !errors.Is(err, io.EOF) {
		fail(w, http.StatusBadRequest, "bad json: "+err.Error())
		return
	}
	a, err := s.st.AckAlert(id, in.Note)
	if err != nil {
		switch {
		case errors.Is(err, store.ErrAlertNotFound):
			fail(w, http.StatusNotFound, err.Error())
		case errors.Is(err, store.ErrAlertResolved):
			fail(w, http.StatusConflict, err.Error())
		default:
			fail(w, http.StatusInternalServerError, err.Error())
		}
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "alert": a})
}
