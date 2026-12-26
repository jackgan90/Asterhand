//go:build windows

package workers

import (
	"fmt"
	"os/user"
	"runtime"
	"strings"

	"github.com/jackgan90/Asterhand/internal/platform/winacl"
	"golang.org/x/sys/windows"
)

// checkDeepSeekWorkspaceACL performs a strictly read-only Win32 DACL inspection
// to detect whether the current non-elevated user has explicit WRITE_DAC rights
// required by DeepSeek Harness's Windows pwsh sandbox (SetNamedSecurityInfoW).
func checkDeepSeekWorkspaceACL(workspaceRoot string) []string {
	has, known := dirGrantsNonAdminWriteDAC(workspaceRoot)
	if !known || has {
		return nil
	}
	userName := "%USERNAME%"
	if u, err := user.Current(); err == nil && u.Username != "" {
		if idx := strings.LastIndex(u.Username, `\`); idx >= 0 && idx+1 < len(u.Username) {
			userName = u.Username[idx+1:]
		} else {
			userName = u.Username
		}
	}
	return []string{
		fmt.Sprintf(
			`Workspace directory lacks an explicit WRITE_DAC (FullControl) ACE for the current non-elevated user; DeepSeek Harness pwsh sandbox may fail (built-in file read/write/edit tools still work). To enable pwsh, run once: icacls "%s" /grant "%s:(OI)(CI)F"`,
			workspaceRoot, userName,
		),
	}
}

func dirGrantsNonAdminWriteDAC(path string) (hasWriteDAC bool, known bool) {
	sd, err := windows.GetNamedSecurityInfo(
		path,
		windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION,
	)
	if err != nil || sd == nil {
		return false, false
	}
	defer runtime.KeepAlive(sd)
	dacl, defaulted, err := sd.DACL()
	if err != nil || dacl == nil {
		return err == nil && !defaulted, err == nil
	}
	userSID, err := winacl.CurrentUserSID()
	if err != nil {
		return false, false
	}
	authUsersSID, _ := windows.CreateWellKnownSid(windows.WinAuthenticatedUserSid)
	worldSID, _ := windows.CreateWellKnownSid(windows.WinWorldSid)
	return winacl.HasAccessGrant(dacl, windows.WRITE_DAC, userSID, authUsersSID, worldSID), true
}
