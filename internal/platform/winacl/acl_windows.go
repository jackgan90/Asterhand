//go:build windows

// Package winacl provides low-level Windows DACL inspection and modification
// primitives built on official Win32 APIs (GetAce, SetSecurityInfo,
// SetNamedSecurityInfo, InitializeAcl) without domain policy decisions.
package winacl

import (
	"errors"
	"fmt"
	"runtime"
	"unsafe"

	"golang.org/x/sys/windows"
)

const aclRevision = 2

var (
	advapi32          = windows.NewLazySystemDLL("advapi32.dll")
	procInitializeAcl = advapi32.NewProc("InitializeAcl")

	// ErrOwnerMismatch indicates that an object's security owner differs from the current user SID.
	ErrOwnerMismatch = errors.New("winacl: handle is not owned by current user")
)

// Supported reports whether Windows ACL operations are available on this host.
func Supported() bool { return true }

// ForEachACE iterates over every ACE in acl using windows.GetAce, invoking fn
// until fn returns false or all entries have been visited.
func ForEachACE(acl *windows.ACL, fn func(ace *windows.ACCESS_ALLOWED_ACE) bool) error {
	if acl == nil || fn == nil {
		return nil
	}
	for i := uint32(0); i < uint32(acl.AceCount); i++ {
		var raw *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(acl, i, &raw); err != nil {
			return err
		}
		if raw == nil {
			continue
		}
		if !fn(raw) {
			return nil
		}
	}
	return nil
}

// ACESID returns the trustee SID embedded in an ACCESS_ALLOWED_ACE.
func ACESID(ace *windows.ACCESS_ALLOWED_ACE) *windows.SID {
	if ace == nil {
		return nil
	}
	return (*windows.SID)(unsafe.Pointer(&ace.SidStart))
}

// HasAccessGrant reports whether acl contains an effective (non-INHERIT_ONLY)
// ACCESS_ALLOWED_ACE granting all bits in wantMask to any non-nil SID in targetSIDs.
func HasAccessGrant(acl *windows.ACL, wantMask uint32, targetSIDs ...*windows.SID) bool {
	if acl == nil || wantMask == 0 || len(targetSIDs) == 0 {
		return false
	}
	matched := false
	_ = ForEachACE(acl, func(ace *windows.ACCESS_ALLOWED_ACE) bool {
		if ace.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE || ace.Header.AceFlags&windows.INHERIT_ONLY_ACE != 0 {
			return true
		}
		if uint32(ace.Mask)&wantMask != wantMask {
			return true
		}
		aceSID := ACESID(ace)
		for _, target := range targetSIDs {
			if target != nil && windows.EqualSid(aceSID, target) {
				matched = true
				return false
			}
		}
		return true
	})
	return matched
}

// CurrentUserSID returns the SID of the current process token user.
func CurrentUserSID() (*windows.SID, error) {
	tu, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil || tu == nil || tu.User.Sid == nil {
		return nil, fmt.Errorf("resolve current user SID: %w", err)
	}
	return tu.User.Sid, nil
}

// VerifyHandleOwnedByCurrentUser confirms that h is owned by the current
// process user and returns that user's SID.
func VerifyHandleOwnedByCurrentUser(h windows.Handle) (*windows.SID, error) {
	userSID, err := CurrentUserSID()
	if err != nil {
		return nil, err
	}
	sd, err := windows.GetSecurityInfo(h, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION)
	if err != nil {
		return nil, fmt.Errorf("read handle owner: %w", err)
	}
	defer runtime.KeepAlive(sd)
	ownerSID, _, err := sd.Owner()
	if err != nil || ownerSID == nil {
		return nil, fmt.Errorf("extract handle owner SID: %w", err)
	}
	if !ownerSID.Equals(userSID) {
		return nil, ErrOwnerMismatch
	}
	return userSID, nil
}

func buildOwnerOnlyDirDACL(ownerSID *windows.SID, includeAdmins bool) (*windows.SECURITY_DESCRIPTOR, *windows.ACL, error) {
	if ownerSID == nil {
		return nil, nil, errors.New("winacl: nil owner SID")
	}
	var sddl string
	if includeAdmins {
		sddl = fmt.Sprintf("D:P(A;OICI;FA;;;%s)(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)", ownerSID.String())
	} else {
		sddl = fmt.Sprintf("D:P(A;OICI;FA;;;SY)(A;OICI;FA;;;%s)", ownerSID.String())
	}
	sd, err := windows.SecurityDescriptorFromString("O:" + ownerSID.String() + sddl)
	if err != nil {
		return nil, nil, fmt.Errorf("build owner-only ACL: %w", err)
	}
	dacl, _, err := sd.DACL()
	if err != nil || dacl == nil {
		return nil, nil, fmt.Errorf("extract owner-only DACL: %w", err)
	}
	return sd, dacl, nil
}

// CurrentUserDirectorySecurity sets the creator's user SID explicitly.
// An elevated token may otherwise assign ownership to the Administrators group.
func CurrentUserDirectorySecurity(includeAdmins bool) (*windows.SECURITY_DESCRIPTOR, error) {
	sid, err := CurrentUserSID()
	if err != nil {
		return nil, err
	}
	sd, _, err := buildOwnerOnlyDirDACL(sid, includeAdmins)
	return sd, err
}

// ApplyOwnerOnlyDirDACLHandle replaces the DACL on an open directory handle
// with a protected (non-inheriting) DACL granting (OI)(CI) Full Access to
// ownerSID and SYSTEM, and optionally Builtin Administrators when includeAdmins is true.
func ApplyOwnerOnlyDirDACLHandle(h windows.Handle, ownerSID *windows.SID, includeAdmins bool) error {
	sd, dacl, err := buildOwnerOnlyDirDACL(ownerSID, includeAdmins)
	if err != nil {
		return err
	}
	defer runtime.KeepAlive(sd)
	return windows.SetSecurityInfo(
		h,
		windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION,
		nil, nil, dacl, nil,
	)
}

// ApplyOwnerOnlyDirDACLPath replaces the DACL on a directory path with a
// protected (non-inheriting) DACL granting (OI)(CI) Full Access to ownerSID
// and SYSTEM, and optionally Builtin Administrators when includeAdmins is true.
func ApplyOwnerOnlyDirDACLPath(path string, ownerSID *windows.SID, includeAdmins bool) error {
	sd, dacl, err := buildOwnerOnlyDirDACL(ownerSID, includeAdmins)
	if err != nil {
		return err
	}
	defer runtime.KeepAlive(sd)
	return windows.SetNamedSecurityInfo(
		path,
		windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION,
		nil, nil, dacl, nil,
	)
}

// ReinheritHandleDACL restores parent DACL inheritance on an open file or
// directory handle by applying an explicitly initialized empty ACL (never a
// NULL DACL) with UNPROTECTED_DACL_SECURITY_INFORMATION.
func ReinheritHandleDACL(h windows.Handle) error {
	var emptyACL [8]byte
	ok, _, callErr := procInitializeAcl.Call(uintptr(unsafe.Pointer(&emptyACL[0])), 8, aclRevision)
	if ok == 0 {
		return callErr
	}
	err := windows.SetSecurityInfo(
		h,
		windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.UNPROTECTED_DACL_SECURITY_INFORMATION,
		nil, nil,
		(*windows.ACL)(unsafe.Pointer(&emptyACL[0])),
		nil,
	)
	runtime.KeepAlive(emptyACL)
	return err
}
