package web

import (
	"github.com/motao123/rollcall/internal/model"
	"github.com/motao123/rollcall/internal/store"
)

// storeAPI 是 internal/web 消费侧对存储层的最小接口集合。
//
// 只列出 Server 及其各域处理函数实际调用的方法（由 store 的导出方法签名生成），
// *store.Store 是唯一的生产实现。这样 web 包不再把具体存储类型写进字段签名：
// 测试可注入假存储，替换存储后端时也能由编译器指出 web 的全部依赖面。
// 新增/修改 store 方法后，接口签名不一致会由下方编译期断言在构建时拦截。
type storeAPI interface {
	APITokens() []*model.APIToken
	AckAlert(id, note string) (*model.Alert, error)
	ActiveAlertCount() int
	ActiveAlertsByNode() map[string]int
	ActiveAlertsByRule(ruleID string) []*model.Alert
	ActiveAlertsByService(serviceID string) []*model.Alert
	AddAPIToken(t *model.APIToken)
	AddAudit(e model.AuditEntry)
	AddMetrics(nodeID string, host model.HostInfo, m model.Metrics, nicSet ...string)
	AddRenewal(r *model.Renewal)
	AdjustTrafficUsed(nodeID string, want uint64) (model.TrafficUsage, bool)
	AgentUpgrades() []*model.AgentUpgradeBatch
	AlertArchivePage(q store.AlertArchiveQuery) ([]*model.Alert, int, error)
	Alerts(limit int) []*model.Alert
	AlertsPage(q store.AlertPageQuery) ([]*model.Alert, int)
	AuditStats() map[string]any
	ContainerLifecycleCapable(nodeID string) bool
	ContainerEvents(nodeID string, since int64) []model.ContainerEvent
	CreateService(sv *model.Service) bool
	DeleteAPIToken(id string) bool
	DeleteAgentUpgrade(id string) (bool, error)
	DeleteIncident(id string) (bool, error)
	DeleteMaintenance(id string) (bool, error)
	DeleteNode(id string) bool
	DeleteRenewal(id string) bool
	DeleteRule(id string) bool
	DeleteService(id string) bool
	DeleteSilence(scope string) bool
	Events(limit int) []model.Event
	ExportConfig() ([]byte, error)
	FleetSeries(resolution string, since int64) []model.FleetPoint
	GetSetting(key string) string
	Groups() []string
	HistoryCounts(nodeID string) map[string]int
	HistorySeries(nodeID, resolution string, since int64) []model.HistoryPoint
	Host(nodeID string) model.HostInfo
	ImportConfig(raw []byte) error
	Incidents() []*model.Incident
	Latest(nodeID string) (model.Metrics, int64, bool)
	LoadErr() error
	MaintenanceAt(ts int64) (global *model.Maintenance, nodeIDs map[string]*model.Maintenance)
	Maintenances() []*model.Maintenance
	MatchAPIToken(hash string, now int64, ip string) (*model.APIToken, bool)
	Node(id string) (*model.Node, bool)
	NodeByPublicHandle(handle string) (*model.Node, bool)
	NodeByToken(token, id string) (*model.Node, bool)
	Nodes() []*model.Node
	NotifyJobs(limit int) []*model.NotifyJob
	NotifyJobsPage(q store.NotifyJobPageQuery) ([]*model.NotifyJob, int)
	NotifyStats() model.NotifyStats
	PublicHandle(nodeID string) string
	QueryAudit(q store.AuditQuery) ([]model.AuditEntry, int)
	Renewals(nodeID string) []*model.Renewal
	ResolveAlert(ruleID, nodeID string) bool
	ResolveRuleAlerts(ruleID string) []*model.Alert
	RetryNotifyJob(id string, now int64) error
	Rules() []*model.AlertRule
	Save() (err error)
	SaveStats() store.SaveStats
	Series(nodeID string, since int64) []model.Metrics
	Service(id string) (*model.Service, bool)
	ServiceLast(id string) (ts int64, latency int, ok bool, has bool)
	ServiceLastFull(id string) (ts int64, latency int, ok bool, certDays int, has bool)
	ServiceLastDomainDays(id string) (days int, has bool)
	ServiceSeries(id string) [][3]int64
	ServiceStats(id string, since int64) store.ServiceStats
	Services() []*model.Service
	SetAgentVersion(nodeID, ver string)
	SetNodeCaps(nodeID, caps string)
	SetNodeIP(nodeID, ip string) (prev string, changed bool)
	SetNodeLastLogin(nodeID string, ev model.LoginEvent) bool
	SetNodeLoginState(nodeID, state string, age, lastTS int64)
	SetReportAuth(nodeID string, signed bool, skew int64)
	SetSetting(key, value string)
	SetSilence(sl *model.Silence)
	SetStatusExtraPages(pages []model.StatusExtraPage)
	SetStatusPage(c model.StatusPage)
	Silences(now int64) []*model.Silence
	StatusExtraPageBySlug(slug string) (model.StatusExtraPage, bool)
	StatusExtraPages() []model.StatusExtraPage
	StatusPage() model.StatusPage
	TrafficUsage(nodeID string) model.TrafficUsage
	UpdateNode(id string, fn func(*model.Node)) bool
	UpsertAgentUpgrade(b *model.AgentUpgradeBatch) error
	UpsertIncident(it *model.Incident) error
	UpsertMaintenance(m *model.Maintenance) error
	UpsertNode(n *model.Node)
	UpsertNodes(nodes []*model.Node)
	UpsertRule(r *model.AlertRule)
	UpsertService(sv *model.Service)
}

// 编译期断言：*store.Store 必须满足 web 侧的全部消费需求。
var _ storeAPI = (*store.Store)(nil)
