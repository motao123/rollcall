package web

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/motao123/rollcall/internal/backup"
	"github.com/motao123/rollcall/internal/backupjob"
	"github.com/motao123/rollcall/internal/offsite"
)

const offsiteSettingKey = "offsiteBackup"

// loadOffsiteConfig 读取已保存的异地备份配置；raw 为空时返回零值。
func (s *Server) loadOffsiteConfig() (offsite.Config, *offsite.Config, error) {
	raw := strings.TrimSpace(s.st.GetSetting(offsiteSettingKey))
	if raw == "" {
		return offsite.Config{}, nil, nil
	}
	var cfg offsite.Config
	if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
		return offsite.Config{}, nil, err
	}
	cfg.Normalize()
	cp := cfg
	return cfg, &cp, nil
}

// reloadOffsite 按当前 store 中的配置重建异地备份运行态目标。
// 配置备份恢复（ImportConfig）会整体替换设置项，恢复后必须调用它，
// 否则运行态仍指向被替换前的目标（甚至已删掉的配置）。
func (s *Server) reloadOffsite() {
	if s.autoBackup == nil {
		return
	}
	cfg, _, err := s.loadOffsiteConfig()
	if err != nil {
		log.Printf("恢复后异地备份配置损坏，已停用: %v", err)
		s.autoBackup.ConfigureOffsite(offsite.Config{}, nil)
		return
	}
	if !cfg.Enabled {
		s.autoBackup.ConfigureOffsite(cfg, nil)
		return
	}
	tgt, err := offsite.New(cfg)
	if err != nil {
		log.Printf("恢复后异地备份配置无效，已停用: %v", err)
		s.autoBackup.ConfigureOffsite(offsite.Config{}, nil)
		return
	}
	s.autoBackup.ConfigureOffsite(cfg, tgt)
}

func (s *Server) offsiteStatus() backupjob.OffsiteStatus {
	if s.autoBackup == nil {
		return backupjob.OffsiteStatus{}
	}
	return s.autoBackup.OffsiteStatus()
}

// handleBackupRemote 读取 / 保存异地备份配置。
//
//	GET /api/admin/backup/remote  → {config(脱敏), status, autoBackup}
//	PUT /api/admin/backup/remote  body: offsite.Config（脱敏占位符自动还原）
func (s *Server) handleBackupRemote(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		cfg, _, err := s.loadOffsiteConfig()
		resp := map[string]any{
			"config":     cfg.Redacted(),
			"status":     s.offsiteStatus(),
			"autoBackup": s.autoBackup != nil,
		}
		if err != nil {
			resp["warning"] = "已保存的异地备份配置损坏，已按空白处理：" + err.Error()
		}
		writeJSON(w, http.StatusOK, resp)

	case http.MethodPut:
		body := http.MaxBytesReader(w, r.Body, 16<<10)
		var in offsite.Config
		dec := json.NewDecoder(body)
		dec.DisallowUnknownFields()
		if err := dec.Decode(&in); err != nil {
			fail(w, http.StatusBadRequest, "bad json: "+err.Error())
			return
		}
		in.Normalize()
		// 与通知配置相同的串行化：读旧配置、还原脱敏占位符、落盘与生效必须原子。
		s.notifySaveMu.Lock()
		defer s.notifySaveMu.Unlock()
		_, old, _ := s.loadOffsiteConfig()
		in.MergeSecrets(old)
		if err := in.Validate(); err != nil {
			fail(w, http.StatusBadRequest, err.Error())
			return
		}
		if in.Enabled && s.autoBackup == nil {
			fail(w, http.StatusConflict, "自动备份未启用：请先通过 -backup-password-file 或 ROLLCALL_BACKUP_PASSWORD 配置备份密码并重启服务")
			return
		}
		raw, err := json.Marshal(&in)
		if err != nil {
			fail(w, http.StatusInternalServerError, "序列化失败")
			return
		}
		var tgt offsite.Target
		if in.Enabled {
			tgt, err = offsite.New(in)
			if err != nil {
				fail(w, http.StatusBadRequest, err.Error())
				return
			}
		}
		s.st.SetSetting(offsiteSettingKey, string(raw))
		if s.autoBackup != nil {
			s.autoBackup.ConfigureOffsite(in, tgt)
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"saved":  true,
			"config": in.Redacted(),
			"status": s.offsiteStatus(),
		})

	default:
		fail(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

// handleBackupRemoteTest 用表单当前值（无需先保存）测试远端可写性：
// 上传一个探针对象后立即删除，验证地址、凭据与写权限。
//
//	POST /api/admin/backup/remote/test  body: offsite.Config
func (s *Server) handleBackupRemoteTest(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		fail(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	body := http.MaxBytesReader(w, r.Body, 16<<10)
	var in offsite.Config
	dec := json.NewDecoder(body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		fail(w, http.StatusBadRequest, "bad json: "+err.Error())
		return
	}
	in.Normalize()
	// 测试不要求先启用自动备份，但必须提供完整凭据（Enabled 置真以触发必填校验）。
	in.Enabled = true
	_, old, _ := s.loadOffsiteConfig()
	// 还原占位符时按"已保存配置的目标地址"匹配；表单里改了地址则不复用旧凭据。
	// MergeSecrets 比较 in 与 old；先记下合并前的目标判断交给 MergeSecrets。
	in.MergeSecrets(old)
	if err := in.Validate(); err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	tgt, err := offsite.New(in)
	if err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	probe := "rollcall-probe-" + time.Now().Format("20060102-150405") + ".txt"
	if err := tgt.Put(ctx, probe, []byte("rollcall offsite connectivity probe")); err != nil {
		fail(w, http.StatusBadGateway, "连接测试失败: "+err.Error())
		return
	}
	// 探针清理失败不影响结论（只是可能留下一个几十字节的 txt）。
	_ = tgt.Delete(ctx, probe)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "kind": in.Kind})
}

// handleBackupRemoteRun 立即把最近一份本地自动备份上传到远端。
//
//	POST /api/admin/backup/remote/run
func (s *Server) handleBackupRemoteRun(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		fail(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if s.autoBackup == nil {
		fail(w, http.StatusConflict, "自动备份未启用")
		return
	}
	st, err := s.autoBackup.UploadLatestOffsite()
	if err != nil {
		switch {
		case errors.Is(err, backupjob.ErrOffsiteNotEnabled), errors.Is(err, backupjob.ErrNoLocalBackup):
			fail(w, http.StatusConflict, err.Error())
		default:
			fail(w, http.StatusBadGateway, "上传失败: "+err.Error())
		}
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "status": st})
}

// handleBackupRemoteList 列出远端可恢复的备份文件。
//
//	GET /api/admin/backup/remote/list
func (s *Server) handleBackupRemoteList(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		fail(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if s.autoBackup == nil {
		fail(w, http.StatusConflict, "自动备份未启用")
		return
	}
	objs, err := s.autoBackup.RemoteList()
	if err != nil {
		if errors.Is(err, backupjob.ErrOffsiteNotEnabled) {
			fail(w, http.StatusConflict, err.Error())
			return
		}
		fail(w, http.StatusBadGateway, "读取远端列表失败: "+err.Error())
		return
	}
	if objs == nil {
		objs = []offsite.Object{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": objs, "count": len(objs)})
}

// handleBackupRemoteRestore 从远端下载指定备份并恢复到本机。
// 下载后在内存中解密、校验通知配置，再走与本地导入完全相同的 applyRestore。
//
//	POST /api/admin/backup/remote/restore  body: {name, password, confirm}
func (s *Server) handleBackupRemoteRestore(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		fail(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if s.autoBackup == nil {
		fail(w, http.StatusConflict, "自动备份未启用")
		return
	}
	body := http.MaxBytesReader(w, r.Body, 8<<10)
	var in struct {
		Name     string `json:"name"`
		Password string `json:"password"`
		Confirm  bool   `json:"confirm"`
	}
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
	if !offsite.IsBackupName(strings.TrimSpace(in.Name)) {
		fail(w, http.StatusBadRequest, "备份文件名不合法")
		return
	}
	if !in.Confirm {
		fail(w, http.StatusBadRequest, "请确认从远端恢复会覆盖备份中包含的配置项")
		return
	}
	if in.Password == "" {
		fail(w, http.StatusBadRequest, "请输入备份密码")
		return
	}
	enc, err := s.autoBackup.RemoteGet(strings.TrimSpace(in.Name))
	if err != nil {
		if errors.Is(err, backupjob.ErrOffsiteNotEnabled) {
			fail(w, http.StatusConflict, err.Error())
			return
		}
		fail(w, http.StatusBadGateway, "下载远端备份失败: "+err.Error())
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
	resp["fromRemote"] = in.Name
	log.Printf("已从远端备份恢复配置: %s", in.Name)
	writeJSON(w, http.StatusOK, resp)
}
