package model

import "testing"

// TestAPITokenAllowsIP 锁定来源白名单的匹配语义：单 IP、IPv4/IPv6 CIDR、
// 空名单不限来源、无法解析的来源与 zone 一律拒绝、非法条目 fail closed。
func TestAPITokenAllowsIP(t *testing.T) {
	cases := []struct {
		name      string
		allowlist []string
		source    string
		want      bool
	}{
		{name: "无白名单允许任意来源", allowlist: nil, source: "203.0.113.7", want: true},
		{name: "空白名单允许任意来源（含不可解析）", allowlist: []string{}, source: "not-an-ip", want: true},
		{name: "IPv4 单 IP 命中", allowlist: []string{"203.0.113.7/32"}, source: "203.0.113.7", want: true},
		{name: "IPv4 单 IP 不命中", allowlist: []string{"203.0.113.7/32"}, source: "203.0.113.8", want: false},
		{name: "IPv4 CIDR 命中", allowlist: []string{"10.0.0.0/8"}, source: "10.1.2.3", want: true},
		{name: "IPv4 CIDR 不命中", allowlist: []string{"10.0.0.0/8"}, source: "11.0.0.1", want: false},
		{name: "IPv6 单 IP 命中", allowlist: []string{"2001:db8::1/128"}, source: "2001:db8::1", want: true},
		{name: "IPv6 单 IP 不命中", allowlist: []string{"2001:db8::1/128"}, source: "2001:db8::2", want: false},
		{name: "IPv6 CIDR 命中", allowlist: []string{"2001:db8::/32"}, source: "2001:db8:ffff::1", want: true},
		{name: "IPv6 CIDR 不命中", allowlist: []string{"2001:db8::/32"}, source: "2001:db9::1", want: false},
		{name: "带主机位的 CIDR 按网络匹配", allowlist: []string{"10.1.2.3/8"}, source: "10.9.9.9", want: true},
		{name: "兼容裸 IP 条目", allowlist: []string{"203.0.113.7"}, source: "203.0.113.7", want: true},
		{name: "多条目任一命中", allowlist: []string{"10.0.0.0/8", "2001:db8::/32"}, source: "2001:db8::5", want: true},
		{name: "带端口来源无法解析", allowlist: []string{"203.0.113.7/32"}, source: "203.0.113.7:80", want: false},
		{name: "带空白来源不解析", allowlist: []string{"203.0.113.7/32"}, source: " 203.0.113.7 ", want: false},
		{name: "方括号来源无法解析", allowlist: []string{"2001:db8::/32"}, source: "[2001:db8::1]", want: false},
		{name: "zone 来源拒绝", allowlist: []string{"fe80::/10"}, source: "fe80::1%eth0", want: false},
		{name: "空来源拒绝", allowlist: []string{"0.0.0.0/0"}, source: "", want: false},
		{name: "非法条目 fail closed", allowlist: []string{"not-a-cidr"}, source: "203.0.113.7", want: false},
		{name: "IPv4-mapped 不匹配 IPv4 条目", allowlist: []string{"203.0.113.0/24"}, source: "::ffff:203.0.113.7", want: false},
		{name: "IPv4-mapped 精确条目命中", allowlist: []string{"::ffff:203.0.113.7/128"}, source: "::ffff:203.0.113.7", want: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tok := &APIToken{IPAllowlist: tc.allowlist}
			if got := tok.AllowsIP(tc.source); got != tc.want {
				t.Fatalf("AllowsIP(%q) = %v, want %v", tc.source, got, tc.want)
			}
		})
	}
}
