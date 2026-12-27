package ilink

import (
	"crypto/aes"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestAESKeyEncodingAndPKCS7(t *testing.T) {
	raw := []byte("0123456789abcdef")
	got := aesKeyBase64(raw)
	decoded, err := base64.StdEncoding.DecodeString(got)
	if err != nil {
		t.Fatal(err)
	}
	if string(decoded) != hex.EncodeToString(raw) || string(decoded) != "30313233343536373839616263646566" {
		t.Fatalf("aes_key must base64-encode the hex string, got %q", string(decoded))
	}
	if len(decoded) != 32 {
		t.Fatalf("expected 32 hex chars, got %d", len(decoded))
	}
	for _, n := range []int{0, 1, 15, 16, 17, 32} {
		padded := pkcs7Pad(make([]byte, n), 16)
		if len(padded)%16 != 0 || len(padded) < n || len(padded) > n+16 {
			t.Fatalf("bad padding for len=%d: %d", n, len(padded))
		}
	}
}

func TestUploadAndSendMedia(t *testing.T) {
	var lastUpload map[string]any
	var uploadedCiphertext []byte
	var sentItems []map[string]any

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ilink/bot/getuploadurl":
			_ = json.NewDecoder(r.Body).Decode(&lastUpload)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"upload_full_url": "http://" + r.Host + "/cdn/upload",
			})
		case "/cdn/upload":
			uploadedCiphertext, _ = io.ReadAll(r.Body)
			w.Header().Set("x-encrypted-param", "download-param-xyz")
		case "/ilink/bot/sendmessage":
			var body struct {
				Msg map[string]any `json:"msg"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			for _, it := range body.Msg["item_list"].([]any) {
				sentItems = append(sentItems, it.(map[string]any))
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"errcode": 0, "message_id": 12345})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	dir := t.TempDir()
	state, _ := json.Marshal(State{
		Token:         "tok",
		BaseURL:       srv.URL,
		UserID:        "wxid_me",
		ContextTokens: map[string]string{"wxid_me": "ctx"},
	})
	if err := os.WriteFile(filepath.Join(dir, "state.json"), state, 0600); err != nil {
		t.Fatal(err)
	}
	c := New(dir, "http://127.0.0.1:1")
	c.loadState()

	// Upload a PNG-like payload and verify the ciphertext decrypts with the
	// hex-decoded aes_key sent to getuploadurl.
	plaintext := []byte("\x89PNG\r\n\x1a\npayload-1234567890")
	if code, msg := c.SendImage("", "", plaintext); code != 0 {
		t.Fatalf("SendImage failed: %d %s", code, msg)
	}
	keyHex := lastUpload["aeskey"].(string)
	if len(keyHex) != 32 {
		t.Fatalf("bad aeskey in getuploadurl: %q", keyHex)
	}
	key, err := hex.DecodeString(keyHex)
	if err != nil {
		t.Fatal(err)
	}
	block, _ := aes.NewCipher(key)
	plain := make([]byte, len(uploadedCiphertext))
	for off := 0; off < len(uploadedCiphertext); off += aes.BlockSize {
		block.Decrypt(plain[off:off+aes.BlockSize], uploadedCiphertext[off:off+aes.BlockSize])
	}
	pad := int(plain[len(plain)-1])
	if string(plain[:len(plain)-pad]) != string(plaintext) {
		t.Fatalf("decrypted payload mismatch: %q", plain[:len(plain)-pad])
	}
	if int(lastUpload["media_type"].(float64)) != MediaImage || int(lastUpload["rawsize"].(float64)) != len(plaintext) {
		t.Fatalf("bad upload request: %+v", lastUpload)
	}
	if lastUpload["rawfilemd5"] == "" || lastUpload["filekey"] == "" {
		t.Fatalf("missing md5/filekey: %+v", lastUpload)
	}
	img := sentItems[0]["image_item"].(map[string]any)
	media := img["media"].(map[string]any)
	if media["encrypt_query_param"] != "download-param-xyz" || media["encrypt_type"] != float64(1) || img["mid_size"] != float64(len(uploadedCiphertext)) {
		t.Fatalf("bad image_item: %+v", img)
	}

	sentItems = nil
	if code, msg := c.SendFile("", "", []byte("hello file"), "test.txt"); code != 0 {
		t.Fatalf("SendFile failed: %d %s", code, msg)
	}
	f := sentItems[0]["file_item"].(map[string]any)
	if f["file_name"] != "test.txt" || f["len"] != "10" || int(lastUpload["media_type"].(float64)) != MediaFile {
		t.Fatalf("bad file_item: %+v upload=%+v", f, lastUpload)
	}

	sentItems = nil
	if code, msg := c.SendVideo("", "", []byte("0000ftypmp42")); code != 0 {
		t.Fatalf("SendVideo failed: %d %s", code, msg)
	}
	v := sentItems[0]["video_item"].(map[string]any)
	if v["video_size"] != float64(len(uploadedCiphertext)) || int(lastUpload["media_type"].(float64)) != MediaVideo {
		t.Fatalf("bad video_item: %+v upload=%+v", v, lastUpload)
	}
}
