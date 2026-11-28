package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestValidateMediaPath(t *testing.T) {
	root := t.TempDir()
	t.Chdir(root)
	outside := t.TempDir()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(os.MkdirAll("media/sub", 0o755))
	must(os.WriteFile("media/ok.ogg", []byte("x"), 0o644))
	must(os.WriteFile("media/sub/ok.ogg", []byte("x"), 0o644))
	must(os.WriteFile(filepath.Join(outside, "secret.txt"), []byte("s"), 0o644))
	must(os.WriteFile("secret-in-workdir.txt", []byte("s"), 0o644))
	must(os.Symlink(filepath.Join(outside, "secret.txt"), "media/link.txt"))
	must(os.Symlink(outside, "media/dirlink"))

	for _, p := range []string{"ok.ogg", "sub/ok.ogg", "sub/../ok.ogg"} {
		if _, err := validateMediaPath(p); err != nil {
			t.Errorf("%q: unexpected error: %v", p, err)
		}
	}
	for _, p := range []string{
		"", "/etc/passwd", "../secret-in-workdir.txt", "sub/../../secret-in-workdir.txt",
		"link.txt", "dirlink/secret.txt", ".", "sub", "missing.ogg",
	} {
		if got, err := validateMediaPath(p); err == nil {
			t.Errorf("%q: expected rejection, got %q", p, got)
		}
	}
}
