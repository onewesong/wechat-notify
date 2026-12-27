package webhook

import (
	"bytes"
	"context"
	"crypto/md5"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"path"
	"strings"
	"time"

	"wechat-notify/internal/ilink"
)

// MediaRef accepts WeCom-style image.base64 (+ optional md5) as well as a
// convenient url for image, file and video. media_id (WeCom native) is
// explicitly rejected with a helpful error.
type MediaRef struct {
	Base64   string `json:"base64"`
	URL      string `json:"url"`
	MD5      string `json:"md5"`
	FileName string `json:"file_name"`
	MediaID  string `json:"media_id"`
}

var safeClient = &http.Client{
	Timeout: 30 * time.Second,
	Transport: &http.Transport{
		DialContext:       publicDialContext,
		MaxIdleConns:      10,
		IdleConnTimeout:   30 * time.Second,
		DisableKeepAlives: true,
	},
	CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) >= 3 {
			return fmt.Errorf("too many redirects")
		}
		if req.URL.Scheme != "http" && req.URL.Scheme != "https" {
			return fmt.Errorf("unsupported redirect scheme")
		}
		return nil
	},
}

// publicDialContext blocks SSRF into loopback, private, link-local and CGNAT
// ranges while still allowing normal public HTTP(S) media URLs.
func publicDialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil {
		return nil, err
	}
	if len(ips) == 0 {
		return nil, fmt.Errorf("no addresses for %s", host)
	}
	for _, ipAddr := range ips {
		if !isPublicIP(ipAddr.IP) {
			return nil, fmt.Errorf("blocked non-public address: %s", ipAddr.IP)
		}
	}
	return (&net.Dialer{Timeout: 10 * time.Second}).DialContext(ctx, network, net.JoinHostPort(ips[0].IP.String(), port))
}

func isPublicIP(ip net.IP) bool {
	if v4 := ip.To4(); v4 != nil {
		if v4.IsPrivate() || v4.IsLoopback() || v4.IsLinkLocalUnicast() || v4.IsMulticast() || v4.IsUnspecified() {
			return false
		}
		// 100.64.0.0/10 (CGNAT), 192.0.0.0/24, 198.18.0.0/15 (benchmarking),
		// 198.51.100.0/24 and 203.0.113.0/24 (documentation).
		for _, cidr := range []string{"100.64.0.0/10", "192.0.0.0/24", "198.18.0.0/15", "198.51.100.0/24", "203.0.113.0/24"} {
			_, block, _ := net.ParseCIDR(cidr)
			if block.Contains(v4) {
				return false
			}
		}
		return true
	}
	return !ip.IsPrivate() && !ip.IsLoopback() && !ip.IsLinkLocalUnicast() &&
		!ip.IsLinkLocalMulticast() && !ip.IsMulticast() && !ip.IsUnspecified()
}

func resolveMedia(msgType string, ref *MediaRef) ([]byte, string, error) {
	if ref == nil {
		return nil, "", fmt.Errorf("缺少 %s 字段", msgType)
	}
	if ref.MediaID != "" {
		return nil, "", fmt.Errorf("media_id 不适用（企业微信素材接口），请改用 url 或 base64")
	}
	hasB64, hasURL := strings.TrimSpace(ref.Base64) != "", strings.TrimSpace(ref.URL) != ""
	if hasB64 == hasURL {
		return nil, "", fmt.Errorf("%s 需要二选一提供 url 或 base64", msgType)
	}
	var data []byte
	var name string
	if hasB64 {
		b64 := strings.TrimSpace(ref.Base64)
		if i := strings.Index(b64, ","); strings.HasPrefix(b64, "data:") && i >= 0 {
			b64 = b64[i+1:]
		}
		var err error
		data, err = base64.StdEncoding.DecodeString(b64)
		if err != nil {
			data, err = base64.RawStdEncoding.DecodeString(b64)
		}
		if err != nil {
			return nil, "", fmt.Errorf("base64 解码失败: %v", err)
		}
	} else {
		var err error
		data, name, err = fetchMediaURL(ref.URL)
		if err != nil {
			return nil, "", err
		}
	}
	if len(data) == 0 {
		return nil, "", fmt.Errorf("媒体内容为空")
	}
	if len(data) > ilink.MaxMediaBytes {
		return nil, "", fmt.Errorf("媒体超过大小上限 %d 字节", ilink.MaxMediaBytes)
	}
	if ref.MD5 != "" {
		sum := md5.Sum(data)
		if !strings.EqualFold(hex.EncodeToString(sum[:]), strings.TrimSpace(ref.MD5)) {
			return nil, "", fmt.Errorf("md5 校验失败")
		}
	}
	if ref.FileName != "" {
		name = path.Base(strings.ReplaceAll(ref.FileName, "\\", "/"))
	}
	switch msgType {
	case "image":
		ext, err := detectImageExt(data)
		if err != nil {
			return nil, "", err
		}
		if name == "" || name == "." || name == "/" {
			name = "image." + ext
		}
	case "video":
		if err := detectVideo(data); err != nil {
			return nil, "", err
		}
		if name == "" || name == "." || name == "/" {
			name = "video.mp4"
		}
	case "file":
		if name == "" || name == "." || name == "/" {
			name = "attachment"
		}
	}
	return data, name, nil
}

func fetchMediaURL(raw string) ([]byte, string, error) {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil {
		return nil, "", fmt.Errorf("仅支持 http/https 媒体 URL")
	}
	req, err := http.NewRequest(http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, "", err
	}
	resp, err := safeClient.Do(req)
	if err != nil {
		return nil, "", fmt.Errorf("下载媒体失败: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, "", fmt.Errorf("下载媒体 HTTP %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, ilink.MaxMediaBytes+1))
	if err != nil {
		return nil, "", fmt.Errorf("读取媒体失败: %v", err)
	}
	if len(data) > ilink.MaxMediaBytes {
		return nil, "", fmt.Errorf("媒体超过大小上限 %d 字节", ilink.MaxMediaBytes)
	}
	name := path.Base(u.Path)
	if name == "." || name == "/" {
		name = ""
	}
	return data, name, nil
}

func detectImageExt(b []byte) (string, error) {
	switch {
	case bytes.HasPrefix(b, []byte("\x89PNG\r\n\x1a\n")):
		return "png", nil
	case bytes.HasPrefix(b, []byte("\xff\xd8\xff")):
		return "jpg", nil
	case bytes.HasPrefix(b, []byte("GIF87a")), bytes.HasPrefix(b, []byte("GIF89a")):
		return "gif", nil
	case len(b) >= 12 && bytes.Equal(b[:4], []byte("RIFF")) && bytes.Equal(b[8:12], []byte("WEBP")):
		return "webp", nil
	default:
		return "", fmt.Errorf("不支持的图片格式（支持 PNG/JPEG/GIF/WEBP）")
	}
}

func detectVideo(b []byte) error {
	if len(b) < 12 || !bytes.Equal(b[4:8], []byte("ftyp")) {
		return fmt.Errorf("不支持的视频格式（需 MP4/MOV）")
	}
	return nil
}

func mediaDescriptor(msgType, fileName string, size int) string {
	label := map[string]string{"image": "图片", "file": "文件", "video": "视频"}[msgType]
	return fmt.Sprintf("[%s] %s (%d B)", label, fileName, size)
}
