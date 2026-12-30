package alert

import (
	"github.com/motao123/rollcall/internal/model"
	"github.com/motao123/rollcall/internal/store"
)

// storeAPI 是 alert 引擎消费侧对存储层的最小接口集合。
//
// 只列出引擎评估、通知与自检实际调用的方法（由 store 的导出方法签名生成），
// *store.Store 是唯一的生产实现。引擎不再直接依赖具体存储类型，
// 测试可注入假实现；签名不一致由下方编译期断言在构建时拦截。
type storeAPI interface {
	ActiveAlerts() []*model.Alert
	ActiveAlertsByRule(ruleID string) []*model.Alert
	AddEvent(e model.Event)
	ContainerEvents(nodeID string, since int64) []model.ContainerEvent
	HistorySeries(nodeID, resolution string, since int64) []model.HistoryPoint
	Latest(nodeID string) (model.Metrics, int64, bool)
	MaintenanceAt(ts int64) (global *model.Maintenance, nodeIDs map[string]*model.Maintenance)
	Nodes() []*model.Node
	OpenAlert(a *model.Alert) (created, ok bool)
	ResolveAlert(ruleID, nodeID string) bool
	ResolveRuleAlerts(ruleID string) []*model.Alert
	ResolveServiceAlert(ruleID, serviceID string) bool
	Rule(id string) (*model.AlertRule, bool)
	Rules() []*model.AlertRule
	Service(id string) (*model.Service, bool)
	ServiceLastDomainDays(id string) (days int, has bool)
	ServiceLastFull(id string) (ts int64, latency int, ok bool, certDays int, has bool)
	ServiceStats(id string, since int64) store.ServiceStats
	Services() []*model.Service
	TrafficUsage(nodeID string) model.TrafficUsage
}

// 编译期断言：*store.Store 必须满足告警引擎的全部消费需求。
var _ storeAPI = (*store.Store)(nil)
