package model

// ProbeAssertion 是 HTTP 探测（单请求或某个多步步骤）的一条声明式断言。
//
// v1.81.0 的断言数组 v2：与旧字段（assertKeyword / assertJsonPath / ...）
// 兼容并共同生效。Type 决定 Target/Op/Value 的语义：
//   - status:  Value 为状态码规格（如 "200-299,301"），Op 固定 in；
//   - maxMs:   Value 为最大耗时毫秒数，Op 固定 lte；
//   - keyword: Value 为文本；Op 可为 contains（默认）/ not_contains / regex / not_regex；
//   - json:    Target 为点路径（如 data.ok / items.0.status）；Op 可为 exists / not_exists /
//     equals / not_equals / contains / not_contains / regex / not_regex，
//     空 Value 时默认 exists，非空时默认 equals；
//   - header:  Target 为响应头名；Op 与 json 相同，空 Value 时默认 exists，非空时默认 contains。
//
// IgnoreCase 只影响文本/JSON/响应头的文本比较与 regex 匹配。
type ProbeAssertion struct {
	Type       string `json:"type"`
	Target     string `json:"target,omitempty"`
	Op         string `json:"op,omitempty"`
	Value      string `json:"value,omitempty"`
	IgnoreCase bool   `json:"ignoreCase,omitempty"`
}

// ServiceStep 是 HTTP-only 多步探测中的一步。
//
// URL 可以是绝对 URL，也可以是以 Service.Target 为基址解析的相对路径；
// URL、Header 值与 Body 支持 {{var}} 占位符，变量来自此前步骤的 Extract。
// Extract 的键是变量名（字母/数字/下划线），值语法：
//
//	json:<点路径>   取 JSON 标量文本（缺失则步骤失败）
//	header:<名称>   取响应头第一个值（缺失则步骤失败）
//	status          取 HTTP 状态码
//	body            取响应体文本（≤64KB）
//	regex:<模式>    用 RE2 从响应体提取第 1 个捕获组（无捕获组时取整个匹配）
//
// AlwaysRun 的步骤即使前面步骤失败也会继续执行（常用于清理/登出）；
// 其失败同样会让整个流程判失败。未标记 AlwaysRun 的步骤在首次失败后跳过。
type ServiceStep struct {
	Name       string            `json:"name,omitempty"`
	Method     string            `json:"method,omitempty"`
	URL        string            `json:"url"`
	Headers    map[string]string `json:"headers,omitempty"`
	Body       string            `json:"body,omitempty"`
	Assertions []ProbeAssertion  `json:"assertions,omitempty"`
	Extract    map[string]string `json:"extract,omitempty"`
	AlwaysRun  bool              `json:"alwaysRun,omitempty"`
}

// StepResult 是多步探测每一步的脱敏结果摘要（不保存 URL、Header、Body 或提取值）。
type StepResult struct {
	Name      string `json:"name,omitempty"`
	OK        bool   `json:"ok"`
	Status    int    `json:"status,omitempty"`
	LatencyMs int    `json:"latencyMs,omitempty"`
	Detail    string `json:"detail,omitempty"`
	// Skipped 表示因前序步骤失败且本步骤未标记 AlwaysRun 而未执行。
	Skipped bool `json:"skipped,omitempty"`
}

// FanInfo 是一个 hwmon 风扇传感器的转速读数（RPM）。
type FanInfo struct {
	Name string `json:"name"` // 传感器名：chip + label（如 nct6775 fan1）
	RPM  int    `json:"rpm"`
}

// ZFSPoolInfo 是一个 ZFS 存储池的健康与容量摘要。
// 数据来源仅限 procfs/sysfs：/proc/spl/kstat/zfs/<pool>/state 与已挂载数据集的
// statfs；读不到容量的池（未挂载）TotalBytes/UsedBytes 为 0，但仍可报告健康状态。
type ZFSPoolInfo struct {
	Name       string `json:"name"`
	State      string `json:"state,omitempty"` // ONLINE / DEGRADED / FAULTED / OFFLINE / UNAVAIL / REMOVED / ...
	Healthy    bool   `json:"healthy"`
	UsedBytes  uint64 `json:"usedBytes,omitempty"`
	TotalBytes uint64 `json:"totalBytes,omitempty"`
}
