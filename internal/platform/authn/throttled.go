package authn

import (
	"context"

	"github.com/google/uuid"

	"altalune.id/yasaku/internal/platform/ratelimit"
	"altalune.id/yasaku/internal/platform/session"
)

// Throttled notes a refused credential, then spends a per-principal and a per-org rate-limit bucket after Next authenticates, so one key, person or tenant cannot crowd out the rest.
type Throttled struct {
	Next      Authenticator
	Throttle  *ratelimit.Throttle
	Principal ratelimit.Rule
	Org       ratelimit.Rule
}

// Authenticate implements Authenticator.
func (t Throttled) Authenticate(ctx context.Context, raw string) (session.Principal, error) {
	p, err := t.Next.Authenticate(ctx, raw)
	if err != nil {
		ratelimit.NoteFailedCredential(ctx)
		return p, err
	}
	if err := t.Spend(ctx, p); err != nil {
		return session.Principal{}, err
	}
	return p, nil
}

// Spend charges p's principal bucket and, when p names an org, the org's bucket.
func (t Throttled) Spend(ctx context.Context, p session.Principal) error {
	subject := "user:" + p.UserID.String()
	if p.KeyID != uuid.Nil {
		subject = "key:" + p.KeyID.String()
	}
	if err := t.spend(ctx, t.Principal, subject); err != nil {
		return err
	}
	if p.ActiveOrgID == uuid.Nil {
		return nil
	}
	return t.SpendOrg(ctx, p.ActiveOrgID)
}

// SpendOrg charges orgID's bucket, for a principal bound to an org after authentication.
func (t Throttled) SpendOrg(ctx context.Context, orgID uuid.UUID) error {
	return t.spend(ctx, t.Org, "org:"+orgID.String())
}

// SECURITY: a refusal keeps the per-IP gate's token, so a holder retrying past its limit runs out of IP budget.
func (t Throttled) spend(ctx context.Context, r ratelimit.Rule, subject string) error {
	err := t.Throttle.Spend(ctx, r, subject)
	if ratelimit.IsLimitedError(err) {
		ratelimit.NoteFailedCredential(ctx)
	}
	return err
}
