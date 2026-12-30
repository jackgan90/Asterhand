//go:build windows

package sandbox

import (
	"errors"
	"runtime"

	"github.com/jackgan90/Asterhand/internal/platform/winacl"
	"golang.org/x/sys/windows"
)

// CheckReadOnlyDirectory rejects broad grants that also match restricting
// identities needed by CreateWriteRestrictedToken for Windows runtime access.
// Inspect the directory itself, without editing its ACL or walking a checkout.
// This does not cover custom ACLs on descendants or external resources.
func CheckReadOnlyDirectory(path string, sid *windows.SID) error {
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return err
	}
	defer runtime.KeepAlive(sd)
	acl, _, err := sd.DACL()
	if err != nil {
		return err
	}
	code, err := windows.StringToSid("S-1-5-33")
	if err != nil {
		return err
	}
	buf, logons, err := readTokenLogonSIDs(windows.GetCurrentProcessToken())
	if err != nil {
		return err
	}
	defer runtime.KeepAlive(buf)
	restricted := append(logons, code, sid)
	unsafe := acl == nil
	err = winacl.ForEachACE(acl, func(ace *windows.ACCESS_ALLOWED_ACE) bool {
		if ace.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE || ace.Header.AceFlags&windows.INHERIT_ONLY_ACE != 0 {
			return true
		}
		const deleteChild = 0x0040
		const write = windows.GENERIC_ALL | windows.GENERIC_WRITE | windows.FILE_WRITE_DATA | windows.FILE_APPEND_DATA | windows.DELETE | deleteChild | windows.WRITE_DAC | windows.WRITE_OWNER
		if uint32(ace.Mask)&write == 0 {
			return true
		}
		target := winacl.ACESID(ace)
		if target.IsWellKnown(windows.WinWorldSid) {
			unsafe = true
			return false
		}
		for _, s := range restricted {
			if s != nil && target.Equals(s) {
				unsafe = true
				return false
			}
		}
		return true
	})
	if err != nil {
		return err
	}
	if unsafe {
		return errors.New("directory grants write access to a restricted identity")
	}
	return nil
}
