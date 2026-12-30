package main

import (
	"fmt"
	"time"

	"github.com/motao123/rollcall/internal/auth"
)

// 在线/本地 Demo 的只读体验账号。
//
// 仅在 -demo 临时实例中创建；账号固定为 demo / viewer，密码是公开的演示
// 口令，不是生产凭据。服务端按 viewer 角色强制只读，不能修改配置、节点、
// 规则或告警；管理员账号仍使用启动时随机生成、只写入日志的密码。
const (
	demoViewerUsername = "demo"
	demoViewerPassword = "rollcall-demo-viewer"
)

// seedDemoViewer 在 -demo 临时数据目录里创建只读演示成员。
// 必须在 web.New 之前调用，让团队文件被正常加载。
func seedDemoViewer(usersPath string) error {
	hash, err := auth.HashPassword(demoViewerPassword)
	if err != nil {
		return fmt.Errorf("哈希演示账号密码失败: %w", err)
	}
	now := time.Now().Unix()
	users := []auth.TeamUser{{
		Username:     demoViewerUsername,
		Role:         auth.RoleViewer,
		PasswordHash: hash,
		CreatedAt:    now,
		UpdatedAt:    now,
	}}
	if err := auth.SaveTeam(usersPath, users); err != nil {
		return fmt.Errorf("写入演示成员失败: %w", err)
	}
	return nil
}
