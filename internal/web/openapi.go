package web

import (
	"net/http"

	"github.com/motao123/rollcall/internal/version"
)

// 本文件提供 /api/v1/openapi.json：v1 接口的 OpenAPI 3.0 描述。
//
// 防漂移：openapi_test.go 会把这里登记的 paths 与路由表里全部 /api/v1/ 路由
// 做双向比对——新增 v1 路由没写进文档、或文档里留了已删除的路由，测试都会失败。
// 因此这里是「路由表的文档视图」，不是一份会过期的独立清单。

func oaParam(name, in, typ, desc string) map[string]any {
	return map[string]any{
		"name": name, "in": in, "required": false,
		"description": desc,
		"schema":      map[string]any{"type": typ},
	}
}

func oaPage(itemSchema string, extra ...map[string]any) map[string]any {
	props := map[string]any{
		"items":   map[string]any{"type": "array", "items": map[string]any{"$ref": "#/components/schemas/" + itemSchema}},
		"total":   map[string]any{"type": "integer", "description": "筛选后的匹配总数"},
		"limit":   map[string]any{"type": "integer"},
		"offset":  map[string]any{"type": "integer"},
		"hasMore": map[string]any{"type": "boolean"},
	}
	for _, e := range extra {
		for k, v := range e {
			props[k] = v
		}
	}
	return map[string]any{
		"200": map[string]any{
			"description": "分页结果（统一信封）",
			"content": map[string]any{"application/json": map[string]any{
				"schema": map[string]any{
					"type":       "object",
					"required":   []string{"items", "total", "limit", "offset", "hasMore"},
					"properties": props,
				},
			}},
		},
		"401": map[string]any{"description": "未认证（只读令牌 / 会话 / 管理令牌）"},
		"403": map[string]any{"description": "权限不足（该接口需要管理员）"},
	}
}

func oaGet(summary string, params []map[string]any, responses map[string]any) map[string]any {
	if params == nil {
		params = []map[string]any{}
	}
	return map[string]any{
		"get": map[string]any{
			"summary": summary, "parameters": params, "responses": responses,
		},
	}
}

// oaPathParam 描述路径参数（必填）。
func oaPathParam(name, typ, desc string) map[string]any {
	return map[string]any{
		"name": name, "in": "path", "required": true, "description": desc,
		"schema": map[string]any{"type": typ},
	}
}

// oaSchemaOf 返回 {type: object, properties: props}（可选 required）。
func oaSchemaOf(props map[string]any, required ...string) map[string]any {
	s := map[string]any{"type": "object", "properties": props}
	if len(required) > 0 {
		s["required"] = required
	}
	return s
}

// oaObjGet 是「非分页对象」GET 接口描述：200 返回给定 schema，附统一鉴权错误响应。
func oaObjGet(summary string, params []map[string]any, schema map[string]any, extraResp map[string]any) map[string]any {
	resp := map[string]any{
		"200": map[string]any{
			"description": "OK",
			"content":     map[string]any{"application/json": map[string]any{"schema": schema}},
		},
		"401": map[string]any{"description": "未认证（只读令牌 / 会话 / 管理令牌）"},
		"403": map[string]any{"description": "权限不足（该接口需要管理员）"},
	}
	for k, v := range extraResp {
		resp[k] = v
	}
	if params == nil {
		params = []map[string]any{}
	}
	return map[string]any{"get": map[string]any{"summary": summary, "parameters": params, "responses": resp}}
}

func v1OpenAPI() map[string]any {
	limit := oaParam("limit", "query", "integer", "每页条数（默认 20，上限 200）")
	offset := oaParam("offset", "query", "integer", "偏移量（默认 0）")
	return map[string]any{
		"openapi": "3.0.3",
		"info": map[string]any{
			"title":   "Rollcall v1 API",
			"version": version.Version,
			"description": "分页接口统一返回 {items,total,limit,offset,hasMore}（可带接口专属附加字段）。" +
				"鉴权：管理会话 Cookie、管理令牌或只读/管理 API 令牌（Authorization: Bearer <token>；" +
				"管理令牌可用 X-Admin-Token 头）。接口不会返回任何上报令牌。",
		},
		"servers": []map[string]any{{"url": "/"}},
		"security": []map[string]any{
			{"bearerToken": []string{}},
			{"sessionCookie": []string{}},
		},
		"paths": map[string]any{
			"/api/v1/alerts": oaGet("分页查询告警历史（含活动告警、静默与通知队列摘要）", []map[string]any{
				limit, offset,
				oaParam("state", "query", "string", "all（默认）| active | resolved"),
				oaParam("q", "query", "string", "按节点名/规则名/文案关键词过滤"),
			}, oaPage("Alert", map[string]any{
				"active":   map[string]any{"type": "array", "items": map[string]any{"$ref": "#/components/schemas/Alert"}},
				"silences": map[string]any{"type": "object"},
				"notify":   map[string]any{"type": "object"},
				"now":      map[string]any{"type": "integer"},
			})),
			"/api/v1/alerts/archive": oaGet("分页查询已恢复告警的滚动归档（独立于内存 500 条上限）", []map[string]any{
				limit, offset,
				oaParam("from", "query", "integer", "开始时间下界（Unix 秒，按 startedAt）"),
				oaParam("to", "query", "integer", "开始时间上界（Unix 秒）"),
			}, oaPage("Alert")),
			"/api/v1/nodes": oaGet("分页列出节点台账", []map[string]any{
				limit, offset,
				oaParam("q", "query", "string", "按名称/服务商/地区/分组/备注过滤"),
				oaParam("group", "query", "string", "按分组精确过滤"),
			}, oaPage("Node")),
			"/api/v1/services": oaGet("分页列出服务探测目标", []map[string]any{
				limit, offset,
				oaParam("nodeId", "query", "string", "只看归属该节点的服务"),
				oaParam("q", "query", "string", "按名称/目标/类型过滤"),
			}, oaPage("Service")),
			"/api/v1/rules": oaGet("分页列出告警规则", []map[string]any{
				limit, offset,
			}, oaPage("AlertRule")),
			"/api/v1/overview": oaObjGet("机群总览（与 /api/overview 同构）", nil,
				map[string]any{"$ref": "#/components/schemas/Overview"}, nil),
			"/api/v1/overview/trend": oaObjGet("机群趋势与资源 Top N（24h 用 5m 桶，7d 用 1h 桶）", []map[string]any{
				oaParam("range", "query", "string", "24h（默认）| 7d"),
			}, oaSchemaOf(map[string]any{
				"range":      map[string]any{"type": "string"},
				"resolution": map[string]any{"type": "string", "description": "5m | 1h"},
				"points": map[string]any{"type": "array", "items": map[string]any{"type": "object", "properties": map[string]any{
					"t": map[string]any{"type": "integer"}, "cpu": map[string]any{"type": "number"}, "mem": map[string]any{"type": "number"},
					"disk": map[string]any{"type": "number"}, "netIn": map[string]any{"type": "number"}, "netOut": map[string]any{"type": "number"},
					"nodes": map[string]any{"type": "integer"},
				}}},
				"top":         map[string]any{"type": "object", "description": "cpu / mem / disk / net 四个维度的前 8 名：{id,name,state,value}"},
				"generatedAt": map[string]any{"type": "integer"},
			}), map[string]any{"400": map[string]any{"description": "未知的时间范围"}}),
			"/api/v1/live": oaGet("分页列出全部节点的轻量当前态（附 rev 版本号）", []map[string]any{
				limit, offset,
				oaParam("group", "query", "string", "按分组精确过滤"),
				oaParam("q", "query", "string", "按名称 / ID / 分组关键词过滤"),
			}, oaPage("LiveNode", map[string]any{
				"rev": map[string]any{"type": "integer", "description": "数据版本号：仅在变化时重绘"},
			})),
			"/api/v1/assets": oaGet("分页列出资产台账（附全部资产合计）", []map[string]any{
				limit, offset,
			}, oaPage("AssetRow", map[string]any{
				"monthlyTotal":   map[string]any{"type": "number", "description": "全部资产月成本合计（与分页无关）"},
				"remainingTotal": map[string]any{"type": "number", "description": "全部未到期资产剩余价值合计（与分页无关）"},
			})),
			"/api/v1/renewals": oaGet("分页列出续费记录（带节点名）", []map[string]any{
				limit, offset,
				oaParam("nodeId", "query", "string", "只看指定节点的续费记录"),
			}, oaPage("Renewal")),
			"/api/v1/compare": oaGet("分页返回跨节点对比（附按过滤后全部节点计算的汇总）", []map[string]any{
				limit, offset,
				oaParam("nodeIds", "query", "string", "逗号分隔的节点 ID，限定对比范围"),
				oaParam("group", "query", "string", "按分组过滤"),
				oaParam("favorite", "query", "string", "1 / true 只看收藏节点"),
			}, oaPage("CompareNode", map[string]any{
				"summary": map[string]any{"$ref": "#/components/schemas/CompareSummary"},
			})),
			"/api/v1/services/compare": oaGet("分页返回按主机聚合的同目标探测对比", []map[string]any{
				limit, offset,
			}, oaPage("ServiceCompareGroup", map[string]any{
				"vantage":   map[string]any{"type": "string", "description": "固定为 control-server（探测均由控制服务器发起）"},
				"note":      map[string]any{"type": "string"},
				"singles":   map[string]any{"type": "integer", "description": "只有单条探测的主机数（不进入 groups）"},
				"ungrouped": map[string]any{"type": "integer", "description": "无法解析出主机名的探测数"},
			})),
			// SLA 报表（只读）：与 legacy /api/sla 同构；CSV/HTML 导出见 /api/sla.csv、/api/sla.html。
			"/api/v1/sla": oaObjGet("月度/季度 SLA 可用率报表（节点 + 服务；UTC；含维护扣除与数据覆盖）", []map[string]any{
				oaParam("period", "query", "string", "month（默认）| quarter"),
				oaParam("date", "query", "string", "YYYY-MM（月）或 YYYY-Q1..Q4（季）；缺省为当前 UTC 月/季"),
			}, map[string]any{"$ref": "#/components/schemas/SLAReport"}, map[string]any{
				"400": map[string]any{"description": "period 或 date 非法（严格校验）"},
			}),
			"/api/v1/nodes/{id}": oaObjGet("单节点当前态（与 /api/nodes/{id} 同构）", []map[string]any{
				oaPathParam("id", "string", "节点 ID"),
			}, oaSchemaOf(map[string]any{
				"node":          map[string]any{"$ref": "#/components/schemas/Node"},
				"host":          map[string]any{"type": "object"},
				"latest":        map[string]any{"type": "object"},
				"traffic":       map[string]any{"type": "object"},
				"lastSeen":      map[string]any{"type": "integer"},
				"online":        map[string]any{"type": "boolean"},
				"state":         map[string]any{"type": "string", "enum": []string{"online", "stale", "offline", "no_data"}},
				"agentOutdated": map[string]any{"type": "boolean"},
				"serverVersion": map[string]any{"type": "string"},
			}), map[string]any{"404": map[string]any{"description": "节点不存在"}}),
			"/api/v1/nodes/{id}/series": oaObjGet("单节点历史序列（与 /api/nodes/{id}/series 同构）", []map[string]any{
				oaPathParam("id", "string", "节点 ID"),
				oaParam("range", "query", "string", "1h（默认）| 6h | 24h | 7d | 30d | 365d"),
			}, oaSchemaOf(map[string]any{
				"node":       map[string]any{"$ref": "#/components/schemas/Node"},
				"range":      map[string]any{"type": "string"},
				"resolution": map[string]any{"type": "string"},
				"points":     map[string]any{"type": "array", "items": map[string]any{"type": "object"}},
				"fleet":      map[string]any{"type": "array", "items": map[string]any{"type": "object"}, "description": "同区间同粒度的机群均值参考线"},
			}), map[string]any{"400": map[string]any{"description": "未知的时间范围"}, "404": map[string]any{"description": "节点不存在"}}),
			"/api/v1/admin/audit": oaGet("分页查询管理审计日志（需管理员）", []map[string]any{
				limit, offset,
				oaParam("range", "query", "string", "24h | 7d | 30d | 90d"),
				oaParam("since", "query", "integer", "起始 Unix 秒"),
				oaParam("until", "query", "integer", "结束 Unix 秒"),
				oaParam("actor", "query", "string", "操作者"),
				oaParam("action", "query", "string", "动作（如 alerts.ack）"),
				oaParam("q", "query", "string", "关键词"),
			}, oaPage("AuditEntry", map[string]any{
				"stats": map[string]any{"type": "object"},
			})),
			"/api/v1/admin/notify/jobs": oaGet("分页查询通知投递队列（需管理员）", []map[string]any{
				limit, offset,
				oaParam("status", "query", "string", "pending | sent | failed | suppressed"),
			}, oaPage("NotifyJob", map[string]any{
				"stats": map[string]any{"type": "object"},
			})),
			"/api/v1/openapi.json": oaGet("本 OpenAPI 描述（公开）", nil, map[string]any{
				"200": map[string]any{"description": "OpenAPI 3.0 JSON"},
			}),
		},
		"components": map[string]any{
			"securitySchemes": map[string]any{
				"bearerToken":   map[string]any{"type": "http", "scheme": "bearer"},
				"sessionCookie": map[string]any{"type": "apiKey", "in": "cookie", "name": "rollcall_session"},
			},
			"schemas": map[string]any{
				"Alert": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"id":          map[string]any{"type": "string"},
						"ruleId":      map[string]any{"type": "string"},
						"ruleName":    map[string]any{"type": "string"},
						"nodeId":      map[string]any{"type": "string", "description": "虚拟节点：__control__ 控制面、hb_* 心跳项"},
						"nodeName":    map[string]any{"type": "string"},
						"serviceId":   map[string]any{"type": "string"},
						"serviceName": map[string]any{"type": "string"},
						"severity":    map[string]any{"type": "string", "enum": []string{"info", "warn", "critical"}},
						"message":     map[string]any{"type": "string"},
						"value":       map[string]any{"type": "number"},
						"startedAt":   map[string]any{"type": "integer"},
						"resolvedAt":  map[string]any{"type": "integer"},
						"ackedAt":     map[string]any{"type": "integer"},
						"ackNote":     map[string]any{"type": "string"},
					},
				},
				"Node": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"id":             map[string]any{"type": "string"},
						"name":           map[string]any{"type": "string"},
						"provider":       map[string]any{"type": "string"},
						"region":         map[string]any{"type": "string"},
						"group":          map[string]any{"type": "string"},
						"expireAt":       map[string]any{"type": "string"},
						"price":          map[string]any{"type": "number"},
						"currency":       map[string]any{"type": "string"},
						"tags":           map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
						"trafficQuotaGb": map[string]any{"type": "number"},
						"agentVersion":   map[string]any{"type": "string"},
						"lastIp":         map[string]any{"type": "string"},
						"signed":         map[string]any{"type": "boolean"},
						"alertExempt":    map[string]any{"type": "boolean"},
					},
				},
				"Service": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"id":               map[string]any{"type": "string"},
						"nodeId":           map[string]any{"type": "string"},
						"name":             map[string]any{"type": "string"},
						"type":             map[string]any{"type": "string", "enum": []string{"http", "https", "tcp", "dns", "icmp"}},
						"target":           map[string]any{"type": "string"},
						"interval":         map[string]any{"type": "integer"},
						"enabled":          map[string]any{"type": "boolean"},
						"method":           map[string]any{"type": "string", "enum": []string{"GET", "HEAD", "POST"}, "description": "HTTP 方法，仅 http/https；默认 GET"},
						"headers":          map[string]any{"type": "object", "additionalProperties": map[string]any{"type": "string"}, "description": "自定义请求头，仅 http/https；最多 20 个、总长 ≤8KB"},
						"body":             map[string]any{"type": "string", "description": "请求体，仅 POST；≤4KB"},
						"assertKeyword":    map[string]any{"type": "string", "description": "响应体前 64KB 必须包含的文本"},
						"assertJsonPath":   map[string]any{"type": "string", "description": "响应 JSON 点路径（如 data.ok / items.0.status），必须存在"},
						"assertJsonEquals": map[string]any{"type": "string", "description": "断言 JSON 路径值必须等于该文本；留空只判断路径存在"},
					},
				},
				"AlertRule": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"id":         map[string]any{"type": "string"},
						"name":       map[string]any{"type": "string"},
						"metric":     map[string]any{"type": "string"},
						"op":         map[string]any{"type": "string", "enum": []string{"gt", "lt"}},
						"threshold":  map[string]any{"type": "number"},
						"duration":   map[string]any{"type": "integer"},
						"severity":   map[string]any{"type": "string"},
						"enabled":    map[string]any{"type": "boolean"},
						"nodeIds":    map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
						"groups":     map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
						"serviceIds": map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
						"channels":   map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
					},
				},
				"AuditEntry": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"ts": map[string]any{"type": "integer"}, "action": map[string]any{"type": "string"},
						"actor": map[string]any{"type": "string"}, "role": map[string]any{"type": "string"},
						"ip": map[string]any{"type": "string"}, "method": map[string]any{"type": "string"},
						"path": map[string]any{"type": "string"}, "status": map[string]any{"type": "integer"},
					},
				},
				"NotifyJob": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"id": map[string]any{"type": "string"}, "status": map[string]any{"type": "string"},
						"channel": map[string]any{"type": "string"}, "attempts": map[string]any{"type": "integer"},
						"lastError": map[string]any{"type": "string"}, "createdAt": map[string]any{"type": "integer"},
					},
				},
				"Overview": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"nodes": map[string]any{"type": "integer"}, "online": map[string]any{"type": "integer"},
						"stale": map[string]any{"type": "integer"}, "offline": map[string]any{"type": "integer"},
						"noData": map[string]any{"type": "integer"}, "activeAlert": map[string]any{"type": "integer"},
						"avgCpu": map[string]any{"type": "number"}, "avgMem": map[string]any{"type": "number"},
						"services": map[string]any{"type": "integer"}, "svcDown": map[string]any{"type": "integer"},
						"trafficIn": map[string]any{"type": "integer"}, "trafficOut": map[string]any{"type": "integer"},
						"monthlyCost": map[string]any{"type": "number"}, "remainingValue": map[string]any{"type": "number"},
						"rateIn": map[string]any{"type": "integer"}, "rateOut": map[string]any{"type": "integer"},
						"periodUsed": map[string]any{"type": "integer"}, "periodQuota": map[string]any{"type": "integer"},
						"expiring": map[string]any{"type": "array", "items": map[string]any{"type": "object"}, "description": "30 天内到期的节点视图"},
					},
				},
				"LiveNode": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"id": map[string]any{"type": "string"}, "name": map[string]any{"type": "string"},
						"group": map[string]any{"type": "string"}, "state": map[string]any{"type": "string"},
						"cpu": map[string]any{"type": "number"}, "memPct": map[string]any{"type": "number"},
						"diskPct": map[string]any{"type": "number"}, "load1": map[string]any{"type": "number"},
						"netRx": map[string]any{"type": "integer"}, "netTx": map[string]any{"type": "integer"},
						"uptime": map[string]any{"type": "integer"}, "lastSeen": map[string]any{"type": "integer"},
						"alerts": map[string]any{"type": "integer"},
					},
				},
				"AssetRow": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"id": map[string]any{"type": "string"}, "name": map[string]any{"type": "string"},
						"provider": map[string]any{"type": "string"}, "region": map[string]any{"type": "string"},
						"expireAt": map[string]any{"type": "string"}, "days": map[string]any{"type": "integer"},
						"price": map[string]any{"type": "number"}, "currency": map[string]any{"type": "string"},
						"monthly": map[string]any{"type": "number"}, "remaining": map[string]any{"type": "number"},
						"os": map[string]any{"type": "string"},
					},
				},
				"Renewal": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"id": map[string]any{"type": "string"}, "nodeId": map[string]any{"type": "string"},
						"nodeName": map[string]any{"type": "string"}, "at": map[string]any{"type": "string", "description": "YYYY-MM-DD"},
						"amount": map[string]any{"type": "number"}, "currency": map[string]any{"type": "string"},
						"note": map[string]any{"type": "string"}, "createdAt": map[string]any{"type": "integer"},
					},
				},
				"CompareNode": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"id": map[string]any{"type": "string"}, "name": map[string]any{"type": "string"},
						"group": map[string]any{"type": "string"}, "region": map[string]any{"type": "string"},
						"country": map[string]any{"type": "string"}, "favorite": map[string]any{"type": "boolean"},
						"state": map[string]any{"type": "string"}, "cpuPct": map[string]any{"type": "number"},
						"memPct": map[string]any{"type": "number"}, "diskPct": map[string]any{"type": "number"},
						"load1": map[string]any{"type": "number"}, "netRx": map[string]any{"type": "integer"},
						"netTx": map[string]any{"type": "integer"}, "uptime": map[string]any{"type": "integer"},
						"traffic": map[string]any{"type": "object"}, "price": map[string]any{"type": "number"},
						"currency": map[string]any{"type": "string"}, "expireAt": map[string]any{"type": "string"},
						"lastSeen": map[string]any{"type": "integer"},
					},
				},
				"CompareSummary": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"nodes": map[string]any{"type": "integer"}, "online": map[string]any{"type": "integer"},
						"avgCpu": map[string]any{"type": "number"}, "avgMem": map[string]any{"type": "number"},
						"maxCpu": map[string]any{"type": "number"}, "maxMem": map[string]any{"type": "number"},
						"cost": map[string]any{"type": "number"}, "remaining": map[string]any{"type": "number"},
						"trafficIn": map[string]any{"type": "integer"}, "favorites": map[string]any{"type": "integer"},
						"unavailable": map[string]any{"type": "integer"},
						"groups":      map[string]any{"type": "array", "items": map[string]any{"type": "object"}, "description": "按分组聚合：{group,nodes,online,avgCpu,avgMem,cost,remaining,trafficIn}"},
					},
				},
				"ServiceCompareGroup": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"host":    map[string]any{"type": "string"},
						"verdict": map[string]any{"type": "string", "enum": []string{"up", "partial", "down", "unknown", "disabled"}},
						"total":   map[string]any{"type": "integer"}, "enabled": map[string]any{"type": "integer"},
						"probed": map[string]any{"type": "integer"}, "failing": map[string]any{"type": "integer"},
						"services": map[string]any{"type": "array", "items": map[string]any{"type": "object"}},
					},
				},
				"SLAReport": map[string]any{
					"type": "object",
					"required": []string{
						"period", "date", "timezone", "state", "from", "to", "periodStart", "periodEnd",
						"dataThrough", "now", "generatedAt", "nodes", "services", "summary",
					},
					"properties": map[string]any{
						"period":              map[string]any{"type": "string", "enum": []string{"month", "quarter"}},
						"date":                map[string]any{"type": "string", "description": "YYYY-MM 或 YYYY-Qn"},
						"timezone":            map[string]any{"type": "string", "description": "固定 UTC"},
						"state":               map[string]any{"type": "string", "enum": []string{"completed", "in_progress", "future"}},
						"from":                map[string]any{"type": "integer", "description": "统计窗口起点（UTC Unix 秒）"},
						"to":                  map[string]any{"type": "integer", "description": "统计窗口终点（已结束周期=周期结束；进行中=now；未来周期=from）"},
						"periodStart":         map[string]any{"type": "integer"},
						"periodEnd":           map[string]any{"type": "integer", "description": "周期结束（左闭右开，UTC）"},
						"dataThrough":         map[string]any{"type": "integer", "description": "min(periodEnd, now)"},
						"now":                 map[string]any{"type": "integer"},
						"generatedAt":         map[string]any{"type": "integer"},
						"nodeCoverageNote":    map[string]any{"type": "string"},
						"serviceCoverageNote": map[string]any{"type": "string"},
						"nodes":               map[string]any{"type": "array", "items": map[string]any{"type": "object", "description": "节点明细：id/name/status/availability/hasData/observedHours/expectedHours/maintenanceHours/maintenanceSeconds/downtimeSeconds/observedBuckets/coveragePct/coverageStart/effectiveStart/effectiveEnd/...（availability 无数据时为 null）"}},
						"services":            map[string]any{"type": "array", "items": map[string]any{"type": "object", "description": "服务明细：id/name/nodeId/enabled/availability/hasData/observedSamples/okSamples/maintenanceDeducted/estimatedDowntimeSeconds/observedHours/expectedHours/coveragePct/...（availability 无数据时为 null）"}},
						"summary":             map[string]any{"type": "object", "description": "汇总：计数、加权/简单平均可用率、totalExpected/evaluated/observed/available/downtime/maintenance 秒数等"},
					},
				},
			},
		},
	}
}

func (s *Server) handleV1OpenAPI(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		fail(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	writeJSON(w, http.StatusOK, v1OpenAPI())
}
