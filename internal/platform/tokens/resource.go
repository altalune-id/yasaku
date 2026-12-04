package tokens

import (
	"errors"
	"net/http"
	"net/url"
	"strconv"

	"github.com/altalune-id/oauthrs"
)

// CLIClientIDMember is the RFC 9728 extension member naming the native client the CLI signs in with. https://www.rfc-editor.org/rfc/rfc9728.html#section-2
const CLIClientIDMember = "cli_client_id"

// Resource carries the identifiers a protected resource's mount, verifier and 401 challenge must agree on. https://www.rfc-editor.org/rfc/rfc9728.html#section-3
type Resource struct {
	Identifier   string
	MetadataPath string
	MetadataURL  string
}

// NewResource derives the RFC 9728 metadata location of a resource identifier.
func NewResource(identifier string) (Resource, error) {
	metadataURL, err := oauthrs.MetadataURL(identifier)
	if err != nil {
		return Resource{}, &ResourceInvalidError{Resource: identifier, Cause: err}
	}
	u, err := url.Parse(metadataURL)
	if err != nil {
		return Resource{}, &ResourceInvalidError{Resource: identifier, Cause: err}
	}
	return Resource{Identifier: identifier, MetadataPath: u.EscapedPath(), MetadataURL: metadataURL}, nil
}

// MetadataHandler serves the resource's RFC 9728 document naming issuer and scopes. SECURITY: unauthenticated by design, so it carries no tenant or per-caller data.
func (r Resource) MetadataHandler(issuer string, scopes []string) http.Handler {
	return oauthrs.MetadataHandler(oauthrs.ProtectedResource{
		Resource: r.Identifier, AuthorizationServers: []string{issuer}, ScopesSupported: scopes,
	})
}

// CLIMetadataHandler serves the resource's RFC 9728 document plus a CLIClientIDMember when cliClientID is set.
func (r Resource) CLIMetadataHandler(issuer string, scopes []string, cliClientID string) http.Handler {
	pr := oauthrs.ProtectedResource{Resource: r.Identifier, AuthorizationServers: []string{issuer}, ScopesSupported: scopes}
	if cliClientID != "" {
		pr.Extra = map[string]any{CLIClientIDMember: cliClientID}
	}
	return oauthrs.MetadataHandler(pr)
}

// Challenge is the WWW-Authenticate value of a 401 on this resource (RFC 6750 Section 3).
func (r Resource) Challenge() string {
	return r.challenge(&oauthrs.MissingTokenError{})
}

// InvalidToken is the WWW-Authenticate value of a 401 for a presented token this resource refuses (RFC 6750 Section 3.1).
func (r Resource) InvalidToken() string {
	return r.challenge(&oauthrs.InvalidTokenError{})
}

// InsufficientScope is the WWW-Authenticate value of a 403 that asks for scope on this resource (RFC 6750 Section 3.1).
func (r Resource) InsufficientScope(scope string) string {
	return r.challenge(&oauthrs.InsufficientScopeError{Scope: scope})
}

func (r Resource) challenge(err error) string {
	if r.MetadataURL != "" {
		return oauthrs.Challenge(r.MetadataURL, err)
	}
	if e, ok := errors.AsType[*oauthrs.InsufficientScopeError](err); ok {
		return `Bearer error="insufficient_scope", scope=` + strconv.Quote(e.Scope)
	}
	if oauthrs.IsMissingTokenError(err) {
		return "Bearer"
	}
	return `Bearer error="invalid_token"`
}

// ResourceInvalidError reports a resource identifier that cannot address an RFC 9728 document.
type ResourceInvalidError struct {
	Resource string
	Cause    error
}

func (e *ResourceInvalidError) Error() string {
	return "tokens: resource identifier " + e.Resource + " is invalid: " + e.Cause.Error()
}

func (e *ResourceInvalidError) Unwrap() error { return e.Cause }

// IsResourceInvalidError reports whether err's tree contains a *ResourceInvalidError.
func IsResourceInvalidError(err error) bool {
	_, ok := errors.AsType[*ResourceInvalidError](err)
	return ok
}
