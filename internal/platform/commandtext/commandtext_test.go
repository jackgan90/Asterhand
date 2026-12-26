package commandtext

import (
	"os"
	"reflect"
	"testing"
)

func TestASCIILowerPreservesUTF8LengthsAndUnicode(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"", ""},
		{"already_lower/123", "already_lower/123"},
		{"C:\\Users\\O\u2019Neil\\.GEMINI", "c:\\users\\o\u2019neil\\.gemini"},
		// Turkish dotted I (U+0130, 2 bytes) must stay untouched so byte offsets match.
		{"\u0130stanbul/FILE.TXT", "\u0130stanbul/file.txt"},
		{"中文路径/README.MD", "中文路径/readme.md"},
		{"\u201cQuoted\u201d \u2018Path\u2019", "\u201cquoted\u201d \u2018path\u2019"},
	}
	for _, tc := range cases {
		got := ASCIILower(tc.in)
		if got != tc.want {
			t.Errorf("ASCIILower(%q) = %q, want %q", tc.in, got, tc.want)
		}
		if len(got) != len(tc.in) {
			t.Errorf("ASCIILower(%q) changed byte length: got %d want %d", tc.in, len(got), len(tc.in))
		}
	}
}

func TestHasWindowsDrivePrefix(t *testing.T) {
	cases := []struct {
		in   string
		want bool
	}{
		{"", false},
		{"C:", false},
		{"C:relative", false},
		{"C:\\", true},
		{"c:/work/file.go", true},
		{"Z:\\Program Files\\tool.exe", true},
		{"1:\\not-a-drive", false},
		{"::/bad", false},
		{"/usr/bin", false},
		{`\\server\share`, false},
	}
	for _, tc := range cases {
		if got := HasWindowsDrivePrefix(tc.in); got != tc.want {
			t.Errorf("HasWindowsDrivePrefix(%q) = %v, want %v", tc.in, got, tc.want)
		}
	}
}

func TestStripFileURIPrefix(t *testing.T) {
	cases := []struct {
		in       string
		wantRest string
		wantOK   bool
	}{
		{"", "", false},
		{"file:///C:/work/a.txt", "C:/work/a.txt", true},
		{"FILE:///C:/Work/O\u2019Neil.txt", "C:/Work/O\u2019Neil.txt", true},
		{"file://server/share/a.txt", "server/share/a.txt", true},
		{"FiLe://localhost/tmp", "localhost/tmp", true},
		// Strips only once so malformed nested schemes stay detectable.
		{"file:///file://nested", "file://nested", true},
		{"https://example.com/a", "https://example.com/a", false},
		{"file:/single-slash", "file:/single-slash", false},
		{"C:/plain/path", "C:/plain/path", false},
	}
	for _, tc := range cases {
		rest, ok := StripFileURIPrefix(tc.in)
		if rest != tc.wantRest || ok != tc.wantOK {
			t.Errorf("StripFileURIPrefix(%q) = (%q, %v), want (%q, %v)", tc.in, rest, ok, tc.wantRest, tc.wantOK)
		}
	}
}

func TestStripFileURIPrefixExact(t *testing.T) {
	cases := []struct {
		in       string
		wantRest string
		wantOK   bool
	}{
		{"", "", false},
		{"file:///C:/work/a.txt", "C:/work/a.txt", true},
		{"file://server/share/a.txt", "server/share/a.txt", true},
		{"FILE:///C:/work/a.txt", "FILE:///C:/work/a.txt", false},
		{"File:///C:/work/a.txt", "File:///C:/work/a.txt", false},
		{"FILE://server/share/a.txt", "FILE://server/share/a.txt", false},
		{"FiLe://localhost/tmp", "FiLe://localhost/tmp", false},
		{"file:///file://nested", "file://nested", true},
		{"https://example.com/a", "https://example.com/a", false},
		{"file:/single-slash", "file:/single-slash", false},
		{"C:/plain/path", "C:/plain/path", false},
	}
	for _, tc := range cases {
		rest, ok := StripFileURIPrefixExact(tc.in)
		if rest != tc.wantRest || ok != tc.wantOK {
			t.Errorf("StripFileURIPrefixExact(%q) = (%q, %v), want (%q, %v)", tc.in, rest, ok, tc.wantRest, tc.wantOK)
		}
	}
}

func TestStripTildeAndHomePrefix(t *testing.T) {
	tildeCases := []struct {
		in       string
		wantRest string
		wantOK   bool
	}{
		{"", "", false},
		{"~", "", false},
		{"~/", "", true},
		{`~\`, "", true},
		{"~/.ssh/id_rsa", ".ssh/id_rsa", true},
		{`~\.gemini\config`, `.gemini\config`, true},
		{"%USERPROFILE%\\.ssh", "", false},
	}
	for _, tc := range tildeCases {
		rest, ok := StripTildePrefix(tc.in)
		if rest != tc.wantRest || ok != tc.wantOK {
			t.Errorf("StripTildePrefix(%q) = (%q, %v), want (%q, %v)", tc.in, rest, ok, tc.wantRest, tc.wantOK)
		}
	}

	homeCases := []struct {
		in       string
		wantRest string
		wantOK   bool
	}{
		{"", "", false},
		{"~", "", false},
		{"~/", "", true},
		{"~/.ssh/id_rsa", ".ssh/id_rsa", true},
		{`~\O` + "\u2019" + `Neil\a.txt`, `O` + "\u2019" + `Neil\a.txt`, true},
		{`$env:USERPROFILE\.claude\settings.json`, `.claude\settings.json`, true},
		{`$ENV:userprofile/work`, `work`, true},
		{`$env:userprofile`, "", false},
		{`%USERPROFILE%\.codex\config.toml`, `.codex\config.toml`, true},
		{`%UserProfile%/docs`, `docs`, true},
		{`%USERPROFILE%`, "", false},
		{`$HOME/.aws/credentials`, `.aws/credentials`, true},
		{`$home\sub`, `sub`, true},
		{`$HOME2/not-home`, "", false},
		{`$env:USERPROFILE_EXTRA/nope`, "", false},
	}
	for _, tc := range homeCases {
		rest, ok := StripHomePrefix(tc.in)
		if rest != tc.wantRest || ok != tc.wantOK {
			t.Errorf("StripHomePrefix(%q) = (%q, %v), want (%q, %v)", tc.in, rest, ok, tc.wantRest, tc.wantOK)
		}
	}
}

func TestExpandEnvVarsAndKnownPathEnvVars(t *testing.T) {
	lookup := func(name string) (string, bool) {
		switch ASCIILower(name) {
		case "userprofile", "home":
			return `C:\Users\Alice`, true
		case "appdata":
			return `C:\Users\Alice\AppData\Roaming`, true
		case "programdata":
			return `C:\ProgramData`, true
		default:
			return "", false
		}
	}
	cases := []struct {
		in   string
		want string
	}{
		{"", ""},
		{"plain/path/no-vars", "plain/path/no-vars"},
		{`%USERPROFILE%\.ssh\id_rsa`, `C:\Users\Alice\.ssh\id_rsa`},
		{`$env:userprofile\.kube\config`, `C:\Users\Alice\.kube\config`},
		{`$ENV:ProgramData/Tailscale`, `C:\ProgramData/Tailscale`},
		{`$HOME/.aws`, `C:\Users\Alice/.aws`},
		{`${HOME}/.gnupg`, `C:\Users\Alice/.gnupg`},
		{`%UNKNOWN% $env:MISSING $NOPE ${NOPE}`, `%UNKNOWN% $env:MISSING $NOPE ${NOPE}`},
		{`"%APPDATA%\Asterhand" "${USERPROFILE}\x"`, `"C:\Users\Alice\AppData\Roaming\Asterhand" "C:\Users\Alice\x"`},
	}
	for _, tc := range cases {
		if got := ExpandEnvVars(tc.in, lookup); got != tc.want {
			t.Errorf("ExpandEnvVars(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
	if got := ExpandEnvVars("%USERPROFILE%", nil); got != "%USERPROFILE%" {
		t.Errorf("ExpandEnvVars with nil lookup = %q", got)
	}

	tmpHome := t.TempDir()
	tmpProg := t.TempDir()
	t.Setenv("USERPROFILE", tmpHome)
	t.Setenv("HOME", tmpHome)
	t.Setenv("PROGRAMDATA", tmpProg)
	t.Setenv("ProgramData", tmpProg)
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		if got := ExpandKnownPathEnvVars(`%USERPROFILE%\.ssh`); got != home+`\.ssh` {
			t.Errorf("ExpandKnownPathEnvVars(USERPROFILE) = %q, want %q", got, home+`\.ssh`)
		}
		if got := ExpandKnownPathEnvVars(`$env:HOME/.aws`); got != home+`/.aws` {
			t.Errorf("ExpandKnownPathEnvVars($env:HOME) = %q, want %q", got, home+`/.aws`)
		}
	}
	if got := ExpandKnownPathEnvVars(""); got != "" {
		t.Errorf("ExpandKnownPathEnvVars(\"\") = %q, want empty", got)
	}
	if got := ExpandKnownPathEnvVars(`%ProgramData%/Tailscale`); got != tmpProg+`/Tailscale` {
		t.Errorf("ExpandKnownPathEnvVars(ProgramData) = %q, want %q", got, tmpProg+`/Tailscale`)
	}
}

func TestHasDotDotSegment(t *testing.T) {
	cases := []struct {
		in   string
		want bool
	}{
		{"", false},
		{"..", true},
		{"../secret", true},
		{`sub\..\..\wt-2`, true},
		{"a/b/..", true},
		{"  ../x  ", true},
		{"a/..hidden/file", false},
		{"a/file..", false},
		{"./local/file.go", false},
	}
	for _, tc := range cases {
		if got := HasDotDotSegment(tc.in); got != tc.want {
			t.Errorf("HasDotDotSegment(%q) = %v, want %v", tc.in, got, tc.want)
		}
	}
}

func TestQuoteAssignmentFlagAndEnclosureHelpers(t *testing.T) {
	if got := TrimShellQuotes(""); got != "" {
		t.Errorf("TrimShellQuotes(\"\") = %q, want empty", got)
	}
	if got := TrimShellQuotes(`"'` + "`" + ` hello ` + "`" + `'"`); got != "hello" {
		t.Errorf("TrimShellQuotes = %q, want %q", got, "hello")
	}
	// Curly quotes are not stripped as ASCII shell quotes.
	if got := TrimShellQuotes("\u201chello\u201d"); got != "\u201chello\u201d" {
		t.Errorf("TrimShellQuotes curly = %q", got)
	}

	assignCases := []struct {
		tok    string
		want   string
		wantOK bool
	}{
		{"", "", false},
		{"=val", "", false},
		{"key=", "", false},
		{"--file=../wt-2/main.go", "../wt-2/main.go", true},
		{"FOO=a=b", "a=b", true},
		{"plain", "", false},
	}
	for _, tc := range assignCases {
		got, ok := SplitAssignmentValue(tc.tok)
		if got != tc.want || ok != tc.wantOK {
			t.Errorf("SplitAssignmentValue(%q) = (%q, %v), want (%q, %v)", tc.tok, got, ok, tc.want, tc.wantOK)
		}
	}

	flagCases := []struct {
		tok  string
		want string
	}{
		{"", ""},
		{"-v", ""},
		{"--verbose", ""},
		{"-=nope", ""},
		{"--file=../wt-2/main.go", "../wt-2/main.go"},
		{`--path="C:\Work Dir\a.go"`, `C:\Work Dir\a.go`},
		{`-C='../other'`, `../other`},
		{`"../wt-2/main.go"`, `../wt-2/main.go`},
		{"\u2014flag=val", "\u2014flag=val"}, // Unicode em-dash is not ASCII '-'
	}
	for _, tc := range flagCases {
		if got := ExtractFlagArgValue(tc.tok); got != tc.want {
			t.Errorf("ExtractFlagArgValue(%q) = %q, want %q", tc.tok, got, tc.want)
		}
	}

	enclosureCases := []struct {
		tok  string
		want string
	}{
		{"", ""},
		{`("C:\Users\John Doe (Admin)\file (1).ps1"),`, `C:\Users\John Doe (Admin)\file (1).ps1`},
		{`[(~/.ssh/id_rsa)];`, `~/.ssh/id_rsa`},
		{`(C:\foo\bar`, `C:\foo\bar`},
		{`C:\foo\bar)`, `C:\foo\bar`},
		{`{a/b};`, `a/b`},
		{`C:\dir (1)\sub (2)`, `C:\dir (1)\sub (2)`},
	}
	for _, tc := range enclosureCases {
		if got := TrimTokenEnclosure(tc.tok); got != tc.want {
			t.Errorf("TrimTokenEnclosure(%q) = %q, want %q", tc.tok, got, tc.want)
		}
	}
}

func TestStatementSeparatorsAndQuotedSpans(t *testing.T) {
	if !IsStatementBreak(';') || !IsStatementBreak('&') || !IsStatementBreak('|') || !IsStatementBreak('\n') || !IsStatementBreak('\r') {
		t.Fatal("expected statement breaks recognized")
	}
	if IsStatementBreak(' ') || IsStatementBreak('a') {
		t.Fatal("unexpected statement break")
	}

	if IsShellStmtSeparatorAt("", 0) {
		t.Fatal("empty string must return false for IsShellStmtSeparatorAt")
	}
	if len(CollectQuotedSpans("")) != 0 {
		t.Fatal("empty string must return empty CollectQuotedSpans")
	}
	rd := `C:\work\R&D\a.go && echo hi & ls`
	if IsShellStmtSeparatorAt(rd, -1) || IsShellStmtSeparatorAt(rd, len(rd)) {
		t.Fatal("out-of-range index must return false")
	}
	// '&' in "R&D" at index 9 is interior, not a shell separator.
	if IsShellStmtSeparatorAt(rd, 9) {
		t.Fatalf("interior '&' in R&D must not be treated as separator")
	}
	// "&&" at indices 17, 18 and standalone '&' at index 28 are separators.
	for _, idx := range []int{17, 18, 28} {
		if !IsShellStmtSeparatorAt(rd, idx) {
			t.Fatalf("expected index %d (%q) in %q to be separator", idx, rd[idx], rd)
		}
	}

	spans := CollectQuotedSpans(`cmd "C:\my dir\a.txt" 'D:\b c.txt'; echo \"E:\esc.txt\" & ` + "`" + `"F:\pwsh.txt` + "`" + `"`)
	want := []string{`C:\my dir\a.txt`, `D:\b c.txt`, `E:\esc.txt`, `F:\pwsh.txt`}
	var got []string
	for _, sp := range spans {
		got = append(got, sp.Text)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("CollectQuotedSpans texts = %#v, want %#v", got, want)
	}
	// Statement break stops an unclosed quote before pairing across commands.
	if gotBroken := CollectQuotedSpans("echo \"unclosed\necho \"ok\""); len(gotBroken) != 1 || gotBroken[0].Text != "ok" {
		t.Fatalf("CollectQuotedSpans across newline = %#v", gotBroken)
	}
	// Curly quotes are not ASCII quotes.
	if gotCurly := CollectQuotedSpans("echo \u201cfoo bar\u201d"); len(gotCurly) != 0 {
		t.Fatalf("expected curly quotes ignored by CollectQuotedSpans, got %#v", gotCurly)
	}
}

func TestScanLooseTokensAndSplitStatementSegments(t *testing.T) {
	tokenCases := []struct {
		name string
		in   string
		want []string
	}{
		{"empty", "", nil},
		{"whitespace_only", "   \t\r\n  ", nil},
		{"quotes_and_escapes", `tool --flag="a \"b\" c" 'it''s ok' "" ''`, []string{`tool`, `--flag=a "b" c`, `it's ok`, ``, ``}},
		{"pwsh_backtick_and_doubled_dquote", "echo \"a`\"b\" \"c\"\"d\"", []string{`echo`, `a"b`, `c"d`}},
		{"redirections_and_operators", `cmd --out=foo.txt >out.log 2>>err.log <in.txt | grep ok && (echo done)`, []string{`cmd`, `--out=foo.txt`, `out.log`, `2`, `err.log`, `in.txt`, `grep`, `ok`, `echo`, `done`}},
		{"unicode_and_curly_quotes", `tool "O’Neil/中文.ps1" “bare”`, []string{`tool`, `O’Neil/中文.ps1`, `“bare”`}},
		{"unclosed_quote", `echo "trailing text`, []string{`echo`, `trailing text`}},
	}
	for _, tc := range tokenCases {
		t.Run(tc.name, func(t *testing.T) {
			if got := ScanLooseTokens(tc.in); !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("ScanLooseTokens(%q) = %#v, want %#v", tc.in, got, tc.want)
			}
		})
	}

	segCases := []struct {
		name string
		in   string
		want []string
	}{
		{"empty", "", nil},
		{"multi_sep", "echo 'a;b|c' ; echo \"x|y\"\r\npython app.py | tee out.txt", []string{
			`echo 'a;b|c'`,
			`echo "x|y"`,
			`python app.py`,
			`tee out.txt`,
		}},
		{"escaped_single_quote", "echo 'it''s;still|one' ; ls", []string{
			`echo 'it''s;still|one'`,
			`ls`,
		}},
		{"ampersand_not_split", "cmd /c \"ver & hostname\" && echo ok", []string{
			`cmd /c "ver & hostname" && echo ok`,
		}},
	}
	for _, tc := range segCases {
		t.Run(tc.name, func(t *testing.T) {
			if got := SplitStatementSegments(tc.in); !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("SplitStatementSegments(%q) = %#v, want %#v", tc.in, got, tc.want)
			}
		})
	}
}

func TestSplitShellTokensAndSplitQuotedArgs(t *testing.T) {
	if got := SplitShellTokens(""); len(got) != 0 {
		t.Fatalf("SplitShellTokens(\"\") = %#v, want empty", got)
	}
	got := SplitShellTokens(`(cd "R&D/sub" && cat ../a.txt) || echo 'x | y'; ls >out.txt`)
	want := []ShellToken{
		{Value: "(", Separator: true},
		{Value: "cd"},
		{Value: "R&D/sub"},
		{Value: "&&", Separator: true},
		{Value: "cat"},
		{Value: "../a.txt"},
		{Value: ")", Separator: true},
		{Value: "||", Separator: true},
		{Value: "echo"},
		{Value: "x | y"},
		{Value: ";", Separator: true},
		{Value: "ls"},
		{Value: ">out.txt"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("SplitShellTokens mismatch:\ngot:  %#v\nwant: %#v", got, want)
	}

	newlineToks := SplitShellTokens("cd a\ncat b\r\npwd")
	wantNewline := []ShellToken{
		{Value: "cd"}, {Value: "a"}, {Value: ";", Separator: true},
		{Value: "cat"}, {Value: "b"}, {Value: ";", Separator: true}, {Value: ";", Separator: true},
		{Value: "pwd"},
	}
	if !reflect.DeepEqual(newlineToks, wantNewline) {
		t.Fatalf("SplitShellTokens newlines:\ngot:  %#v\nwant: %#v", newlineToks, wantNewline)
	}

	if gotArgs := SplitQuotedArgs(""); len(gotArgs) != 0 {
		t.Fatalf("SplitQuotedArgs(\"\") = %#v, want empty", gotArgs)
	}
	argGot := SplitQuotedArgs(`git --no-pager diff -- "dir/O’Neil file.go" 'a;b|c' --output=x`)
	argWant := []string{"git", "--no-pager", "diff", "--", "dir/O’Neil file.go", "a;b|c", "--output=x"}
	if !reflect.DeepEqual(argGot, argWant) {
		t.Fatalf("SplitQuotedArgs = %#v, want %#v", argGot, argWant)
	}
}
