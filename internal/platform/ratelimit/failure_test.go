package ratelimit_test

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"altalune.id/yasaku/internal/platform/ratelimit"
)

func TestFailureNote(t *testing.T) {
	ratelimit.NoteFailedCredential(t.Context())

	ctx, failed := ratelimit.WithFailureNote(t.Context())
	assert.False(t, failed())
	ratelimit.NoteFailedCredential(ctx)
	assert.True(t, failed())
}

// SECURITY: a real credential whose holder is stopped keeps its IP's budget, whatever authentication notes after it.
func TestFailureNote_GenuineCredentialIsNotAFailure(t *testing.T) {
	ratelimit.NoteGenuineCredential(t.Context())

	ctx, failed := ratelimit.WithFailureNote(t.Context())
	ratelimit.NoteGenuineCredential(ctx)
	ratelimit.NoteFailedCredential(ctx)
	assert.False(t, failed())
}

func TestChargeOrg(t *testing.T) {
	org := uuid.New()
	assert.NoError(t, ratelimit.ChargeOrg(t.Context(), org), "no charge on ctx spends nothing")

	var got uuid.UUID
	ctx := ratelimit.WithOrgCharge(t.Context(), func(_ context.Context, id uuid.UUID) error {
		got = id
		return nil
	})
	require.NoError(t, ratelimit.ChargeOrg(ctx, org))
	assert.Equal(t, org, got)
}
