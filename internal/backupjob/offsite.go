package backupjob

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/motao123/rollcall/internal/atomicfile"
	"github.com/motao123/rollcall/internal/offsite"
)

const offsiteTimeout = 120 * time.Second

// 异地备份的可区分错误：web 层据此返回 409（前置条件不满足）或 502（远端失败）。
var (
	ErrOffsiteNotEnabled = errors.New("异地备份未启用")
	ErrNoLocalBackup     = errors.New("还没有本地自动备份，请先执行一次自动备份")
)

// ConfigureOffsite 热更新异地备份目标（传 Enabled=false 或 nil 目标即关闭）。
// 运行态目标与配置由外部（web 设置接口）按保存后的配置构造。
func (m *Manager) ConfigureOffsite(cfg offsite.Config, target offsite.Target) {
	if !cfg.Enabled || target == nil {
		target = nil
	}
	m.offMu.Lock()
	m.offCfg = cfg
	m.offTarget = target
	m.offStatus.Enabled = target != nil
	m.offStatus.Kind = cfg.Kind
	m.offStatus.Keep = cfg.Keep
	if target == nil {
		// 关闭后不再保留"上次失败"错误，避免自检告警因历史错误永远不恢复。
		m.offStatus.LastError = ""
	}
	m.offMu.Unlock()
	m.saveOffsiteStatus()
}

// OffsiteStatus 返回异地备份状态副本。
func (m *Manager) OffsiteStatus() OffsiteStatus {
	m.offMu.RLock()
	defer m.offMu.RUnlock()
	return m.offStatus
}

// uploadOffsite 上传一份备份并按 Keep 清理远端旧文件。
// 未配置目标返回 (false, nil)；上传失败返回 (false, err)；
// 远端清理失败只记日志，不影响本次上传成功的语义。
func (m *Manager) uploadOffsite(name string, data []byte) (bool, error) {
	m.offMu.RLock()
	tgt := m.offTarget
	keep := m.offCfg.Keep
	m.offMu.RUnlock()
	if tgt == nil {
		return false, nil
	}
	if keep <= 0 {
		keep = 14
	}
	ctx, cancel := context.WithTimeout(context.Background(), offsiteTimeout)
	defer cancel()
	if err := tgt.Put(ctx, name, data); err != nil {
		m.recordOffsite(name, int64(len(data)), err)
		return false, err
	}
	// 保留策略：按「时间戳 + 同秒序号」从新到旧排序，超出 keep 的删除。
	// 不能直接按文件名字符串排序："-1.rcbk" 里的 '-' 小于 '.'，同一秒的
	// 手工多次备份会排到无后缀的文件之前，把最新一份误判成最旧。
	if objs, lerr := tgt.List(ctx); lerr != nil {
		log.Printf("列出远端备份失败（本次跳过远端保留清理）: %v", lerr)
	} else {
		sortObjectsNewestFirst(objs)
		for i := keep; i < len(objs); i++ {
			if derr := tgt.Delete(ctx, objs[i].Name); derr != nil {
				log.Printf("删除远端旧备份 %s 失败: %v", objs[i].Name, derr)
			}
		}
	}
	m.recordOffsite(name, int64(len(data)), nil)
	return true, nil
}

func (m *Manager) recordOffsite(name string, size int64, err error) {
	m.offMu.Lock()
	if err != nil {
		m.offStatus.Failures++
		m.offStatus.LastError = err.Error()
	} else {
		m.offStatus.Uploaded++
		m.offStatus.LastAt = time.Now().Unix()
		m.offStatus.LastFile = name
		m.offStatus.LastSize = size
		m.offStatus.LastError = ""
	}
	m.offMu.Unlock()
	m.saveOffsiteStatus()
}

func (m *Manager) saveOffsiteStatus() {
	m.offMu.RLock()
	st := m.offStatus
	m.offMu.RUnlock()
	b, err := json.Marshal(st)
	if err != nil {
		log.Printf("编码异地备份状态失败: %v", err)
		return
	}
	if err := atomicfile.Write(m.offStatusPath+".tmp", m.offStatusPath, append(b, '\n'), 0o600); err != nil {
		log.Printf("写入异地备份状态失败: %v", err)
	}
}

func (m *Manager) loadOffsiteStatus() {
	b, err := os.ReadFile(m.offStatusPath)
	if errors.Is(err, os.ErrNotExist) {
		return
	}
	if err != nil {
		log.Printf("读取异地备份状态失败: %v", err)
		return
	}
	var st OffsiteStatus
	if err := json.Unmarshal(b, &st); err != nil {
		log.Printf("异地备份状态文件损坏，已忽略: %v", err)
		return
	}
	// 持久化文件里只恢复计数/最近结果；Enabled 由启动时加载的配置重新设置。
	st.Enabled = false
	m.offMu.Lock()
	m.offStatus = st
	m.offMu.Unlock()
}

// UploadLatestOffsite 立即把最近一份本地自动备份上传到远端。
func (m *Manager) UploadLatestOffsite() (OffsiteStatus, error) {
	m.offMu.RLock()
	tgt := m.offTarget
	m.offMu.RUnlock()
	if tgt == nil {
		return m.OffsiteStatus(), ErrOffsiteNotEnabled
	}
	files, err := m.listFiles()
	if err != nil {
		return m.OffsiteStatus(), fmt.Errorf("列出本地备份失败: %w", err)
	}
	if len(files) == 0 {
		return m.OffsiteStatus(), ErrNoLocalBackup
	}
	name := files[0].Name
	data, err := os.ReadFile(filepath.Join(m.cfg.Dir, name))
	if err != nil {
		return m.OffsiteStatus(), fmt.Errorf("读取本地备份失败: %w", err)
	}
	if len(data) > offsite.MaxObjectBytes {
		return m.OffsiteStatus(), fmt.Errorf("备份文件超过 %d MB 上限", offsite.MaxObjectBytes>>20)
	}
	if uploaded, err := m.uploadOffsite(name, data); err != nil {
		return m.OffsiteStatus(), err
	} else if !uploaded {
		return m.OffsiteStatus(), ErrOffsiteNotEnabled
	}
	return m.OffsiteStatus(), nil
}

// RemoteList 列出远端备份（按名称倒序）。
func (m *Manager) RemoteList() ([]offsite.Object, error) {
	m.offMu.RLock()
	tgt := m.offTarget
	m.offMu.RUnlock()
	if tgt == nil {
		return nil, ErrOffsiteNotEnabled
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	objs, err := tgt.List(ctx)
	if err != nil {
		return nil, err
	}
	sortObjectsNewestFirst(objs)
	return objs, nil
}

// backupNameKey 把自动备份文件名解析为 (时间戳, 同秒序号)。
// 文件名形如 rollcall-auto-YYYYMMDD-HHMMSS.rcbk 或 ...-HHMMSS-N.rcbk（N=1..）。
func backupNameKey(name string) (string, int) {
	core := strings.TrimSuffix(strings.TrimPrefix(name, "rollcall-auto-"), ".rcbk")
	if len(core) < 15 {
		return core, 0
	}
	ts := core[:15]
	rest := core[15:]
	if strings.HasPrefix(rest, "-") {
		n := 0
		for _, c := range rest[1:] {
			if c < '0' || c > '9' {
				break
			}
			n = n*10 + int(c-'0')
		}
		return ts, n
	}
	return ts, 0
}

// sortObjectsNewestFirst 按时间戳与同秒序号从新到旧排序。
func sortObjectsNewestFirst(objs []offsite.Object) {
	sort.Slice(objs, func(i, j int) bool {
		ti, ni := backupNameKey(objs[i].Name)
		tj, nj := backupNameKey(objs[j].Name)
		if ti != tj {
			return ti > tj
		}
		return ni > nj
	})
}

// RemoteGet 下载指定的远端备份文件（文件名必须符合自动备份命名白名单）。
func (m *Manager) RemoteGet(name string) ([]byte, error) {
	if !offsite.IsBackupName(name) {
		return nil, errors.New("非法的远端备份文件名")
	}
	m.offMu.RLock()
	tgt := m.offTarget
	m.offMu.RUnlock()
	if tgt == nil {
		return nil, ErrOffsiteNotEnabled
	}
	ctx, cancel := context.WithTimeout(context.Background(), offsiteTimeout)
	defer cancel()
	return tgt.Get(ctx, name)
}
