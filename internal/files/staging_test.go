package files

import (
	"io/fs"
	"os"
	"strings"
	"testing"
)

func TestStagingConflictLeavesOriginalAndCleansUp(t *testing.T) {
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	area, err := newStagingArea(root, ".")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"a.txt", "b.txt"} {
		if err := writeStagedFile(area.stage, name, strings.NewReader("new")); err != nil {
			t.Fatal(err)
		}
	}
	if err := root.WriteFile("b.txt", []byte("existing"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := area.publish(); err == nil {
		t.Fatal("published a conflicting batch")
	}
	area.close()
	items, err := fs.ReadDir(root.FS(), ".")
	if err != nil || len(items) != 1 || items[0].Name() != "b.txt" {
		t.Fatalf("unexpected entries: %v, %v", items, err)
	}
	data, err := root.ReadFile("b.txt")
	if err != nil || string(data) != "existing" {
		t.Fatalf("original changed: %q, %v", data, err)
	}
}

func TestMoveRollsBackOnLateConflict(t *testing.T) {
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if err := root.Mkdir("target", 0700); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"first", "second", "target/second"} {
		if err := root.WriteFile(path, []byte(path), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := moveFiles(root, ".", "target", []string{"first", "second"}); err == nil {
		t.Fatal("expected conflict")
	}
	for _, path := range []string{"first", "second", "target/second"} {
		if data, err := root.ReadFile(path); err != nil || string(data) != path {
			t.Fatalf("unexpected %s: %q, %v", path, data, err)
		}
	}
	if _, err := root.Lstat("target/first"); !os.IsNotExist(err) {
		t.Fatalf("first item still in target: %v", err)
	}
}
