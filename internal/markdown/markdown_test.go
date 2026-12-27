package markdown

import (
	"strings"
	"testing"
)

func TestRender(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want []string // substrings expected in order
		no   []string // substrings that must not appear
	}{
		{
			name: "headings and emphasis",
			in:   "# 标题\n\n这是 **粗体** 和 `代码` 以及 ~~删除~~\n\n## 小节\n\n### 三级",
			want: []string{"▍ 标题", "这是 粗体 和 代码 以及 删除", "▍ 小节", "三级"},
			no:   []string{"**", "~~", "###", "##"},
		},
		{
			name: "lists and tasks",
			in:   "- 第一项\n* 第二项\n1. 有序\n- [x] 完成\n- [ ] 待办",
			want: []string{"• 第一项", "• 第二项", "1. 有序", "☑ 完成", "☐ 待办"},
			no:   []string{"- [x]", "- [ ]"},
		},
		{
			name: "quote hr and link",
			in:   "> 引用内容\n\n---\n\n[文档](https://example.com) 和 ![图片](https://img.example/a.png)",
			want: []string{"▎ 引用内容", "────────", "文档 (https://example.com)", "[图片: 图片] https://img.example/a.png"},
			no:   []string{"!["},
		},
		{
			name: "code fence",
			in:   "```bash\necho hi\n```",
			want: []string{"代码（bash）", "  echo hi"},
			no:   []string{"```"},
		},
		{
			name: "table",
			in:   "| 服务 | 状态 |\n| --- | --- |\n| webhook | 正常 |",
			want: []string{"服务", "状态", "webhook", "正常"},
			no:   []string{"| --- |"},
		},
		{
			name: "cjk emphasis preserved, snake_case untouched",
			in:   "这是 *中文斜体* 与 *italic* 和 snake_case_name",
			want: []string{"*中文斜体*", "italic", "snake_case_name"},
			no:   []string{"**"},
		},
		{
			name: "plain text unchanged",
			in:   "服务器告警：磁盘 90%",
			want: []string{"服务器告警：磁盘 90%"},
		},
		{
			name: "escaped chars",
			in:   `\*不是斜体\*`,
			want: []string{"*不是斜体*"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := Render(tc.in)
			pos := 0
			for _, w := range tc.want {
				idx := strings.Index(got[pos:], w)
				if idx < 0 {
					t.Fatalf("missing %q in rendered output:\n%s", w, got)
				}
				pos += idx + len(w)
			}
			for _, n := range tc.no {
				if strings.Contains(got, n) {
					t.Fatalf("unexpected %q in rendered output:\n%s", n, got)
				}
			}
		})
	}
}

func TestRenderCROnlyAndUnclosedFence(t *testing.T) {
	got := Render("# 标题\r\n\r\n```go\r\nfmt.Println(1)")
	if !strings.Contains(got, "▍ 标题") || !strings.Contains(got, "代码（go）") || !strings.Contains(got, "fmt.Println(1)") {
		t.Fatalf("unexpected output:\n%s", got)
	}
}
