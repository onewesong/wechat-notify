// Package admin serves the management UI and its JSON API. It is bound to a
// separate listener from the webhook API, so public webhook traffic can never
// reach these routes.
package admin

import (
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"strconv"
	"strings"

	"wechat-notify/internal/ilink"
	"wechat-notify/internal/store"
	"wechat-notify/internal/webhook"
)

type Handler struct {
	st         *store.Store
	il         *ilink.Client
	fsys       fs.FS
	adminToken string
	version    string
}

// New creates the admin handler. adminToken may be empty when an outer
// authentication layer (e.g. Cloudflare Access) protects this listener.
func New(st *store.Store, il *ilink.Client, fsys fs.FS, adminToken, version string) *Handler {
	return &Handler{st: st, il: il, fsys: fsys, adminToken: adminToken, version: version}
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func fail(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]any{"ok": false, "error": msg})
}

func decode(r *http.Request, v any) error {
	return json.NewDecoder(io.LimitReader(r.Body, 32<<20)).Decode(v)
}

func (h *Handler) authed(r *http.Request) bool {
	if h.adminToken == "" {
		return true
	}
	t := r.Header.Get("X-Admin-Token")
	if t == "" {
		t = strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	}
	return t == h.adminToken
}

// api wraps an API endpoint with the optional admin token check.
func (h *Handler) api(fn http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !h.authed(r) {
			fail(w, 401, "unauthorized")
			return
		}
		fn(w, r)
	}
}

// Handler returns the admin-only mux.
func (h *Handler) Handler() http.Handler {
	mux := http.NewServeMux()

	mux.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{"status": "ok", "service": "wechat-notify-admin", "version": h.version})
	})
	mux.HandleFunc("GET /login/qr.png", func(w http.ResponseWriter, r *http.Request) {
		png, err := h.il.QRPNG()
		if err != nil {
			http.Error(w, err.Error(), http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "image/png")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write(png)
	})
	mux.HandleFunc("GET /login/qr", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, `<meta charset="utf-8"><h2>微信扫码登录</h2><img src="/login/qr.png" alt="二维码" width="320"><p>状态见管理后台「登录状态」页</p><meta http-equiv="refresh" content="10">`)
	})

	mux.HandleFunc("GET /api/status", h.api(func(w http.ResponseWriter, r *http.Request) {
		s := h.il.Status()
		st, err := h.st.Settings()
		if err != nil {
			fail(w, 500, err.Error())
			return
		}
		keys, _ := h.st.Keys()
		writeJSON(w, 200, map[string]any{
			"ok": true, "wechat": s, "version": h.version,
			"settings": st, "keys_count": len(keys),
			"admin_token_required": h.adminToken != "",
		})
	}))
	mux.HandleFunc("POST /api/login/refresh", h.api(func(w http.ResponseWriter, r *http.Request) {
		h.il.RefreshLogin()
		writeJSON(w, 200, map[string]any{"ok": true})
	}))

	mux.HandleFunc("GET /api/keys", h.api(func(w http.ResponseWriter, r *http.Request) {
		keys, err := h.st.Keys()
		if err != nil {
			fail(w, 500, err.Error())
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true, "keys": keys})
	}))
	mux.HandleFunc("POST /api/keys", h.api(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Name      string `json:"name"`
			Prefix    string `json:"prefix"`
			Note      string `json:"note"`
			RateLimit int    `json:"rate_limit"`
			Record    *bool  `json:"record"`
		}
		if err := decode(r, &req); err != nil {
			fail(w, 400, "invalid JSON")
			return
		}
		record := true
		if req.Record != nil {
			record = *req.Record
		}
		k, plain, err := h.st.CreateKey(req.Name, req.Prefix, req.Note, req.RateLimit, record)
		if err != nil {
			fail(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true, "key": k, "secret": plain,
			"notice": "明文密钥仅显示这一次，请立即保存"})
	}))
	mux.HandleFunc("PATCH /api/keys/{id}", h.api(func(w http.ResponseWriter, r *http.Request) {
		id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
		var p store.KeyPatch
		if err := decode(r, &p); err != nil {
			fail(w, 400, "invalid JSON")
			return
		}
		k, err := h.st.UpdateKey(id, p)
		if err != nil {
			fail(w, 500, err.Error())
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true, "key": k})
	}))
	mux.HandleFunc("DELETE /api/keys/{id}", h.api(func(w http.ResponseWriter, r *http.Request) {
		id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
		if err := h.st.DeleteKey(id); err != nil {
			fail(w, 500, err.Error())
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true})
	}))
	mux.HandleFunc("POST /api/keys/{id}/rotate", h.api(func(w http.ResponseWriter, r *http.Request) {
		id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
		k, plain, err := h.st.RotateKey(id)
		if err != nil {
			fail(w, 500, err.Error())
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true, "key": k, "secret": plain,
			"notice": "旧密钥已立即失效，明文仅显示这一次"})
	}))

	mux.HandleFunc("GET /api/messages", h.api(func(w http.ResponseWriter, r *http.Request) {
		limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
		offset, _ := strconv.Atoi(r.URL.Query().Get("offset"))
		keyID, _ := strconv.ParseInt(r.URL.Query().Get("key_id"), 10, 64)
		msgs, total, err := h.st.Messages(limit, offset, keyID)
		if err != nil {
			fail(w, 500, err.Error())
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true, "messages": msgs, "total": total})
	}))
	mux.HandleFunc("DELETE /api/messages", h.api(func(w http.ResponseWriter, r *http.Request) {
		if err := h.st.ClearMessages(); err != nil {
			fail(w, 500, err.Error())
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true})
	}))

	mux.HandleFunc("GET /api/settings", h.api(func(w http.ResponseWriter, r *http.Request) {
		st, err := h.st.Settings()
		if err != nil {
			fail(w, 500, err.Error())
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true, "settings": st})
	}))
	mux.HandleFunc("PATCH /api/settings", h.api(func(w http.ResponseWriter, r *http.Request) {
		var st store.Settings
		if err := decode(r, &st); err != nil {
			fail(w, 400, "invalid JSON")
			return
		}
		if err := h.st.SaveSettings(st); err != nil {
			fail(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true, "settings": st})
	}))

	mux.HandleFunc("POST /api/test", h.api(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			KeyID       int64  `json:"key_id"`
			Text        string `json:"text"`
			MsgType     string `json:"msgtype"`
			MediaURL    string `json:"media_url"`
			MediaBase64 string `json:"media_base64"`
			FileName    string `json:"file_name"`
			MD5         string `json:"md5"`
		}
		if err := decode(r, &req); err != nil {
			fail(w, 400, "无效请求")
			return
		}
		if req.MsgType == "" {
			req.MsgType = "text"
		}
		media := false
		switch req.MsgType {
		case "text", "markdown":
			if strings.TrimSpace(req.Text) == "" {
				fail(w, 400, "需要 key_id 与 text")
				return
			}
		case "image", "file", "video":
			media = true
			if (req.MediaURL == "") == (req.MediaBase64 == "") {
				fail(w, 400, "媒体消息需要 media_url 或 media_base64 二选一")
				return
			}
		default:
			fail(w, 400, "msgtype 只能是 text / markdown / image / file / video")
			return
		}
		keys, err := h.st.Keys()
		if err != nil {
			fail(w, 500, err.Error())
			return
		}
		var k *store.APIKey
		for i := range keys {
			if keys[i].ID == req.KeyID {
				k = &keys[i]
				break
			}
		}
		if k == nil {
			fail(w, 400, "key 不存在")
			return
		}
		in := webhook.DispatchInput{
			MsgType:  req.MsgType,
			Content:  req.Text,
			SourceIP: "admin-test",
		}
		if media {
			ref := &webhook.MediaRef{URL: req.MediaURL, Base64: req.MediaBase64, FileName: req.FileName, MD5: req.MD5}
			switch req.MsgType {
			case "image":
				in.Image = ref
			case "file":
				in.File = ref
			case "video":
				in.Video = ref
			}
		}
		code, msg, final := webhook.Dispatch(h.st, h.il, *k, in)
		writeJSON(w, 200, map[string]any{"ok": code == 0, "errcode": code, "errmsg": msg, "content": final})
	}))

	// Static SPA with history fallback.
	fileServer := http.FileServerFS(h.fsys)
	mux.HandleFunc("GET /", func(w http.ResponseWriter, r *http.Request) {
		path := strings.TrimPrefix(r.URL.Path, "/")
		if path != "" {
			if f, err := h.fsys.Open(path); err == nil {
				_ = f.Close()
				fileServer.ServeHTTP(w, r)
				return
			}
		}
		b, err := fs.ReadFile(h.fsys, "index.html")
		if err != nil {
			http.Error(w, "frontend not built", http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		_, _ = w.Write(b)
	})
	return mux
}
