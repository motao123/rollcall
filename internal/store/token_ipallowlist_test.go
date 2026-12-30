package store

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/motao123/rollcall/internal/model"
)

// ipTestFindToken 从 APITokens 视图里按 ID 找令牌；找不到直接失败。
func ipTestFindToken(t *testing.T, st *Store, id string) *model.APIToken {
	t.Helper()
	for _, tok := range st.APITokens() {
		if tok.ID == id {
			return tok
		}
	}
	t.Fatalf("令牌 %s 不在列表中", id)
	return nil
}

// TestMatchAPITokenIPAllowlist 覆盖白名单允许/拒绝的全部分支：
// 空列表/无配置保持旧行为，非空时来源必须可解析且命中单 IP 或 CIDR。
func TestMatchAPITokenIPAllowlist(t *testing.T) {
	st := New(t.TempDir())
	add := func(id, hash string, allow []string) {
		st.AddAPIToken(&model.APIToken{
			ID: id, Name: id, Hash: hash, Scopes: []string{"read"}, IPAllowlist: allow,
		})
	}
	add("v4-single", "hash-v4-single", []string{"203.0.113.7/32"})
	add("v4-cidr", "hash-v4-cidr", []string{"10.0.0.0/8"})
	add("v6-single", "hash-v6-single", []string{"2001:db8::1/128"})
	add("v6-cidr", "hash-v6-cidr", []string{"2001:db8::/32"})
	add("unlimited-nil", "hash-unlimited-nil", nil)
	add("unlimited-empty", "hash-unlimited-empty", []string{})
	add("require-parse", "hash-require-parse", []string{"0.0.0.0/0", "::/0"})
	add("broken-entry", "hash-broken-entry", []string{"not-a-cidr"})

	now := int64(1_700_000_000)
	cases := []struct {
		name string
		id   string
		hash string
		ip   string
		want bool
	}{
		{"IPv4 单 IP 命中", "v4-single", "hash-v4-single", "203.0.113.7", true},
		{"IPv4 单 IP 不命中", "v4-single", "hash-v4-single", "203.0.113.8", false},
		{"IPv4 单 IP 不匹配 IPv4-mapped", "v4-single", "hash-v4-single", "::ffff:203.0.113.7", false},
		{"IPv4 CIDR 命中", "v4-cidr", "hash-v4-cidr", "10.20.30.40", true},
		{"IPv4 CIDR 不命中", "v4-cidr", "hash-v4-cidr", "11.0.0.1", false},
		{"空来源在有白名单时拒绝", "v4-cidr", "hash-v4-cidr", "", false},
		{"IPv6 单 IP 命中", "v6-single", "hash-v6-single", "2001:db8::1", true},
		{"IPv6 单 IP 不命中", "v6-single", "hash-v6-single", "2001:db8::2", false},
		{"IPv6 CIDR 命中", "v6-cidr", "hash-v6-cidr", "2001:db8:abcd::1", true},
		{"IPv6 CIDR 不命中", "v6-cidr", "hash-v6-cidr", "2001:db9::1", false},
		{"无配置保持不限来源", "unlimited-nil", "hash-unlimited-nil", "198.51.100.9", true},
		{"无配置不解析来源（旧行为）", "unlimited-nil", "hash-unlimited-nil", "not-an-ip", true},
		{"空列表保持不限来源", "unlimited-empty", "hash-unlimited-empty", "not-an-ip", true},
		{"0.0.0.0/0 命中 IPv4", "require-parse", "hash-require-parse", "203.0.113.7", true},
		{"::/0 命中 IPv6", "require-parse", "hash-require-parse", "2001:db8::1", true},
		{"白名单存在时来源必须可解析", "require-parse", "hash-require-parse", "not-an-ip", false},
		{"带端口来源无法解析", "require-parse", "hash-require-parse", "203.0.113.7:80", false},
		{"带 zone 来源拒绝", "require-parse", "hash-require-parse", "fe80::1%eth0", false},
		{"非法条目 fail closed", "broken-entry", "hash-broken-entry", "203.0.113.7", false},
		{"非法条目不能靠同名文本命中", "broken-entry", "hash-broken-entry", "not-a-cidr", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := st.MatchAPIToken(tc.hash, now, tc.ip)
			if ok != tc.want {
				t.Fatalf("MatchAPIToken(%s, %q) = (%v, %v), want ok=%v", tc.hash, tc.ip, got, ok, tc.want)
			}
			if tc.want {
				if got == nil || got.ID != tc.id {
					t.Fatalf("命中令牌应为 %s，实际 %+v", tc.id, got)
				}
			} else if got != nil {
				t.Fatalf("拒绝时不应返回令牌，实际 %+v", got)
			}
		})
	}

	// 错误摘要不会因来源命中而放行（既有行为）。
	if _, ok := st.MatchAPIToken("wrong-hash", now, "10.20.30.40"); ok {
		t.Fatal("错误摘要不应命中")
	}
}

// TestMatchAPITokenIPAllowlistRejectKeepsLastUsed 证明来源校验发生在更新
// LastUsedAt/LastUsedIP 之前：不匹配或无法解析的请求绝不更新最近使用状态，
// 即使已超过「每分钟最多落盘一次」的更新窗口。
func TestMatchAPITokenIPAllowlistRejectKeepsLastUsed(t *testing.T) {
	st := New(t.TempDir())
	st.AddAPIToken(&model.APIToken{
		ID: "tk-ip", Name: "ip", Hash: "hash-ip", Scopes: []string{"read"},
		IPAllowlist: []string{"203.0.113.7/32"},
	})
	tok := ipTestFindToken(t, st, "tk-ip")
	if tok.LastUsedAt != 0 || tok.LastUsedIP != "" {
		t.Fatalf("初始使用状态应为空，实际 at=%d ip=%q", tok.LastUsedAt, tok.LastUsedIP)
	}

	now := int64(1_700_000_000)
	// 从未成功使用过：先来两次被拒绝的来源，LastUsed 必须保持为空。
	for _, ip := range []string{"198.51.100.9", "not-an-ip"} {
		if got, ok := st.MatchAPIToken("hash-ip", now, ip); ok || got != nil {
			t.Fatalf("来源 %q 应被拒绝，实际 (%v, %v)", ip, got, ok)
		}
	}
	tok = ipTestFindToken(t, st, "tk-ip")
	if tok.LastUsedAt != 0 || tok.LastUsedIP != "" {
		t.Fatalf("被拒绝的请求不应更新 LastUsed，实际 at=%d ip=%q", tok.LastUsedAt, tok.LastUsedIP)
	}

	// 白名单来源成功使用：更新为本次来源。
	if got, ok := st.MatchAPIToken("hash-ip", now, "203.0.113.7"); !ok || got == nil {
		t.Fatalf("白名单来源应放行，实际 (%v, %v)", got, ok)
	}
	tok = ipTestFindToken(t, st, "tk-ip")
	if tok.LastUsedAt != now || tok.LastUsedIP != "203.0.113.7" {
		t.Fatalf("成功使用应更新 LastUsed，实际 at=%d ip=%q", tok.LastUsedAt, tok.LastUsedIP)
	}

	// 已过更新窗口（+120s）但从非白名单来源访问：不得更新。
	if got, ok := st.MatchAPIToken("hash-ip", now+120, "198.51.100.9"); ok || got != nil {
		t.Fatalf("非白名单来源应被拒绝，实际 (%v, %v)", got, ok)
	}
	if got, ok := st.MatchAPIToken("hash-ip", now+120, "203.0.113.7:80"); ok || got != nil {
		t.Fatalf("带端口来源应被拒绝，实际 (%v, %v)", got, ok)
	}
	tok = ipTestFindToken(t, st, "tk-ip")
	if tok.LastUsedAt != now || tok.LastUsedIP != "203.0.113.7" {
		t.Fatalf("被拒绝的请求不应改写 LastUsed，实际 at=%d ip=%q", tok.LastUsedAt, tok.LastUsedIP)
	}

	// 窗口过后白名单来源再次成功：正常刷新。
	if got, ok := st.MatchAPIToken("hash-ip", now+120, "203.0.113.7"); !ok || got == nil {
		t.Fatalf("白名单来源应再次放行，实际 (%v, %v)", got, ok)
	}
	tok = ipTestFindToken(t, st, "tk-ip")
	if tok.LastUsedAt != now+120 || tok.LastUsedIP != "203.0.113.7" {
		t.Fatalf("成功使用应刷新 LastUsed，实际 at=%d ip=%q", tok.LastUsedAt, tok.LastUsedIP)
	}
}

// TestMatchAPITokenIPAllowlistKeepsOldSemantics：过期与路径限定不因新增
// 白名单而改变。路径限定由 web 层 matchAPIToken 判断，store 层不做路径匹配；
// 过期令牌即便来源命中白名单也拒绝，且不更新 LastUsed。
func TestMatchAPITokenIPAllowlistKeepsOldSemantics(t *testing.T) {
	st := New(t.TempDir())
	now := int64(1_700_000_000)

	st.AddAPIToken(&model.APIToken{
		ID: "tk-path", Name: "path", Hash: "hash-path", Scopes: []string{"read"},
		Paths: []string{"/api/overview"}, IPAllowlist: []string{"203.0.113.7/32"},
	})
	got, ok := st.MatchAPIToken("hash-path", now, "203.0.113.7")
	if !ok || got == nil {
		t.Fatalf("路径限定的令牌在 store 层仍应按摘要与来源匹配，实际 (%v, %v)", got, ok)
	}
	if !reflect.DeepEqual(got.Paths, []string{"/api/overview"}) {
		t.Fatalf("路径限定应原样保留，实际 %v", got.Paths)
	}

	st.AddAPIToken(&model.APIToken{
		ID: "tk-expired", Name: "expired", Hash: "hash-expired", Scopes: []string{"read"},
		IPAllowlist: []string{"203.0.113.7/32"}, ExpiresAt: now - 1,
	})
	if got, ok := st.MatchAPIToken("hash-expired", now, "203.0.113.7"); ok || got != nil {
		t.Fatalf("过期令牌应拒绝（即使来源命中白名单），实际 (%v, %v)", got, ok)
	}
	expired := ipTestFindToken(t, st, "tk-expired")
	if expired.LastUsedAt != 0 || expired.LastUsedIP != "" {
		t.Fatalf("过期令牌不应更新 LastUsed，实际 at=%d ip=%q", expired.LastUsedAt, expired.LastUsedIP)
	}

	// 不带白名单的过期令牌保持旧行为。
	st.AddAPIToken(&model.APIToken{
		ID: "tk-expired-open", Name: "expired-open", Hash: "hash-expired-open",
		Scopes: []string{"read"}, ExpiresAt: now - 1,
	})
	if got, ok := st.MatchAPIToken("hash-expired-open", now, "203.0.113.7"); ok || got != nil {
		t.Fatalf("旧式过期令牌应拒绝，实际 (%v, %v)", got, ok)
	}
}

// TestAPITokenIPAllowlistDeepCopy 验证入参、列表视图、匹配返回值三处都是
// 独立切片：任何一处被调用方修改都不能放宽存储内的白名单。
func TestAPITokenIPAllowlistDeepCopy(t *testing.T) {
	st := New(t.TempDir())
	allow := []string{"203.0.113.7/32", "2001:db8::/32"}
	st.AddAPIToken(&model.APIToken{
		ID: "tk-copy", Name: "copy", Hash: "hash-copy", Scopes: []string{"read"}, IPAllowlist: allow,
	})
	// 1) 修改 AddAPIToken 的入参切片。
	allow[0] = "0.0.0.0/0"
	if _, ok := st.MatchAPIToken("hash-copy", 1000, "198.51.100.9"); ok {
		t.Fatal("修改入参切片不应放宽存储内的白名单")
	}
	list := st.APITokens()
	if len(list) != 1 {
		t.Fatalf("应只有 1 个令牌，实际 %d", len(list))
	}
	if !reflect.DeepEqual(list[0].IPAllowlist, []string{"203.0.113.7/32", "2001:db8::/32"}) {
		t.Fatalf("列表视图应保留原始白名单，实际 %v", list[0].IPAllowlist)
	}
	// 2) 修改 APITokens 返回的切片。
	list[0].IPAllowlist[0] = "0.0.0.0/0"
	if got := ipTestFindToken(t, st, "tk-copy").IPAllowlist; !reflect.DeepEqual(got, []string{"203.0.113.7/32", "2001:db8::/32"}) {
		t.Fatalf("修改列表视图不应影响存储，实际 %v", got)
	}
	// 3) 修改 MatchAPIToken 返回的切片。
	got, ok := st.MatchAPIToken("hash-copy", 1000, "203.0.113.7")
	if !ok || got == nil {
		t.Fatalf("白名单来源应放行，实际 (%v, %v)", got, ok)
	}
	got.IPAllowlist[0] = "0.0.0.0/0"
	if _, ok := st.MatchAPIToken("hash-copy", 2000, "198.51.100.9"); ok {
		t.Fatal("修改匹配返回值不应放宽存储内的白名单")
	}
	if got := ipTestFindToken(t, st, "tk-copy").IPAllowlist; !reflect.DeepEqual(got, []string{"203.0.113.7/32", "2001:db8::/32"}) {
		t.Fatalf("修改匹配返回值不应影响存储，实际 %v", got)
	}
}

// TestAPITokenIPAllowlistPersistsAndLegacySnapshotLoads 覆盖：
//   - Save 快照写入规范化后的 ipAllowlist 并能被新 Store 加载；
//   - 没有 ipAllowlist 字段的旧快照可正常加载，且旧令牌视为不限来源。
func TestAPITokenIPAllowlistPersistsAndLegacySnapshotLoads(t *testing.T) {
	dir := t.TempDir()
	st := New(dir)
	want := []string{"203.0.113.7/32", "10.0.0.0/8", "2001:db8::/32"}
	allow := append([]string(nil), want...)
	st.AddAPIToken(&model.APIToken{
		ID: "tk-persist", Name: "persist", Hash: "hash-persist",
		Scopes: []string{"read"}, IPAllowlist: allow,
	})
	allow[0] = "0.0.0.0/0"
	if err := st.Save(); err != nil {
		t.Fatalf("Save: %v", err)
	}

	snapshotPath := filepath.Join(dir, "state.json")
	raw := readSnapshotFile(t, snapshotPath)
	var snap struct {
		APITokens map[string]struct {
			IPAllowlist []string `json:"ipAllowlist"`
		} `json:"apiTokens"`
	}
	if err := json.Unmarshal(raw, &snap); err != nil {
		t.Fatalf("解析快照: %v", err)
	}
	if got := snap.APITokens["tk-persist"].IPAllowlist; !reflect.DeepEqual(got, want) {
		t.Fatalf("快照 ipAllowlist = %v, want %v", got, want)
	}

	reloaded := New(dir)
	loaded := ipTestFindToken(t, reloaded, "tk-persist")
	if !reflect.DeepEqual(loaded.IPAllowlist, want) {
		t.Fatalf("重载后 ipAllowlist = %v, want %v", loaded.IPAllowlist, want)
	}
	if _, ok := reloaded.MatchAPIToken("hash-persist", 1_800_000_000, "198.51.100.9"); ok {
		t.Fatal("重载后非白名单来源仍应被拒绝")
	}
	if _, ok := reloaded.MatchAPIToken("hash-persist", 1_800_000_060, "203.0.113.7"); !ok {
		t.Fatal("重载后白名单来源应被允许")
	}

	// 模拟旧版本快照：仅删除 ipAllowlist 字段，其余内容保持原样。
	var generic map[string]json.RawMessage
	if err := json.Unmarshal(raw, &generic); err != nil {
		t.Fatalf("解析快照顶层: %v", err)
	}
	var toks map[string]map[string]json.RawMessage
	if err := json.Unmarshal(generic["apiTokens"], &toks); err != nil {
		t.Fatalf("解析快照 apiTokens: %v", err)
	}
	delete(toks["tk-persist"], "ipAllowlist")
	patchedTokens, err := json.Marshal(toks)
	if err != nil {
		t.Fatalf("序列化旧版 apiTokens: %v", err)
	}
	generic["apiTokens"] = patchedTokens
	legacyRaw, err := json.Marshal(generic)
	if err != nil {
		t.Fatalf("序列化旧版快照: %v", err)
	}
	encoded, err := encodeSnapshot(legacyRaw)
	if err != nil {
		t.Fatalf("压缩旧版快照: %v", err)
	}
	if err := os.WriteFile(snapshotPath, encoded, 0o600); err != nil {
		t.Fatalf("写入旧版快照: %v", err)
	}

	legacy := New(dir)
	legacyTok := ipTestFindToken(t, legacy, "tk-persist")
	if len(legacyTok.IPAllowlist) != 0 {
		t.Fatalf("旧快照令牌不应凭空获得白名单，实际 %v", legacyTok.IPAllowlist)
	}
	if _, ok := legacy.MatchAPIToken("hash-persist", 1_900_000_000, "198.51.100.9"); !ok {
		t.Fatal("旧快照没有 ipAllowlist 时应视为不限来源")
	}
}
