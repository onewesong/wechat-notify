package mcp

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"wechat-notify/internal/store"
	"wechat-notify/internal/webhook"
)

// capture stands in for the webhook-only mux. It accepts nothing but the one
// path MCP is allowed to call, proving that no admin route is reachable.
type capture struct {
	mu      sync.Mutex
	count   int
	path    string
	key     string
	ip      string
	body    string
	errcode int
	errmsg  string
}

func (c *capture) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	b, _ := io.ReadAll(r.Body)
	c.mu.Lock()
	c.count++
	c.path, c.key, c.ip, c.body = r.URL.Path, webhook.PresentedKey(r), webhook.ClientIP(r), string(b)
	code, msg := c.errcode, c.errmsg
	c.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	if r.URL.Path != webhookPath || r.Method != http.MethodPost {
		http.NotFound(w, r)
		return
	}
	if code == 0 {
		msg = "ok"
	}
	fmt.Fprintf(w, `{"errcode":%d,"errmsg":%q}`, code, msg)
}

type fixture struct {
	handler http.Handler
	cap     *capture
	plain   string
}

func newFixture(t *testing.T) fixture {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "notify.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	_, plain, err := st.CreateKey("MCP 测试密钥", "[MCP] ", "", 10, true)
	if err != nil {
		t.Fatal(err)
	}
	cap := &capture{}
	return fixture{handler: New(st, cap, "test", nil), cap: cap, plain: plain}
}

func (f fixture) request(t *testing.T, method, body string, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(method, "/mcp", strings.NewReader(body))
	for k, v := range headers {
		r.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	f.handler.ServeHTTP(w, r)
	return w
}

func (f fixture) post(t *testing.T, body string, key string) map[string]any {
	t.Helper()
	h := map[string]string{
		"Content-Type":         "application/json",
		"Accept":               "application/json, text/event-stream",
		"MCP-Protocol-Version": protocolVersion,
		"X-API-Key":            key,
		"CF-Connecting-IP":     "203.0.113.7",
	}
	if key == "" {
		delete(h, "X-API-Key")
	}
	w := f.request(t, http.MethodPost, body, h)
	var out map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatalf("响应不是 JSON (%d): %s", w.Code, w.Body.String())
	}
	out["_status"] = float64(w.Code)
	return out
}

func resultMap(t *testing.T, out map[string]any) map[string]any {
	t.Helper()
	r, ok := out["result"].(map[string]any)
	if !ok {
		t.Fatalf("没有 result: %v", out)
	}
	return r
}

func errorCode(t *testing.T, out map[string]any) float64 {
	t.Helper()
	e, ok := out["error"].(map[string]any)
	if !ok {
		t.Fatalf("没有 error: %v", out)
	}
	return e["code"].(float64)
}

func TestAuthenticationIsMandatoryForEveryMethod(t *testing.T) {
	f := newFixture(t)
	for _, key := range []string{"", "wn_not_a_real_key"} {
		out := f.post(t, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}`, key)
		if out["_status"] != float64(http.StatusUnauthorized) || errorCode(t, out) != -32001 {
			t.Fatalf("key=%q 应被 401 拒绝: %v", key, out)
		}
		out = f.post(t, `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`, key)
		if out["_status"] != float64(http.StatusUnauthorized) {
			t.Fatalf("tools/list 也必须鉴权: %v", out)
		}
	}
	if f.cap.count != 0 {
		t.Fatal("未鉴权请求不应触达 webhook")
	}
}

func TestInitializeToolsListAndCapabilityBoundary(t *testing.T) {
	f := newFixture(t)
	out := f.post(t, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"test","version":"1"}}}`, f.plain)
	r := resultMap(t, out)
	if r["protocolVersion"] != protocolVersion {
		t.Fatalf("协议版本协商错误: %v", r["protocolVersion"])
	}
	caps := r["capabilities"].(map[string]any)
	if _, ok := caps["tools"]; !ok {
		t.Fatal("必须声明 tools 能力")
	}
	if _, ok := caps["resources"]; ok {
		t.Fatal("不应声明 resources 能力")
	}
	if _, ok := caps["prompts"]; ok {
		t.Fatal("不应声明 prompts 能力")
	}
	if !strings.Contains(r["instructions"].(string), "MCP 测试密钥") {
		t.Fatal("initialize 未绑定/回显 API Key 身份")
	}

	out = f.post(t, `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`, f.plain)
	tools := resultMap(t, out)["tools"].([]any)
	if len(tools) != 1 || tools[0].(map[string]any)["name"] != toolName {
		t.Fatalf("只允许暴露一个工具: %v", tools)
	}
	out = f.post(t, `{"jsonrpc":"2.0","id":3,"method":"resources/list"}`, f.plain)
	if errorCode(t, out) != -32601 {
		t.Fatal("resources/list 必须 method not found")
	}
	out = f.post(t, `{"jsonrpc":"2.0","id":4,"method":"ping"}`, f.plain)
	if len(resultMap(t, out)) != 0 {
		t.Fatalf("ping 应返回空 result: %v", out)
	}
	if f.cap.count != 0 {
		t.Fatal("initialize/tools/list/ping 都不应触发 webhook 调用")
	}
}

func TestToolCallOnlyReachesWebhookSend(t *testing.T) {
	f := newFixture(t)
	out := f.post(t, `{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"send_wechat_message","arguments":{"content":"MCP 测试消息","msgtype":"markdown"}}}`, f.plain)
	r := resultMap(t, out)
	if r["isError"] != false {
		t.Fatalf("调用应成功: %v", r)
	}
	sc := r["structuredContent"].(map[string]any)
	if sc["errcode"] != float64(0) {
		t.Fatalf("errcode 应为 0: %v", sc)
	}
	if f.cap.count != 1 || f.cap.path != webhookPath {
		t.Fatalf("只应调用一次 webhook send，实际 count=%d path=%s", f.cap.count, f.cap.path)
	}
	if f.cap.key != f.plain {
		t.Fatal("MCP 必须使用同一把 API Key 绑定身份")
	}
	if f.cap.ip != "203.0.113.7" {
		t.Fatalf("来源 IP 未透传给消息记录: %q", f.cap.ip)
	}
	var body map[string]any
	if err := json.Unmarshal([]byte(f.cap.body), &body); err != nil {
		t.Fatal(err)
	}
	if body["msgtype"] != "markdown" || body["markdown"].(map[string]any)["content"] != "MCP 测试消息" {
		t.Fatalf("转发体不是企微 webhook 格式: %v", body)
	}
}

func TestToolCallErrorsAndValidation(t *testing.T) {
	f := newFixture(t)
	out := f.post(t, `{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"list_api_keys","arguments":{}}}`, f.plain)
	if errorCode(t, out) != -32602 || f.cap.count != 0 {
		t.Fatalf("未知工具必须被拒绝且不得触达 webhook: %v", out)
	}
	out = f.post(t, `{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"send_wechat_message","arguments":{"content":"  "}}}`, f.plain)
	if errorCode(t, out) != -32602 || f.cap.count != 0 {
		t.Fatalf("空 content 必须被拒绝: %v", out)
	}
	out = f.post(t, `{"jsonrpc":"2.0","id":8,"method":"tools/call","params":{"name":"send_wechat_message","arguments":{"content":"x","msgtype":"image"}}}`, f.plain)
	if errorCode(t, out) != -32602 {
		t.Fatalf("非法 msgtype 必须被拒绝: %v", out)
	}

	f.cap.errcode, f.cap.errmsg = 45009, "rate limit exceeded for this api key"
	out = f.post(t, `{"jsonrpc":"2.0","id":9,"method":"tools/call","params":{"name":"send_wechat_message","arguments":{"content":"hi"}}}`, f.plain)
	r := resultMap(t, out)
	if r["isError"] != true || r["structuredContent"].(map[string]any)["errcode"] != float64(45009) {
		t.Fatalf("webhook 错误应转成 isError: %v", r)
	}
	if f.cap.count != 1 {
		t.Fatalf("只应有一次真实 webhook 调用，实际 %d", f.cap.count)
	}
}

func TestTransportGuards(t *testing.T) {
	f := newFixture(t)
	body := `{"jsonrpc":"2.0","method":"notifications/initialized"}`
	if w := f.request(t, http.MethodPost, body, map[string]string{"X-API-Key": f.plain}); w.Code != http.StatusAccepted || w.Body.Len() != 0 {
		t.Fatalf("通知应返回 202 空体，实际 %d %q", w.Code, w.Body.String())
	}
	if w := f.request(t, http.MethodPost, body, map[string]string{"X-API-Key": f.plain, "Origin": "https://evil.example"}); w.Code != http.StatusForbidden {
		t.Fatalf("非法 Origin 应 403，实际 %d", w.Code)
	}
	if w := f.request(t, http.MethodPost, body, map[string]string{"X-API-Key": f.plain, "MCP-Protocol-Version": "1999-01-01"}); w.Code != http.StatusBadRequest {
		t.Fatalf("不支持的协议版本应 400，实际 %d", w.Code)
	}
	for _, method := range []string{http.MethodGet, http.MethodDelete} {
		if w := f.request(t, method, "", map[string]string{"X-API-Key": f.plain}); w.Code != http.StatusMethodNotAllowed {
			t.Fatalf("%s 应 405，实际 %d", method, w.Code)
		}
	}
	if f.cap.count != 0 {
		t.Fatal("传输层探测不应触达 webhook")
	}
}

func TestToolCallMedia(t *testing.T) {
	f := newFixture(t)
	out := f.post(t, `{"jsonrpc":"2.0","id":20,"method":"tools/call","params":{"name":"send_wechat_message","arguments":{"msgtype":"image","media_url":"https://example.com/a.png","md5":"d41d8cd98f00b204e9800998ecf8427e"}}}`, f.plain)
	if resultMap(t, out)["isError"] != false {
		t.Fatalf("图片调用应成功: %v", out)
	}
	if f.cap.count != 1 || f.cap.path != webhookPath || f.cap.key != f.plain {
		t.Fatal("媒体调用也必须走同一 webhook 与同一 API Key")
	}
	var body map[string]any
	if err := json.Unmarshal([]byte(f.cap.body), &body); err != nil {
		t.Fatal(err)
	}
	img, ok := body["image"].(map[string]any)
	if body["msgtype"] != "image" || !ok || img["url"] != "https://example.com/a.png" || img["md5"] != "d41d8cd98f00b204e9800998ecf8427e" {
		t.Fatalf("媒体转发体不正确: %v", body)
	}

	out = f.post(t, `{"jsonrpc":"2.0","id":21,"method":"tools/call","params":{"name":"send_wechat_message","arguments":{"msgtype":"video","media_base64":"AAAA","file_name":"clip.mp4"}}}`, f.plain)
	if resultMap(t, out)["isError"] != false {
		t.Fatalf("视频调用应成功: %v", out)
	}
	body = nil
	_ = json.Unmarshal([]byte(f.cap.body), &body)
	vid := body["video"].(map[string]any)
	if body["msgtype"] != "video" || vid["base64"] != "AAAA" || vid["file_name"] != "clip.mp4" {
		t.Fatalf("视频转发体不正确: %v", body)
	}

	out = f.post(t, `{"jsonrpc":"2.0","id":22,"method":"tools/call","params":{"name":"send_wechat_message","arguments":{"msgtype":"file"}}}`, f.plain)
	if errorCode(t, out) != -32602 {
		t.Fatalf("缺少 media_url/media_base64 应报错: %v", out)
	}
	out = f.post(t, `{"jsonrpc":"2.0","id":23,"method":"tools/call","params":{"name":"send_wechat_message","arguments":{"msgtype":"text"}}}`, f.plain)
	if errorCode(t, out) != -32602 {
		t.Fatalf("text 缺少 content 应报错: %v", out)
	}
}
