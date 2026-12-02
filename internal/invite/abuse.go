package invite

import (
	"context"
	"strings"
	"time"

	"github.com/google/uuid"

	"altalune.id/yasaku/internal/platform/ratelimit"
)

const dailyWindow = 24 * time.Hour

// RecipientRule is one org's invite budget for one address: 5 a day.
func RecipientRule() ratelimit.Rule {
	return ratelimit.Rule{Name: "invite-recipient", Rate: 5, Per: dailyWindow, Burst: 5}
}

// OrgRule is one org's invite budget across every address: 20 a day.
func OrgRule() ratelimit.Rule {
	return ratelimit.Rule{Name: "invite-org", Rate: 20, Per: dailyWindow, Burst: 20}
}

// WithThrottle spends OrgRule per org and RecipientRule per org and invited address.
func WithThrottle(t *ratelimit.Throttle) SendOption {
	return func(w *SendWorkflow) { w.throttle = t }
}

func (w *SendWorkflow) checkCaps(ctx context.Context, orgID uuid.UUID, email string) error {
	if err := w.throttle.Check(ctx, OrgRule(), orgSubject(orgID)); err != nil {
		return err
	}
	return w.throttle.Check(ctx, RecipientRule(), recipientSubject(orgID, email))
}

// NOTE: spent after commit, so a rolled-back send costs nothing; concurrent sends can overshoot the budget slightly.
func (w *SendWorkflow) spendCaps(ctx context.Context, orgID uuid.UUID, email string) {
	_ = w.throttle.Spend(ctx, OrgRule(), orgSubject(orgID))
	_ = w.throttle.Spend(ctx, RecipientRule(), recipientSubject(orgID, email))
}

func orgSubject(orgID uuid.UUID) string { return "org:" + orgID.String() }

// SECURITY: keyed by org and the address without its plus tag, so one org cannot block another's invites or dodge its own budget with tags.
func recipientSubject(orgID uuid.UUID, email string) string {
	local, domain, ok := strings.Cut(strings.ToLower(strings.TrimSpace(email)), "@")
	if ok {
		local, _, _ = strings.Cut(local, "+")
		email = local + "@" + domain
	}
	return orgSubject(orgID) + ":" + ratelimit.EmailSubject(email)
}
