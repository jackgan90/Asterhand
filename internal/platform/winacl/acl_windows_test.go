//go:build windows

package winacl

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

func TestForEachACEAndHasAccessGrant(t *testing.T) {
	userSID, err := CurrentUserSID()
	if err != nil {
		t.Fatalf("CurrentUserSID failed: %v", err)
	}
	otherSID, err := windows.StringToSid("S-1-9-111-222-333-444")
	if err != nil {
		t.Fatal(err)
	}
	inheritOnlySID, err := windows.StringToSid("S-1-9-555-666-777-888")
	if err != nil {
		t.Fatal(err)
	}

	const modifyMask = uint32(0x001301BF)
	// Build a DACL containing:
	// 1) Denied ACE for otherSID
	// 2) Inherit-only (IO) Full Access ACE for inheritOnlySID (must be ignored!)
	// 3) Effective Modify ACE (no WRITE_DAC) for otherSID
	// 4) Effective Full Access ACE for userSID
	sddl := "D:P" +
		"(D;;FA;;;" + otherSID.String() + ")" +
		"(A;OICIIO;FA;;;" + inheritOnlySID.String() + ")" +
		"(A;;0x001301BF;;;" + otherSID.String() + ")" +
		"(A;OICI;FA;;;" + userSID.String() + ")"
	sd, err := windows.SecurityDescriptorFromString(sddl)
	if err != nil {
		t.Fatalf("SecurityDescriptorFromString: %v", err)
	}
	defer runtime.KeepAlive(sd)
	dacl, _, err := sd.DACL()
	if err != nil || dacl == nil {
		t.Fatalf("sd.DACL: dacl=%v err=%v", dacl, err)
	}

	visited := 0
	if err := ForEachACE(dacl, func(*windows.ACCESS_ALLOWED_ACE) bool {
		visited++
		return true
	}); err != nil {
		t.Fatalf("ForEachACE failed: %v", err)
	}
	if visited != 4 {
		t.Fatalf("ForEachACE visited %d ACEs, want 4", visited)
	}

	// Early stop returns after the first ACE.
	stopped := 0
	if err := ForEachACE(dacl, func(*windows.ACCESS_ALLOWED_ACE) bool {
		stopped++
		return false
	}); err != nil {
		t.Fatalf("ForEachACE early stop failed: %v", err)
	}
	if stopped != 1 {
		t.Fatalf("ForEachACE early stop visited %d, want 1", stopped)
	}

	if !HasAccessGrant(dacl, windows.WRITE_DAC, userSID) {
		t.Fatal("expected userSID to have WRITE_DAC")
	}
	if !HasAccessGrant(dacl, windows.WRITE_DAC, nil, otherSID, userSID) {
		t.Fatal("expected multi-SID HasAccessGrant to match userSID")
	}
	if HasAccessGrant(dacl, windows.WRITE_DAC, otherSID) {
		t.Fatal("otherSID should not have WRITE_DAC")
	}
	if !HasAccessGrant(dacl, modifyMask, otherSID) {
		t.Fatal("expected otherSID to have modifyMask")
	}
	if HasAccessGrant(dacl, windows.WRITE_DAC, inheritOnlySID) {
		t.Fatal("INHERIT_ONLY_ACE must not count as an effective grant")
	}
	if HasAccessGrant(nil, windows.WRITE_DAC, userSID) {
		t.Fatal("nil ACL must return false")
	}
	if HasAccessGrant(dacl, 0, userSID) {
		t.Fatal("zero wantMask must return false")
	}
}

// Request only ownership here so the test still has to replace an inherited DACL.
func newUserOwnedDir(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "owned")
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	sd, err := windows.SecurityDescriptorFromString("O:" + user.User.Sid.String())
	if err != nil {
		t.Fatal(err)
	}
	sa := windows.SecurityAttributes{SecurityDescriptor: sd}
	sa.Length = uint32(unsafe.Sizeof(sa))
	p, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := windows.CreateDirectory(p, &sa); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestCurrentUserDirectorySecurityPinsOwnerAndDACL(t *testing.T) {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	sd, err := CurrentUserDirectorySecurity(true)
	if err != nil {
		t.Fatal(err)
	}
	defer runtime.KeepAlive(sd)
	owner, defaulted, err := sd.Owner()
	if err != nil || defaulted || owner == nil || !owner.Equals(user.User.Sid) {
		t.Fatalf("expected explicit current-user owner, got %v (defaulted=%v): %v", owner, defaulted, err)
	}
	control, _, err := sd.Control()
	if err != nil || control&windows.SE_DACL_PROTECTED == 0 {
		t.Fatalf("expected protected DACL, control=%#x err=%v", control, err)
	}
}

func TestOwnerOnlyAndReinheritHandleDACL(t *testing.T) {
	dir := newUserOwnedDir(t)
	ptr, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		t.Fatal(err)
	}
	hDir, err := windows.CreateFile(
		ptr,
		windows.READ_CONTROL|windows.WRITE_DAC,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil,
		windows.OPEN_EXISTING,
		windows.FILE_FLAG_BACKUP_SEMANTICS,
		0,
	)
	if err != nil {
		t.Fatalf("open dir handle: %v", err)
	}
	defer windows.CloseHandle(hDir)

	ownerSID, err := VerifyHandleOwnedByCurrentUser(hDir)
	if err != nil {
		t.Fatalf("VerifyHandleOwnedByCurrentUser failed: %v", err)
	}

	// Apply protected owner-only DACL without Admins via handle, then with Admins via path.
	if err := ApplyOwnerOnlyDirDACLHandle(hDir, ownerSID, false); err != nil {
		t.Fatalf("ApplyOwnerOnlyDirDACLHandle(includeAdmins=false) failed: %v", err)
	}
	adminsSID, err := windows.CreateWellKnownSid(windows.WinBuiltinAdministratorsSid)
	if err != nil {
		t.Fatal(err)
	}
	systemSID, err := windows.CreateWellKnownSid(windows.WinLocalSystemSid)
	if err != nil {
		t.Fatal(err)
	}
	sd1, err := windows.GetSecurityInfo(hDir, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	dacl1, _, err := sd1.DACL()
	if err != nil {
		t.Fatal(err)
	}
	ctrl1, _, _ := sd1.Control()
	if ctrl1&windows.SE_DACL_PROTECTED == 0 {
		t.Fatal("expected SE_DACL_PROTECTED on handle DACL")
	}
	if !HasAccessGrant(dacl1, windows.GENERIC_ALL|windows.WRITE_DAC, ownerSID) && !HasAccessGrant(dacl1, windows.WRITE_DAC, ownerSID) {
		t.Fatal("expected ownerSID granted full access")
	}
	if !HasAccessGrant(dacl1, windows.WRITE_DAC, systemSID) {
		t.Fatal("expected SYSTEM granted full access")
	}
	if HasAccessGrant(dacl1, windows.WRITE_DAC, adminsSID) {
		t.Fatal("expected Builtin Administrators excluded when includeAdmins=false")
	}
	runtime.KeepAlive(sd1)

	if err := ApplyOwnerOnlyDirDACLPath(dir, ownerSID, true); err != nil {
		t.Fatalf("ApplyOwnerOnlyDirDACLPath(includeAdmins=true) failed: %v", err)
	}
	sd2, err := windows.GetNamedSecurityInfo(dir, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	dacl2, _, err := sd2.DACL()
	if err != nil {
		t.Fatal(err)
	}
	if !HasAccessGrant(dacl2, windows.WRITE_DAC, adminsSID) {
		t.Fatal("expected Builtin Administrators included when includeAdmins=true")
	}
	runtime.KeepAlive(sd2)
}

func openACLHandleForTest(t *testing.T, path string, isDir bool) windows.Handle {
	t.Helper()
	ptr, err := windows.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	flags := uint32(windows.FILE_ATTRIBUTE_NORMAL)
	if isDir {
		flags = windows.FILE_FLAG_BACKUP_SEMANTICS
	}
	h, err := windows.CreateFile(
		ptr,
		windows.READ_CONTROL|windows.WRITE_DAC,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil,
		windows.OPEN_EXISTING,
		flags,
		0,
	)
	if err != nil {
		t.Fatalf("open ACL handle %s: %v", path, err)
	}
	return h
}

func TestReinheritHandleDACLRestoresParentGrant(t *testing.T) {
	dir := newUserOwnedDir(t)
	hDir := openACLHandleForTest(t, dir, true)
	defer windows.CloseHandle(hDir)

	ownerSID, err := VerifyHandleOwnedByCurrentUser(hDir)
	if err != nil {
		t.Fatalf("VerifyHandleOwnedByCurrentUser failed: %v", err)
	}
	if err := ApplyOwnerOnlyDirDACLHandle(hDir, ownerSID, true); err != nil {
		t.Fatal(err)
	}
	sdParent, err := windows.GetSecurityInfo(hDir, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	daclParent, _, err := sdParent.DACL()
	if err != nil {
		t.Fatal(err)
	}
	defer runtime.KeepAlive(sdParent)

	customSID, err := windows.StringToSid("S-1-9-900-901-902-903")
	if err != nil {
		t.Fatal(err)
	}
	const modifyMask = uint32(0x001301BF)
	grantEntry := windows.EXPLICIT_ACCESS{
		AccessPermissions: windows.ACCESS_MASK(modifyMask),
		AccessMode:        windows.GRANT_ACCESS,
		Inheritance:       windows.CONTAINER_INHERIT_ACE | windows.OBJECT_INHERIT_ACE,
		Trustee: windows.TRUSTEE{
			TrusteeForm:  windows.TRUSTEE_IS_SID,
			TrusteeType:  windows.TRUSTEE_IS_WELL_KNOWN_GROUP,
			TrusteeValue: windows.TrusteeValueFromSID(customSID),
		},
	}
	parentACL, err := windows.ACLFromEntries([]windows.EXPLICIT_ACCESS{grantEntry}, daclParent)
	if err != nil {
		t.Fatal(err)
	}
	if err := windows.SetSecurityInfo(hDir, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION, nil, nil, parentACL, nil); err != nil {
		t.Fatal(err)
	}
	runtime.KeepAlive(parentACL)

	childPath := filepath.Join(dir, "child.txt")
	if err := os.WriteFile(childPath, []byte("ok"), 0600); err != nil {
		t.Fatal(err)
	}
	hChild := openACLHandleForTest(t, childPath, false)
	defer windows.CloseHandle(hChild)

	if err := ApplyOwnerOnlyDirDACLHandle(hChild, ownerSID, false); err != nil {
		t.Fatal(err)
	}
	sdBefore, err := windows.GetSecurityInfo(hChild, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	dBefore, _, _ := sdBefore.DACL()
	if HasAccessGrant(dBefore, modifyMask, customSID) {
		t.Fatal("protected child should not have customSID before ReinheritHandleDACL")
	}
	runtime.KeepAlive(sdBefore)

	if err := ReinheritHandleDACL(hChild); err != nil {
		t.Fatalf("ReinheritHandleDACL failed: %v", err)
	}
	sdAfter, err := windows.GetSecurityInfo(hChild, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	dAfter, _, _ := sdAfter.DACL()
	if !HasAccessGrant(dAfter, modifyMask, customSID) {
		t.Fatal("expected ReinheritHandleDACL to restore parent customSID Modify grant")
	}
	runtime.KeepAlive(sdAfter)
}
