package templates

import (
	"strings"
	"testing"

	"altalune.id/yasaku/internal/web"
)

func TestErrorPage_BackLinkAndNotFoundVariant(t *testing.T) {
	d := web.LayoutData{}
	body := render(t, ErrorPage(d, ErrorView{Status: 400, Title: "t", BackLabel: "Back to wallets", BackHref: "/orgs/acme/projects/main/wallets"}))
	back := strings.Index(body, `href="/orgs/acme/projects/main/wallets"`)
	home := strings.Index(body, "error.return_home")
	if back < 0 || home < 0 || back > home {
		t.Fatalf("want the back link before Return home: %s", body)
	}

	nf := render(t, ErrorPage(d, ErrorView{
		Status: 404, Title: "Page not found", BackLabel: "Sign in", BackHref: "/login",
		AboutLabel: "About Yasaku", AboutHref: "https://example.com/yasaku/", NotFound: true,
	}))
	for _, want := range []string{`href="/login"`, `href="https://example.com/yasaku/"`, "<svg"} {
		if !strings.Contains(nf, want) {
			t.Errorf("not-found page lacks %q", want)
		}
	}
	if strings.Contains(nf, "error.return_home") {
		t.Error("the state action replaces Return home on the not-found page")
	}
	if plain := render(t, ErrorPage(d, ErrorView{Status: 404, Title: "x"})); strings.Contains(plain, "<svg") {
		t.Error("an ordinary error page shows no brand mark")
	}
}
