package daemon

import (
	"fmt"
	"os/exec"
	"path/filepath"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

// detached says the process has no console, as DETACHED_PROCESS starts it.
func detached() bool {
	h, _, _ := windows.NewLazySystemDLL("kernel32.dll").NewProc("GetConsoleWindow").Call()
	return h == 0
}

// othersAdmitted says whom but the user path's DACL admits.
func othersAdmitted(path string) error {
	user, err := currentUser()
	if err != nil {
		return err
	}
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return err
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		return err
	}
	if dacl == nil {
		return fmt.Errorf("%s has no DACL: anyone may open it", path)
	}
	for i := range uint32(dacl.AceCount) {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(dacl, i, &ace); err != nil {
			return err
		}
		if ace.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE {
			continue
		}
		sid := (*windows.SID)(unsafe.Pointer(&ace.SidStart))
		if !sid.Equals(user) {
			return fmt.Errorf("%s admits %s", path, sid)
		}
	}
	return nil
}

func TestAUserDirRefusesAJunction(t *testing.T) {
	junction := filepath.Join(t.TempDir(), "incant")
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", junction, t.TempDir()).CombinedOutput(); err != nil {
		t.Fatalf("making a junction: %v: %s", err, out)
	}
	if err := UserDir(junction); err == nil {
		t.Fatal("UserDir took a junction")
	}
}
