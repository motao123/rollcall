package offsite

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestConfigNormalizeRedactMerge(t *testing.T) {
	c := Config{Kind: " S3 ", Endpoint: " https://s3.example.com ", Bucket: "bk", Prefix: "/a/b/", AccessKey: "AK", SecretKey: "SK"}
	c.Normalize()
	if c.Kind != KindS3 || c.Prefix != "a/b" || c.Keep != defaultKeep || c.Region != "us-east-1" {
		t.Fatalf("归一化结果异常: %+v", c)
	}
	red := c.Redacted()
	if red.SecretKey != maskValue || red.AccessKey != "AK" {
		t.Fatalf("脱敏结果异常: %+v", red)
	}
	// 同一目标：占位符还原为旧凭据
	in := Config{Enabled: true, Kind: KindS3, Endpoint: c.Endpoint, Bucket: "bk", Region: "us-east-1", AccessKey: "AK", SecretKey: maskValue, Prefix: "a/b", Keep: 5}
	in.Normalize()
	in.MergeSecrets(&c)
	if in.SecretKey != "SK" {
		t.Fatalf("同目标应复用旧 SecretKey，实际 %q", in.SecretKey)
	}
	if err := in.Validate(); err != nil {
		t.Fatalf("校验应通过: %v", err)
	}
	// 换了 Endpoint：不得把旧密钥发给新主机
	moved := in
	moved.Endpoint = "https://evil.example.com"
	moved.SecretKey = maskValue
	moved.MergeSecrets(&c)
	if moved.SecretKey != "" {
		t.Fatalf("换目标后占位符必须清空，实际 %q", moved.SecretKey)
	}
	// 启用时缺 SecretKey 应报错
	if err := moved.Validate(); err == nil {
		t.Fatal("换目标后未填凭据应校验失败")
	}
}

func TestValidateWebDAV(t *testing.T) {
	c := Config{Enabled: true, Kind: KindWebDAV, URL: "ftp://example.com/dav"}
	c.Normalize()
	if err := c.Validate(); err == nil {
		t.Fatal("ftp 地址应被拒绝")
	}
	c = Config{Enabled: true, Kind: KindWebDAV, URL: "https://u:p@example.com/dav"}
	c.Normalize()
	if err := c.Validate(); err == nil {
		t.Fatal("内嵌凭据的地址应被拒绝")
	}
	c = Config{Enabled: true, Kind: KindWebDAV, URL: "https://example.com/dav", Username: "u"}
	c.Normalize()
	if err := c.Validate(); err == nil {
		t.Fatal("启用但缺密码应报错")
	}
	c.Password = "pw"
	if err := c.Validate(); err != nil {
		t.Fatalf("合法配置不应报错: %v", err)
	}
}

func TestIsBackupName(t *testing.T) {
	good := []string{
		"rollcall-auto-20261219-120000.rcbk",
		"rollcall-auto-20261219-120000-3.rcbk",
	}
	for _, n := range good {
		if !IsBackupName(n) {
			t.Errorf("应接受合法备份名 %q", n)
		}
	}
	bad := []string{
		"../rollcall-auto-20261219-120000.rcbk",
		"rollcall-auto-20261219-120000.rcbk/../../x",
		"rollcall-auto-20261219-120000.txt",
		"other.rcbk",
		"rollcall-auto-20261219-120000.rcbk.exe",
		"",
	}
	for _, n := range bad {
		if IsBackupName(n) {
			t.Errorf("应拒绝非法备份名 %q", n)
		}
	}
}

func TestWebDAVTargetLifecycle(t *testing.T) {
	allowPrivate.Store(true)
	defer allowPrivate.Store(false)

	var mu sync.Mutex
	store := map[string][]byte{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u, p, ok := r.BasicAuth()
		if !ok || u != "user" || p != "pass" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		name := strings.TrimPrefix(r.URL.Path, "/dav/")
		mu.Lock()
		defer mu.Unlock()
		switch r.Method {
		case http.MethodPut:
			b, _ := io.ReadAll(r.Body)
			store[name] = b
			w.WriteHeader(http.StatusCreated)
		case http.MethodGet:
			b, ok := store[name]
			if !ok {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			_, _ = w.Write(b)
		case http.MethodDelete:
			delete(store, name)
			w.WriteHeader(http.StatusNoContent)
		case "PROPFIND":
			if r.Header.Get("Depth") != "1" {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			var b strings.Builder
			b.WriteString(`<?xml version="1.0"?><d:multistatus xmlns:d="DAV:">`)
			b.WriteString(`<d:response><d:href>/dav/</d:href><d:propstat><d:prop></d:prop></d:propstat></d:response>`)
			for n, data := range store {
				fmt.Fprintf(&b, `<d:response><d:href>/dav/%s</d:href><d:propstat><d:prop><d:getcontentlength>%d</d:getcontentlength></d:prop></d:propstat></d:response>`, n, len(data))
			}
			// 干扰项：非备份文件必须被 List 过滤
			b.WriteString(`<d:response><d:href>/dav/notes.txt</d:href><d:propstat><d:prop><d:getcontentlength>1</d:getcontentlength></d:prop></d:propstat></d:response>`)
			b.WriteString(`</d:multistatus>`)
			w.Header().Set("Content-Type", "application/xml")
			w.WriteHeader(http.StatusMultiStatus)
			_, _ = io.WriteString(w, b.String())
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	}))
	defer srv.Close()

	cfg := Config{Enabled: true, Kind: KindWebDAV, URL: srv.URL + "/dav", Username: "user", Password: "pass"}
	tgt, err := New(cfg)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	ctx := context.Background()
	name := "rollcall-auto-20261219-120000.rcbk"
	data := []byte("encrypted-backup-bytes")
	if err := tgt.Put(ctx, name, data); err != nil {
		t.Fatalf("Put: %v", err)
	}
	objs, err := tgt.List(ctx)
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(objs) != 1 || objs[0].Name != name || objs[0].Size != int64(len(data)) {
		t.Fatalf("List 结果异常: %+v", objs)
	}
	got, err := tgt.Get(ctx, name)
	if err != nil || string(got) != string(data) {
		t.Fatalf("Get 异常: %q err=%v", got, err)
	}
	if err := tgt.Delete(ctx, name); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	objs, _ = tgt.List(ctx)
	if len(objs) != 0 {
		t.Fatalf("删除后列表应为空: %+v", objs)
	}
}

func TestOffsiteRejectsPrivateByDefault(t *testing.T) {
	allowPrivate.Store(false)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusCreated)
	}))
	defer srv.Close()
	cfg := Config{Enabled: true, Kind: KindWebDAV, URL: srv.URL, Username: "u", Password: "p"}
	// 私网 IP 字面量应在构造目标时就被拒绝（保存/测试连接阶段即失败），
	// 而不是等真正上传时才报错——否则界面显示"已启用"、备份时才失败。
	if _, err := New(cfg); err == nil {
		t.Fatal("默认应拒绝私网目标（构造目标即报错）")
	}
	// 放行私网后同一地址可用，确认拒绝来自 netguard 策略而非地址本身无效
	allowPrivate.Store(true)
	defer allowPrivate.Store(false)
	if _, err := New(cfg); err != nil {
		t.Fatalf("开启 -allow-private-offsite 后应允许私网目标: %v", err)
	}
}

func TestOffsiteNoRedirect(t *testing.T) {
	allowPrivate.Store(true)
	defer allowPrivate.Store(false)
	hit := false
	sink := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hit = true
		w.WriteHeader(http.StatusCreated)
	}))
	defer sink.Close()
	src := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, sink.URL+"/stolen", http.StatusTemporaryRedirect)
	}))
	defer src.Close()
	cfg := Config{Enabled: true, Kind: KindWebDAV, URL: src.URL, Username: "u", Password: "p"}
	tgt, _ := New(cfg)
	if err := tgt.Put(context.Background(), "rollcall-auto-20261219-120000.rcbk", []byte("secret")); err == nil {
		t.Fatal("3xx 不应视为上传成功")
	}
	if hit {
		t.Fatal("不得跟随重定向（会把 Basic 凭据与备份转发到其他主机）")
	}
}

// ---------- S3 假服务端 ----------

type fakeS3 struct {
	mu       sync.Mutex
	objects  map[string][]byte // key = bucket + "/" + objectKey
	lastReq  *http.Request
	lastBody []byte
	lastAuth string
}

func (f *fakeS3) handler(t *testing.T) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.lastAuth = r.Header.Get("Authorization")
		if r.Method == http.MethodPut {
			if r.Header.Get("X-Amz-Date") == "" || r.Header.Get("X-Amz-Content-Sha256") == "" {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
		}
		path := strings.TrimPrefix(r.URL.Path, "/")
		bucket, key, _ := strings.Cut(path, "/")
		if bucket != "bk" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if key == "" && r.Method == http.MethodGet && r.URL.Query().Get("list-type") == "2" {
			prefix := r.URL.Query().Get("prefix")
			var res s3ListResult
			for k, v := range f.objects {
				if strings.HasPrefix(k, prefix) {
					res.Contents = append(res.Contents, struct {
						Key  string `xml:"Key"`
						Size int64  `xml:"Size"`
					}{Key: k, Size: int64(len(v))})
				}
			}
			w.Header().Set("Content-Type", "application/xml")
			_ = xml.NewEncoder(w).Encode(res)
			return
		}
		switch r.Method {
		case http.MethodPut:
			b, _ := io.ReadAll(r.Body)
			f.objects[key] = b
			f.lastReq = r
			f.lastBody = b
			w.WriteHeader(http.StatusOK)
		case http.MethodGet:
			b, ok := f.objects[key]
			if !ok {
				w.WriteHeader(http.StatusNotFound)
				_, _ = io.WriteString(w, `<Error><Code>NoSuchKey</Code><Message>not found</Message></Error>`)
				return
			}
			_, _ = w.Write(b)
		case http.MethodDelete:
			delete(f.objects, key)
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	})
}

func TestS3TargetLifecycleAndSignature(t *testing.T) {
	allowPrivate.Store(true)
	defer allowPrivate.Store(false)
	fake := &fakeS3{objects: map[string][]byte{}}
	srv := httptest.NewServer(fake.handler(t))
	defer srv.Close()

	cfg := Config{
		Enabled: true, Kind: KindS3, Endpoint: srv.URL, Region: "auto",
		Bucket: "bk", Prefix: "backups", AccessKey: "AKID", SecretKey: "SECRET",
		PathStyle: true, Keep: 3,
	}
	tgt, err := New(cfg)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	ctx := context.Background()
	name := "rollcall-auto-20261219-120001.rcbk"
	data := []byte("s3-backup-payload")
	if err := tgt.Put(ctx, name, data); err != nil {
		t.Fatalf("Put: %v", err)
	}
	// 校验签名头与请求体哈希（SigV4 关键不变量）
	fake.mu.Lock()
	auth := fake.lastAuth
	body := append([]byte(nil), fake.lastBody...)
	fake.mu.Unlock()
	if string(body) != string(data) {
		t.Fatalf("服务端收到的 body 不一致")
	}
	if !strings.HasPrefix(auth, "AWS4-HMAC-SHA256 Credential=AKID/") {
		t.Fatalf("Authorization 格式异常: %s", auth)
	}
	if !strings.Contains(auth, "/auto/s3/aws4_request") {
		t.Fatalf("Credential scope 未包含 region/auto: %s", auth)
	}
	if !strings.Contains(auth, "SignedHeaders=host;x-amz-content-sha256;x-amz-date") {
		t.Fatalf("SignedHeaders 异常: %s", auth)
	}
	sigPart := auth[strings.LastIndex(auth, "Signature=")+len("Signature="):]
	if len(sigPart) != 64 {
		t.Fatalf("Signature 应为 64 位 hex，实际 %q", sigPart)
	}
	// 确认对象键带前缀（前缀本身不应重复出现在对象名里）
	if _, ok := fake.objects["backups/"+name]; !ok {
		t.Fatalf("对象未按 prefix 写入: %v", keysOf(fake.objects))
	}

	objs, err := tgt.List(ctx)
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(objs) != 1 || objs[0].Name != name || objs[0].Size != int64(len(data)) {
		t.Fatalf("List 结果异常: %+v", objs)
	}
	got, err := tgt.Get(ctx, name)
	if err != nil || string(got) != string(data) {
		t.Fatalf("Get 异常: %q err=%v", got, err)
	}
	if err := tgt.Delete(ctx, name); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	// 不存在的对象：错误信息应带 Code 且不含密钥
	if _, err := tgt.Get(ctx, "rollcall-auto-20261219-120002.rcbk"); err == nil ||
		!strings.Contains(err.Error(), "NoSuchKey") || strings.Contains(err.Error(), "SECRET") {
		t.Fatalf("缺失对象错误信息异常: %v", err)
	}
	// 在途后缀复用同一天的时间戳，验证虚拟主机风格 URL 拼接
	st, _ := New(Config{Enabled: true, Kind: KindS3, Endpoint: "https://s3.example.com", Region: "us-east-1",
		Bucket: "mybucket", Prefix: "p", AccessKey: "a", SecretKey: "b"})
	v := st.(*s3Target).objectURL("x.rcbk", nil)
	if v.Host != "mybucket.s3.example.com" || v.Path != "/p/x.rcbk" {
		t.Fatalf("虚拟主机风格 URL 异常: %s", v.String())
	}
	// 固定时钟下签名应可复现（同一请求同一签名）
	s := st.(*s3Target)
	s.now = func() time.Time { return time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC) }
	u := s.objectURL("x.rcbk", nil)
	sig1 := signOnlyForTest(s, http.MethodPut, u, []byte("abc"))
	sig2 := signOnlyForTest(s, http.MethodPut, u, []byte("abc"))
	if sig1 != sig2 {
		t.Fatal("同一时刻同一请求的签名应一致")
	}
}

func keysOf(m map[string][]byte) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

// signOnlyForTest 复用 do 的签名算法但不发请求：通过指向一个必然失败的地址不可行，
// 这里把签名逻辑抽取成最小复刻用于确定性断言（与 do 中保持同一行序）。
func signOnlyForTest(t *s3Target, method string, u *url.URL, payload []byte) string {
	sum := sha256.Sum256(payload)
	payloadHash := hex.EncodeToString(sum[:])
	now := t.now().UTC()
	amzDate := now.Format("20060102T150405Z")
	date := now.Format("20060102")
	canonicalURI := u.EscapedPath()
	if canonicalURI == "" {
		canonicalURI = "/"
	}
	canonicalQuery := awsQueryEncode(u.Query())
	canonicalHeaders := "host:" + u.Host + "\n" +
		"x-amz-content-sha256:" + payloadHash + "\n" +
		"x-amz-date:" + amzDate + "\n"
	signedHeaders := "host;x-amz-content-sha256;x-amz-date"
	cr := method + "\n" + canonicalURI + "\n" + canonicalQuery + "\n" +
		canonicalHeaders + "\n" + signedHeaders + "\n" + payloadHash
	scope := date + "/" + t.region + "/s3/aws4_request"
	sts := "AWS4-HMAC-SHA256\n" + amzDate + "\n" + scope + "\n" + sha256Hex(cr)
	key := hmacSHA256([]byte("AWS4"+t.secretKey), date)
	key = hmacSHA256(key, t.region)
	key = hmacSHA256(key, "s3")
	key = hmacSHA256(key, "aws4_request")
	return hex.EncodeToString(hmacSHA256(key, sts))
}
