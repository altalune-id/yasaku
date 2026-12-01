package web

import (
	"regexp"
	"strings"
	"testing"
)

func TestStaticThemesCSS_FollowsTheWritingDirection(t *testing.T) {
	b, err := staticFS.ReadFile("static/themes.css")
	if err != nil {
		t.Fatal(err)
	}
	src := string(b)
	if hit := regexp.MustCompile(`text-align:\s*(left|right)`).FindString(src); hit != "" {
		t.Errorf("themes.css uses %q; use start or end", hit)
	}
	if strings.Contains(src, "translateX(") && !strings.Contains(src, ":dir(rtl)") {
		t.Error("themes.css nudges along x with no :dir(rtl) mirror")
	}
}

func TestStaticThemesCSS_MirrorsTheSSOChevron(t *testing.T) {
	b, err := staticFS.ReadFile("static/themes.css")
	if err != nil {
		t.Fatal(err)
	}
	src := string(b)
	if !regexp.MustCompile(`\n\.btn-sso__chev:dir\(rtl\)\s*\{[^}]*transform:\s*scaleX\(-1\)`).MatchString(src) {
		t.Error("the SSO arrow must point the other way in RTL")
	}
	if !regexp.MustCompile(`focus-visible \.btn-sso__chev:dir\(rtl\)\s*\{[^}]*translateX\(-2px\) scaleX\(-1\)`).MatchString(src) {
		t.Error("the RTL hover nudge must keep the arrow mirrored")
	}
}
