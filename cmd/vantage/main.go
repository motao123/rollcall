// Command vantage 是多视角探测 worker：独立部署在另一网络位置（不同地区
// VPS / 机房），定期从控制端拉取服务探测目标并上报结果。
//
// 与 Agent 的区别：
//   - 独立的二进制、独立的令牌（X-Vantage-Token），不复用 Agent 上报通道；
//   - 只读拉取探测目标 + 上报结果，不接收任何管理指令、不上报主机指标；
//   - 默认只做与服务端相同的出站探测（probe.Runner），受 netguard 约束。
package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"time"

	"github.com/motao123/rollcall/internal/model"
	"github.com/motao123/rollcall/internal/probe"
	"github.com/motao123/rollcall/internal/version"
)

type targetsResp struct {
	Worker struct {
		ID     string `json:"id"`
		Name   string `json:"name"`
		Region string `json:"region"`
	} `json:"worker"`
	Services []model.Service `json:"services"`
}

type resultItem struct {
	ServiceID string `json:"serviceId"`
	OK        bool   `json:"ok"`
	LatencyMs int    `json:"latencyMs"`
	Status    int    `json:"status"`
	CertDays  int    `json:"certDays"`
	Detail    string `json:"detail"`
}

func main() {
	server := flag.String("server", "", "控制端地址，例如 https://rollcall.example.com")
	token := flag.String("token", "", "多视角探测令牌（面板创建 worker 时获得）")
	interval := flag.Int("interval", 60, "轮询间隔（秒，10–3600）")
	insecure := flag.Bool("insecure", false, "跳过 TLS 证书校验（自签名/测试环境）")
	allowPrivate := flag.Bool("allow-private", false, "允许探测回环/私网目标（内网自建服务）")
	showVersion := flag.Bool("version", false, "显示版本号后退出")
	flag.Parse()
	if *showVersion {
		fmt.Println("rollcall-vantage " + version.Version)
		return
	}
	base := strings.TrimRight(strings.TrimSpace(*server), "/")
	if base == "" || strings.TrimSpace(*token) == "" {
		log.Fatal("必须提供 -server 与 -token（在面板创建多视角探测 worker 后获得）")
	}
	if !strings.HasPrefix(base, "http://") && !strings.HasPrefix(base, "https://") {
		log.Fatal("-server 必须以 http:// 或 https:// 开头")
	}
	if *interval < 10 || *interval > 3600 {
		log.Fatal("-interval 必须在 10–3600 秒之间")
	}
	client := &http.Client{
		Timeout: 20 * time.Second,
		Transport: &http.Transport{
			TLSClientConfig: &tls.Config{InsecureSkipVerify: *insecure},
		},
		// 不跟随重定向：避免令牌被转发到其它主机
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	runner := probe.NewRunner(probe.Config{AllowPrivate: *allowPrivate, InsecureTLS: *insecure})

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	log.Printf("多视角探测 worker 启动：server=%s interval=%ds version=%s", base, *interval, version.Version)
	for {
		if err := runOnce(ctx, client, base, *token, runner); err != nil {
			log.Printf("本轮探测失败: %v", err)
		}
		select {
		case <-ctx.Done():
			log.Println("收到退出信号，停止")
			return
		case <-time.After(time.Duration(*interval) * time.Second):
		}
	}
}

func runOnce(ctx context.Context, client *http.Client, base, token string, runner *probe.Runner) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/api/vantage/targets", nil)
	if err != nil {
		return err
	}
	req.Header.Set("X-Vantage-Token", token)
	req.Header.Set("User-Agent", "rollcall-vantage/"+version.Version)
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("拉取探测目标: %w", err)
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("拉取探测目标: HTTP %d %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var tr targetsResp
	if err := json.Unmarshal(body, &tr); err != nil {
		return fmt.Errorf("解析探测目标: %w", err)
	}
	results := make([]resultItem, 0, len(tr.Services))
	for _, sv := range tr.Services {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		r := runner.Do(sv)
		results = append(results, resultItem{
			ServiceID: sv.ID, OK: r.OK, LatencyMs: r.LatencyMs,
			Status: r.Status, CertDays: r.CertDays, Detail: r.Detail,
		})
	}
	payload, err := json.Marshal(map[string]any{"results": results})
	if err != nil {
		return err
	}
	post, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/api/vantage/report", bytes.NewReader(payload))
	if err != nil {
		return err
	}
	post.Header.Set("Content-Type", "application/json")
	post.Header.Set("X-Vantage-Token", token)
	post.Header.Set("User-Agent", "rollcall-vantage/"+version.Version)
	presp, err := client.Do(post)
	if err != nil {
		return fmt.Errorf("上报探测结果: %w", err)
	}
	pbody, _ := io.ReadAll(io.LimitReader(presp.Body, 8<<10))
	presp.Body.Close()
	if presp.StatusCode != http.StatusOK {
		return fmt.Errorf("上报探测结果: HTTP %d %s", presp.StatusCode, strings.TrimSpace(string(pbody)))
	}
	log.Printf("worker=%s 上报 %d 条结果（%d 个启用服务）", tr.Worker.Name, len(results), len(tr.Services))
	return nil
}
