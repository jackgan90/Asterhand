package model

import "testing"

func TestConversationMediaRefKeyMatchesLegacyHash(t *testing.T) {
	cases := [][2]string{
		{"", ""},
		{"conv1", "img1"},
		{"conv1", "run1"},
		{"conv_a:1", "remote_123456789012345"},
		{"conv/with/slashes", "id\"quoted\""},
		{"中文会话", "图片_01"},
	}
	seen := make(map[string][2]string, len(cases))
	for _, tc := range cases {
		got := ConversationMediaRefKey(tc[0], tc[1])
		want := Hash([2]string{tc[0], tc[1]})
		if got != want {
			t.Fatalf("ConversationMediaRefKey(%q, %q) = %q, want %q", tc[0], tc[1], got, want)
		}
		if len(got) != 64 {
			t.Fatalf("ConversationMediaRefKey(%q, %q) len = %d, want 64", tc[0], tc[1], len(got))
		}
		if prev, dup := seen[got]; dup {
			t.Fatalf("unexpected collision between %v and %v", prev, tc)
		}
		seen[got] = tc
	}
	if ConversationMediaRefKey("a", "bc") == ConversationMediaRefKey("ab", "c") {
		t.Fatal("tuple boundary must distinguish (a, bc) from (ab, c)")
	}
}
