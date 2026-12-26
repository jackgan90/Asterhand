package sandbox

import (
	"path/filepath"
	"regexp"
	"strings"

	"github.com/jackgan90/Asterhand/internal/platform/commandtext"
)

var (
	reVerbRunAs      = regexp.MustCompile(`(?i)(?:^|[\s;|&({])-verb\s+['"]?runas\b`)
	rePropVerbRunAs  = regexp.MustCompile(`(?i)\.verb\s*=\s*['"]runas['"]`)
	reShellExecRunAs = regexp.MustCompile(`(?i)shellexecute\w*\s*\([^)]*['"]runas['"]`)
)

// CheckElevationVerbs rejects commands that attempt to request OS UAC elevation
// via ShellExecute RunAs or runas/sudo launchers, which would either block on the
// secure desktop or break away from the non-elevated Job Object.
func CheckElevationVerbs(command string) bool {
	if strings.TrimSpace(command) == "" {
		return false
	}
	if reVerbRunAs.MatchString(command) || rePropVerbRunAs.MatchString(command) || reShellExecRunAs.MatchString(command) {
		return true
	}
	return hasUnquotedElevationCommand(command)
}

func hasUnquotedElevationCommand(command string) bool {
	var quote byte
	atCmdStart := true
	for i := 0; i < len(command); {
		b := command[i]
		if quote != 0 {
			if b == quote && (quote != '"' || i == 0 || (command[i-1] != '\\' && command[i-1] != '`')) {
				quote = 0
			}
			i++
			continue
		}
		if b == '"' || b == '\'' {
			quote = b
			atCmdStart = false
			i++
			continue
		}
		if b == ' ' || b == '\t' || b == '@' || b == '&' && i+1 < len(command) && command[i+1] == ' ' {
			i++
			continue
		}
		if commandtext.IsStatementBreak(b) || b == '(' || b == '{' || b == '`' {
			atCmdStart = true
			i++
			continue
		}
		if b == ')' || b == '}' || b == '=' {
			atCmdStart = false
			i++
			continue
		}
		start := i
		for i < len(command) && !isTokenDelim(command[i]) && command[i] != '(' && command[i] != '{' && command[i] != ')' && command[i] != '}' {
			i++
		}
		if i == start {
			i++
			continue
		}
		if atCmdStart {
			base := strings.ToLower(filepath.Base(strings.Trim(command[start:i], `"'`)))
			switch base {
			case "runas", "runas.exe", "sudo", "sudo.exe", "gsudo", "gsudo.exe":
				return true
			}
		}
		atCmdStart = false
	}
	return false
}
