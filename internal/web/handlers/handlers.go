// Package handlers hosts the HTTP handlers behind the templ-rendered pages.
package handlers

import (
	"cmp"
	"context"
	"log"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/a-h/templ"
	"github.com/google/uuid"

	"altalune.id/yasaku/internal/apperror"
	"altalune.id/yasaku/internal/i18n"
	"altalune.id/yasaku/internal/org"
	"altalune.id/yasaku/internal/platform/authz"
	"altalune.id/yasaku/internal/platform/capabilities"
	"altalune.id/yasaku/internal/platform/config"
	"altalune.id/yasaku/internal/platform/session"
	"altalune.id/yasaku/internal/platform/tenant"
	"altalune.id/yasaku/internal/project"
	"altalune.id/yasaku/internal/role"
	"altalune.id/yasaku/internal/user"
	"altalune.id/yasaku/internal/web"
	"altalune.id/yasaku/internal/web/middleware"
	"altalune.id/yasaku/internal/web/templates"
	"altalune.id/yasaku/reqid"
	"altalune.id/yasaku/version"
)

// Deps is the common bag of dependencies every handler in this package needs.
type Deps struct {
	Cfg      *config.Config
	Caps     capabilities.Capabilities
	Sessions session.Store
	Logger   *log.Logger
	Orgs     *org.Service
	Users    *user.Service
	Projects *project.Service
	// Roles manages the org's custom roles.
	Roles *role.Service
	// Authz binds an org-scoped request with the caller's held set.
	Authz *authz.Resolver
	I18n  *i18n.Bundle
	// ProjectLocation resolves the zone a project's dates are kept in; nil shows no project zone.
	ProjectLocation func(ctx context.Context, orgID, projectID uuid.UUID) (*time.Location, error)
	Secret          []byte
}

// Base builds a minimal LayoutData for chromeless pages (login, onboarding, error).
func (d Deps) Base(r *http.Request, title string) web.LayoutData {
	p := session.PrincipalFrom(r.Context())
	var pp *session.Principal
	if p.UserID != uuid.Nil {
		pp = &p
	}
	loc := i18n.From(r.Context())
	dir := loc.Dir()
	var supported []i18n.Locale
	if d.I18n != nil {
		dir = d.I18n.Dir(loc)
		supported = d.I18n.All()
	}
	theme := themePref(r, pp)
	return web.LayoutData{
		Title:         title,
		BasePath:      d.Cfg.HTTP.BasePath,
		BaseURL:       d.Cfg.HTTP.BaseURL,
		Version:       version.Default(),
		Caps:          d.Caps,
		Principal:     pp,
		Locale:        loc,
		Dir:           dir,
		Translator:    i18n.TranslatorFrom(r.Context()),
		CurrentPath:   r.URL.RequestURI(),
		SupportedLocs: supported,
		Theme:         theme,
		ThemeAttr:     theme.Attr(),
		FamilyAttr:    theme.FamilyAttr(),
		RequestID:     reqid.FromContext(r.Context()),
		Nonce:         middleware.NonceFrom(r.Context()),
		CSPEnforced:   d.Cfg.HTTP.CSP.Enabled && !d.Cfg.HTTP.CSP.ReportOnly,
		Opensheet:     d.Cfg.Opensheet.Mounted(),
	}
}

//i18n:use title.*
//i18n:use error_title.*

func pageTitle(r *http.Request, key string, scope ...string) string {
	return strings.Join(append([]string{i18n.TranslatorFrom(r.Context()).T(key)}, scope...), " · ")
}

// Layout builds a LayoutData for a signed-in page and populates org/project switchers.
func (d Deps) Layout(r *http.Request, title string, nav web.ActiveNav) web.LayoutData {
	return d.layout(r, title, nav, uuid.Nil, uuid.Nil)
}

// NOTE: the pinned org must be known before the list is split, or it lands in both Current and Switch.
func (d Deps) layout(r *http.Request, title string, nav web.ActiveNav, pinnedOrg, pinnedProject uuid.UUID) web.LayoutData {
	base := d.Base(r, title)
	if base.Principal == nil {
		return base
	}
	base.ActiveNav = nav
	ctx := r.Context()
	p := *base.Principal
	if p.Notice != "" {
		base.Flash = &web.FlashMessage{Kind: "warn", Message: p.Notice}
		d.clearNotice(r, p)
	}
	if d.Orgs == nil {
		return base
	}

	orgs, err := d.Orgs.List(ctx, p.UserID)
	if err != nil {
		d.LogErr("layout: list orgs", err)
	}
	base.ActiveOrg, base.OtherOrgs = splitOrgs(orgs, cmp.Or(pinnedOrg, p.ActiveOrgID))
	if d.Caps.OrgCreation {
		createErr := d.Orgs.CreateAllowed(ctx, p.UserID)
		base.OrgCreateHidden = orgCreateQuiet(createErr)
		base.OrgCreateBlocked, _ = d.limitBlocked(r, createErr, "layout: org create allowed")
	}
	d.applySupport(ctx, &base, p, pinnedOrg)
	if base.ActiveOrg == nil {
		return base
	}

	orgID := uuidFromString(base.ActiveOrg.ID)
	if bound := session.PrincipalFrom(ctx); bound.HeldOrgID == orgID {
		base.ActiveOrg.Role = capitaliseRole(bound.HeldRole)
		base.ActiveOrg.CanManage = authz.Can(ctx, authz.MembersWrite) == nil
	} else if m, mErr := d.Orgs.MembershipOf(ctx, orgID, p.UserID); mErr == nil && m != nil {
		base.ActiveOrg.Role = capitaliseRole(string(m.Role))
		base.ActiveOrg.CanManage = slices.Contains(authz.Builtin(string(m.Role)), authz.MembersWrite)
	}
	if d.Projects == nil {
		return base
	}
	// SECURITY: the project switcher lists the pinned org's projects, so a stale session cannot leak another org's names.
	tctx := tenant.Into(ctx, tenant.Context{OrgID: orgID, UserID: p.UserID, ProjectID: pinnedProject})
	projects, pErr := d.Projects.List(tctx, orgID)
	if pErr != nil {
		d.LogErr("layout: list projects", pErr)
	}
	base.ActiveProject, base.OtherProjects = splitProjects(projects, cmp.Or(pinnedProject, p.ActiveProjectID))
	return base
}

// LayoutForOrg tags a page as org-scoped and pins both switchers to the org named by the path.
func (d Deps) LayoutForOrg(r *http.Request, title, slug, orgKey string) web.LayoutData {
	return d.layout(r, title, web.ActiveNav{Scope: web.NavScopeOrg, OrgKey: orgKey}, d.orgIDForSlug(r, slug), uuid.Nil)
}

func (d Deps) orgIDForSlug(r *http.Request, slug string) uuid.UUID {
	if slug == "" || d.Orgs == nil {
		return uuid.Nil
	}
	o, err := d.Orgs.BySlug(r.Context(), slug)
	if err != nil || o == nil {
		return uuid.Nil
	}
	return o.ID
}

// ProjectFragmentBase builds the LayoutData for an htmx fragment of a project page. NOTE: Deps.Base alone leaves ActiveOrg nil, which collapses every project path to /orgs.
func (d Deps) ProjectFragmentBase(sc ProjectScope) web.LayoutData {
	l := d.fragmentBase(sc.req, sc.org)
	l.TimeZone = d.ProjectZone(sc)
	return l
}

// OrgFragmentBase builds the LayoutData an org-scoped HTMX fragment renders with.
func (d Deps) OrgFragmentBase(sc OrgScope) web.LayoutData { return d.fragmentBase(sc.req, sc.org) }

func (d Deps) fragmentBase(r *http.Request, o *org.Org) web.LayoutData {
	l := d.Base(r, "")
	l.ActiveOrg = &web.ActiveOrg{ID: o.ID.String(), Slug: o.Slug, Name: o.Name}
	return l
}

// ProjectURL returns the base-path-qualified URL of suffix under the scope's project.
func (d Deps) ProjectURL(sc ProjectScope, suffix string) string {
	return web.Path(d.Cfg.HTTP.BasePath, projectPath(sc.org.Slug, sc.project.Slug, suffix))
}

// LayoutForProject tags a page as project-scoped and pins both switchers to the org and project the path names.
func (d Deps) LayoutForProject(r *http.Request, title, orgSlug string, proj *project.Project, projectKey string) web.LayoutData {
	nav := web.ActiveNav{Scope: web.NavScopeProject, ProjectKey: projectKey}
	l := d.layout(r, title, nav, d.orgIDForSlug(r, orgSlug), proj.ID)
	if l.ActiveProject == nil || l.ActiveProject.Slug != proj.Slug {
		l.ActiveProject = &web.ActiveProject{ID: proj.ID.String(), Slug: proj.Slug, Name: proj.Name}
	}
	l.TimeZone = d.projectZone(r.Context(), proj.OrgID, proj.ID)
	return l
}

type zoneMemoKey struct{}

type zoneMemo struct {
	done bool
	loc  *time.Location
}

// ProjectZone returns the scope's project zone, resolved at most once per request; nil when unknown.
func (d Deps) ProjectZone(sc ProjectScope) *time.Location {
	return d.projectZone(sc.req.Context(), sc.org.ID, sc.project.ID)
}

func (d Deps) projectZone(ctx context.Context, orgID, projectID uuid.UUID) *time.Location {
	if d.ProjectLocation == nil {
		return nil
	}
	memo, _ := ctx.Value(zoneMemoKey{}).(*zoneMemo)
	if memo != nil && memo.done {
		return memo.loc
	}
	loc, err := d.ProjectLocation(ctx, orgID, projectID)
	if err != nil {
		d.LogErr("layout: project zone", err)
		loc = nil
	}
	if memo != nil {
		memo.done, memo.loc = true, loc
	}
	return loc
}

// ProjectScopeFor resolves the project named by slug inside orgID and returns a request scoped to both. SECURITY: r must already carry the org scope from OrgScopeFor, whose membership check gates this lookup.
func (d Deps) ProjectScopeFor(w http.ResponseWriter, r *http.Request, orgID uuid.UUID, slug string) (*project.Project, *http.Request, bool) {
	proj, err := d.Projects.BySlug(r.Context(), orgID, slug)
	if err != nil {
		d.ErrorPage(w, r, http.StatusNotFound, pageTitle(r, "error_title.project_not_found"), "No project with that slug in this organization.", err)
		return nil, nil, false
	}
	ctx := context.WithValue(tenant.WithProject(r.Context(), proj.ID), zoneMemoKey{}, &zoneMemo{})
	return proj, r.WithContext(ctx), true
}

func splitOrgs(items []*org.Org, activeID uuid.UUID) (active *web.ActiveOrg, others []web.ActiveOrg) { //nolint:nonamedreturns // two return values differ in role
	others = make([]web.ActiveOrg, 0, len(items))
	for _, o := range items {
		summary := web.ActiveOrg{ID: o.ID.String(), Slug: o.Slug, Name: o.Name, System: o.System}
		if o.ID == activeID {
			a := summary
			active = &a
			continue
		}
		others = append(others, summary)
	}
	if active == nil && len(items) > 0 {
		a := web.ActiveOrg{ID: items[0].ID.String(), Slug: items[0].Slug, Name: items[0].Name, System: items[0].System}
		active = &a
		others = others[:0]
		for _, o := range items[1:] {
			others = append(others, web.ActiveOrg{ID: o.ID.String(), Slug: o.Slug, Name: o.Name, System: o.System})
		}
	}
	return active, others
}

func splitProjects(items []*project.Project, activeID uuid.UUID) (active *web.ActiveProject, others []web.ActiveProject) { //nolint:nonamedreturns // two return values differ in role
	others = make([]web.ActiveProject, 0, len(items))
	for _, p := range items {
		summary := web.ActiveProject{ID: p.ID.String(), Slug: p.Slug, Name: p.Name}
		if p.ID == activeID {
			a := summary
			active = &a
			continue
		}
		others = append(others, summary)
	}
	return active, others
}

func uuidFromString(s string) uuid.UUID {
	id, err := uuid.Parse(s)
	if err != nil {
		return uuid.Nil
	}
	return id
}

func capitaliseRole(name string) string {
	if name == "" {
		return ""
	}
	return strings.ToUpper(name[:1]) + strings.ToLower(name[1:])
}

// Key returns the cookie-signing key for purpose, derived from Secret.
func (d Deps) Key(purpose string) []byte { return web.DeriveKey(d.Secret, purpose) }

// SecureCookie reports whether cookies written for r carry the Secure attribute.
func (d Deps) SecureCookie(r *http.Request) bool { return web.SecureCookie(d.Cfg.HTTP.CookieSecure, r) }

// LogErr prints via the injected logger (or the stdlib default when nil).
func (d Deps) LogErr(msg string, err error) {
	if err == nil {
		return
	}
	if d.Logger != nil {
		d.Logger.Printf("%s: %v", msg, err)
		return
	}
	log.Printf("%s: %v", msg, err)
}

// Render writes a templ.Component with a 200 status.
func Render(w http.ResponseWriter, r *http.Request, c templ.Component) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := c.Render(r.Context(), w); err != nil {
		log.Printf("render: %v", err)
	}
}

// RenderStatus writes a templ.Component with an explicit status.
func RenderStatus(w http.ResponseWriter, r *http.Request, status int, c templ.Component) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	if err := c.Render(r.Context(), w); err != nil {
		log.Printf("render: %v", err)
	}
}

// ErrorPage renders the error.templ full page with the given status/title/message.
func (d Deps) ErrorPage(w http.ResponseWriter, r *http.Request, status int, title, msg string, cause ...error) {
	base := d.Base(r, title)
	// SECURITY: a failed request's query can carry upstream text, so the chrome's return path drops it.
	base.CurrentPath = r.URL.EscapedPath()
	view := templates.ErrorView{
		Status: status, Title: title, Message: msg,
		RequestID: reqid.FromContext(r.Context()),
		Code:      ErrorRef(cause...),
	}
	if web.IsHTMXRequest(r) {
		RenderStatus(w, r, status, templates.ErrorFragment(base, view))
		return
	}
	RenderStatus(w, r, status, templates.ErrorLayout(base, view))
}

// NotFound renders the branded page for a console path no route claims; it reads the same for a missing and a forbidden resource.
func (d Deps) NotFound(w http.ResponseWriter, r *http.Request) {
	base := d.Base(r, pageTitle(r, "error.not_found.title"))
	base.CurrentPath = r.URL.EscapedPath()
	view := templates.ErrorView{
		Status: http.StatusNotFound, Title: base.Tr("error.not_found.title"), Message: base.Tr("error.not_found.body"),
		BackLabel: base.Tr("login.title"), BackHref: base.Href("/login"),
		NotFound: true,
	}
	if base.Principal != nil {
		view.BackLabel, view.BackHref = base.Tr("error.not_found.projects"), base.Href("/")
	}
	if about := d.Cfg.Brand.MarketingURL; about != "" && base.Principal == nil {
		view.AboutLabel, view.AboutHref = base.Tr("error.not_found.about", "App", templates.AppName), about
	}
	w.Header().Set("X-Robots-Tag", "noindex")
	w.Header().Set("Cache-Control", "no-store")
	if web.IsHTMXRequest(r) {
		RenderStatus(w, r, http.StatusNotFound, templates.ErrorFragment(base, view))
		return
	}
	RenderStatus(w, r, http.StatusNotFound, templates.ErrorLayout(base, view))
}

// ErrorRef returns the code carried by the first of errs that is an AppError, or "" when none is.
func ErrorRef(errs ...error) string {
	for _, err := range errs {
		if ae, ok := apperror.AsAppError(err); ok {
			return ae.Code()
		}
	}
	return ""
}

// OrgScopeFor resolves the org named by slug and returns a context scoped to it, refusing callers who are not members unless staff on a live support visit. SECURITY: the handler, not RLS, picks the org, so membership is verified here and a non-member gets the same 404 as a bad slug.
func (d Deps) OrgScopeFor(w http.ResponseWriter, r *http.Request, p session.Principal, slug string) (*org.Org, *http.Request, bool) {
	o, err := d.Orgs.BySlug(r.Context(), slug)
	if err != nil {
		d.ErrorPage(w, r, http.StatusNotFound, pageTitle(r, "error_title.organization_not_found"), "", err)
		return nil, nil, false
	}
	tc := tenant.Context{OrgID: o.ID, UserID: p.UserID}
	scoped := orgScopedRequest(r, p, o)
	if _, err := d.Orgs.MembershipOf(scoped.Context(), o.ID, p.UserID); err != nil {
		if !d.admitSupport(w, r, p, o, err) {
			return nil, nil, false
		}
		tc.ReadOnly = true
	}
	ctx, err := d.Authz.Bind(r.Context(), p, tc)
	if err != nil {
		d.ErrorPage(w, r, http.StatusInternalServerError, pageTitle(r, "error_title.lookup_failed"), "", err)
		return nil, nil, false
	}
	return o, r.WithContext(ctx), true
}

// LoadSession reads the sid cookie, verifies its HMAC, and loads the Principal from the store. SECURITY: a suspended or deleted user loads as signed out.
func (d Deps) LoadSession(r *http.Request) (session.Principal, string, bool) {
	p, sid, ok := d.loadSession(r)
	if !ok || p.UserID == uuid.Nil || d.Users == nil {
		return p, sid, ok
	}
	if err := d.Users.RequireActive(r.Context(), p.UserID); err != nil {
		return session.Principal{}, "", false
	}
	return p, sid, true
}

func (d Deps) loadSession(r *http.Request) (session.Principal, string, bool) {
	c, err := r.Cookie(web.SessionCookieName)
	if err != nil {
		return session.Principal{}, "", false
	}
	sid, err := web.VerifyCookie(d.Key(web.PurposeSession), c.Value)
	if err != nil {
		return session.Principal{}, "", false
	}
	p, ok, err := d.Sessions.Load(r.Context(), sid)
	if err != nil || !ok {
		return session.Principal{}, "", false
	}
	return p, sid, true
}

// WriteSession saves the Principal under a fresh sid and writes the signed cookie.
func (d Deps) WriteSession(w http.ResponseWriter, r *http.Request, p session.Principal) error {
	sid, err := web.NewSID()
	if err != nil {
		return err
	}
	if err := d.Sessions.Save(r.Context(), sid, p, time.Now().Add(web.SessionTTL)); err != nil {
		return err
	}
	web.SetCookie(w, web.CookieOpts{
		Name:         web.SessionCookieName,
		Value:        web.SignCookie(d.Key(web.PurposeSession), sid),
		BasePath:     d.Cfg.HTTP.BasePath,
		CookieSecure: d.SecureCookie(r),
		MaxAge:       int(web.SessionTTL.Seconds()),
	})
	return nil
}

func (d Deps) clearNotice(r *http.Request, p session.Principal) {
	_, sid, ok := d.LoadSession(r)
	if !ok {
		return
	}
	p.Notice = ""
	if err := d.UpdateSession(r, sid, p); err != nil {
		d.LogErr("layout: clear notice", err)
	}
}

// UpdateSession re-saves the Principal under the existing sid, preserving the cookie.
func (d Deps) UpdateSession(r *http.Request, sid string, p session.Principal) error {
	return d.Sessions.Save(r.Context(), sid, p, time.Now().Add(web.SessionTTL))
}

// ClearSession deletes the store row + expires the cookie.
func (d Deps) ClearSession(w http.ResponseWriter, r *http.Request) {
	if _, sid, ok := d.loadSession(r); ok {
		_ = d.Sessions.Delete(r.Context(), sid)
	}
	web.ClearCookie(w, web.SessionCookieName, d.Cfg.HTTP.BasePath, d.SecureCookie(r))
}

// SanitizeReturnTo rejects any return_to that leaves the same-origin.
func SanitizeReturnTo(raw string) string {
	normalized := strings.ReplaceAll(raw, "\\", "/")
	u, err := url.Parse(normalized)
	if err != nil {
		return ""
	}
	if u.Scheme != "" || u.Host != "" || u.Opaque != "" {
		return ""
	}
	if !strings.HasPrefix(u.Path, "/") {
		return ""
	}
	if strings.HasPrefix(u.Path, "//") {
		return ""
	}
	out := u.EscapedPath()
	if u.RawQuery != "" {
		out += "?" + u.RawQuery
	}
	if u.Fragment != "" {
		out += "#" + u.EscapedFragment()
	}
	return out
}

// ResolveReturnTo returns a safe destination, defaulting to basePath+"/" when raw is unsafe.
func ResolveReturnTo(basePath, raw string) string {
	if s := SanitizeReturnTo(raw); s != "" {
		return web.Path(basePath, s)
	}
	return web.Path(basePath, "/")
}
