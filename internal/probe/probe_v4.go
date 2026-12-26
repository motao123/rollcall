package probe

// 探测能力扩展（v1.76.0）：对标 Gatus 的 network（地址族）与 STARTTLS 探测。
//
//   - ipVersion：所有探测类型通用，""（自动）/ "4" / "6"。
//     HTTP 通过 context 把地址族传给 Transport.DialContext；TCP/TLS/NTP 直接拼
//     tcp4/tcp6/udp4/udp6；DNS 约束解析器拨号协议族并按 auto 记录类型选 A/AAAA；
//     ICMP 过滤解析结果。
//   - tlsStartTls：TLS 探测先完成 SMTP / IMAP / POP3 的 STARTTLS 协商再升级握手，
//     用于 587 / 143 / 110 等明文端口上的证书与可用性监控。

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"

	"github.com/motao123/rollcall/internal/model"
)

// familyCtxKey 是 HTTP 探测把地址族传给 Transport.DialContext 的 context key。
type familyCtxKey struct{}

// serviceFamily 返回探测限定的地址族：'4' / '6'；未限定（自动）返回 0。
func serviceFamily(sv model.Service) byte {
	switch strings.TrimSpace(sv.IPVersion) {
	case "4":
		return '4'
	case "6":
		return '6'
	}
	return 0
}

// networkFor 给基础网络名追加地址族后缀：tcp -> tcp6、udp -> udp4。
// 已有后缀的先剥掉再拼，避免出现 tcp44。
func networkFor(fam byte, base string) string {
	if fam == 0 {
		return base
	}
	base = strings.TrimRight(base, "46")
	return base + string(fam)
}

// maxStartTLSLine 是 STARTTLS 协商阶段单行响应的长度上限，防止恶意服务端
// 用超长行撑爆内存。
const maxStartTLSLine = 1024

// bufferedConn 让 TLS 握手先消费 bufio 已缓冲的字节，再回落到原连接。
// STARTTLS 协商用 bufio 读取响应，可能多读进几个字节（例如服务端紧接着
// 发来的 TLS 记录），直接交给 tls.Client 会丢掉这部分导致握手失败。
type bufferedConn struct {
	net.Conn
	r *bufio.Reader
}

func (b *bufferedConn) Read(p []byte) (int, error) { return b.r.Read(p) }

// startTLSUpgrade 在已建立的明文连接上完成 STARTTLS 协商，返回可直接用于
// tls.Client 的连接。调用方负责设置连接 deadline。
func startTLSUpgrade(conn net.Conn, proto string) (net.Conn, error) {
	br := bufio.NewReaderSize(conn, 4096)
	switch strings.ToLower(strings.TrimSpace(proto)) {
	case "smtp":
		if err := smtpStartTLS(conn, br); err != nil {
			return nil, err
		}
	case "imap":
		if err := imapStartTLS(conn, br); err != nil {
			return nil, err
		}
	case "pop3":
		if err := pop3StartTLS(conn, br); err != nil {
			return nil, err
		}
	default:
		return nil, errors.New("tls STARTTLS 只能是 smtp / imap / pop3")
	}
	return &bufferedConn{Conn: conn, r: br}, nil
}

// readStartTLSLine 读取一行文本响应（去 CRLF），限制单行长度。
func readStartTLSLine(br *bufio.Reader) (string, error) {
	line, err := br.ReadString('\n')
	if err != nil {
		if err == io.EOF && line != "" {
			return strings.TrimRight(line, "\r\n"), nil
		}
		return "", err
	}
	if len(line) > maxStartTLSLine {
		return "", errors.New("STARTTLS 响应行过长")
	}
	return strings.TrimRight(line, "\r\n"), nil
}

func smtpStartTLS(conn net.Conn, br *bufio.Reader) error {
	// 1. 欢迎信息：220 单行或多行（"220-" 续行，"220 " 结束）。
	if _, err := readSMTPMultiline(br, "220"); err != nil {
		return fmt.Errorf("SMTP 欢迎信息异常：%w", err)
	}
	// 2. EHLO 获取能力列表，确认服务端声明了 STARTTLS。
	if _, err := io.WriteString(conn, "EHLO rollcall.probe\r\n"); err != nil {
		return fmt.Errorf("发送 EHLO 失败：%w", err)
	}
	lines, err := readSMTPMultiline(br, "250")
	if err != nil {
		return fmt.Errorf("SMTP EHLO 失败：%w", err)
	}
	advertised := false
	for _, line := range lines {
		if len(line) > 4 && strings.EqualFold(strings.TrimSpace(line[4:]), "STARTTLS") {
			advertised = true
			break
		}
	}
	if !advertised {
		return errors.New("SMTP 服务器未声明 STARTTLS 支持")
	}
	// 3. STARTTLS：期望 220，随后即可开始 TLS 握手。
	if _, err := io.WriteString(conn, "STARTTLS\r\n"); err != nil {
		return fmt.Errorf("发送 STARTTLS 失败：%w", err)
	}
	if _, err := readSMTPMultiline(br, "220"); err != nil {
		return fmt.Errorf("STARTTLS 被拒绝：%w", err)
	}
	return nil
}

// readSMTPMultiline 读取一条（可能多行的）SMTP 响应，直到状态码带空格结束行，
// 并校验状态码等于 want。返回所有响应行（含状态码前缀）。
func readSMTPMultiline(br *bufio.Reader, want string) ([]string, error) {
	var lines []string
	for i := 0; i < 64; i++ {
		line, err := readStartTLSLine(br)
		if err != nil {
			return lines, err
		}
		if len(line) < 3 {
			return lines, fmt.Errorf("响应格式异常：%q", clipText(line, 40))
		}
		code := line[:3]
		lines = append(lines, line)
		if len(line) == 3 || line[3] == ' ' {
			if code != want {
				return lines, fmt.Errorf("返回 %s（期望 %s）", code, want)
			}
			return lines, nil
		}
		if line[3] != '-' {
			return lines, fmt.Errorf("响应格式异常：%q", clipText(line, 40))
		}
	}
	return lines, errors.New("SMTP 响应行过多")
}

func imapStartTLS(conn net.Conn, br *bufio.Reader) error {
	greeting, err := readStartTLSLine(br)
	if err != nil {
		return fmt.Errorf("IMAP 问候读取失败：%w", err)
	}
	if !strings.HasPrefix(strings.ToUpper(strings.TrimSpace(greeting)), "* OK") {
		return fmt.Errorf("IMAP 问候异常：%q", clipText(greeting, 60))
	}
	if _, err := io.WriteString(conn, "a001 STARTTLS\r\n"); err != nil {
		return fmt.Errorf("发送 STARTTLS 失败：%w", err)
	}
	for i := 0; i < 16; i++ {
		line, err := readStartTLSLine(br)
		if err != nil {
			return fmt.Errorf("STARTTLS 响应读取失败：%w", err)
		}
		up := strings.ToUpper(strings.TrimSpace(line))
		if strings.HasPrefix(up, "A001 ") {
			if strings.HasPrefix(up, "A001 OK") {
				return nil
			}
			return fmt.Errorf("IMAP STARTTLS 被拒绝：%q", clipText(line, 60))
		}
		if strings.HasPrefix(up, "* BYE") {
			return fmt.Errorf("IMAP 服务关闭连接：%q", clipText(line, 60))
		}
	}
	return errors.New("IMAP STARTTLS 未收到标记响应")
}

func pop3StartTLS(conn net.Conn, br *bufio.Reader) error {
	greeting, err := readStartTLSLine(br)
	if err != nil {
		return fmt.Errorf("POP3 问候读取失败：%w", err)
	}
	if !strings.HasPrefix(strings.ToUpper(strings.TrimSpace(greeting)), "+OK") {
		return fmt.Errorf("POP3 问候异常：%q", clipText(greeting, 60))
	}
	if _, err := io.WriteString(conn, "STLS\r\n"); err != nil {
		return fmt.Errorf("发送 STLS 失败：%w", err)
	}
	line, err := readStartTLSLine(br)
	if err != nil {
		return fmt.Errorf("STLS 响应读取失败：%w", err)
	}
	if !strings.HasPrefix(strings.ToUpper(strings.TrimSpace(line)), "+OK") {
		return fmt.Errorf("POP3 STLS 被拒绝：%q", clipText(line, 60))
	}
	return nil
}
