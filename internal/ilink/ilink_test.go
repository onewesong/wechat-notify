package ilink

import "testing"

func TestSendResult(t *testing.T) {
	cases := []struct {
		name      string
		resp      map[string]any
		wantCode  int
		wantStale bool
	}{
		{"empty success", map[string]any{}, 0, false},
		{"ret zero with message_id", map[string]any{"ret": 0, "message_id": "123"}, 0, false},
		{"prepare failed", map[string]any{"ret": -2, "errmsg": "prepare failed"}, ErrUpstream, false},
		{"errcode failure", map[string]any{"errcode": 1, "errmsg": "bad request"}, ErrUpstream, false},
		{"ret -14 stale", map[string]any{"ret": -14, "errmsg": "session timeout"}, ErrStale, true},
		{"errcode -14 stale", map[string]any{"errcode": -14, "errmsg": "session timeout"}, ErrStale, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			code, msg, stale := sendResult(tc.resp)
			if code != tc.wantCode || stale != tc.wantStale {
				t.Fatalf("got code=%d msg=%q stale=%v, want code=%d stale=%v",
					code, msg, stale, tc.wantCode, tc.wantStale)
			}
			if tc.wantCode != 0 && msg == "ok" {
				t.Fatalf("error response reported ok")
			}
		})
	}
}
