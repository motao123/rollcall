package collect

import "testing"

func TestParseMDStat(t *testing.T) {
	sample := `Personalities : [raid1] [raid6] [raid5] [raid4]
md0 : active raid1 sda1[0] sdb1[1]
      1046528 blocks super 1.2 [2/2] [UU]

md1 : active raid5 sda2[0] sdb2[1](F) sdc2[2]
      2093056 blocks super 1.2 level 5, 512k chunk, algorithm 2 [3/2] [UU_]

md2 : inactive raid0 sdd1[0] sde1[1]
      1024000 blocks super 1.2 [2/2] [UU]

unused devices: <none>
`
	got := parseMDStat(sample)
	if len(got) != 3 {
		t.Fatalf("应解析 3 个阵列，实际 %d: %+v", len(got), got)
	}
	if got[0].Name != "md0" || got[0].Level != "raid1" || got[0].State != "active" || got[0].Total != 2 || got[0].Active != 2 || got[0].Degraded {
		t.Fatalf("md0 状态异常: %+v", got[0])
	}
	if got[1].Name != "md1" || got[1].Level != "raid5" || got[1].Total != 3 || got[1].Active != 2 || !got[1].Degraded {
		t.Fatalf("md1 应为降级（3 盘中 2 盘在线）: %+v", got[1])
	}
	if got[2].Name != "md2" || got[2].State != "inactive" || !got[2].Degraded {
		t.Fatalf("inactive 阵列应标记为降级/异常: %+v", got[2])
	}
	if empty := parseMDStat("Personalities : [raid1]\nunused devices: <none>\n"); len(empty) != 0 {
		t.Fatalf("无阵列时应返回空: %+v", empty)
	}
	// 缺少 [N/M] 行时用设备列表计数并识别 (F)
	fallback := parseMDStat("md3 : active raid1 sda[0] sdb[1](F)\n")
	if len(fallback) != 1 || fallback[0].Total != 2 || fallback[0].Active != 1 || !fallback[0].Degraded {
		t.Fatalf("缺少 [N/M] 时降级识别异常: %+v", fallback)
	}
}
