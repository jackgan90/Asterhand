package conversation

import (
	"strings"
	"testing"
)

func TestFallbackAndSanitizeTitle(t *testing.T) {
	if got := FallbackTitle("   \n```go\n```\n  "); got != "" {
		t.Fatalf("expected empty fallback title, got %q", got)
	}
	md := "# 请帮我分析一下\n- `internal/conversation/title.go` 的**性能问题**与内存占用"
	got := FallbackTitle(md)
	if strings.Contains(got, "#") || strings.Contains(got, "`") || strings.Contains(got, "**") || strings.Contains(got, "\n") {
		t.Fatalf("markdown or newline leaked into fallback title: %q", got)
	}
	if !strings.HasSuffix(got, "…") || len(got) > maxTitleBytes {
		t.Fatalf("unexpected truncated fallback title: %q", got)
	}
	short := FallbackTitle("Check Go tests")
	if short != "Check Go tests" {
		t.Fatalf("short fallback altered: %q", short)
	}

	cases := []struct {
		raw  string
		want string
	}{
		{"标题：「优化聊天历史标题」\n补充说明", "优化聊天历史标题"},
		{"Title: **Fix SQLite Lock**.", "Fix SQLite Lock"},
		{"```text\n排查 WebSocket 断线重连。\n```", "排查 WebSocket 断线重连"},
		{"---", ""},
		{strings.Repeat("甲乙丙丁", 20), strings.Repeat("甲乙丙丁", 11) + "甲乙丙…"},
	}
	for _, tc := range cases {
		actual := SanitizeTitle(tc.raw)
		if actual != tc.want {
			t.Fatalf("SanitizeTitle(%q) = %q, want %q", tc.raw, actual, tc.want)
		}
		if len(actual) > maxTitleBytes {
			t.Fatalf("title exceeded max bytes: %d", len(actual))
		}
	}
}
