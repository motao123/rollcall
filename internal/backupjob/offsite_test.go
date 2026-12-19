package backupjob

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/motao123/rollcall/internal/model"
	"github.com/motao123/rollcall/internal/offsite"
	"github.com/motao123/rollcall/internal/store"
)

// fakeTarget 是内存版异地目标，用于验证上传/清理/失败记录/远端恢复的数据流。
type fakeTarget struct {
	mu      sync.Mutex
	objs    map[string][]byte
	putErr  error
	getErr  error
	listErr error
	deleted []string
}

func newFakeTarget() *fakeTarget { return &fakeTarget{objs: map[string][]byte{}} }

func (f *fakeTarget) Kind() string { return offsite.KindS3 }

func (f *fakeTarget) Put(_ context.Context, name string, data []byte) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.putErr != nil {
		return f.putErr
	}
	f.objs[name] = append([]byte(nil), data...)
	return nil
}

func (f *fakeTarget) Get(_ context.Context, name string) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.getErr != nil {
		return nil, f.getErr
	}
	b, ok := f.objs[name]
	if !ok {
		return nil, errors.New("not found")
	}
	return append([]byte(nil), b...), nil
}

func (f *fakeTarget) Delete(_ context.Context, name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.deleted = append(f.deleted, name)
	delete(f.objs, name)
	return nil
}

func (f *fakeTarget) List(_ context.Context) ([]offsite.Object, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.listErr != nil {
		return nil, f.listErr
	}
	out := make([]offsite.Object, 0, len(f.objs))
	for n, b := range f.objs {
		out = append(out, offsite.Object{Name: n, Size: int64(len(b))})
	}
	return out, nil
}

func (f *fakeTarget) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.objs)
}

func newOffsiteTestManager(t *testing.T) (*Manager, *store.Store) {
	t.Helper()
	st := store.New(t.TempDir())
	st.UpsertNode(&model.Node{ID: "n1", Name: "节点一"})
	m, err := New(Config{
		Dir:      t.TempDir(),
		Interval: time.Hour,
		Keep:     5,
		Password: "offsite-test-password",
		Store:    st,
	})
	if err != nil {
		t.Fatalf("创建备份管理器失败: %v", err)
	}
	return m, st
}

func TestOffsiteUploadPruneAndRestore(t *testing.T) {
	m, _ := newOffsiteTestManager(t)
	fake := newFakeTarget()
	cfg := offsite.Config{Enabled: true, Kind: offsite.KindS3, Keep: 2}
	m.ConfigureOffsite(cfg, fake)

	// 连续三次自动备份（同一秒内会得到 -1 / -2 后缀），远端只保留最新 2 份
	var last Result
	for i := 0; i < 3; i++ {
		res, err := m.RunNow()
		if err != nil {
			t.Fatalf("第 %d 次备份失败: %v", i+1, err)
		}
		if !res.OffsiteUploaded || res.OffsiteError != "" {
			t.Fatalf("第 %d 次备份应成功上传异地: %+v", i+1, res)
		}
		last = res
		time.Sleep(2 * time.Millisecond)
	}
	if got := fake.count(); got != 2 {
		t.Fatalf("远端保留份数应为 2，实际 %d（%v）", got, fake.deleted)
	}
	// 被删除的必须是第一份（最旧）——验证同秒后缀排序不会误删最新文件
	m.mu.Lock()
	files, _ := m.listFiles()
	m.mu.Unlock()
	if len(files) != 3 {
		t.Fatalf("本地应保留 3 份自动备份，实际 %d", len(files))
	}
	for _, f := range files {
		fake.mu.Lock()
		_, ok := fake.objs[f.Name]
		fake.mu.Unlock()
		if f.Name == last.File && !ok {
			t.Fatalf("最新备份 %s 不应被远端清理删除", f.Name)
		}
	}

	// 状态记录
	osSt := m.OffsiteStatus()
	if !osSt.Enabled || osSt.Uploaded != 3 || osSt.LastFile != last.File || osSt.LastError != "" {
		t.Fatalf("异地备份状态异常: %+v", osSt)
	}
	if st := m.Status(); st.Offsite == nil || !st.Offsite.Enabled || st.Offsite.LastFile != last.File {
		t.Fatalf("Status 应携带异地备份状态: %+v", st.Offsite)
	}

	// 远端列表与下载
	objs, err := m.RemoteList()
	if err != nil || len(objs) != 2 {
		t.Fatalf("RemoteList 异常: %+v err=%v", objs, err)
	}
	if objs[0].Name != last.File {
		t.Fatalf("RemoteList 应按新→旧排序，首项 %s 期望 %s", objs[0].Name, last.File)
	}
	data, err := m.RemoteGet(last.File)
	if err != nil || len(data) == 0 {
		t.Fatalf("RemoteGet 失败: %v", err)
	}
	if _, err := m.RemoteGet("../etc/passwd"); err == nil {
		t.Fatal("非法文件名应被拒绝")
	}
	if _, err := m.RemoteGet("rollcall-auto-20261219-999999.rcbk"); err == nil {
		t.Fatal("不存在的远端备份应报错")
	}

	// 立即上传最近一份：不再产生新本地备份，只重复上传同一份
	stBefore := m.OffsiteStatus()
	stAfter, err := m.UploadLatestOffsite()
	if err != nil || stAfter.Uploaded != stBefore.Uploaded+1 {
		t.Fatalf("UploadLatestOffsite 异常: %+v err=%v", stAfter, err)
	}
	if fake.count() != 2 {
		t.Fatalf("重复上传不应突破保留份数: %d", fake.count())
	}
}

func TestOffsiteFailureRecordedWithoutFailingLocalBackup(t *testing.T) {
	m, _ := newOffsiteTestManager(t)
	fake := newFakeTarget()
	m.ConfigureOffsite(offsite.Config{Enabled: true, Kind: offsite.KindS3, Keep: 2}, fake)

	fake.mu.Lock()
	fake.putErr = errors.New("HTTP 503 ServiceUnavailable")
	fake.mu.Unlock()

	res, err := m.RunNow()
	if err != nil {
		t.Fatalf("异地失败不应让本地备份报错: %v", err)
	}
	if res.File == "" || res.OffsiteUploaded || res.OffsiteError == "" {
		t.Fatalf("结果应标明本地成功、异地失败: %+v", res)
	}
	m.mu.Lock()
	files, _ := m.listFiles()
	m.mu.Unlock()
	if len(files) != 1 {
		t.Fatalf("本地备份应已落盘，实际 %d 份", len(files))
	}
	st := m.OffsiteStatus()
	if st.LastError == "" || st.Failures != 1 || st.Uploaded != 0 {
		t.Fatalf("失败状态记录异常: %+v", st)
	}
	if full := m.Status(); full.Offsite == nil || full.Offsite.LastError == "" {
		t.Fatalf("Status 应带上异地错误供自检告警读取: %+v", full.Offsite)
	}

	// 上传恢复成功后 LastError 应清空，否则自检告警永远不会恢复
	fake.mu.Lock()
	fake.putErr = nil
	fake.mu.Unlock()
	if _, err := m.UploadLatestOffsite(); err != nil {
		t.Fatalf("恢复上传失败: %v", err)
	}
	if st := m.OffsiteStatus(); st.LastError != "" || st.Uploaded != 1 {
		t.Fatalf("成功后应清空错误: %+v", st)
	}

	// 关闭异地备份：错误清空、Enabled=false
	m.ConfigureOffsite(offsite.Config{Enabled: false}, nil)
	if st := m.OffsiteStatus(); st.Enabled || st.LastError != "" {
		t.Fatalf("关闭后状态异常: %+v", st)
	}
	if _, err := m.UploadLatestOffsite(); !errors.Is(err, ErrOffsiteNotEnabled) {
		t.Fatalf("未启用时应返回 ErrOffsiteNotEnabled，实际 %v", err)
	}
	if _, err := m.RemoteList(); !errors.Is(err, ErrOffsiteNotEnabled) {
		t.Fatalf("未启用时列目录应返回 ErrOffsiteNotEnabled，实际 %v", err)
	}
}

func TestBackupNameKeyOrdering(t *testing.T) {
	objs := []offsite.Object{
		{Name: "rollcall-auto-20261219-120000.rcbk"},
		{Name: "rollcall-auto-20261219-120000-10.rcbk"},
		{Name: "rollcall-auto-20261219-120000-2.rcbk"},
		{Name: "rollcall-auto-20261219-120001.rcbk"},
		{Name: "rollcall-auto-20261218-235959.rcbk"},
	}
	sortObjectsNewestFirst(objs)
	want := []string{
		"rollcall-auto-20261219-120001.rcbk",
		"rollcall-auto-20261219-120000-10.rcbk",
		"rollcall-auto-20261219-120000-2.rcbk",
		"rollcall-auto-20261219-120000.rcbk",
		"rollcall-auto-20261218-235959.rcbk",
	}
	for i, w := range want {
		if objs[i].Name != w {
			t.Fatalf("排序第 %d 项 = %s，期望 %s（全部: %v）", i, objs[i].Name, w, names(objs))
		}
	}
}

func names(objs []offsite.Object) []string {
	out := make([]string, len(objs))
	for i, o := range objs {
		out[i] = o.Name
	}
	return out
}
