package templates

import (
	"strings"
	"testing"

	"altalune.id/yasaku/internal/i18n"
	"altalune.id/yasaku/internal/platform/capabilities"
	"altalune.id/yasaku/internal/web"
)

func TestLogin_SSOButton(t *testing.T) {
	d := web.LayoutData{
		Translator: i18n.NewEmbeddedBundle(i18n.EnUS).For(i18n.EnUS),
		Caps:       capabilities.Capabilities{ExternalIdentity: true},
	}

	body := render(t, LoginPage(d, LoginView{}))
	if !strings.Contains(body, "Sign in or create an account") {
		t.Error("first visit: want the neutral sign-in label")
	}
	if !strings.Contains(body, `src="/static/othra-mark-tile.svg?v=`) {
		t.Error("first visit: want the bundled fingerprint tile as the default logo")
	}

	body = render(t, LoginPage(d, LoginView{LastEmail: "siti@example.co.id"}))
	if !strings.Contains(body, `<span class="shrink-0">Continue as</span>`) {
		t.Error("returning visit: want the prefix in a shrink-0 span so it never clips")
	}
	if !strings.Contains(body, `<bdi dir="ltr" class="block min-w-0 truncate">siti@example.co.id</bdi>`) {
		t.Error("returning visit: want the email in an LTR, truncating <bdi> so RTL cuts its end")
	}

	d.Caps.OIDCButtonLogoURL = "/brand/idp.svg"
	d.Caps.OIDCButtonLabel = "Sign in with Acme"
	body = render(t, LoginPage(d, LoginView{}))
	if !strings.Contains(body, `src="/brand/idp.svg"`) || !strings.Contains(body, "Sign in with Acme") {
		t.Error("oidc.buttonLogoURL and oidc.buttonLabel must still override the defaults")
	}
}
