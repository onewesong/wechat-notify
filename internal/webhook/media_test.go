package webhook

import (
	"crypto/md5"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"wechat-notify/internal/ilink"
	"wechat-notify/internal/store"
)

var testPNG = []byte("\x89PNG\r\n\x1a\n" + "fake-png-content-1234567890")
var testMP4 = []byte("\x00\x00\x00\x18ftypmp42" + "fake-mp4-content")

func TestResolveMediaValidation(t *testing.T) {
	b64 := base64.StdEncoding.EncodeToString(testPNG)
	sum := md5.Sum(testPNG)
	md5hex := hex.EncodeToString(sum[:])

	data, name, err := resolveMedia("image", &MediaRef{Base64: "data:image/png;base64," + b64, MD5: md5hex})
	if err != nil || string(data) != string(testPNG) || name != "image.png" {
		t.Fatalf("valid image: %v name=%q", err, name)
	}
	if _, _, err := resolveMedia("image", &MediaRef{Base64: b64, MD5: "deadbeef"}); err == nil {
		t.Fatal("md5 mismatch should fail")
	}
	if _, _, err := resolveMedia("image", &MediaRef{Base64: base64.StdEncoding.EncodeToString([]byte("not an image"))}); err == nil {
		t.Fatal("invalid image magic should fail")
	}
	if _, _, err := resolveMedia("video", &MediaRef{Base64: base64.StdEncoding.EncodeToString(testMP4), FileName: "demo.mp4"}); err != nil {
		t.Fatalf("valid video: %v", err)
	}
	if _, _, err := resolveMedia("file", &MediaRef{Base64: b64, FileName: "report.bin"}); err != nil {
		t.Fatalf("valid file: %v", err)
	}
	if _, _, err := resolveMedia("image", &MediaRef{MediaID: "abc"}); err == nil || !strings.Contains(err.Error(), "url 或 base64") {
		t.Fatalf("media_id should be rejected with hint: %v", err)
	}
	if _, _, err := resolveMedia("image", &MediaRef{Base64: b64, URL: "https://example.com/a.png"}); err == nil {
		t.Fatal("both url and base64 should fail")
	}
	// SSRF guard on URL resolution.
	if _, _, err := resolveMedia("image", &MediaRef{URL: "http://127.0.0.1:9479/health"}); err == nil {
		t.Fatal("loopback URL should be blocked")
	}
	if _, _, err := resolveMedia("image", &MediaRef{URL: "file:///etc/passwd"}); err == nil {
		t.Fatal("non-http URL should be blocked")
	}
}

func TestIsPublicIP(t *testing.T) {
	for _, s := range []string{"127.0.0.1", "10.0.0.1", "192.168.1.1", "172.16.0.1", "169.254.169.254", "100.64.0.1", "::1", "fc00::1"} {
		if isPublicIP(net.ParseIP(s)) {
			t.Fatalf("%s must be blocked", s)
		}
	}
	for _, s := range []string{"1.1.1.1", "8.8.8.8", "2606:4700:4700::1111"} {
		if !isPublicIP(net.ParseIP(s)) {
			t.Fatalf("%s should be allowed", s)
		}
	}
}

func TestWebhookMediaDelivery(t *testing.T) {
	var mu sync.Mutex
	var sent []map[string]any

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ilink/bot/getupdates":
			_ = json.NewEncoder(w).Encode(map[string]any{"errcode": 0})
		case "/ilink/bot/getuploadurl":
			_ = json.NewEncoder(w).Encode(map[string]any{"upload_full_url": "http://" + r.Host + "/cdn/upload"})
		case "/cdn/upload":
			w.Header().Set("x-encrypted-param", "dl-param")
		case "/ilink/bot/sendmessage":
			var body struct {
				Msg map[string]any `json:"msg"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			mu.Lock()
			sent = append(sent, body.Msg)
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"errcode": 0, "message_id": 999})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	dir := t.TempDir()
	state, _ := json.Marshal(ilink.State{
		Token: "tok", BaseURL: srv.URL, UserID: "wxid_me",
		ContextTokens: map[string]string{"wxid_me": "ctx"},
	})
	_ = os.WriteFile(filepath.Join(dir, "state.json"), state, 0600)
	st, err := store.Open(filepath.Join(dir, "notify.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	k, plain, err := st.CreateKey("媒体测试", "[Test]", "note", 10, true)
	if err != nil {
		t.Fatal(err)
	}
	settings, _ := st.Settings()
	settings.PrefixSeparator = " "
	_ = st.SaveSettings(settings)

	il := ilink.New(dir, "http://127.0.0.1:1")
	il.Start()
	h := New(st, il)
	ts := httptest.NewServer(h.Handler())
	defer ts.Close()

	post := func(body any) map[string]any {
		b, _ := json.Marshal(body)
		resp, err := http.Post(ts.URL+"/cgi-bin/webhook/send?key="+plain, "application/json", strings.NewReader(string(b)))
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var out map[string]any
		_ = json.NewDecoder(resp.Body).Decode(&out)
		return out
	}

	sum := md5.Sum(testPNG)
	out := post(map[string]any{
		"msgtype": "image",
		"image": map[string]any{
			"base64": base64.StdEncoding.EncodeToString(testPNG),
			"md5":    hex.EncodeToString(sum[:]),
		},
	})
	if out["errcode"] != float64(0) {
		t.Fatalf("image send failed: %+v", out)
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		if len(sent) >= 2 {
			mu.Unlock()
			break
		}
		mu.Unlock()
		time.Sleep(20 * time.Millisecond)
	}
	mu.Lock()
	got := append([]map[string]any(nil), sent...)
	mu.Unlock()
	if len(got) != 2 {
		t.Fatalf("expected caption + image item, got %d", len(got))
	}
	caption := got[0]["item_list"].([]any)[0].(map[string]any)["text_item"].(map[string]any)["text"].(string)
	if !strings.Contains(caption, "[Test] [图片] image.png") {
		t.Fatalf("unexpected caption: %q", caption)
	}
	img := got[1]["item_list"].([]any)[0].(map[string]any)["image_item"].(map[string]any)
	if img["media"].(map[string]any)["encrypt_query_param"] != "dl-param" {
		t.Fatalf("unexpected image_item: %+v", img)
	}
	msgs, total, _ := st.Messages(10, 0, k.ID)
	if total != 1 || msgs[0].MsgType != "image" || strings.Contains(msgs[0].Content, base64.StdEncoding.EncodeToString(testPNG)) {
		t.Fatalf("bad message record: total=%d %+v", total, msgs)
	}

	out = post(map[string]any{"msgtype": "file", "file": map[string]any{"media_id": "abc"}})
	if out["errcode"] != float64(codeBadParam) {
		t.Fatalf("media_id should be rejected: %+v", out)
	}
	out = post(map[string]any{"msgtype": "file", "file": map[string]any{"url": "http://127.0.0.1:9479/health"}})
	if out["errcode"] != float64(codeBadParam) {
		t.Fatalf("loopback URL should be rejected: %+v", out)
	}
}
