// Package commands handles inbound slash commands received over the WeChat
// iLink bot channel. The channel is bound to the owner's own WeChat account,
// so every inbound message is trusted and all commands are available directly.
package commands

import (
	"fmt"
	"log"
	"sort"
	"strconv"
	"strings"
	"unicode"

	"wechat-notify/internal/ilink"
	"wechat-notify/internal/store"
)

// Sender is the subset of ilink.Client needed to reply to commands.
type Sender interface {
	SendTo(to, contextToken, text string) (int, string)
	Status() ilink.Status
}

// Options configures the command handler.
type Options struct {
	Version string
}

// Handler parses and executes inbound slash commands.
type Handler struct {
	st   *store.Store
	il   Sender
	opts Options
}

// New creates a command handler.
func New(st *store.Store, il Sender, opts Options) *Handler {
	return &Handler{st: st, il: il, opts: opts}
}

// Handle processes one inbound text message. It returns true if the message
// looked like a slash command (and therefore was replied to).
func (h *Handler) Handle(from, contextToken, text string) bool {
	line := strings.TrimSpace(text)
	if !strings.HasPrefix(line, "/") {
		return false
	}
	args, err := splitArgs(line)
	if err != nil {
		h.reply(from, contextToken, "命令解析失败："+err.Error()+"\n输入 /help 查看用法")
		return true
	}
	if len(args) == 0 {
		h.reply(from, contextToken, "输入 /help 查看用法")
		return true
	}
	name := strings.ToLower(strings.TrimPrefix(args[0], "/"))
	out := h.run(name, args[1:])
	log.Printf("[cmd] op=%s from=%s ok=%v", name, from, !strings.HasPrefix(out, "❌"))
	h.reply(from, contextToken, out)
	return true
}

func (h *Handler) reply(from, contextToken, text string) {
	code, msg := h.il.SendTo(from, contextToken, text)
	if code != 0 {
		log.Printf("[cmd] reply failed from=%s code=%d msg=%s", from, code, msg)
	}
}

func (h *Handler) run(name string, args []string) string {
	switch name {
	case "help":
		return h.help()
	case "ping":
		st := h.il.Status()
		state := "未登录"
		if st.LoggedIn {
			state = "已登录"
		}
		return fmt.Sprintf("pong · wechat-notify %s · 微信%s", h.opts.Version, state)
	case "status":
		return h.status()
	case "list", "keys":
		return h.list()
	case "add", "addkey":
		return h.addKey(args)
	default:
		return "❌ 未知命令 /" + name + "，输入 /help 查看可用命令。"
	}
}

func (h *Handler) help() string {
	return "微信通知网关命令\n" +
		"/help  查看命令\n" +
		"/ping  连通性检查\n" +
		"/status  登录与通道状态\n" +
		"\n【API Key】\n" +
		"/list  列出所有 Key（不显示明文）\n" +
		"/add <名称> [--prefix 前缀] [--limit N] [--no-record] [--note 备注]\n" +
		"\n更多配置请前往 Web 管理后台"
}

func (h *Handler) status() string {
	st := h.il.Status()
	keyList, err := h.st.Keys()
	if err != nil {
		return "❌ 读取 Key 失败：" + err.Error()
	}
	_, total, err := h.st.Messages(1, 0, 0)
	if err != nil {
		return "❌ 读取消息记录失败：" + err.Error()
	}
	login := "未登录"
	if st.LoggedIn {
		login = "已登录"
	}
	return fmt.Sprintf("状态：%s（%s）\n版本：%s\n会话上下文：%d\n最近同步：%s\nAPI Key：%d 个\n消息记录：%d 条",
		login, h.opts.Version, st.AccountID, st.ContextTokens,
		st.LastUpdates.Format("2006-01-02 15:04:05"), len(keyList), total)
}

func (h *Handler) list() string {
	list, err := h.st.Keys()
	if err != nil {
		return "❌ 读取 Key 失败：" + err.Error()
	}
	if len(list) == 0 {
		return "暂无 API Key。"
	}
	var b strings.Builder
	b.WriteString("API Key（明文不回显）：\n")
	for _, k := range list {
		state := "启用"
		if !k.Enabled {
			state = "停用"
		}
		rec := "记录"
		if !k.Record {
			rec = "不记录"
		}
		fmt.Fprintf(&b, "#%d %s | %s | 前缀:%q | %d/min | %s | %s\n",
			k.ID, k.Name, k.KeyHint, k.Prefix, k.RateLimit, rec, state)
	}
	return strings.TrimRight(b.String(), "\n")
}

func (h *Handler) addKey(args []string) string {
	if len(args) == 0 {
		return "❌ 用法：/addkey <名称> [--prefix 前缀] [--limit N] [--no-record] [--note 备注]"
	}
	name, prefix, note := args[0], "", ""
	limit, record := 10, true
	for i := 1; i < len(args); i++ {
		switch args[i] {
		case "--prefix":
			if i+1 >= len(args) {
				return "❌ --prefix 缺少值"
			}
			i++
			prefix = args[i]
		case "--limit":
			if i+1 >= len(args) {
				return "❌ --limit 缺少值"
			}
			i++
			n, err := strconv.Atoi(args[i])
			if err != nil || n <= 0 {
				return "❌ --limit 需要正整数"
			}
			limit = n
		case "--no-record":
			record = false
		case "--note":
			if i+1 >= len(args) {
				return "❌ --note 缺少值"
			}
			i++
			note = args[i]
		default:
			return "❌ 未知选项：" + args[i]
		}
	}
	k, plain, err := h.st.CreateKey(name, prefix, note, limit, record)
	if err != nil {
		return "❌ 创建失败：" + err.Error()
	}
	st, _ := h.st.Settings()
	host := st.WebhookPublicURL
	if host == "" {
		host = "https://<webhook-host>"
	}
	return fmt.Sprintf("✅ 已创建 Key #%d %s\n明文（仅此一次，请立即保存）：\n%s\n\n调用示例：\ncurl -X POST '%s/cgi-bin/webhook/send?key=%s' -H 'Content-Type: application/json' -d '{\"msgtype\":\"text\",\"text\":{\"content\":\"测试\"}}'",
		k.ID, k.Name, plain, strings.TrimRight(host, "/"), plain)
}

// splitArgs tokenizes a command line, supporting single/double quotes and
// backslash escapes so prefixes may contain spaces.
func splitArgs(line string) ([]string, error) {
	var out []string
	var cur strings.Builder
	quote := rune(0)
	started, escaped := false, false
	for _, r := range line {
		if escaped {
			cur.WriteRune(r)
			escaped = false
			started = true
			continue
		}
		if r == '\\' && quote != 0 {
			escaped = true
			continue
		}
		if quote != 0 {
			if r == quote {
				quote = 0
			} else {
				cur.WriteRune(r)
			}
			continue
		}
		switch {
		case r == '"' || r == '\'':
			quote = r
			started = true
		case unicode.IsSpace(r):
			if started {
				out = append(out, cur.String())
				cur.Reset()
				started = false
			}
		default:
			started = true
			cur.WriteRune(r)
		}
	}
	if quote != 0 || escaped {
		return nil, fmt.Errorf("引号未闭合")
	}
	if started {
		out = append(out, cur.String())
	}
	return out, nil
}

// Names returns the sorted list of advertised command names (for tests).
func Names() []string {
	all := []string{"add", "help", "list", "ping", "status"}
	sort.Strings(all)
	return all
}
