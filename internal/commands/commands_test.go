package commands

import (
	"path/filepath"
	"strings"
	"testing"

	"wechat-notify/internal/ilink"
	"wechat-notify/internal/store"
)

type fakeSender struct {
	to, ctx, text string
	calls         int
}

func (f *fakeSender) SendTo(to, contextToken, text string) (int, string) {
	f.to, f.ctx, f.text = to, contextToken, text
	f.calls++
	return 0, "ok"
}

func (f *fakeSender) Status() ilink.Status {
	return ilink.Status{LoggedIn: true, AccountID: "wxid_owner", ContextTokens: 1}
}

func newTestHandler(t *testing.T) (*Handler, *fakeSender, *store.Store) {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "notify.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	il := &fakeSender{}
	return New(st, il, Options{Version: "v1.2.3"}), il, st
}

func (f *fakeSender) runCmd(t *testing.T, h *Handler, from, text string) string {
	t.Helper()
	before := f.calls
	if !h.Handle(from, "ctx-token", text) {
		t.Fatalf("expected command to be handled: %q", text)
	}
	if f.calls != before+1 {
		t.Fatalf("expected 1 reply, got %d", f.calls-before)
	}
	if f.to != from || f.ctx != "ctx-token" {
		t.Fatalf("reply routed to %q/%q, want %q/ctx-token", f.to, f.ctx, from)
	}
	return f.text
}

func TestNoPermissionGate(t *testing.T) {
	h, il, st := newTestHandler(t)
	for _, from := range []string{"wxid_owner", "wxid_someone_else", ""} {
		out := il.runCmd(t, h, from, "/help")
		if strings.Contains(out, "无权限") || strings.Contains(out, "/auth") || strings.Contains(out, "管理员") {
			t.Fatalf("unexpected permission wording for from=%q: %s", from, out)
		}
		out = il.runCmd(t, h, from, "/add 直连测试")
		if !strings.HasPrefix(out, "✅ 已创建 Key") {
			t.Fatalf("expected add success for from=%q, got: %s", from, out)
		}
	}
	list, err := st.Keys()
	if err != nil || len(list) != 3 {
		t.Fatalf("want 3 keys, got %d (err=%v)", len(list), err)
	}
}

func TestAddAndList(t *testing.T) {
	h, il, st := newTestHandler(t)
	if out := il.runCmd(t, h, "wxid_owner", "/list"); !strings.Contains(out, "暂无 API Key") {
		t.Fatalf("empty list: %s", out)
	}
	out := il.runCmd(t, h, "wxid_owner", `/add 测试 --prefix "[测试] " --limit 20 --no-record --note 备注`)
	if !strings.Contains(out, "✅ 已创建 Key #1") {
		t.Fatalf("add: %s", out)
	}
	plain := strings.Split(out, "\n")[2]
	list, err := st.Keys()
	if err != nil || len(list) != 1 {
		t.Fatalf("keys: %v %v", list, err)
	}
	k := list[0]
	if k.Name != "测试" || k.Prefix != "[测试] " || k.RateLimit != 20 || k.Record || k.Note != "备注" {
		t.Fatalf("unexpected key: %+v", k)
	}
	if _, err := st.KeyByPlain(plain); err != nil {
		t.Fatalf("plain key not usable: %v", err)
	}
	if out := il.runCmd(t, h, "wxid_owner", "/list"); !strings.Contains(out, "#1 测试") || strings.Contains(out, plain) {
		t.Fatalf("list should show key without plaintext: %s", out)
	}
	// Legacy aliases remain accepted but are not advertised in /help.
	if out := il.runCmd(t, h, "wxid_owner", "/keys"); !strings.Contains(out, "#1 测试") {
		t.Fatalf("alias /keys: %s", out)
	}
}

func TestWebOnlyCommandsRemoved(t *testing.T) {
	h, il, _ := newTestHandler(t)
	for _, cmd := range []string{
		"/rotate 1", "/setprefix 1 x", "/setlimit 1 10", "/enable 1", "/disable 1",
		"/delkey 1 confirm", "/settings", "/set markdown_render on", "/auth 1234",
	} {
		out := il.runCmd(t, h, "wxid_owner", cmd)
		if !strings.Contains(out, "未知命令") {
			t.Fatalf("%s should be web-only, got: %s", cmd, out)
		}
	}
}

func TestStatusAndPing(t *testing.T) {
	h, il, _ := newTestHandler(t)
	if out := il.runCmd(t, h, "wxid_owner", "/status"); !strings.Contains(out, "已登录") || !strings.Contains(out, "v1.2.3") {
		t.Fatalf("status: %s", out)
	}
	if out := il.runCmd(t, h, "wxid_owner", "/ping"); !strings.Contains(out, "pong · wechat-notify v1.2.3") {
		t.Fatalf("ping: %s", out)
	}
	if out := il.runCmd(t, h, "wxid_owner", "/nope"); !strings.Contains(out, "未知命令 /nope") {
		t.Fatalf("unknown: %s", out)
	}
}

func TestHelpListsAdvertisedCommands(t *testing.T) {
	h, il, _ := newTestHandler(t)
	out := il.runCmd(t, h, "wxid_owner", "/help")
	for _, name := range Names() {
		if !strings.Contains(out, "/"+name+" ") && !strings.Contains(out, "/"+name+"\n") {
			t.Fatalf("help missing /%s: %s", name, out)
		}
	}
	if strings.Contains(out, "设置") && !strings.Contains(out, "更多配置请前往 Web 管理后台") {
		t.Fatalf("unexpected settings menu: %s", out)
	}
}

func TestPlainTextIgnored(t *testing.T) {
	h, il, _ := newTestHandler(t)
	if h.Handle("wxid_owner", "ctx-token", "你好，这不是命令") {
		t.Fatal("plain message should not be treated as a command")
	}
	if il.calls != 0 {
		t.Fatal("plain message should not trigger a reply")
	}
}

func TestSplitArgs(t *testing.T) {
	got, err := splitArgs(`/add "my key" --prefix "[Test] "`)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"/add", "my key", "--prefix", "[Test] "}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("got %q, want %q", got, want)
	}
	if _, err := splitArgs(`/add "unterminated`); err == nil {
		t.Fatal("expected unterminated quote error")
	}
}
