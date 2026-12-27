package main

import (
	"errors"
	"flag"
	"io/fs"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	notify "wechat-notify"
	"wechat-notify/internal/admin"
	"wechat-notify/internal/commands"
	"wechat-notify/internal/ilink"
	"wechat-notify/internal/mcp"
	"wechat-notify/internal/store"
	"wechat-notify/internal/webhook"
)

// version is overridable at build time: -ldflags "-X main.version=v1.0.0"
var version = "dev"

func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func flagEnv(name, envKey, def, usage string) *string {
	return flag.String(name, env(envKey, def), usage)
}

func main() {
	log.SetFlags(log.LstdFlags | log.Lmsgprefix)
	adminAddr := flagEnv("admin-addr", "ADMIN_ADDR", "127.0.0.1:9478", "管理后台监听地址（只应绑定 loopback）")
	hookAddr := flagEnv("webhook-addr", "WEBHOOK_ADDR", "127.0.0.1:9479", "Webhook API 监听地址")
	dataDir := flagEnv("data", "NOTIFY_DATA", "./data", "数据目录")
	adminToken := flagEnv("admin-token", "ADMIN_TOKEN", "", "管理 API 独立令牌（可选，配合外层 Access 使用）")
	showVersion := flag.Bool("version", false, "打印版本")
	flag.Parse()
	if *showVersion {
		log.Printf("wechat-notify %s", version)
		return
	}

	if err := os.MkdirAll(*dataDir, 0700); err != nil {
		log.Fatalf("创建数据目录失败: %v", err)
	}
	st, err := store.Open(filepath.Join(*dataDir, "notify.db"))
	if err != nil {
		log.Fatalf("打开数据库失败: %v", err)
	}
	defer st.Close()

	// One-time migration from the legacy single-key deployment.
	legacy := filepath.Join(*dataDir, "api-key")
	if b, err := os.ReadFile(legacy); err == nil && strings.TrimSpace(string(b)) != "" {
		if k, err := st.ImportLegacyKey(string(b), "默认密钥（旧版导入）"); err != nil {
			log.Printf("[migrate] 旧版 api-key 导入失败: %v", err)
		} else {
			log.Printf("[migrate] 已导入旧版 api-key 为 id=%d (%s)", k.ID, k.KeyHint)
			_ = os.Remove(legacy)
		}
	}

	il := ilink.New(*dataDir, "http://"+*adminAddr)
	cmdHandler := commands.New(st, il, commands.Options{Version: version})
	il.SetOnMessage(func(from, contextToken, text string) {
		cmdHandler.Handle(from, contextToken, text)
	})
	il.Start()
	log.Printf("微信斜杠命令已启用：/help（绑定本人微信通道，所有命令直接可用）")

	fsys, err := fs.Sub(notify.WebFS, "web/dist")
	if err != nil {
		log.Fatalf("内嵌前端资源不可用: %v", err)
	}
	adminSrv := &http.Server{
		Addr: *adminAddr, Handler: admin.New(st, il, fsys, *adminToken, version).Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}
	// MCP shares the Webhook listener. It is mounted in front of the webhook
	// mux and dispatches its only tool to that same mux in-process.
	hookHandler := webhook.New(st, il).Handler()
	var extraOrigins []string
	for _, o := range strings.Split(env("MCP_ALLOWED_ORIGINS", ""), ",") {
		if o = strings.TrimSpace(o); o != "" {
			extraOrigins = append(extraOrigins, o)
		}
	}
	mcpHandler := mcp.New(st, hookHandler, version, extraOrigins)
	outer := http.NewServeMux()
	outer.Handle("/mcp", mcpHandler)
	outer.Handle("/mcp/", mcpHandler)
	outer.Handle("/", hookHandler)
	hookSrv := &http.Server{
		Addr: *hookAddr, Handler: outer,
		ReadHeaderTimeout: 10 * time.Second,
	}

	errCh := make(chan error, 2)
	go func() {
		log.Printf("管理后台 http://%s （内嵌 Web，%s）", *adminAddr, version)
		errCh <- adminSrv.ListenAndServe()
	}()
	go func() {
		log.Printf("Webhook API http://%s/cgi-bin/webhook/send?key=...（企业微信格式）", *hookAddr)
		log.Printf("MCP 端点 http://%s/mcp（Streamable HTTP，仅 %s，复用同一 API Key）", *hookAddr, "send_wechat_message")
		errCh <- hookSrv.ListenAndServe()
	}()
	if err := <-errCh; err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Fatalf("监听失败: %v", err)
	}
}
