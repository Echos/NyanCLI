//go:build windows

package main

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func TestWindowsSystemAttributeFiltering(t *testing.T) {
	m, proj := testModel(t)
	sysFile := filepath.Join(proj, "sysonly.dat")
	if err := os.WriteFile(sysFile, []byte("sys"), 0o644); err != nil {
		t.Fatal(err)
	}
	p16, err := syscall.UTF16PtrFromString(sysFile)
	if err != nil {
		t.Fatal(err)
	}
	if err := syscall.SetFileAttributes(p16, syscall.FILE_ATTRIBUTE_ARCHIVE|fileAttrSystem); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = syscall.SetFileAttributes(p16, syscall.FILE_ATTRIBUTE_NORMAL) }()

	m.activeTab().Active = 0

	itemsShow, err := listLocalWithAttrs(filepath.ToSlash(proj), true, true, SortNameNatural)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, it := range itemsShow {
		if it.name == "sysonly.dat" {
			found = it.isSystem
		}
	}
	if !found {
		t.Fatalf("expected sysonly.dat with isSystem=true when showSystem=true")
	}

	itemsHide, err := listLocalWithAttrs(filepath.ToSlash(proj), true, false, SortNameNatural)
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range itemsHide {
		if it.name == "sysonly.dat" {
			t.Fatalf("expected sysonly.dat hidden when showSystem=false")
		}
	}
}
