package traffic

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

// A command beside the server neither makes a history nor puts one aside.
func TestExistingLeavesTheFileAlone(t *testing.T) {
	path := filepath.Join(t.TempDir(), "traffic.db")
	if _, err := Existing(t.Context(), path); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("no file: %v", err)
	}
	if _, err := os.Stat(path); err == nil {
		t.Error("the file was made")
	}
	s, err := Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	s.Close()
	if s, err = Existing(t.Context(), path); err != nil {
		t.Fatal(err)
	}
	s.Close()
	if err := os.WriteFile(path+found, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Existing(t.Context(), path); !errors.Is(err, errDamaged) {
		t.Errorf("damage was found before: %v", err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Error("the file is gone")
	}
}
