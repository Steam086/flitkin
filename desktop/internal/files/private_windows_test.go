package files

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"
)

func TestPrivateRecordRejectsBroadAccess(t *testing.T) {
	path := filepath.Join(t.TempDir(), "private")
	must(t, os.WriteFile(path, []byte("test"), 0600))
	current, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	sd, err := windows.SecurityDescriptorFromString("D:P(A;;FA;;;" + current.User.Sid.String() + ")(A;;FR;;;WD)")
	must(t, err)
	acl, _, err := sd.DACL()
	must(t, err)
	must(t, windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, acl, nil))
	if data, err := ReadPrivateRecord(path, 4); !errors.Is(err, os.ErrPermission) || data != nil {
		t.Fatal("accepted a record readable by everyone")
	}
}
