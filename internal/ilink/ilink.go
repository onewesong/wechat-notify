// Package ilink implements the WeChat iLink bot protocol (QR login,
// getupdates long-polling keepalive and sendmessage).
package ilink

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	qrcode "github.com/skip2/go-qrcode"
)

const (
	fixedBaseURL   = "https://ilinkai.weixin.qq.com"
	botType        = "3"
	channelVersion = "2.1.10"
	appClientVer   = "131338" // 2.1.10 -> (2<<16)|(1<<8)|10
)

// Application-level error codes returned by Send.
const (
	ErrStale     = 50001 // WeChat session expired, a new QR login is required
	ErrNoContext = 50002 // no context_token available yet
	ErrUpstream  = 50003 // upstream/network failure
)

// State is persisted as state.json (600). The schema is deliberately stable
// so that upgrading from an older deployment does not require a new QR scan.
type State struct {
	Token         string            `json:"token"`
	BaseURL       string            `json:"base_url"`
	UserID        string            `json:"user_id"`
	AccountID     string            `json:"account_id"`
	SyncBuf       string            `json:"sync_buf"`
	ContextTokens map[string]string `json:"context_tokens"`
	SavedAt       string            `json:"saved_at"`
}

// Login describes the current QR login attempt.
type Login struct {
	QRCode  string `json:"qrcode"`
	URL     string `json:"url"`
	Status  string `json:"status"`
	Started string `json:"started"`
}

// Status is the public, sanitized view of the client.
type Status struct {
	LoggedIn      bool      `json:"logged_in"`
	LoginPending  bool      `json:"login_pending"`
	UserID        string    `json:"user_id"`
	AccountID     string    `json:"account_id"`
	BaseURL       string    `json:"base_url"`
	ContextTokens int       `json:"context_tokens"`
	SavedAt       string    `json:"saved_at"`
	LastUpdates   time.Time `json:"last_updates"`
	LastError     string    `json:"last_error"`
	Login         *Login    `json:"login"`
}

// Client owns the WeChat session. It is safe for concurrent use.
type Client struct {
	mu        sync.RWMutex
	state     State
	login     *Login
	dataDir   string
	adminURL  string
	lastUpd   time.Time
	lastErr   string
	onMessage func(from, contextToken, text string)
}

// SetOnMessage registers a handler for inbound text messages delivered by
// getupdates. It is called asynchronously, outside the client lock.
func (c *Client) SetOnMessage(fn func(from, contextToken, text string)) {
	c.mu.Lock()
	c.onMessage = fn
	c.mu.Unlock()
}

// New creates a client. adminURL is only used in log messages pointing at the
// QR login page, it does not affect the protocol.
func New(dataDir, adminURL string) *Client {
	return &Client{
		dataDir:  dataDir,
		adminURL: adminURL,
		state:    State{ContextTokens: map[string]string{}},
	}
}

// Start loads the cached session, launches the keepalive loop and, when there
// is no cached session, begins QR login.
func (c *Client) Start() {
	c.loadState()
	go c.updatesLoop()
	if c.token() == "" {
		go c.startLogin()
	}
}

func (c *Client) statePath() string { return filepath.Join(c.dataDir, "state.json") }

func (c *Client) loadState() {
	b, err := os.ReadFile(c.statePath())
	if err != nil {
		return
	}
	var st State
	if json.Unmarshal(b, &st) == nil && st.Token != "" {
		if st.BaseURL == "" {
			st.BaseURL = fixedBaseURL
		}
		if st.ContextTokens == nil {
			st.ContextTokens = map[string]string{}
		}
		c.mu.Lock()
		c.state = st
		c.mu.Unlock()
		log.Printf("[ilink] 已加载登录缓存 account=%s user=%s saved_at=%s", st.AccountID, mask(st.UserID), st.SavedAt)
	}
}

func (c *Client) saveState() {
	c.mu.RLock()
	b, _ := json.MarshalIndent(c.state, "", "  ")
	c.mu.RUnlock()
	if err := os.WriteFile(c.statePath(), append(b, '\n'), 0600); err != nil {
		log.Printf("[ilink] 保存状态失败: %v", err)
	}
}

func mask(v string) string {
	if len(v) <= 8 {
		return "***"
	}
	return v[:4] + "…" + v[len(v)-4:]
}

func randomUIN() string {
	var b [4]byte
	_, _ = rand.Read(b[:])
	return base64.StdEncoding.EncodeToString([]byte(fmt.Sprint(binary.BigEndian.Uint32(b[:]))))
}

func (c *Client) token() string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.state.Token
}

func headers(token string) http.Header {
	h := http.Header{}
	h.Set("Content-Type", "application/json")
	h.Set("AuthorizationType", "ilink_bot_token")
	h.Set("X-WECHAT-UIN", randomUIN())
	h.Set("iLink-App-Id", "bot")
	h.Set("iLink-App-ClientVersion", appClientVer)
	if token != "" {
		h.Set("Authorization", "Bearer "+token)
	}
	return h
}

func str(m map[string]any, k string) string { v, _ := m[k].(string); return v }
func num(m map[string]any, k string) float64 {
	switch v := m[k].(type) {
	case float64:
		return v
	case int:
		return float64(v)
	case int64:
		return float64(v)
	case json.Number:
		f, _ := v.Float64()
		return f
	}
	return 0
}

func (c *Client) apiRequest(method, base, endpoint string, body any, timeout time.Duration) (map[string]any, error) {
	var rdr io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		rdr = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, strings.TrimRight(base, "/")+"/"+endpoint, rdr)
	if err != nil {
		return nil, err
	}
	for k, vs := range headers(c.token()) {
		for _, v := range vs {
			req.Header.Add(k, v)
		}
	}
	client := &http.Client{Timeout: timeout}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("HTTP %d: %s", resp.StatusCode, string(raw[:min(len(raw), 200)]))
	}
	var out map[string]any
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &out); err != nil {
			return nil, fmt.Errorf("响应非 JSON: %s", string(raw[:min(len(raw), 200)]))
		}
	}
	if out == nil {
		out = map[string]any{}
	}
	return out, nil
}

// ---------- QR login ----------

func terminalQR(content string) string {
	q, err := qrcode.New(content, qrcode.Medium)
	if err != nil {
		return ""
	}
	q.DisableBorder = true
	bits := q.Bitmap()
	width := len(bits[0]) + 8
	var b strings.Builder
	border := strings.Repeat("  ", width) + "\n"
	b.WriteString(strings.Repeat(border, 4))
	for _, row := range bits {
		b.WriteString("        ")
		for _, v := range row {
			if v { // true = white module
				b.WriteString("  ")
			} else {
				b.WriteString("██")
			}
		}
		b.WriteString("      \n")
	}
	b.WriteString(strings.Repeat(border, 4))
	return b.String()
}

func (c *Client) startLogin() {
	c.mu.Lock()
	if c.login != nil && c.login.Status == "wait" {
		c.mu.Unlock()
		return
	}
	c.state.Token = ""
	c.mu.Unlock()

	resp, err := c.apiRequest("GET", fixedBaseURL, "ilink/bot/get_bot_qrcode?bot_type="+botType, nil, 15*time.Second)
	if err != nil {
		log.Printf("[ilink] 获取二维码失败: %v（30 秒后重试）", err)
		time.AfterFunc(30*time.Second, c.startLogin)
		return
	}
	qr, url := str(resp, "qrcode"), str(resp, "qrcode_img_content")
	if qr == "" || url == "" {
		log.Printf("[ilink] 二维码响应异常: ret=%v（30 秒后重试）", resp["ret"])
		time.AfterFunc(30*time.Second, c.startLogin)
		return
	}
	c.mu.Lock()
	c.login = &Login{QRCode: qr, URL: url, Status: "wait", Started: time.Now().Format(time.RFC3339)}
	c.mu.Unlock()
	c.saveState()

	log.Printf("[ilink] === 需要用微信扫码登录 ===")
	log.Printf("[ilink] 二维码链接: %s", url)
	if q := terminalQR(url); q != "" {
		fmt.Println(q)
	}
	log.Printf("[ilink] 也可在管理后台「登录状态」页扫码，或打开 %s/login/qr", c.adminURL)
	go c.loginLoop()
}

func (c *Client) loginLoop() {
	deadline := time.Now().Add(8 * time.Minute)
	refreshes := 0
	for time.Now().Before(deadline) {
		c.mu.RLock()
		if c.login == nil {
			c.mu.RUnlock()
			return
		}
		lg := *c.login
		c.mu.RUnlock()
		if lg.Status != "wait" {
			return
		}
		resp, err := c.apiRequest("GET", fixedBaseURL,
			"ilink/bot/get_qrcode_status?qrcode="+lg.QRCode, nil, 40*time.Second)
		if err != nil || resp == nil {
			time.Sleep(time.Second)
			continue
		}
		switch str(resp, "status") {
		case "confirmed":
			token, uid, acct, base := str(resp, "bot_token"), str(resp, "ilink_user_id"), str(resp, "ilink_bot_id"), str(resp, "baseurl")
			if token == "" || uid == "" {
				log.Printf("[ilink] 登录确认但缺少 token/userId，重新发起")
				c.startLogin()
				return
			}
			if base == "" {
				base = fixedBaseURL
			}
			c.mu.Lock()
			c.state.Token, c.state.UserID, c.state.AccountID, c.state.BaseURL = token, uid, acct, base
			c.state.ContextTokens = map[string]string{}
			c.state.SyncBuf = ""
			c.state.SavedAt = time.Now().Format(time.RFC3339)
			if c.login != nil {
				c.login.Status = "confirmed"
			}
			c.mu.Unlock()
			c.saveState()
			log.Printf("[ilink] 微信登录成功 account=%s user=%s，缓存已保存", acct, mask(uid))
			return
		case "expired":
			refreshes++
			if refreshes > 3 {
				log.Printf("[ilink] 二维码多次过期，登录终止；可在后台点「重新生成二维码」")
				c.mu.Lock()
				if c.login != nil {
					c.login.Status = "expired"
				}
				c.mu.Unlock()
				return
			}
			log.Printf("[ilink] 二维码过期，刷新 (%d/3)", refreshes)
			c.mu.Lock()
			c.login = nil
			c.mu.Unlock()
			c.startLogin()
			return
		case "scaned":
			log.Printf("[ilink] 已扫码，请在微信上确认授权")
		case "scaned_but_redirect":
			log.Printf("[ilink] 扫码成功，服务端重定向（redirect_host=%s）", str(resp, "redirect_host"))
		}
		time.Sleep(time.Second)
	}
	log.Printf("[ilink] 扫码登录超时；可在后台点「重新生成二维码」")
	c.mu.Lock()
	if c.login != nil {
		c.login.Status = "timeout"
	}
	c.mu.Unlock()
}

func (c *Client) markStale(reason string) {
	c.mu.Lock()
	if c.state.Token == "" {
		c.mu.Unlock()
		return
	}
	c.state.Token = ""
	c.lastErr = reason
	c.mu.Unlock()
	log.Printf("[ilink] 会话失效（%s），清空登录缓存并重新发起扫码", reason)
	c.saveState()
	c.startLogin()
}

// RefreshLogin discards the current session and starts a fresh QR login.
func (c *Client) RefreshLogin() {
	c.mu.Lock()
	c.state.Token, c.login = "", nil
	c.lastErr = ""
	c.mu.Unlock()
	c.saveState()
	go c.startLogin()
}

// QRPNG renders the current login QR as a 320x320 PNG.
func (c *Client) QRPNG() ([]byte, error) {
	c.mu.RLock()
	lg := c.login
	c.mu.RUnlock()
	if lg == nil {
		return nil, fmt.Errorf("二维码尚未就绪")
	}
	q, err := qrcode.New(lg.URL, qrcode.Medium)
	if err != nil {
		return nil, err
	}
	return q.PNG(320)
}

// ---------- keepalive ----------

func (c *Client) updatesLoop() {
	for {
		token := c.token()
		if token == "" {
			time.Sleep(5 * time.Second)
			continue
		}
		c.mu.RLock()
		base, buf := c.state.BaseURL, c.state.SyncBuf
		c.mu.RUnlock()
		if base == "" {
			base = fixedBaseURL
		}
		resp, err := c.apiRequest("POST", base, "ilink/bot/getupdates",
			map[string]any{"get_updates_buf": buf, "base_info": map[string]string{"channel_version": channelVersion}},
			40*time.Second)
		if err != nil {
			time.Sleep(3 * time.Second)
			continue
		}
		if num(resp, "errcode") == -14 || str(resp, "errmsg") == "session timeout" {
			c.markStale("getupdates: session timeout")
			time.Sleep(5 * time.Second)
			continue
		}
		c.mu.Lock()
		if nb := str(resp, "get_updates_buf"); nb != "" {
			c.state.SyncBuf = nb
		}
		type inbound struct{ from, contextToken, text string }
		var incoming []inbound
		onMessage := c.onMessage
		if msgs, ok := resp["msgs"].([]any); ok {
			for _, m := range msgs {
				msg, ok := m.(map[string]any)
				if !ok {
					continue
				}
				from, ct := str(msg, "from_user_id"), str(msg, "context_token")
				if from != "" && ct != "" {
					c.state.ContextTokens[from] = ct
				}
				if onMessage != nil && from != "" && ct != "" {
					for _, item := range msgItems(msg) {
						if text := itemText(item); text != "" {
							incoming = append(incoming, inbound{from, ct, text})
						}
					}
				}
			}
		}
		c.lastUpd = time.Now()
		c.mu.Unlock()
		c.saveState()
		for _, in := range incoming {
			go onMessage(in.from, in.contextToken, in.text)
		}
		time.Sleep(time.Second)
	}
}

// ---------- send ----------

// msgItems extracts the item_list array from a WeixinMessage.
func msgItems(msg map[string]any) []any {
	items, _ := msg["item_list"].([]any)
	return items
}

// itemText returns the text of a type=1 TEXT item, if any.
func itemText(item any) string {
	m, ok := item.(map[string]any)
	if !ok || num(m, "type") != 1 {
		return ""
	}
	ti, ok := m["text_item"].(map[string]any)
	if !ok {
		return ""
	}
	return str(ti, "text")
}

// defaultTarget returns the logged-in user id and a usable context token.
func (c *Client) defaultTarget() (string, string) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	to, ctx := c.state.UserID, c.state.ContextTokens[c.state.UserID]
	if ctx == "" {
		for _, v := range c.state.ContextTokens {
			ctx = v
		}
	}
	return to, ctx
}

// Send delivers a text message to the default (logged-in) conversation.
// It returns (0, "ok") on success, otherwise an application error code from
// the constants above and a human readable reason.
func (c *Client) Send(text string) (int, string) {
	to, ctx := c.defaultTarget()
	return c.SendTo(to, ctx, text)
}

// SendTo delivers a text message to a specific conversation identified by
// to (from_user_id) and contextToken. Used for replying to slash commands.
func (c *Client) SendTo(to, contextToken, text string) (int, string) {
	return c.SendItem(to, contextToken, map[string]any{
		"type":      1,
		"text_item": map[string]string{"text": text},
	})
}

// SendItem delivers one arbitrary item_list entry (text, image, file or video)
// to a conversation. to/contextToken may be empty to use the default target.
func (c *Client) SendItem(to, contextToken string, item map[string]any) (int, string) {
	c.mu.RLock()
	token := c.state.Token
	if to == "" {
		to = c.state.UserID
	}
	if contextToken == "" {
		contextToken = c.state.ContextTokens[to]
	}
	c.mu.RUnlock()
	if token == "" {
		return ErrStale, "未登录或会话已失效，请在管理后台扫码登录"
	}
	if to == "" || contextToken == "" {
		return ErrNoContext, "暂无可用会话上下文（需先在微信里给机器人发一条消息）"
	}

	code, msg, stale := c.sendItemOnce(to, contextToken, item)
	if stale {
		c.markStale("sendmessage: " + msg)
		return ErrStale, "会话超时，已重新发起扫码登录"
	}
	if code != ErrUpstream || !strings.Contains(msg, "ret=-2") {
		return code, msg
	}

	// prepare failed usually means only the conversation context expired. Keep
	// the login token, refresh getupdates once, then retry with the new context.
	c.clearContext(to, contextToken)
	if err := c.refreshContext(); err != nil {
		if err == errSessionStale {
			return ErrStale, "会话超时，已重新发起扫码登录"
		}
		return ErrUpstream, "刷新会话上下文失败: " + err.Error()
	}
	c.mu.RLock()
	freshContext := c.state.ContextTokens[to]
	c.mu.RUnlock()
	if freshContext == "" || freshContext == contextToken {
		return code, msg
	}
	code, msg, stale = c.sendItemOnce(to, freshContext, item)
	if stale {
		c.markStale("sendmessage retry: " + msg)
		return ErrStale, "会话超时，已重新发起扫码登录"
	}
	return code, msg
}

var errSessionStale = fmt.Errorf("session stale")

func (c *Client) sendItemOnce(to, contextToken string, item map[string]any) (int, string, bool) {
	c.mu.RLock()
	base := c.state.BaseURL
	c.mu.RUnlock()
	body := map[string]any{
		"msg": map[string]any{
			"from_user_id": "", "to_user_id": to,
			"client_id":    fmt.Sprintf("wechat-notify-%d", time.Now().UnixNano()),
			"message_type": 2, "message_state": 2,
			"item_list": []any{item}, "context_token": contextToken,
		},
		"base_info": map[string]string{"channel_version": channelVersion},
	}
	if base == "" {
		base = fixedBaseURL
	}
	resp, err := c.apiRequest("POST", base, "ilink/bot/sendmessage", body, 15*time.Second)
	if err != nil {
		return ErrUpstream, "上游请求失败: " + err.Error(), false
	}
	return sendResult(resp)
}

func (c *Client) clearContext(to, old string) {
	c.mu.Lock()
	if c.state.ContextTokens[to] == old {
		delete(c.state.ContextTokens, to)
	}
	c.mu.Unlock()
	c.saveState()
}

// refreshContext performs one getupdates request without changing the login
// token. It only needs to collect fresh context tokens for a retry.
func (c *Client) refreshContext() error {
	c.mu.RLock()
	base, buf := c.state.BaseURL, c.state.SyncBuf
	c.mu.RUnlock()
	if base == "" {
		base = fixedBaseURL
	}
	resp, err := c.apiRequest("POST", base, "ilink/bot/getupdates",
		map[string]any{"get_updates_buf": buf, "base_info": map[string]string{"channel_version": channelVersion}}, 40*time.Second)
	if err != nil {
		return err
	}
	if num(resp, "errcode") == -14 || str(resp, "errmsg") == "session timeout" {
		c.markStale("refresh context: session timeout")
		return errSessionStale
	}
	c.mu.Lock()
	if nb := str(resp, "get_updates_buf"); nb != "" {
		c.state.SyncBuf = nb
	}
	if msgs, ok := resp["msgs"].([]any); ok {
		for _, raw := range msgs {
			msg, ok := raw.(map[string]any)
			if !ok {
				continue
			}
			from, ct := str(msg, "from_user_id"), str(msg, "context_token")
			if from != "" && ct != "" {
				c.state.ContextTokens[from] = ct
			}
		}
	}
	c.lastUpd = time.Now()
	c.mu.Unlock()
	c.saveState()
	return nil
}

// sendResult inspects both the top-level ret and errcode fields. iLink has
// been observed returning HTTP 200 with {"ret":-2,"errmsg":"prepare failed"}
// on sendmessage without an errcode; treating that as success hid real
// delivery failures (message was never shown in WeChat).
func sendResult(resp map[string]any) (int, string, bool) {
	ret, ec := num(resp, "ret"), num(resp, "errcode")
	errmsg := str(resp, "errmsg")
	if ret == -14 || ec == -14 || errmsg == "session timeout" {
		return ErrStale, "session timeout", true
	}
	if ret != 0 {
		return ErrUpstream, fmt.Sprintf("微信返回 ret=%v errmsg=%s（请在微信给机器人发一条消息刷新会话，或在后台重新扫码）", ret, errmsg), false
	}
	if ec != 0 {
		return ErrUpstream, fmt.Sprintf("微信返回 errcode=%v errmsg=%s", ec, errmsg), false
	}
	return 0, "ok", false
}

// Status returns a sanitized snapshot of the current session.
func (c *Client) Status() Status {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return Status{
		LoggedIn:      c.state.Token != "",
		LoginPending:  c.login != nil && c.login.Status == "wait",
		UserID:        mask(c.state.UserID),
		AccountID:     c.state.AccountID,
		BaseURL:       c.state.BaseURL,
		ContextTokens: len(c.state.ContextTokens),
		SavedAt:       c.state.SavedAt,
		LastUpdates:   c.lastUpd,
		LastError:     c.lastErr,
		Login:         c.login,
	}
}
