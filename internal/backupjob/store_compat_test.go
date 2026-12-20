package backupjob

import "github.com/motao123/rollcall/internal/store"

// 编译期断言：*store.Store 满足备份任务的消费侧窄接口。
// 生产代码不再 import store，具体实现的适配关系由这里在测试构建时守住。
var _ ConfigStore = (*store.Store)(nil)
