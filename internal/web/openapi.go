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
