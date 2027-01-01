package privatefile

import (
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"
)

func TestCreateInSharedDirectory(t *testing.T) {
	dir := t.TempDir()
	current, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	sd, err := windows.SecurityDescriptorFromString("D:P(A;OICI;FA;;;" + current.User.Sid.String() + ")(A;OICI;FR;;;WD)")
	if err != nil {
		t.Fatal(err)
	}
	acl, _, err := sd.DACL()
	if err != nil {
		t.Fatal(err)
	}
	if err := windows.SetNamedSecurityInfo(dir, windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, acl, nil); err != nil {
		t.Fatal(err)
	}
	f, err := CreateTemp(dir, "private-*.dat")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := Check(f); err != nil {
		t.Fatal(err)
	}
	actual, err := windows.GetSecurityInfo(windows.Handle(f.Fd()), windows.SE_FILE_OBJECT,
		windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	control, _, err := actual.Control()
	if err != nil || control&windows.SE_DACL_PROTECTED == 0 {
		t.Fatal("inherited parent permissions", err)
	}
	owner, _, err := actual.Owner()
	if err != nil || !current.User.Sid.Equals(owner) {
		t.Fatal("unexpected owner", err)
	}
	if err = f.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := Create(f.Name()); !os.IsExist(err) {
		t.Fatal("replaced existing private file", err)
	}
	if err := os.Link(f.Name(), filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	if CheckPath(f.Name()) == nil {
		t.Fatal("accepted linked private file")
	}
}
