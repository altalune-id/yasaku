package invite_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"altalune.id/yasaku/internal/invite"
	"altalune.id/yasaku/internal/platform/ratelimit"
	"altalune.id/yasaku/internal/platform/ratelimit/memory"
	"altalune.id/yasaku/internal/platform/tenant"
	"altalune.id/yasaku/internal/testutil/fakes"
	"altalune.id/yasaku/mailer"
)

type countingMailer struct{ sent int }

func (m *countingMailer) Send(context.Context, mailer.Message) error {
	m.sent++
	return nil
}

func cappedWorkflow(t *testing.T, mail *countingMailer) *invite.SendWorkflow {
	t.Helper()
	unex := 0
	return invite.NewSendWorkflow(fakes.NewInvite(), mail, "https://yasaku.example.test", newTestLogger(), noopUnexpected(&unex),
		invite.WithThrottle(ratelimit.NewThrottle(memory.New(0), newTestLogger())))
}

func ownerCtx(orgID uuid.UUID) context.Context {
	return fakes.Owner(context.Background(), tenant.Context{OrgID: orgID, UserID: uuid.New()})
}

// SECURITY: revoke and resend never refunds the budget, so one address gets at most 5 invite mails a day from one org.
func TestSendWorkflow_RecipientCapFiveADay(t *testing.T) {
	mail := &countingMailer{}
	wf := cappedWorkflow(t, mail)
	ctx := ownerCtx(uuid.New())
	for i := range 5 {
		_, err := wf.Execute(ctx, invite.SendRequest{Email: "alice@example.com", Role: invite.RoleMember})
		require.NoError(t, err, "send %d", i+1)
	}
	_, err := wf.Execute(ctx, invite.SendRequest{Email: "Alice+again@Example.com", Role: invite.RoleMember})
	le, ok := ratelimit.AsLimitedError(err)
	require.True(t, ok, "the sixth send, plus tag and case aside, is refused: %v", err)
	assert.Greater(t, le.RetryAfter, time.Hour)
	assert.Equal(t, 5, mail.sent, "no mail goes out past the cap")

	_, err = wf.Execute(ownerCtx(uuid.New()), invite.SendRequest{Email: "alice@example.com", Role: invite.RoleMember})
	require.NoError(t, err, "another org keeps its own budget for the same address")
}

func TestSendWorkflow_OrgCapADay(t *testing.T) {
	mail := &countingMailer{}
	wf := cappedWorkflow(t, mail)
	ctx := ownerCtx(uuid.New())
	for i := range invite.OrgRule().Burst {
		_, err := wf.Execute(ctx, invite.SendRequest{Email: fmt.Sprintf("p%d@example.com", i), Role: invite.RoleMember})
		require.NoError(t, err, "send %d", i+1)
	}
	_, err := wf.Execute(ctx, invite.SendRequest{Email: "one-more@example.com", Role: invite.RoleMember})
	require.True(t, ratelimit.IsLimitedError(err), "the org is over its daily invites: %v", err)
	assert.Equal(t, invite.OrgRule().Burst, mail.sent)
}
