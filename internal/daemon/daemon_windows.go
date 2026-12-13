package daemon

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// RuntimeVar names the user's local application data, which only the
// user reads.
const RuntimeVar = "LOCALAPPDATA"

// UserDir makes dir, refusing one another user owns or a link or
// junction (any reparse point), and leaves it admitting the user only:
// a protected DACL granting the user alone, inherited by the socket
// and lock. What an elevated
// administrator makes, Windows gives the Administrators group, the
// token's default owner, so that owner is the user's too.
func UserDir(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	attrs := info.Sys().(*syscall.Win32FileAttributeData).FileAttributes
	if !info.IsDir() || attrs&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		return fmt.Errorf("%s is not a directory", dir)
	}
	user, err := currentUser()
	if err != nil {
		return err
	}
	sd, err := windows.GetNamedSecurityInfo(dir, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION)
	if err != nil {
		return err
	}
	owner, _, err := sd.Owner()
	if err != nil {
		return err
	}
	defaultOwner, err := tokenOwner()
	if err != nil {
		return err
	}
	if !owner.Equals(user) && !owner.Equals(defaultOwner) {
		return fmt.Errorf("%s belongs to another user", dir)
	}
	return userOnly(dir)
}

// tokenOwner is the owner Windows gives what this process makes.
func tokenOwner() (*windows.SID, error) {
	t := windows.GetCurrentProcessToken()
	for n := uint32(64); ; {
		b := make([]byte, n)
		err := windows.GetTokenInformation(t, windows.TokenOwner, &b[0], n, &n)
		if err == nil {
			return (*struct{ Owner *windows.SID })(unsafe.Pointer(&b[0])).Owner.Copy()
		}
		if !errors.Is(err, windows.ERROR_INSUFFICIENT_BUFFER) {
			return nil, err
		}
	}
}

func currentUser() (*windows.SID, error) {
	u, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return nil, err
	}
	return u.User.Sid, nil
}

// userOnly gives path a protected DACL granting the user alone.
func userOnly(path string) error {
	user, err := currentUser()
	if err != nil {
		return err
	}
	acl, err := windows.ACLFromEntries([]windows.EXPLICIT_ACCESS{{
		AccessPermissions: windows.GENERIC_ALL,
		AccessMode:        windows.GRANT_ACCESS,
		Inheritance:       windows.SUB_CONTAINERS_AND_OBJECTS_INHERIT,
		Trustee: windows.TRUSTEE{
			TrusteeForm:  windows.TRUSTEE_IS_SID,
			TrusteeType:  windows.TRUSTEE_IS_USER,
			TrusteeValue: windows.TrusteeValueFromSID(user),
		},
	}}, nil)
	if err != nil {
		return err
	}
	return windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, acl, nil)
}

// socketUserOnly leaves the socket as it is: a socket is a reparse
// point, whose security Windows does not read or set through its path,
// and it inherits the directory's DACL, which admits the user alone.
func socketUserOnly(string) error { return nil }

// Lock locks f, waiting for it when wait is set, else failing when
// another process holds it.
func Lock(f *os.File, wait bool) error {
	flags := uint32(windows.LOCKFILE_EXCLUSIVE_LOCK)
	if !wait {
		flags |= windows.LOCKFILE_FAIL_IMMEDIATELY
	}
	err := windows.LockFileEx(windows.Handle(f.Fd()), flags, 0, 1, 0, &windows.Overlapped{})
	if errors.Is(err, windows.ERROR_LOCK_VIOLATION) {
		return errors.New("locked by another process")
	}
	return err
}

func unlock(f *os.File) { windows.UnlockFileEx(windows.Handle(f.Fd()), 0, 1, 0, &windows.Overlapped{}) }

// Detach has cmd start with no console and in a process group of its
// own, so it outlives its parent's console and Ctrl-C.
func Detach(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.DETACHED_PROCESS | windows.CREATE_NEW_PROCESS_GROUP}
}

// RedirectOutput sends the process's stdout and stderr to f, so what
// libraries print reaches the daemon's log.
func RedirectOutput(f *os.File) {
	windows.SetStdHandle(windows.STD_OUTPUT_HANDLE, windows.Handle(f.Fd()))
	windows.SetStdHandle(windows.STD_ERROR_HANDLE, windows.Handle(f.Fd()))
	os.Stdout, os.Stderr = f, f
}
