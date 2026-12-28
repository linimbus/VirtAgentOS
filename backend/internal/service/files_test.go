package service

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func newTestFiles(t *testing.T) (*FileService, string) {
	t.Helper()
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "docs"), 0o755); err != nil {
		t.Fatal(err)
	}
	return NewFileService(root), root
}

func TestCleanRelativeRejectsEscapes(t *testing.T) {
	bad := []string{
		"/etc/passwd", "../etc/passwd", "docs/../../etc/passwd", "a/../b",
		"..", `docs\..\etc`, "x\x00y", "C:/Windows",
	}
	for _, p := range bad {
		if _, err := CleanRelative(p); !errors.Is(err, ErrInvalidFilePath) {
			t.Errorf("CleanRelative(%q) err=%v, want ErrInvalidFilePath", p, err)
		}
	}
	good := map[string]string{
		"":              "",
		"docs":          "docs",
		"docs/a.txt":    "docs/a.txt",
		"docs//sub/./x": "docs/sub/x",
	}
	for p, want := range good {
		got, err := CleanRelative(p)
		if err != nil || got != want {
			t.Errorf("CleanRelative(%q)=(%q,%v), want %q", p, got, err, want)
		}
	}
}

func TestFileServiceCRUDAndISOs(t *testing.T) {
	s, root := newTestFiles(t)
	if _, err := s.Mkdir("nested/deeper"); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	e, err := s.SaveFile("nested/deeper", "hello.txt", strings.NewReader("hello /data"))
	if err != nil {
		t.Fatalf("save: %v", err)
	}
	if e.Path != "nested/deeper/hello.txt" || e.Size != 11 || e.IsDir {
		t.Fatalf("unexpected entry: %+v", e)
	}
	// Overwrite is atomic and keeps a single file.
	if _, err := s.SaveFile("nested/deeper", "hello.txt", strings.NewReader("updated")); err != nil {
		t.Fatalf("overwrite: %v", err)
	}
	f, fi, name, clean, err := s.OpenForDownload("nested/deeper/hello.txt")
	if err != nil {
		t.Fatalf("download open: %v", err)
	}
	b, _ := io.ReadAll(f)
	_ = f.Close()
	if string(b) != "updated" || fi.Size() != 7 || name != "hello.txt" || clean != "nested/deeper/hello.txt" {
		t.Fatalf("download got %q size=%d name=%q clean=%q", b, fi.Size(), name, clean)
	}
	list, err := s.List("nested/deeper")
	if err != nil || len(list.Entries) != 1 || list.Entries[0].Name != "hello.txt" || list.Parent != "nested" {
		t.Fatalf("list: %+v err=%v", list, err)
	}
	if _, err := s.Rename("nested/deeper/hello.txt", "docs/moved.txt"); err != nil {
		t.Fatalf("rename: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "docs", "moved.txt")); err != nil {
		t.Fatalf("rename target missing: %v", err)
	}
	// ISOs discovery and validation.
	if _, err := s.SaveFile("", "install.iso", strings.NewReader("iso-bytes")); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SaveFile("docs", "notiso.txt", strings.NewReader("x")); err != nil {
		t.Fatal(err)
	}
	isos, err := s.ISOs()
	if err != nil || len(isos) != 1 || isos[0].Name != "install.iso" {
		t.Fatalf("ISOs=%+v err=%v", isos, err)
	}
	abs, err := s.ResolveISO(isos[0].Path)
	if err != nil || abs != filepath.Join(root, "install.iso") {
		t.Fatalf("ResolveISO abs=%q err=%v", abs, err)
	}
	if _, err := s.ResolveISO("docs/notiso.txt"); !errors.Is(err, ErrInvalidFilePath) {
		t.Fatalf("non-iso should fail, err=%v", err)
	}
	if _, err := s.ResolveISO("/etc/passwd"); !errors.Is(err, ErrForbiddenFilePath) {
		t.Fatalf("outside iso should be forbidden, err=%v", err)
	}
	if err := s.Delete("nested"); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "nested")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("nested dir still exists: %v", err)
	}
	if err := s.Delete("does-not-exist"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("delete missing err=%v, want ErrNotExist", err)
	}
}

func TestFileServiceRejectsSymlinkEscape(t *testing.T) {
	s, root := newTestFiles(t)
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "secret.txt"), []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "escape")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(outside, "secret.txt"), filepath.Join(root, "secret-link")); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"escape", "escape/secret.txt", "secret-link"} {
		if _, err := s.List(p); !errors.Is(err, ErrForbiddenFilePath) {
			t.Errorf("List(%q) err=%v, want ErrForbiddenFilePath", p, err)
		}
		if _, _, _, _, err := s.OpenForDownload(p); !errors.Is(err, ErrForbiddenFilePath) {
			t.Errorf("OpenForDownload(%q) err=%v, want ErrForbiddenFilePath", p, err)
		}
		if err := s.Delete(p); !errors.Is(err, ErrForbiddenFilePath) {
			t.Errorf("Delete(%q) err=%v, want ErrForbiddenFilePath", p, err)
		}
	}
	if _, err := s.SaveFile("escape", "new.txt", strings.NewReader("x")); !errors.Is(err, ErrForbiddenFilePath) {
		t.Errorf("SaveFile into symlink err=%v, want ErrForbiddenFilePath", err)
	}
	if _, err := s.SaveFile("", "secret-link", strings.NewReader("x")); !errors.Is(err, ErrForbiddenFilePath) {
		t.Errorf("SaveFile over symlink err=%v, want ErrForbiddenFilePath", err)
	}
	// A symlinked parent for mkdir/rename must also be refused.
	if _, err := s.Mkdir("escape/newdir"); !errors.Is(err, ErrForbiddenFilePath) {
		t.Errorf("Mkdir through symlink err=%v, want ErrForbiddenFilePath", err)
	}
	if _, err := os.Stat(filepath.Join(outside, "secret.txt")); err != nil {
		t.Fatalf("outside file changed: %v", err)
	}
	if b, _ := os.ReadFile(filepath.Join(outside, "secret.txt")); string(b) != "secret" {
		t.Fatalf("outside file overwritten: %q", b)
	}
}

func TestFileServiceDiskUsage(t *testing.T) {
	s, root := newTestFiles(t)
	usage, err := s.DiskUsage("")
	if err != nil {
		t.Fatalf("root disk usage: %v", err)
	}
	if usage.TotalBytes == 0 || usage.UsedBytes > usage.TotalBytes || usage.AvailableBytes > usage.TotalBytes || usage.UsagePercent < 0 || usage.UsagePercent > 100 {
		t.Fatalf("unexpected root disk usage: %+v", usage)
	}
	if usage.Path != root {
		t.Fatalf("usage path=%q want %q", usage.Path, root)
	}
	sub, err := s.DiskUsage("docs")
	if err != nil {
		t.Fatalf("subdir disk usage: %v", err)
	}
	if sub.TotalBytes != usage.TotalBytes {
		t.Fatalf("subdir total=%d want %d", sub.TotalBytes, usage.TotalBytes)
	}
	list, err := s.List("docs")
	if err != nil || list.DiskUsage == nil || list.DiskUsage.TotalBytes == 0 {
		t.Fatalf("listing should include disk usage: list=%+v err=%v", list, err)
	}
	if _, err := s.DiskUsage("../"); !errors.Is(err, ErrInvalidFilePath) {
		t.Fatalf("traversal disk usage err=%v, want ErrInvalidFilePath", err)
	}
	if err := os.Symlink(t.TempDir(), filepath.Join(root, "escape-usage")); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DiskUsage("escape-usage"); !errors.Is(err, ErrForbiddenFilePath) {
		t.Fatalf("symlink disk usage err=%v, want ErrForbiddenFilePath", err)
	}
}

func TestFileServiceValidation(t *testing.T) {
	s, _ := newTestFiles(t)
	if _, err := s.List("../"); !errors.Is(err, ErrInvalidFilePath) {
		t.Fatalf("list traversal err=%v", err)
	}
	if _, err := s.Mkdir(""); !errors.Is(err, ErrInvalidFilePath) {
		t.Fatalf("mkdir root err=%v", err)
	}
	if err := s.Delete(""); !errors.Is(err, ErrInvalidFilePath) {
		t.Fatalf("delete root err=%v", err)
	}
	if _, err := s.SaveFile("docs", "../evil", strings.NewReader("x")); !errors.Is(err, ErrInvalidFilePath) {
		t.Fatalf("bad upload filename err=%v", err)
	}
	if _, err := s.Mkdir("docs"); err == nil || !strings.Contains(err.Error(), "已存在") {
		t.Fatalf("mkdir existing err=%v", err)
	}
}
