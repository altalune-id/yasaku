package web

import (
	"io/fs"
	"testing"
)

func TestStatic_BundlesTheSSOTile(t *testing.T) {
	if _, err := staticFS.ReadFile("static/othra-mark-tile.svg"); err != nil {
		t.Fatalf("default SSO logo missing: %v", err)
	}
	if _, err := fs.Stat(staticFS, "static/altalune-logo.png"); err == nil {
		t.Error("altalune-logo.png has no user left; delete it")
	}
}
