package web

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/motao123/rollcall/internal/model"
	"github.com/motao123/rollcall/internal/probe"
	"github.com/motao123/rollcall/internal/store"
)

// ---------- 服务探测管理 API ----------

// maxServiceBodyBytes 是新增/编辑服务请求体的上限。v1.81.0 起服务可携带
// 断言数组与最多 10 步的多步流程（每步请求体 ≤4KB、请求头 ≤8KB、断言 ≤20 条、
// 提取变量 ≤10 个）；按最坏 JSON 转义（控制字符 6 倍膨胀）估算合法配置上限
// 约 850KB，旧的 16KB 上限会误伤合法配置，因此放宽到 1MB（仅管理员可写）。
const maxServiceBodyBytes = 1 << 20

func (s *Server) handleAdminServices(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, 200, s.st.Services())

	case http.MethodPost:
		body := http.MaxBytesReader(w, r.Body, maxServiceBodyBytes)
		// Enabled 用指针接收，以区分"未提供"（默认启用）与"显式 false"
		var req struct {
			ID               string                 `json:"id"`
			NodeID           string                 `json:"nodeId"`
			Name             string                 `json:"name"`
			Type             string                 `json:"type"`
			Target           string                 `json:"target"`
			Interval         int                    `json:"interval"`
			Enabled          *bool                  `json:"enabled"`
			Method           string                 `json:"method"`
			Headers          map[string]string      `json:"headers"`
			Body             string                 `json:"body"`
			AssertKeyword    string                 `json:"assertKeyword"`
			AssertJSONPath   string                 `json:"assertJsonPath"`
			AssertJSONEquals string                 `json:"assertJsonEquals"`
			AssertStatus     string                 `json:"assertStatus"`
			AssertMaxMs      int                    `json:"assertMaxMs"`
			Retries          int                    `json:"retries"`
			DNSRecord        string                 `json:"dnsRecord"`
			DNSExpect        string                 `json:"dnsExpect"`
			TCPSend          string                 `json:"tcpSend"`
			TCPExpect        string                 `json:"tcpExpect"`
			NTPMaxOffsetMs   int                    `json:"ntpMaxOffsetMs"`
			NoRedirects      bool                   `json:"noRedirects"`
			HostHeader       string                 `json:"hostHeader"`
			AssertHeader     string                 `json:"assertHeader"`
			TLSMinDays       int                    `json:"tlsMinDays"`
			TLSServerName    string                 `json:"tlsServerName"`
			IPVersion        string                 `json:"ipVersion"`
			TLSStartTLS      string                 `json:"tlsStartTls"`
			TLSMinVersion    string                 `json:"tlsMinVersion"`
			SNMPOID          string                 `json:"snmpOid"`
			SNMPCommunity    string                 `json:"snmpCommunity"`
			SNMPExpect       string                 `json:"snmpExpect"`
			Assertions       []model.ProbeAssertion `json:"assertions"`
			Steps            []model.ServiceStep    `json:"steps"`
		}
		dec := json.NewDecoder(body)
		dec.DisallowUnknownFields()
		if err := dec.Decode(&req); err != nil {
			fail(w, 400, "bad json: "+err.Error())
			return
		}
		in := model.Service{
			ID: req.ID, NodeID: req.NodeID, Name: req.Name,
			Type: req.Type, Target: req.Target, Interval: req.Interval,
			Enabled: true, // 默认启用
			Method:  req.Method, Headers: req.Headers, Body: req.Body,
			AssertKeyword: req.AssertKeyword, AssertJSONPath: req.AssertJSONPath, AssertJSONEquals: req.AssertJSONEquals,
			AssertStatus: req.AssertStatus, AssertMaxMs: req.AssertMaxMs, Retries: req.Retries,
			DNSRecord: req.DNSRecord, DNSExpect: req.DNSExpect,
			TCPSend: req.TCPSend, TCPExpect: req.TCPExpect, NTPMaxOffsetMs: req.NTPMaxOffsetMs,
			NoRedirects: req.NoRedirects, HostHeader: req.HostHeader, AssertHeader: req.AssertHeader,
			TLSMinDays: req.TLSMinDays, TLSServerName: req.TLSServerName,
			IPVersion: req.IPVersion, TLSStartTLS: req.TLSStartTLS, TLSMinVersion: req.TLSMinVersion,
			SNMPOID: req.SNMPOID, SNMPCommunity: req.SNMPCommunity, SNMPExpect: req.SNMPExpect,
			Assertions: req.Assertions, Steps: req.Steps,
		}
		if req.Enabled != nil {
			in.Enabled = *req.Enabled
		}
		if msg := s.normalizeService(&in); msg != "" {
			fail(w, 400, msg)
			return
		}
		if in.ID == "" {
			in.ID = store.NewID("s")
		}
		// 客户端自带 ID 时按「新建」处理：已存在必须报 409，
		// 不能让一次复制粘贴的 POST 静默覆盖线上服务配置。
		if req.ID != "" && !s.st.CreateService(&in) {
			fail(w, 409, "service id already exists")
			return
		}
		if req.ID == "" {
			s.st.UpsertService(&in)
		}
		writeJSON(w, 201, in)

	default:
		fail(w, 405, "method not allowed")
	}
}

// normalizeService 统一校验并规整服务定义，POST 与 PUT 共用。
func (s *Server) normalizeService(in *model.Service) string {
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" {
		return "name is required"
	}
	typ := strings.ToLower(strings.TrimSpace(in.Type))
	switch typ {
	case "http", "https", "tcp", "dns", "icmp", "ntp", "tls", "domain", "snmp":
	default:
		return "type 必须是 http / https / tcp / dns / icmp / ntp / tls / domain / snmp"
	}
	in.Type = typ
	in.Target = strings.TrimSpace(in.Target)
	if in.Target == "" {
		return "target is required"
	}
	if in.Interval <= 0 {
		in.Interval = 60
	}
	if in.Interval < 10 {
		return "interval 不能小于 10 秒"
	}
	if in.Interval > 86400 {
		return "interval 不能超过 86400 秒"
	}
	// HTTP/HTTPS 专属选项：规整取值；非 HTTP 类型一律清空（编辑时切换类型
	// 不必手工清理残留字段）。校验独立于 runner，runner 未启用时同样生效。
	if in.Type != "http" && in.Type != "https" {
		in.Method, in.Headers, in.Body = "", nil, ""
		in.AssertKeyword, in.AssertJSONPath, in.AssertJSONEquals = "", "", ""
		in.AssertStatus, in.AssertMaxMs = "", 0
		in.NoRedirects, in.HostHeader, in.AssertHeader = false, "", ""
		// v1.81.0：断言数组 v2 与多步流程仅属于 HTTP/HTTPS；切换类型时清空残留。
		in.Assertions, in.Steps = nil, nil
	} else {
		in.Method = strings.ToUpper(strings.TrimSpace(in.Method))
		if in.Method == "" {
			in.Method = http.MethodGet
		}
		if len(in.Headers) > 0 {
			cleaned := make(map[string]string, len(in.Headers))
			for k, v := range in.Headers {
				cleaned[strings.TrimSpace(k)] = strings.TrimSpace(v)
			}
			in.Headers = cleaned
		} else {
			in.Headers = nil
		}
		// Body 保持原样：请求体里的空白/换行可能是协议要求的一部分。
		in.AssertKeyword = strings.TrimSpace(in.AssertKeyword)
		in.AssertJSONPath = strings.TrimSpace(in.AssertJSONPath)
		in.AssertJSONEquals = strings.TrimSpace(in.AssertJSONEquals)
		in.AssertStatus = strings.TrimSpace(in.AssertStatus)
		in.HostHeader = strings.TrimSpace(in.HostHeader)
		in.AssertHeader = strings.TrimSpace(in.AssertHeader)
		// v1.81.0：断言 v2 与多步流程统一走 probe 的规范化/校验，入库即规范形态；
		// 错误信息带「断言 #N」「第 N 步」定位，runner 未启用时也在这里拦截。
		na, err := probe.NormalizeAssertions(in.Assertions)
		if err != nil {
			// 多步模式下顶层 assertions 不执行：与 probe.ValidateHTTPOptions
			// 一致，不因残留/不完整的顶层断言行拒绝保存；合法时仍规范化。
			if len(in.Steps) == 0 {
				return err.Error()
			}
		} else {
			in.Assertions = na
		}
		ns, err := probe.NormalizeSteps(in.Steps)
		if err != nil {
			return err.Error()
		}
		in.Steps = ns
	}
	if in.Type != "dns" {
		in.DNSRecord, in.DNSExpect = "", ""
	} else {
		in.DNSRecord = strings.ToLower(strings.TrimSpace(in.DNSRecord))
		if in.DNSRecord == "auto" {
			in.DNSRecord = ""
		}
		in.DNSExpect = strings.TrimSpace(in.DNSExpect)
	}
	if in.Type != "tcp" {
		in.TCPSend, in.TCPExpect = "", ""
	}
	if in.Type != "ntp" {
		in.NTPMaxOffsetMs = 0
	}
	if in.Type != "tls" {
		in.TLSMinDays, in.TLSServerName, in.TLSStartTLS, in.TLSMinVersion = 0, "", "", ""
	} else {
		in.TLSServerName = strings.TrimSpace(in.TLSServerName)
		in.TLSStartTLS = strings.ToLower(strings.TrimSpace(in.TLSStartTLS))
		if in.TLSStartTLS == "none" {
			in.TLSStartTLS = ""
		}
		in.TLSMinVersion = strings.TrimSpace(in.TLSMinVersion)
	}
	// v1.77.0：SNMP 探测专属选项，非 snmp 类型一律清空。
	if in.Type != "snmp" {
		in.SNMPOID, in.SNMPCommunity, in.SNMPExpect = "", "", ""
	} else {
		in.SNMPOID = strings.TrimSpace(in.SNMPOID)
		in.SNMPCommunity = strings.TrimSpace(in.SNMPCommunity)
		in.SNMPExpect = strings.TrimSpace(in.SNMPExpect)
	}
	// IP 协议族（所有探测类型通用）："" 自动 / "4" 仅 IPv4 / "6" 仅 IPv6。
	in.IPVersion = strings.TrimSpace(in.IPVersion)
	if err := probe.ValidateOptions(*in); err != nil {
		return err.Error()
	}
	if s.runner != nil {
		if err := s.runner.ValidateService(*in); err != nil {
			return err.Error()
		}
	}
	return ""
}

func (s *Server) handleAdminServiceByID(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/api/admin/services/")
	if rest == "" || strings.HasPrefix(rest, "/") {
		fail(w, 400, "missing service id")
		return
	}
	// POST /api/admin/services/{id}/test 立即执行一次探测，不写历史。
	// 结果只用于后台「检测」按钮核对目标与证书状态。
	if id, ok := strings.CutSuffix(rest, "/test"); ok {
		if r.Method != http.MethodPost {
			fail(w, 405, "method not allowed")
			return
		}
		if id == "" || strings.Contains(id, "/") {
			fail(w, 404, "service not found")
			return
		}
		sv, found := s.st.Service(id)
		if !found {
			fail(w, 404, "service not found")
			return
		}
		if s.runner == nil {
			fail(w, 503, "探测执行器未启用")
			return
		}
		writeJSON(w, 200, s.runner.Do(*sv))
		return
	}
	id := rest
	switch r.Method {
	case http.MethodPut:
		old, ok := s.st.Service(id)
		if !ok {
			fail(w, 404, "service not found")
			return
		}
		body := http.MaxBytesReader(w, r.Body, maxServiceBodyBytes)
		// 新增的 HTTP 选项用指针接收：省略（或 null）表示保持原值，
		// 旧客户端（例如只改启停状态的脚本）不会把已配置的请求头/断言清空；
		// 显式传空串 / {} 才表示清除。
		var req struct {
			NodeID           string                  `json:"nodeId"`
			Name             string                  `json:"name"`
			Type             string                  `json:"type"`
			Target           string                  `json:"target"`
			Interval         int                     `json:"interval"`
			Enabled          *bool                   `json:"enabled"`
			Method           *string                 `json:"method"`
			Headers          *map[string]string      `json:"headers"`
			Body             *string                 `json:"body"`
			AssertKeyword    *string                 `json:"assertKeyword"`
			AssertJSONPath   *string                 `json:"assertJsonPath"`
			AssertJSONEquals *string                 `json:"assertJsonEquals"`
			AssertStatus     *string                 `json:"assertStatus"`
			AssertMaxMs      *int                    `json:"assertMaxMs"`
			Retries          *int                    `json:"retries"`
			DNSRecord        *string                 `json:"dnsRecord"`
			DNSExpect        *string                 `json:"dnsExpect"`
			TCPSend          *string                 `json:"tcpSend"`
			TCPExpect        *string                 `json:"tcpExpect"`
			NTPMaxOffsetMs   *int                    `json:"ntpMaxOffsetMs"`
			NoRedirects      *bool                   `json:"noRedirects"`
			HostHeader       *string                 `json:"hostHeader"`
			AssertHeader     *string                 `json:"assertHeader"`
			TLSMinDays       *int                    `json:"tlsMinDays"`
			TLSServerName    *string                 `json:"tlsServerName"`
			IPVersion        *string                 `json:"ipVersion"`
			TLSStartTLS      *string                 `json:"tlsStartTls"`
			TLSMinVersion    *string                 `json:"tlsMinVersion"`
			SNMPOID          *string                 `json:"snmpOid"`
			SNMPCommunity    *string                 `json:"snmpCommunity"`
			SNMPExpect       *string                 `json:"snmpExpect"`
			Assertions       *[]model.ProbeAssertion `json:"assertions"`
			Steps            *[]model.ServiceStep    `json:"steps"`
		}
		dec := json.NewDecoder(body)
		dec.DisallowUnknownFields()
		if err := dec.Decode(&req); err != nil {
			fail(w, 400, "bad json: "+err.Error())
			return
		}
		in := model.Service{
			ID: id, NodeID: req.NodeID, Name: req.Name,
			Type: req.Type, Target: req.Target, Interval: req.Interval,
			// 未提供 enabled 时保持原状态，避免一次编辑把已停用的探测悄悄启用。
			Enabled: old.Enabled,
			// HTTP 选项同样默认沿用旧值（旧快照里的字段为零值时原样保留）。
			Method: old.Method, Headers: old.Headers, Body: old.Body,
			AssertKeyword: old.AssertKeyword, AssertJSONPath: old.AssertJSONPath, AssertJSONEquals: old.AssertJSONEquals,
			AssertStatus: old.AssertStatus, AssertMaxMs: old.AssertMaxMs, Retries: old.Retries,
			DNSRecord: old.DNSRecord, DNSExpect: old.DNSExpect,
			TCPSend: old.TCPSend, TCPExpect: old.TCPExpect, NTPMaxOffsetMs: old.NTPMaxOffsetMs,
			NoRedirects: old.NoRedirects, HostHeader: old.HostHeader, AssertHeader: old.AssertHeader,
			TLSMinDays: old.TLSMinDays, TLSServerName: old.TLSServerName,
			IPVersion: old.IPVersion, TLSStartTLS: old.TLSStartTLS, TLSMinVersion: old.TLSMinVersion,
			SNMPOID: old.SNMPOID, SNMPCommunity: old.SNMPCommunity, SNMPExpect: old.SNMPExpect,
			// v1.81.0：与其它 HTTP 选项一致，省略或 null 保持原值，显式 [] 才清空。
			Assertions: old.Assertions, Steps: old.Steps,
		}
		if req.Method != nil {
			in.Method = *req.Method
		}
		if req.Headers != nil {
			in.Headers = *req.Headers
		}
		if req.Body != nil {
			in.Body = *req.Body
		}
		if req.AssertKeyword != nil {
			in.AssertKeyword = *req.AssertKeyword
		}
		if req.AssertJSONPath != nil {
			in.AssertJSONPath = *req.AssertJSONPath
		}
		if req.AssertJSONEquals != nil {
			in.AssertJSONEquals = *req.AssertJSONEquals
		}
		if req.AssertStatus != nil {
			in.AssertStatus = *req.AssertStatus
		}
		if req.AssertMaxMs != nil {
			in.AssertMaxMs = *req.AssertMaxMs
		}
		if req.Retries != nil {
			in.Retries = *req.Retries
		}
		if req.DNSRecord != nil {
			in.DNSRecord = *req.DNSRecord
		}
		if req.DNSExpect != nil {
			in.DNSExpect = *req.DNSExpect
		}
		if req.TCPSend != nil {
			in.TCPSend = *req.TCPSend
		}
		if req.TCPExpect != nil {
			in.TCPExpect = *req.TCPExpect
		}
		if req.NTPMaxOffsetMs != nil {
			in.NTPMaxOffsetMs = *req.NTPMaxOffsetMs
		}
		if req.NoRedirects != nil {
			in.NoRedirects = *req.NoRedirects
		}
		if req.HostHeader != nil {
			in.HostHeader = *req.HostHeader
		}
		if req.AssertHeader != nil {
			in.AssertHeader = *req.AssertHeader
		}
		if req.TLSMinDays != nil {
			in.TLSMinDays = *req.TLSMinDays
		}
		if req.TLSServerName != nil {
			in.TLSServerName = *req.TLSServerName
		}
		if req.IPVersion != nil {
			in.IPVersion = *req.IPVersion
		}
		if req.TLSStartTLS != nil {
			in.TLSStartTLS = *req.TLSStartTLS
		}
		if req.TLSMinVersion != nil {
			in.TLSMinVersion = *req.TLSMinVersion
		}
		if req.SNMPOID != nil {
			in.SNMPOID = *req.SNMPOID
		}
		if req.SNMPCommunity != nil {
			in.SNMPCommunity = *req.SNMPCommunity
		}
		if req.SNMPExpect != nil {
			in.SNMPExpect = *req.SNMPExpect
		}
		if req.Assertions != nil {
			in.Assertions = *req.Assertions
		}
		if req.Steps != nil {
			in.Steps = *req.Steps
		}
		if req.Enabled != nil {
			in.Enabled = *req.Enabled
		}
		if msg := s.normalizeService(&in); msg != "" {
			fail(w, 400, msg)
			return
		}
		s.st.UpsertService(&in)
		writeJSON(w, 200, in)

	case http.MethodDelete:
		active := s.st.ActiveAlertsByService(id)
		if !s.st.DeleteService(id) {
			fail(w, 404, "service not found")
			return
		}
		if s.engine != nil {
			s.engine.RecoverClosed(active, "服务已删除")
		}
		writeJSON(w, 200, map[string]any{"deleted": id})

	default:
		fail(w, 405, "method not allowed")
	}
}
