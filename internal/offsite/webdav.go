package offsite

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"sort"
	"strings"
	"time"
)

// webdavTarget 通过 WebDAV 协议上传备份（PUT / GET / DELETE / PROPFIND）。
// 适配 Nextcloud、坚果云、Alist 等任何支持 Basic 认证的 WebDAV 服务。
type webdavTarget struct {
	base   *url.URL
	user   string
	pass   string
	client *http.Client
}

func newWebDAV(cfg Config) (Target, error) {
	u, err := parseTargetURL(cfg.URL)
	if err != nil {
		return nil, err
	}
	return &webdavTarget{
		base:   u,
		user:   cfg.Username,
		pass:   cfg.Password,
		client: newHTTPClient(120 * time.Second),
	}, nil
}

func (t *webdavTarget) Kind() string { return KindWebDAV }

// objectURL 拼出目标文件的 URL：保留 base 的路径前缀，文件名按路径段转义。
func (t *webdavTarget) objectURL(name string) string {
	u := *t.base
	basePath := strings.TrimRight(u.Path, "/")
	if name == "" {
		if basePath == "" {
			basePath = "/"
		}
		u.Path = basePath
	} else {
		u.Path = basePath + "/" + name
	}
	u.RawPath = ""
	return u.String()
}

func (t *webdavTarget) do(ctx context.Context, method, name string, body io.Reader, headers map[string]string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, t.objectURL(name), body)
	if err != nil {
		return nil, errors.New("构造 WebDAV 请求失败")
	}
	req.Header.Set("User-Agent", "rollcall-offsite/1.0")
	if t.user != "" || t.pass != "" {
		req.SetBasicAuth(t.user, t.pass)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := t.client.Do(req)
	if err != nil {
		return nil, errors.New("连接 WebDAV 失败（请检查地址、网络与证书）")
	}
	return resp, nil
}

func webdavError(resp *http.Response, op string) error {
	var status string
	if resp != nil {
		status = resp.Status
	}
	return fmt.Errorf("WebDAV %s失败: HTTP %s", op, status)
}

func (t *webdavTarget) Put(ctx context.Context, name string, data []byte) error {
	resp, err := t.do(ctx, http.MethodPut, name, bytes.NewReader(data), map[string]string{
		"Content-Type": "application/octet-stream",
	})
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusCreated && resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusNoContent {
		return webdavError(resp, "上传")
	}
	return nil
}

func (t *webdavTarget) Get(ctx context.Context, name string) ([]byte, error) {
	resp, err := t.do(ctx, http.MethodGet, name, nil, nil)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		_ = resp.Body.Close()
		return nil, webdavError(resp, "下载")
	}
	data, err := readObject(resp)
	if err != nil {
		return nil, err
	}
	return data, nil
}

func (t *webdavTarget) Delete(ctx context.Context, name string) error {
	resp, err := t.do(ctx, http.MethodDelete, name, nil, nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusNoContent || resp.StatusCode == http.StatusOK {
		return nil
	}
	return webdavError(resp, "删除")
}

type davMultistatus struct {
	Responses []davResponse `xml:"response"`
}

type davResponse struct {
	Href     string `xml:"href"`
	Propstat []struct {
		Prop struct {
			Length string `xml:"getcontentlength"`
		} `xml:"prop"`
	} `xml:"propstat"`
}

const davPropfindBody = `<?xml version="1.0" encoding="utf-8"?>
<d:propfind xmlns:d="DAV:"><d:prop><d:getcontentlength/></d:prop></d:propfind>`

func (t *webdavTarget) List(ctx context.Context) ([]Object, error) {
	resp, err := t.do(ctx, "PROPFIND", "", strings.NewReader(davPropfindBody), map[string]string{
		"Depth":        "1",
		"Content-Type": "application/xml; charset=utf-8",
	})
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusMultiStatus && resp.StatusCode != http.StatusOK {
		return nil, webdavError(resp, "列目录")
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, errors.New("读取 WebDAV 目录列表失败")
	}
	var ms davMultistatus
	if err := xml.Unmarshal(raw, &ms); err != nil {
		return nil, errors.New("解析 WebDAV 目录列表失败")
	}
	out := make([]Object, 0, len(ms.Responses))
	for _, r := range ms.Responses {
		href := strings.TrimSpace(r.Href)
		if href == "" {
			continue
		}
		// href 可能是绝对 URL 或绝对路径；统一取最后一段并解码。
		u, err := url.Parse(href)
		if err != nil {
			continue
		}
		name := path.Base(strings.TrimRight(u.Path, "/"))
		if !IsBackupName(name) {
			continue
		}
		var size int64
		for _, ps := range r.Propstat {
			if ps.Prop.Length != "" {
				_, _ = fmt.Sscanf(ps.Prop.Length, "%d", &size)
				break
			}
		}
		out = append(out, Object{Name: name, Size: size})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name > out[j].Name })
	return out, nil
}
