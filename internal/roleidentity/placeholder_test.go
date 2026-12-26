package roleidentity

import "testing"

func TestNormalizeOpenClawIdentityValue(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"  _(pick something you like)_  ", "pick something you like"},
		{"*Not Set Yet*", "not set yet"},
		{"`YOUR   SIGNATURE \u2014 PICK ONE THAT FEELS RIGHT`", "your signature - pick one that feels right"},
		{" (your signature \u2013 pick one that feels right) ", "your signature - pick one that feels right"},
		{"  ()  ", ""},
		{"   ", ""},
		{"Alice", "alice"},
	}
	for _, tc := range cases {
		if got := NormalizeOpenClawIdentityValue(tc.in); got != tc.want {
			t.Errorf("NormalizeOpenClawIdentityValue(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestIsOpenClawIdentityPlaceholder(t *testing.T) {
	placeholders := []string{
		"not set yet",
		"NOT SET YET",
		"_(pick something you like)_",
		"  (Pick Something You Like) ",
		"**AI? robot? familiar? ghost in the machine? something weirder?**",
		"_(how do you come across? sharp? warm? chaotic? calm?)_",
		"_(your signature — pick one that feels right)_",
		"_(your signature – pick one that feels right)_",
		"`workspace-relative path, http(s) url, or data uri`",
	}
	for _, raw := range placeholders {
		if !IsOpenClawIdentityPlaceholder(raw) {
			t.Errorf("IsOpenClawIdentityPlaceholder(%q) = false, want true", raw)
		}
	}

	nonPlaceholders := []string{
		"",
		"   ",
		"()",
		"__**``",
		"Alice",
		"英语老师",
		"not set yet extra",
		"pick something you like!",
	}
	for _, raw := range nonPlaceholders {
		if IsOpenClawIdentityPlaceholder(raw) {
			t.Errorf("IsOpenClawIdentityPlaceholder(%q) = true, want false", raw)
		}
	}
}
