// Package webhook exposes a WeCom (企业微信) compatible robot webhook.
package webhook

import (
	"encoding/json"
	"io"
	"log"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"wechat-notify/internal/ilink"
	"wechat-notify/internal/markdown"
	"wechat-notify/internal/store"
)

// Error codes follow the WeCom webhook conventions (extra 5xxxx codes are
// specific to this project's WeChat iLink transport).
const (
	codeOK       = 0
	codeBadKey   = 40001
	codeBadParam = 40003
	codeRate     = 45009
	codeStale    = 50001
	codeNoCtx    = 50002
	codeUpstream = 50003
)

type Handler struct {
	st     *store.Store
	il     *ilink.Client
	mu     sync.Mutex
	window map[int64]*counter
}

type counter struct {
	start time.Time
	count int
}

// New creates a webhook handler.
func New(st *store.Store, il *ilink.Client) *Handler {
	return &Handler{st: st, il: il, window: map[int64]*counter{}}
}

type request struct {
	MsgType  string `json:"msgtype"`
	Text     *body  `json:"text"`
	Markdown *body  `json:"markdown"`
}

type body struct {
	Content string `json:"content"`
}

func write(w http.ResponseWriter, errcode int, errmsg string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusOK) // WeCom webhooks always return HTTP 200 with an errcode
	_ = json.NewEncoder(w).Encode(map[string]any{"errcode": errcode, "errmsg": errmsg})
}

func (h *Handler) allow(k store.APIKey) bool {
	if k.RateLimit <= 0 {
		return true
	}
	now := time.Now()
	h.mu.Lock()
	defer h.mu.Unlock()
	c := h.window[k.ID]
	if c == nil || now.Sub(c.start) >= time.Minute {
		h.window[k.ID] = &counter{start: now, count: 1}
		return true
	}
	if c.count >= k.RateLimit {
		return false
	}
	c.count++
	return true
}

// PresentedKey extracts the API key from the same three sources the webhook
// accepts, so other frontends (e.g. MCP) bind to the identical identity.
func PresentedKey(r *http.Request) string {
	if k := r.URL.Query().Get("key"); k != "" {
		return k
	}
	if k := r.Header.Get("X-API-Key"); k != "" {
		return k
	}
	return strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
}

// ClientIP returns the caller IP, honouring the Cloudflare tunnel header.
func ClientIP(r *http.Request) string {
	if ip := r.Header.Get("CF-Connecting-IP"); ip != "" {
		return ip
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// Handler returns the webhook-only mux. Admin routes are never registered here.
func (h *Handler) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) {
		write(w, codeOK, "ok")
	})
	mux.HandleFunc("POST /cgi-bin/webhook/send", h.send)
	// convenience alias, same semantics
	mux.HandleFunc("POST /webhook/send", h.send)
	return mux
}

// renderContent applies markdown rendering (when enabled) and the key prefix.
func renderContent(msgType, content string, k store.APIKey, st store.Settings) string {
	final := content
	if msgType == "markdown" && st.MarkdownRender {
		final = markdown.Render(final)
	}
	if k.Prefix != "" {
		final = k.Prefix + st.PrefixSeparator + final
	}
	return final
}

func (h *Handler) send(w http.ResponseWriter, r *http.Request) {
	started := time.Now()
	plain := PresentedKey(r)
	if plain == "" {
		write(w, codeBadKey, "missing api key (use ?key= or X-API-Key)")
		return
	}
	k, err := h.st.KeyByPlain(plain)
	if err != nil || !k.Enabled {
		write(w, codeBadKey, "invalid or disabled api key")
		return
	}
	if !h.allow(k) {
		write(w, codeRate, "rate limit exceeded for this api key")
		return
	}
	var req request
	dec := json.NewDecoder(io.LimitReader(r.Body, 1<<20))
	if err := dec.Decode(&req); err != nil {
		write(w, codeBadParam, "invalid JSON body")
		return
	}
	var content string
	msgType := req.MsgType
	switch msgType {
	case "text":
		if req.Text != nil {
			content = req.Text.Content
		}
	case "markdown":
		if req.Markdown != nil {
			content = req.Markdown.Content
		}
	case "":
		msgType = "text"
		if req.Text != nil {
			content = req.Text.Content
		}
	default:
		write(w, codeBadParam, "unsupported msgtype (text|markdown)")
		return
	}
	if strings.TrimSpace(content) == "" {
		write(w, codeBadParam, "empty content")
		return
	}

	st, err := h.st.Settings()
	if err != nil {
		write(w, codeUpstream, "settings unavailable")
		return
	}
	final := renderContent(msgType, content, k, st)

	h.st.TouchKey(k.ID)
	code, msg := h.il.Send(final)
	outCode, outMsg := codeOK, "ok"
	if code != 0 {
		switch code {
		case ilink.ErrStale:
			outCode, outMsg = codeStale, msg
		case ilink.ErrNoContext:
			outCode, outMsg = codeNoCtx, msg
		default:
			outCode, outMsg = codeUpstream, msg
		}
		log.Printf("[webhook] key=%s(id=%d) 发送失败: %s", k.Name, k.ID, msg)
	}

	if k.Record {
		_ = h.st.AddMessage(store.Message{
			KeyID: k.ID, KeyName: k.Name, MsgType: msgType, Content: final,
			SourceIP: ClientIP(r), ErrCode: outCode, ErrMsg: outMsg,
			DurationMS: time.Since(started).Milliseconds(),
		})
	}
	write(w, outCode, outMsg)
}
