package ilink

import (
	"bytes"
	"crypto/aes"
	"crypto/md5"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// iLink upload media_type and item_list type values (verified against the live
// WeChat iLink bot API on 2026-12-27).
const (
	MediaImage = 1
	MediaVideo = 2
	MediaFile  = 3
	MediaVoice = 4

	ItemText  = 1
	ItemImage = 2
	ItemVoice = 3
	ItemFile  = 4
	ItemVideo = 5

	defaultCDNBaseURL = "https://novac2c.cdn.weixin.qq.com/c2c"
	MaxMediaBytes     = 20 << 20 // 20 MiB plaintext
)

// CDNMedia is the encrypted media reference carried inside an item_list entry.
type CDNMedia struct {
	EncryptQueryParam string `json:"encrypt_query_param"`
	AESKey            string `json:"aes_key"`
	EncryptType       int    `json:"encrypt_type"`
}

// UploadMedia encrypts plaintext with AES-128-ECB (PKCS7), uploads it to the
// WeChat CDN, and returns the media reference plus the ciphertext size.
func (c *Client) UploadMedia(plaintext []byte, mediaType int, toUser string) (CDNMedia, int, error) {
	if len(plaintext) == 0 {
		return CDNMedia{}, 0, fmt.Errorf("empty media")
	}
	if len(plaintext) > MaxMediaBytes {
		return CDNMedia{}, 0, fmt.Errorf("media too large: %d bytes (limit %d)", len(plaintext), MaxMediaBytes)
	}
	c.mu.RLock()
	token, base, defaultTo := c.state.Token, c.state.BaseURL, c.state.UserID
	c.mu.RUnlock()
	if token == "" {
		return CDNMedia{}, 0, fmt.Errorf("未登录或会话已失效")
	}
	if toUser == "" {
		toUser = defaultTo
	}
	if base == "" {
		base = fixedBaseURL
	}

	filekey := make([]byte, 16)
	aeskey := make([]byte, 16)
	if _, err := rand.Read(filekey); err != nil {
		return CDNMedia{}, 0, err
	}
	if _, err := rand.Read(aeskey); err != nil {
		return CDNMedia{}, 0, err
	}
	keyHex := hex.EncodeToString(aeskey)
	padded := pkcs7Pad(plaintext, aes.BlockSize)
	ciphertext := make([]byte, len(padded))
	block, err := aes.NewCipher(aeskey)
	if err != nil {
		return CDNMedia{}, 0, err
	}
	for off := 0; off < len(padded); off += aes.BlockSize {
		block.Encrypt(ciphertext[off:off+aes.BlockSize], padded[off:off+aes.BlockSize])
	}
	rawMD5 := md5.Sum(plaintext)

	resp, err := c.apiRequest("POST", base, "ilink/bot/getuploadurl", map[string]any{
		"filekey":       hex.EncodeToString(filekey),
		"media_type":    mediaType,
		"to_user_id":    toUser,
		"rawsize":       len(plaintext),
		"rawfilemd5":    hex.EncodeToString(rawMD5[:]),
		"filesize":      len(ciphertext),
		"no_need_thumb": true,
		"aeskey":        keyHex,
		"base_info":     map[string]string{"channel_version": channelVersion},
	}, 15*time.Second)
	if err != nil {
		return CDNMedia{}, 0, fmt.Errorf("获取上传地址失败: %w", err)
	}
	fullURL := strings.TrimSpace(str(resp, "upload_full_url"))
	param := str(resp, "upload_param")
	if fullURL == "" && param == "" {
		return CDNMedia{}, 0, fmt.Errorf("getuploadurl 未返回上传地址: %s", truncateJSON(resp))
	}
	uploadURL := fullURL
	if uploadURL == "" {
		cdnBase := str(resp, "cdn_base_url")
		if cdnBase == "" {
			cdnBase = defaultCDNBaseURL
		}
		uploadURL = strings.TrimRight(cdnBase, "/") + "/upload?encrypted_query_param=" +
			url.QueryEscape(param) + "&filekey=" + hex.EncodeToString(filekey)
	}

	req, err := http.NewRequest(http.MethodPost, uploadURL, bytes.NewReader(ciphertext))
	if err != nil {
		return CDNMedia{}, 0, err
	}
	req.Header.Set("Content-Type", "application/octet-stream")
	client := &http.Client{Timeout: 30 * time.Second}
	upResp, err := client.Do(req)
	if err != nil {
		return CDNMedia{}, 0, fmt.Errorf("CDN 上传失败: %w", err)
	}
	defer upResp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(upResp.Body, 1<<10))
	if upResp.StatusCode < 200 || upResp.StatusCode >= 300 {
		return CDNMedia{}, 0, fmt.Errorf("CDN 上传 HTTP %d: %s", upResp.StatusCode, upResp.Header.Get("x-error-message"))
	}
	downloadParam := upResp.Header.Get("x-encrypted-param")
	if downloadParam == "" {
		return CDNMedia{}, 0, fmt.Errorf("CDN 上传响应缺少 x-encrypted-param")
	}
	// AES key on the wire is base64 of the 32-character hex string (not of the
	// 16 raw key bytes); verified against the live iLink CDN.
	return CDNMedia{
		EncryptQueryParam: downloadParam,
		AESKey:            aesKeyBase64(aeskey),
		EncryptType:       1,
	}, len(ciphertext), nil
}

// SendImage uploads and sends a PNG/JPEG/GIF/WEBP image.
func (c *Client) SendImage(to, contextToken string, plaintext []byte) (int, string) {
	return c.sendMedia(to, contextToken, plaintext, MediaImage, "", ItemImage, "image_item")
}

// SendFile uploads and sends a file attachment with a display name.
func (c *Client) SendFile(to, contextToken string, plaintext []byte, fileName string) (int, string) {
	return c.sendMedia(to, contextToken, plaintext, MediaFile, fileName, ItemFile, "file_item")
}

// SendVideo uploads and sends a video clip.
func (c *Client) SendVideo(to, contextToken string, plaintext []byte) (int, string) {
	return c.sendMedia(to, contextToken, plaintext, MediaVideo, "", ItemVideo, "video_item")
}

func (c *Client) sendMedia(to, contextToken string, plaintext []byte, mediaType int, fileName string, itemType int, field string) (int, string) {
	if to == "" {
		to, contextToken = c.defaultTarget()
	}
	media, cipherSize, err := c.UploadMedia(plaintext, mediaType, to)
	if err != nil {
		return ErrUpstream, err.Error()
	}
	payload := map[string]any{"media": media}
	switch itemType {
	case ItemImage:
		payload["mid_size"] = cipherSize
		payload["hd_size"] = cipherSize
	case ItemFile:
		payload["file_name"] = fileName
		payload["len"] = fmt.Sprintf("%d", len(plaintext))
	case ItemVideo:
		payload["video_size"] = cipherSize
	}
	return c.SendItem(to, contextToken, map[string]any{
		"type": itemType,
		field:  payload,
	})
}

func aesKeyBase64(raw []byte) string {
	return base64.StdEncoding.EncodeToString([]byte(hex.EncodeToString(raw)))
}

func pkcs7Pad(b []byte, blockSize int) []byte {
	pad := blockSize - len(b)%blockSize
	out := make([]byte, len(b)+pad)
	copy(out, b)
	for i := len(b); i < len(out); i++ {
		out[i] = byte(pad)
	}
	return out
}

func truncateJSON(m map[string]any) string {
	b, _ := json.Marshal(m)
	if len(b) > 240 {
		return string(b[:240]) + "..."
	}
	return string(b)
}
