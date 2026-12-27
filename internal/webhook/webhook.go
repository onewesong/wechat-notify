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
	MsgType  string    `json:"msgtype"`
	Text     *body     `json:"text"`
	Markdown *body     `json:"markdown"`
	Image    *MediaRef `json:"image"`
	File     *MediaRef `json:"file"`
	Video    *MediaRef `json:"video"`
}

type body struct {
	Content string `json:"content"`
}

// DispatchInput describes one delivery under an authenticated API key.
// Shared by the public webhook and the Admin "test push" endpoint.
type DispatchInput struct {
	MsgType  string
	Content  string
	Image    *MediaRef
	File     *MediaRef
	Video    *MediaRef
	SourceIP string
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

// Dispatch validates, sends and records one message under an authenticated key.
// It returns (errcode, errmsg, finalContent); errcode == 0 on success.
func Dispatch(st *store.Store, il *ilink.Client, k store.APIKey, in DispatchInput) (int, string, string) {
	started := time.Now()
	msgType := in.MsgType
	content := in.Content
	var ref *MediaRef
	switch msgType {
	case "text", "markdown":
	case "image", "file", "video":
		ref = map[string]*MediaRef{"image": in.Image, "file": in.File, "video": in.Video}[msgType]
	case "":
		msgType = "text"
	default:
		return codeBadParam, "unsupported msgtype (text|markdown|image|file|video)", ""
	}
	var mediaData []byte
	var fileName string
	if ref != nil {
		var err error
		mediaData, fileName, err = resolveMedia(msgType, ref)
		if err != nil {
			return codeBadParam, err.Error(), ""
		}
		content = mediaDescriptor(msgType, fileName, len(mediaData))
	} else if strings.TrimSpace(content) == "" {
		return codeBadParam, "empty content", ""
	}

	settings, err := st.Settings()
	if err != nil {
		return codeUpstream, "settings unavailable", ""
	}
	final := renderContent(msgType, content, k, settings)

	st.TouchKey(k.ID)
	var code int
	var msg string
	if ref == nil {
		code, msg = il.Send(final)
	} else {
		// Key prefix is sent as a short caption before the media so the source
		// stays identifiable; the descriptor (never base64) is stored in history.
		if k.Prefix != "" {
			if c, m := il.Send(final); c != 0 {
				code, msg = c, m
			}
		}
		if code == 0 {
			switch msgType {
			case "image":
				code, msg = il.SendImage("", "", mediaData)
			case "file":
				code, msg = il.SendFile("", "", mediaData, fileName)
			case "video":
				code, msg = il.SendVideo("", "", mediaData)
			}
		}
	}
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
		_ = st.AddMessage(store.Message{
			KeyID: k.ID, KeyName: k.Name, MsgType: msgType, Content: final,
			SourceIP: in.SourceIP, ErrCode: outCode, ErrMsg: outMsg,
			DurationMS: time.Since(started).Milliseconds(),
		})
	}
	return outCode, outMsg, final
}

func (h *Handler) send(w http.ResponseWriter, r *http.Request) {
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
	dec := json.NewDecoder(io.LimitReader(r.Body, 32<<20))
	if err := dec.Decode(&req); err != nil {
		write(w, codeBadParam, "invalid JSON body")
		return
	}
	code, msg, _ := Dispatch(h.st, h.il, k, DispatchInput{
		MsgType:  req.MsgType,
		Content:  contentOf(req),
		Image:    req.Image,
		File:     req.File,
		Video:    req.Video,
		SourceIP: ClientIP(r),
	})
	write(w, code, msg)
}

func contentOf(req request) string {
	switch req.MsgType {
	case "markdown":
		if req.Markdown != nil {
			return req.Markdown.Content
		}
	default:
		if req.Text != nil {
			return req.Text.Content
		}
	}
	return ""
}
