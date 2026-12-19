package web

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/motao123/rollcall/internal/backup"
	"github.com/motao123/rollcall/internal/notify"
)

type backupRequest struct {
	Password string `json:"password"`
}

type restoreRequest struct {
	Password string `json:"password"`
	Data     string `json:"data"`
	Confirm  bool   `json:"confirm"`
}

// handleBackup 导出加密的配置备份。
func (s *Server) handleBackup(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		fail(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	var in backupRequest
	if !decodeAccountJSON(w, r, &in) {
		return
	}
	if len(in.Password) < 8 {
		fail(w, http.StatusBadRequest, "备份密码至少 8 个字符")
		return
	}
	raw, err := s.st.ExportConfig()
	if err != nil {
		fail(w, http.StatusInternalServerError, "导出配置失败: "+err.Error())
		return
	}
	enc, err := backup.Encrypt(raw, in.Password)
	if err != nil {
		fail(w, http.StatusInternalServerError, "加密备份失败: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"filename": "rollcall-backup-" + time.Now().Format("20060102-150405") + ".rcbk",
		"data":     base64.StdEncoding.EncodeToString(enc),
		"size":     len(enc),
		"checksum": backup.Checksum(enc),
	})
}

// handleRestore 导入加密配置备份。v3 起备份携带聚合监控历史：
// 存在 HistoryGz 时历史随配置一起**整体替换**（原始 24h 环形不在备份内，
// 恢复后随上报自愈）；v2 及更早的备份仍只覆盖配置。
func (s *Server) handleRestore(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		fail(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	body := http.MaxBytesReader(w, r.Body, 32<<20)
	var in restoreRequest
	dec := json.NewDecoder(body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		fail(w, http.StatusBadRequest, "bad json: "+err.Error())
		return
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		fail(w, http.StatusBadRequest, "请求包含多余内容")
		return
	}
	if !in.Confirm {
		fail(w, http.StatusBadRequest, "请确认导入会覆盖备份中包含的配置项")
		return
	}
	if in.Password == "" {
		fail(w, http.StatusBadRequest, "请输入备份密码")
		return
	}
	enc, err := base64.StdEncoding.DecodeString(strings.TrimSpace(in.Data))
	if err != nil || len(enc) == 0 {
		fail(w, http.StatusBadRequest, "备份数据不是有效的 base64")
		return
	}
	raw, err := backup.Decrypt(enc, in.Password)
	if err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	resp, err := s.applyRestore(raw)
	if err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

// applyRestore 校验并导入解密后的配置备份，返回成功响应体。
// 错误均属于「备份内容不合法/不可应用」，调用方按 400 返回。
// 本地导入与远端恢复共用这一条路径，保证两者的校验与告警/通知重载语义一致。
func (s *Server) applyRestore(raw []byte) (map[string]any, error) {
	// ★ 先校验备份里的通知配置，再落库。
	// 反过来做（先导入、失败只回 warning）会把一份非法的 notify 配置
	// 持久化下来：运行态仍是旧配置，重启时 notify.Parse 失败，通知直接静默停摆。
	// 历史快照的 schema 校验在 ImportConfig 内部最前面完成（同样先于任何落库）。
	var peek struct {
		Settings  map[string]string `json:"settings"`
		HistoryGz []byte            `json:"historyGz"`
	}
	if err := json.Unmarshal(raw, &peek); err == nil {
		if nv := strings.TrimSpace(peek.Settings["notify"]); nv != "" {
			nc, perr := notify.Parse(nv)
			if perr != nil {
				return nil, errors.New("备份中的通知配置无法解析，已拒绝导入: " + perr.Error())
			}
			if verr := nc.Validate(); verr != nil {
				return nil, errors.New("备份中的通知配置不合法，已拒绝导入: " + verr.Error())
			}
		}
	}
	if err := s.st.ImportConfig(raw); err != nil {
		return nil, err
	}
	// v3 备份还原成功时如实告知历史已被整体替换——管理员需要知道
	// 曲线现在来自备份时间点，原始 24h 环形会随上报在一天内重建。
	historyRestored := len(peek.HistoryGz) > 0
	// 设置里包含通知配置；导入后必须**先校验**再重新装载。
	// 校验失败不能静默：备份已经落库，运行态却还是旧配置，
	// 管理员会看到"导入成功"但通知行为没变（直到重启才在日志里发现）。
	warning := ""
	// 备份包含全部设置项（含异地备份配置），恢复后重建异地备份运行态。
	s.reloadOffsite()
	s.notifySaveMu.Lock()
	defer s.notifySaveMu.Unlock()
	if nc, err := notify.Parse(s.st.GetSetting("notify")); err != nil {
		log.Printf("导入后通知配置解析失败: %v", err)
		warning = "配置已导入，但通知配置无法解析，未生效: " + err.Error()
	} else if verr := nc.Validate(); verr != nil {
		log.Printf("导入后通知配置校验失败: %v", verr)
		warning = "配置已导入，但通知配置不合法，未生效: " + verr.Error()
	} else {
		s.applyNotifyConfig(nc)
	}

	resp := map[string]any{
		"ok":              true,
		"nodes":           len(s.st.Nodes()),
		"services":        len(s.st.Services()),
		"rules":           len(s.st.Rules()),
		"historyRestored": historyRestored,
	}
	if warning != "" {
		resp["warning"] = warning
	}
	return resp, nil
}
