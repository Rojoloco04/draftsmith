package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestIsCheckout(t *testing.T) {
	// This package's test runs inside the real checkout.
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	if !isCheckout(root) {
		t.Errorf("%s should count as Draftsmith's source tree", root)
	}

	// A folder with just the exe (a copy somewhere else) isn't one.
	dir := t.TempDir()
	if isCheckout(dir) {
		t.Error("an empty folder isn't a checkout")
	}

	// Nor is another module that happens to have cmd/draftsmith.
	os.MkdirAll(filepath.Join(dir, "cmd", "draftsmith"), 0o755)
	os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/other\n\ngo 1.27\n"), 0o644)
	if isCheckout(dir) {
		t.Error("another module isn't Draftsmith's checkout")
	}
	os.WriteFile(filepath.Join(dir, "go.mod"), []byte("// comment\nmodule "+modulePath+"\n"), 0o644)
	if !isCheckout(dir) {
		t.Error("Draftsmith's go.mod with cmd/draftsmith is a checkout")
	}
}

func TestSourceNewer(t *testing.T) {
	dir := t.TempDir()
	built := time.Now()
	old := built.Add(-time.Hour)
	write := func(rel string, mod time.Time) {
		p := filepath.Join(dir, rel)
		os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		os.Chtimes(p, mod, mod)
	}
	write("go.mod", old)
	write("go.sum", old)
	write("cmd/draftsmith/main.go", old)
	write("internal/web/static/style.css", old)
	if sourceNewer(dir, built) {
		t.Fatal("nothing changed since the build")
	}

	// Tests, test data and files outside the build don't count.
	later := built.Add(time.Minute)
	write("internal/web/web_test.go", later)
	write("internal/web/testdata/page.html", later)
	write("README.md", later)
	write("data/draftsmith.db", later)
	if sourceNewer(dir, built) {
		t.Fatal("only files the build doesn't read changed")
	}

	for _, rel := range []string{"internal/web/static/style.css", "go.sum", "cmd/draftsmith/main.go"} {
		write(rel, later)
		if !sourceNewer(dir, built) {
			t.Errorf("%s changed after the build", rel)
		}
		write(rel, old)
	}
}
