package probe

import (
	"testing"

	"github.com/motao123/rollcall/internal/model"
)

// TestStepsIgnoreTopLevelCrossValidation 覆盖 P2-6：多步模式下顶层单请求
// 字段不执行，旧服务的 HEAD + assertKeyword 等组合不应阻止新增 steps。
func TestStepsIgnoreTopLevelCrossValidation(t *testing.T) {
	sv := model.Service{
		Type: "https", Target: "https://example.com",
		Method: "HEAD", AssertKeyword: "anything",
		Steps: []model.ServiceStep{{Name: "health", Method: "GET", URL: "/healthz"}},
	}
	if err := ValidateOptions(sv); err != nil {
		t.Fatalf("多步模式不应校验被忽略的顶层单请求组合: %v", err)
	}
	// 步骤自身仍必须校验。
	sv.Steps = []model.ServiceStep{{URL: "ftp://example.com/x"}}
	if err := ValidateOptions(sv); err == nil {
		t.Fatal("非法步骤 URL 仍应被拒绝")
	}
}
