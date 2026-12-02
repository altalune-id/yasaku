package authn_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"altalune.id/yasaku/internal/platform/authn"
	"altalune.id/yasaku/internal/platform/ratelimit"
	"altalune.id/yasaku/internal/platform/ratelimit/memory"
	"altalune.id/yasaku/internal/platform/session"
)

type fixedAuthn struct{ p session.Principal }

func (f fixedAuthn) Authenticate(context.Context, string) (session.Principal, error) { return f.p, nil }

func throttled(next authn.Authenticator, store *memory.Store) authn.Throttled {
	return authn.Throttled{
		Next:      next,
		Throttle:  ratelimit.NewThrottle(store, nil),
		Principal: ratelimit.Rule{Name: "principal", Rate: 2, Per: time.Minute, Burst: 2},
		Org:       ratelimit.Rule{Name: "org", Rate: 3, Per: time.Minute, Burst: 3},
	}
}

func TestThrottled_PrincipalBucketPerKeyOrUser(t *testing.T) {
	store := memory.New(0)
	org := uuid.New()
	key := throttled(fixedAuthn{session.Principal{KeyID: uuid.New(), ActiveOrgID: org}}, store)
	user := throttled(fixedAuthn{session.Principal{UserID: uuid.New()}}, store)
	for range 2 {
		_, err := key.Authenticate(t.Context(), "k")
		require.NoError(t, err)
	}
	_, err := key.Authenticate(t.Context(), "k")
	assert.True(t, ratelimit.IsLimitedError(err), "the key's own bucket ran out, got %v", err)
	_, err = user.Authenticate(t.Context(), "u")
	assert.NoError(t, err, "another principal has its own bucket")
}

func TestRateLimit_OrgBucketSharedAcrossKeys(t *testing.T) {
	store := memory.New(0)
	org := uuid.New()
	for range 3 {
		_, err := throttled(fixedAuthn{session.Principal{KeyID: uuid.New(), ActiveOrgID: org}}, store).Authenticate(t.Context(), "k")
		require.NoError(t, err)
	}
	_, err := throttled(fixedAuthn{session.Principal{KeyID: uuid.New(), ActiveOrgID: org}}, store).Authenticate(t.Context(), "k")
	assert.True(t, ratelimit.IsLimitedError(err), "the org's bucket ran out across keys, got %v", err)
	_, err = throttled(fixedAuthn{session.Principal{KeyID: uuid.New(), ActiveOrgID: uuid.New()}}, store).Authenticate(t.Context(), "k")
	assert.NoError(t, err, "another org is untouched")
}

type failingAuthn struct{ err error }

func (f failingAuthn) Authenticate(context.Context, string) (session.Principal, error) {
	return session.Principal{}, f.err
}

// SECURITY: every credential that ends refused keeps its IP's gate token, so a suspended or over-limit holder runs out of budget before introspection.
func TestThrottled_NotesEveryRefusedCredential(t *testing.T) {
	for name, err := range map[string]error{
		"bad credential": &authn.UnauthorizedError{},
		"refused holder": &authn.RefusedError{Cause: errors.New("suspended")},
		"outage":         &authn.UnavailableError{},
	} {
		t.Run(name, func(t *testing.T) {
			ctx, failed := ratelimit.WithFailureNote(t.Context())
			_, got := throttled(failingAuthn{err: err}, memory.New(0)).Authenticate(ctx, "x")
			require.Error(t, got)
			assert.True(t, failed())
		})
	}
	store := memory.New(0)
	p := session.Principal{KeyID: uuid.New()}
	for range 2 {
		ctx, failed := ratelimit.WithFailureNote(t.Context())
		_, err := throttled(fixedAuthn{p}, store).Authenticate(ctx, "k")
		require.NoError(t, err)
		assert.False(t, failed(), "a valid key within its rate spends nothing")
	}
	ctx, failed := ratelimit.WithFailureNote(t.Context())
	_, err := throttled(fixedAuthn{p}, store).Authenticate(ctx, "k")
	require.True(t, ratelimit.IsLimitedError(err))
	assert.True(t, failed(), "a key over its rate keeps the gate token")
}

// SECURITY: a principal with no active org is charged in the org it binds to, so a person in several orgs cannot skip the per-org bucket.
func TestThrottled_SpendOrgChargesTheBoundOrg(t *testing.T) {
	store := memory.New(0)
	org := uuid.New()
	th := throttled(nil, store)
	for range 3 {
		require.NoError(t, th.SpendOrg(t.Context(), org))
	}
	ctx, failed := ratelimit.WithFailureNote(t.Context())
	assert.True(t, ratelimit.IsLimitedError(th.SpendOrg(ctx, org)))
	assert.True(t, failed(), "an org over its rate keeps the gate token")
	assert.NoError(t, th.SpendOrg(t.Context(), uuid.New()), "another org is untouched")
}

func TestRefusedError_NilCauseDoesNotPanic(t *testing.T) {
	assert.Equal(t, "authn: refused", (&authn.RefusedError{}).Error())
}
