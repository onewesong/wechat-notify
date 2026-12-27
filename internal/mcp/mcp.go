// Package mcp exposes a minimal Model Context Protocol (Streamable HTTP) server.
//
// Security model: the MCP endpoint shares the Webhook listener and uses the
// SAME API keys as POST /cgi-bin/webhook/send. Every tool call is dispatched to
// that webhook handler through an in-process HTTP request, so the MCP surface
// can never reach an admin route or any store capability that the public
// webhook does not already expose. The authenticated store.APIKey (prefix,
// rate limit, message recording, source IP) is therefore the single identity
// for both channels.
package mcp

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"strings"

	"wechat-notify/internal/store"
	"wechat-notify/internal/webhook"
)

const (
	protocolVersion = "2025-06-18"
	toolName        = "send_wechat_message"
	webhookPath     = "/cgi-bin/webhook/send"
)

// supportedVersions are the Streamable HTTP protocol versions we understand.
var supportedVersions = map[string]bool{
	"2025-06-18": true,
	"2025-03-26": true,
}

var tool = map[string]any{
	"name":  toolName,
	"title": "发送微信通知",
	"description": "Send one notification to WeChat using the WeCom-compatible webhook. " +
		"The authenticated API key determines the message prefix, rate limit and whether the delivery is recorded. " +
		"text/markdown use content (markdown is delivered as raw Markdown for WeChat's native rich-text rendering); " +
		"image/file/video use media_url or media_base64 (max 20 MiB).",
	"inputSchema": map[string]any{
		"type": "object",
		"properties": map[string]any{
			"content": map[string]any{
				"type":        "string",
				"description": "Notification content for text/markdown.",
			},
			"msgtype": map[string]any{
				"type":        "string",
				"enum":        []string{"text", "markdown", "image", "file", "video"},
				"default":     "text",
				"description": "text/markdown for content; image/file/video for media_url or media_base64.",
			},
			"media_url": map[string]any{
				"type":        "string",
				"description": "Public http/https URL of the image, file or video (private/loopback addresses are blocked).",
			},
			"media_base64": map[string]any{
				"type":        "string",
				"description": "Base64-encoded media bytes (data URI prefix is accepted).",
			},
			"file_name": map[string]any{
				"type":        "string",
				"description": "Display file name for file/video (inferred from URL when omitted).",
			},
			"md5": map[string]any{
				"type":        "string",
				"description": "Optional hex MD5 to verify downloaded/decoded media.",
			},
		},
		"required":             []string{},
		"additionalProperties": false,
	},
	"outputSchema": map[string]any{
		"type": "object",
		"properties": map[string]any{
			"errcode": map[string]any{"type": "integer", "description": "0 on success, WeCom/iLink error code otherwise"},
			"errmsg":  map[string]any{"type": "string"},
		},
		"required": []string{"errcode", "errmsg"},
	},
	"annotations": map[string]any{
		"readOnlyHint":   false,
		"openWorldHint":  true,
		"idempotentHint": false,
	},
}

type Server struct {
	st      *store.Store
	hook    http.Handler // the webhook-only mux; the sole capability source
	version string
	origins []string // extra allowed Origin values (env MCP_ALLOWED_ORIGINS)
}

// New creates the /mcp handler. hook must be webhook.Handler.Handler().
func New(st *store.Store, hook http.Handler, version string, allowedOrigins []string) http.Handler {
	return &Server{st: st, hook: hook, version: version, origins: allowedOrigins}
}

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeResult(w http.ResponseWriter, id json.RawMessage, result any) {
	writeJSON(w, http.StatusOK, map[string]any{"jsonrpc": "2.0", "id": id, "result": result})
}

func writeError(w http.ResponseWriter, id json.RawMessage, code int, msg string, status int) {
	writeJSON(w, status, map[string]any{
		"jsonrpc": "2.0", "id": id,
		"error": map[string]any{"code": code, "message": msg},
	})
}

// recorder captures an in-process HTTP response without a network hop.
type recorder struct {
	header http.Header
	status int
	body   bytes.Buffer
}

func (r *recorder) Header() http.Header { return r.header }
func (r *recorder) WriteHeader(code int) {
	if r.status == 0 {
		r.status = code
	}
}
func (r *recorder) Write(b []byte) (int, error) {
	if r.status == 0 {
		r.status = http.StatusOK
	}
	return r.body.Write(b)
}

func (s *Server) originOK(r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if origin == "" {
		return true // non-browser MCP clients normally send no Origin
	}
	u, err := url.Parse(origin)
	if err != nil {
		return false
	}
	switch u.Hostname() {
	case "localhost", "127.0.0.1", "::1":
		return true // local MCP clients / browser tooling
	}
	for _, allowed := range s.origins {
		if strings.EqualFold(strings.TrimRight(allowed, "/"), strings.TrimRight(origin, "/")) {
			return true
		}
	}
	return false
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/mcp" && r.URL.Path != "/mcp/" {
		http.NotFound(w, r)
		return
	}
	// DNS-rebinding protection: reject browser origins not explicitly allowed.
	if !s.originOK(r) {
		http.Error(w, "forbidden origin", http.StatusForbidden)
		return
	}
	if v := r.Header.Get("MCP-Protocol-Version"); v != "" && !supportedVersions[v] {
		http.Error(w, "unsupported MCP-Protocol-Version", http.StatusBadRequest)
		return
	}
	// The same key as the webhook: authentication happens before ANY MCP method,
	// including initialize and tools/list. The resolved APIKey is the identity.
	plain := webhook.PresentedKey(r)
	k, err := s.st.KeyByPlain(plain)
	if plain == "" || err != nil || !k.Enabled {
		writeError(w, nil, -32001, "invalid or disabled api key (use ?key= or X-API-Key or Bearer)", http.StatusUnauthorized)
		return
	}
	switch r.Method {
	case http.MethodPost:
		s.handlePost(w, r, plain, k)
	case http.MethodGet:
		// Stateless server: no standalone SSE stream (spec allows 405).
		http.Error(w, "SSE stream not supported (stateless JSON responses only)", http.StatusMethodNotAllowed)
	case http.MethodDelete:
		http.Error(w, "stateless server: no session to terminate", http.StatusMethodNotAllowed)
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (s *Server) handlePost(w http.ResponseWriter, r *http.Request, plain string, k store.APIKey) {
	var req rpcRequest
	dec := json.NewDecoder(io.LimitReader(r.Body, 1<<20))
	if err := dec.Decode(&req); err != nil {
		writeError(w, nil, -32700, "parse error: invalid JSON body", http.StatusOK)
		return
	}
	if req.JSONRPC != "2.0" || req.Method == "" {
		writeError(w, req.ID, -32600, "invalid request", http.StatusOK)
		return
	}
	// Notifications (including notifications/initialized) have no response.
	if len(req.ID) == 0 || string(req.ID) == "null" || strings.HasPrefix(req.Method, "notifications/") {
		w.WriteHeader(http.StatusAccepted)
		return
	}

	switch req.Method {
	case "initialize":
		var p struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		_ = json.Unmarshal(req.Params, &p)
		negotiated := protocolVersion
		if supportedVersions[p.ProtocolVersion] {
			negotiated = p.ProtocolVersion
		}
		writeResult(w, req.ID, map[string]any{
			"protocolVersion": negotiated,
			"capabilities":    map[string]any{"tools": map[string]any{}},
			"serverInfo": map[string]any{
				"name": "wechat-notify", "title": "WeChat Notify", "version": s.version,
			},
			"instructions": fmt.Sprintf(
				"WeChat notification gateway. Authenticated as API key %q (id=%d). "+
					"Only one tool is available: %s, which forwards to %s with this same key. "+
					"Admin APIs, key management and message history are NOT exposed over MCP.",
				k.Name, k.ID, toolName, webhookPath),
		})
	case "ping":
		writeResult(w, req.ID, map[string]any{})
	case "tools/list":
		writeResult(w, req.ID, map[string]any{"tools": []any{tool}})
	case "tools/call":
		s.callTool(w, r, req, plain, k)
	default:
		// resources/*, prompts/*, logging/* and everything else stay unavailable.
		writeError(w, req.ID, -32601, "method not found: "+req.Method, http.StatusOK)
	}
}

func (s *Server) callTool(w http.ResponseWriter, r *http.Request, req rpcRequest, plain string, k store.APIKey) {
	var p struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
	}
	if err := json.Unmarshal(req.Params, &p); err != nil || p.Name != toolName {
		writeError(w, req.ID, -32602, "unknown tool (only "+toolName+" is available)", http.StatusOK)
		return
	}
	var args struct {
		Content     string `json:"content"`
		MsgType     string `json:"msgtype"`
		MediaURL    string `json:"media_url"`
		MediaBase64 string `json:"media_base64"`
		FileName    string `json:"file_name"`
		MD5         string `json:"md5"`
	}
	if len(p.Arguments) > 0 {
		if err := json.Unmarshal(p.Arguments, &args); err != nil {
			writeError(w, req.ID, -32602, "invalid arguments: "+err.Error(), http.StatusOK)
			return
		}
	}
	if args.MsgType == "" {
		args.MsgType = "text"
	}
	var bodyValue any
	switch args.MsgType {
	case "text", "markdown":
		if strings.TrimSpace(args.Content) == "" {
			writeError(w, req.ID, -32602, "invalid arguments: content is required", http.StatusOK)
			return
		}
		bodyValue = map[string]any{"content": args.Content}
	case "image", "file", "video":
		if (args.MediaURL == "") == (args.MediaBase64 == "") {
			writeError(w, req.ID, -32602, "invalid arguments: provide exactly one of media_url or media_base64", http.StatusOK)
			return
		}
		ref := map[string]any{}
		if args.MediaURL != "" {
			ref["url"] = args.MediaURL
		}
		if args.MediaBase64 != "" {
			ref["base64"] = args.MediaBase64
		}
		if args.FileName != "" {
			ref["file_name"] = args.FileName
		}
		if args.MD5 != "" {
			ref["md5"] = args.MD5
		}
		bodyValue = ref
	default:
		writeError(w, req.ID, -32602, "invalid arguments: msgtype must be text, markdown, image, file or video", http.StatusOK)
		return
	}

	// The one and only capability: build a WeCom webhook payload and hand it to
	// the webhook mux in-process (same auth, prefix, rate limit, history, error codes).
	payload, err := json.Marshal(map[string]any{
		"msgtype":    args.MsgType,
		args.MsgType: bodyValue,
	})
	if err != nil {
		writeError(w, req.ID, -32603, "internal error", http.StatusOK)
		return
	}
	inner, err := http.NewRequestWithContext(r.Context(), http.MethodPost,
		"http://wechat-notify.invalid"+webhookPath, bytes.NewReader(payload))
	if err != nil {
		writeError(w, req.ID, -32603, "internal error", http.StatusOK)
		return
	}
	inner.Header.Set("Content-Type", "application/json")
	inner.Header.Set("X-API-Key", plain)
	if ip := webhook.ClientIP(r); ip != "" {
		inner.Header.Set("CF-Connecting-IP", ip) // preserve the real caller for message history
		inner.RemoteAddr = ip + ":0"
	}
	rec := &recorder{header: http.Header{}}
	s.hook.ServeHTTP(rec, inner)
	var out struct {
		ErrCode int    `json:"errcode"`
		ErrMsg  string `json:"errmsg"`
	}
	if err := json.Unmarshal(rec.body.Bytes(), &out); err != nil {
		out.ErrCode, out.ErrMsg = 50003, "webhook response unreadable"
	}
	log.Printf("[mcp] key=%s(id=%d) tool=%s errcode=%d", k.Name, k.ID, toolName, out.ErrCode)
	structured := map[string]any{"errcode": out.ErrCode, "errmsg": out.ErrMsg}
	text, _ := json.Marshal(structured)
	writeResult(w, req.ID, map[string]any{
		"content":           []any{map[string]any{"type": "text", "text": string(text)}},
		"structuredContent": structured,
		"isError":           out.ErrCode != 0,
	})
}
