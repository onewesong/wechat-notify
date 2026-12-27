package webhook

import (
	"strings"
	"testing"

	"wechat-notify/internal/store"
)

func TestRenderContent(t *testing.T) {
	k := store.APIKey{Prefix: "[RunWisp]", Name: "RunWisp"}
	st := store.Settings{MarkdownRender: true, PrefixSeparator: " "}

	got := renderContent("markdown", "## 告警\n\n- **磁盘** 90%", k, st)
	if !strings.Contains(got, "[RunWisp] ▍ 告警") || !strings.Contains(got, "• 磁盘 90%") {
		t.Fatalf("markdown render failed:\n%s", got)
	}
	if strings.Contains(got, "##") || strings.Contains(got, "**") {
		t.Fatalf("raw markdown leaked:\n%s", got)
	}

	raw := "## 未渲染\n\n**原文**"
	got = renderContent("markdown", raw, k, store.Settings{MarkdownRender: false, PrefixSeparator: " "})
	if got != "[RunWisp] "+raw {
		t.Fatalf("markdown_render=false should pass through: %q", got)
	}

	got = renderContent("text", raw, k, st)
	if got != "[RunWisp] "+raw {
		t.Fatalf("text should never be rendered: %q", got)
	}
}
