package commands

import (
	"encoding/json"
	"fmt"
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
	"wechat-notify/internal/webhook"
)

// TestEndToEndFakeILink exercises the full inbound loop against a local fake
// iLink server: getupdates -> OnMessage -> command -> SendTo -> sendmessage,
// plus using the newly created API key through the webhook API. No real WeChat
// session is touched.
func TestEndToEndFakeILink(t *testing.T) {
	var mu sync.Mutex
	var queue []map[string]any
	var sent []map[string]any
	seq := 0

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ilink/bot/getupdates":
			mu.Lock()
			msgs := queue
			queue = nil
			seq++
			buf := fmt.Sprintf("buf-%d", seq)
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{
				"errcode":         0,
				"get_updates_buf": buf,
				"msgs":            msgs,
			})
		case "/ilink/bot/sendmessage":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			mu.Lock()
			sent = append(sent, body)
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"ret": 0, "errcode": 0})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	dir := t.TempDir()
	state, _ := json.Marshal(ilink.State{
		Token:         "fake-token",
		BaseURL:       srv.URL,
		UserID:        "wxid_me",
		AccountID:     "acct_me",
		ContextTokens: map[string]string{"wxid_me": "ctx-wxid_me"},
	})
	if err := os.WriteFile(filepath.Join(dir, "state.json"), state, 0600); err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(filepath.Join(dir, "notify.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	il := ilink.New(dir, "http://127.0.0.1:1")
	h := New(st, il, Options{Version: "vtest"})
	il.SetOnMessage(func(from, contextToken, text string) {
		h.Handle(from, contextToken, text)
	})
	il.Start()

	enqueue := func(from, text string) {
		mu.Lock()
		queue = append(queue, map[string]any{
			"from_user_id":  from,
			"context_token": "ctx-" + from,
			"item_list": []any{map[string]any{
				"type":      1,
				"text_item": map[string]string{"text": text},
			}},
		})
		mu.Unlock()
	}
	// Second message comes from a different sender id to prove no admin gate
	// exists on the channel, and that replies follow the originating context.
	enqueue("wxid_me", "/help")
	enqueue("wxid_other", "/add E2E --prefix \"[E2E] \"")

	deadline := time.Now().Add(15 * time.Second)
	var replies []string
	for time.Now().Before(deadline) {
		mu.Lock()
		if len(sent) >= 2 {
			wantTo := []string{"wxid_me", "wxid_other"}
			wantCtx := []string{"ctx-wxid_me", "ctx-wxid_other"}
			for i, b := range sent {
				msg := b["msg"].(map[string]any)
				if msg["to_user_id"] != wantTo[i] || msg["context_token"] != wantCtx[i] {
					t.Fatalf("reply routed to wrong conversation: %+v", msg)
				}
				items := msg["item_list"].([]any)
				replies = append(replies, items[0].(map[string]any)["text_item"].(map[string]any)["text"].(string))
			}
			mu.Unlock()
			break
		}
		mu.Unlock()
		time.Sleep(100 * time.Millisecond)
	}
	if len(replies) != 2 {
		t.Fatalf("expected 2 replies, got %d", len(replies))
	}
	if !strings.Contains(replies[0], "/add") || strings.Contains(replies[0], "无权限") {
		t.Fatalf("help reply unexpected: %s", replies[0])
	}
	if !strings.Contains(replies[1], "✅ 已创建 Key #1") {
		t.Fatalf("addkey reply unexpected: %s", replies[1])
	}
	plain := strings.Split(replies[1], "\n")[2]

	// Use the freshly created key against the real webhook handler.
	req := httptest.NewRequest(http.MethodPost, "/cgi-bin/webhook/send?key="+plain,
		strings.NewReader(`{"msgtype":"text","text":{"content":"端到端验证"}}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	webhook.New(st, il).Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("webhook status=%d body=%s", rec.Code, rec.Body.String())
	}

	deadline = time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		if len(sent) >= 3 {
			msg := sent[2]["msg"].(map[string]any)
			items := msg["item_list"].([]any)
			text := items[0].(map[string]any)["text_item"].(map[string]any)["text"].(string)
			mu.Unlock()
			if !strings.HasPrefix(text, "[E2E] ") || !strings.Contains(text, "端到端验证") {
				t.Fatalf("webhook delivery unexpected: %q", text)
			}
			return
		}
		mu.Unlock()
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatal("webhook message was not delivered to fake iLink")
}
