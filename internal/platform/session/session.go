// Package session models the authenticated caller (Principal) and the store that persists it.
package session

import (
	"context"
	"slices"
	"time"

	"github.com/google/uuid"
)

type Source string

const (
	SourceGenesis Source = "genesis"
	SourceOIDC    Source = "oidc"
	SourceToken   Source = "token"
	SourceLocal   Source = "local"
	SourceAPIKey  Source = "apikey"
	SourceSystem  Source = "system"
)

// KeyKind is the kind of API key a key principal holds; the empty kind is no key.
type KeyKind string

// The key kinds a key principal can hold.
const (
	KeyKindProject  KeyKind = "project"
	KeyKindOrg      KeyKind = "org"
	KeyKindPersonal KeyKind = "personal"
)

type Principal struct {
	UserID uuid.UUID
	// KeyID is the API key id when this principal is a key rather than a person.
	// SECURITY: a key principal keeps UserID == uuid.Nil, so it is never mistaken for a signed-in human.
	KeyID uuid.UUID
	// KeyKind is the kind of key this principal is. SECURITY: used only for role checks, rebuilt from the key on every request.
	KeyKind KeyKind `json:"-"`
	// KeyOwnerID is the person a key acts for: a personal key's owner or an org or project key's creator. SECURITY: used only for role checks, never as an identity.
	KeyOwnerID uuid.UUID `json:"-"`
	Email      string
	Name       string
	Source     Source
	IDPIssuer  string
	IDPSubject string
	IDToken    string
	// ClientID is the OAuth client a token principal's access token was issued to.
	ClientID        string `json:"-"`
	Scopes          []string
	ActiveOrgID     uuid.UUID
	ActiveProjectID uuid.UUID
	// ProjectIDs lists the projects a key principal reaches. SECURITY: rebuilt from the credential on every request, never persisted.
	ProjectIDs []uuid.UUID `json:"-"`
	// AllProjects grants a key principal every project of its org, including ones created later.
	AllProjects bool `json:"-"`
	// ResourceIDs narrows a key principal to these resources; empty means every resource in its projects.
	ResourceIDs     []uuid.UUID `json:"-"`
	IsAdmin         bool
	Locale          string
	Theme           string
	ColorMode       string
	TipsSeen        []string
	TermsAcceptedAt time.Time
	IssuedAt        time.Time
	// Notice is a message shown once after sign-in, then cleared.
	Notice string `json:",omitempty"`
	// Held is the permission set resolved when the request's tenant scope was bound. SECURITY: never persisted; every request resolves it again.
	Held []string `json:"-"`
	// HeldOrg is the display name of the org Held was resolved in, for refusal messages.
	HeldOrg string `json:"-"`
	// HeldOrgID is the org Held was resolved in. SECURITY: Held answers for this org only.
	HeldOrgID uuid.UUID `json:"-"`
	// HeldRole is the role Held came from; owner-only actions read it, since a custom role can hold every permission.
	HeldRole string `json:"-"`
	// Support is the staff member's open support visit, persisted with the session. SECURITY: never proof of staff status; every request checks staff again.
	Support *Support `json:",omitempty"`
}

// SupportTTL is how long a support visit lasts before it ends or is renewed.
const SupportTTL = 60 * time.Minute

// System is the Principal of the stdio MCP command, pinned to orgID and holding scopes. SECURITY: only boot's stdio entry may call it.
func System(orgID, projectID uuid.UUID, scopes []string) Principal {
	return Principal{
		Source:          SourceSystem,
		Name:            "stdio",
		ActiveOrgID:     orgID,
		ActiveProjectID: projectID,
		AllProjects:     true,
		Scopes:          slices.Clone(scopes),
	}
}

// PinnedToOrg reports whether p's ActiveOrgID is its grant, as for an API key or the system principal, so it is checked and never moved.
func (p Principal) PinnedToOrg() bool {
	return p.Source == SourceAPIKey || p.Source == SourceSystem
}

// Support is a staff member's audited, read-only visit to one org.
type Support struct {
	OrgID   uuid.UUID
	Reason  string
	Until   time.Time
	EventID uuid.UUID
}

// Live reports whether s admits orgID at now.
func (s *Support) Live(orgID uuid.UUID, now time.Time) bool {
	return s != nil && s.OrgID == orgID && now.Before(s.Until)
}

type principalKey struct{}

func PrincipalInto(ctx context.Context, p Principal) context.Context {
	return context.WithValue(ctx, principalKey{}, p)
}

func PrincipalFrom(ctx context.Context) Principal {
	p, _ := ctx.Value(principalKey{}).(Principal)
	return p
}

// Store persists sessions by opaque id.
type Store interface {
	Save(ctx context.Context, sid string, p Principal, exp time.Time) error
	Load(ctx context.Context, sid string) (Principal, bool, error)
	Delete(ctx context.Context, sid string) error
	// DeleteExpired removes sessions whose expiry has passed and reports how many went.
	DeleteExpired(ctx context.Context) (int, error)
}
