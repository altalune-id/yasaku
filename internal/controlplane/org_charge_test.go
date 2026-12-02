package controlplane_test

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/require"

	apikeyv1 "altalune.id/yasaku/gen/go/apikey/v1"
	"altalune.id/yasaku/gen/go/apikey/v1/apikeyv1connect"
	projectv1 "altalune.id/yasaku/gen/go/project/v1"
	"altalune.id/yasaku/gen/go/project/v1/projectv1connect"
	"altalune.id/yasaku/internal/platform/authn"
	"altalune.id/yasaku/internal/platform/ratelimit"
	"altalune.id/yasaku/internal/platform/ratelimit/memory"
)

// SECURITY: a person in several orgs is charged in the org each request binds, so naming another org never skips that org's budget.
func TestBind_NamedOrgSpendsItsBudget(t *testing.T) {
	f := newMultiOrgFixture(t)
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	spend := authn.Throttled{
		Throttle: ratelimit.NewThrottle(memory.New(0), log),
		Org:      ratelimit.Rule{Name: "api-org", Rate: 1, Per: time.Hour, Burst: 2},
	}
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.h.mux.ServeHTTP(w, r.WithContext(ratelimit.WithOrgCharge(r.Context(), spend.SpendOrg)))
	}))
	t.Cleanup(ts.Close)
	projects := projectv1connect.NewProjectServiceClient(http.DefaultClient, ts.URL+"/api")
	keys := apikeyv1connect.NewAPIKeyServiceClient(http.DefaultClient, ts.URL+"/api")

	for i := range 2 {
		_, err := projects.ListProjects(context.Background(), withBearerReq(&projectv1.ListProjectsRequest{Org: "beta"}))
		require.NoError(t, err, "call %d", i+1)
	}
	_, err := projects.ListProjects(context.Background(), withBearerReq(&projectv1.ListProjectsRequest{Org: "beta"}))
	require.Equal(t, connect.CodeResourceExhausted, connectCode(err), "beta's budget is spent: %v", err)

	_, err = keys.List(context.Background(), withBearerReq(&apikeyv1.ListRequest{ProjectId: f.beta.ID.String()}))
	require.Equal(t, connect.CodeResourceExhausted, connectCode(err), "a project in beta binds beta: %v", err)

	_, err = projects.ListProjects(context.Background(), withBearerReq(&projectv1.ListProjectsRequest{Org: "alpha"}))
	require.NoError(t, err, "alpha keeps its own budget")
}
