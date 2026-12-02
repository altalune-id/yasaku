package controlplane

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/require"

	authv1 "altalune.id/yasaku/gen/go/auth/v1"
	"altalune.id/yasaku/internal/apperror"
	"altalune.id/yasaku/internal/platform"
	"altalune.id/yasaku/internal/platform/authn"
	"altalune.id/yasaku/internal/platform/session"
	"altalune.id/yasaku/internal/platform/tokens"
)

type countingVerifier struct{ calls atomic.Int32 }

func (v *countingVerifier) Verify(context.Context, string) (session.Principal, error) {
	v.calls.Add(1)
	return session.Principal{Source: session.SourceOIDC}, nil
}

func readLimitServer(t *testing.T, verifier *countingVerifier) string {
	t.Helper()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	s := &Server{
		Kernel: &platform.Kernel{Log: log, Reporter: apperror.NewReporter(log, false), Verifier: verifier},
		Authn:  authn.Chain{tokens.NewAuthenticator(verifier, authn.Scheme{})},
	}
	const procedure = "/test.LimitService/Echo"
	mux := http.NewServeMux()
	mux.Handle(procedure, connect.NewUnaryHandlerSimple(
		procedure,
		func(context.Context, *authv1.WhoamiRequest) (*authv1.WhoamiResponse, error) {
			return &authv1.WhoamiResponse{}, nil
		},
		s.handlerOptions()...,
	))
	ts := httptest.NewServer(mux)
	t.Cleanup(ts.Close)
	return ts.URL + procedure
}

func postJSON(t *testing.T, url string, body []byte, gzipped bool, bearer string) (int, string) {
	t.Helper()
	if gzipped {
		var buf bytes.Buffer
		zw := gzip.NewWriter(&buf)
		_, err := zw.Write(body)
		require.NoError(t, err)
		require.NoError(t, zw.Close())
		body = buf.Bytes()
	}
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, url, bytes.NewReader(body))
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/json")
	if gzipped {
		req.Header.Set("Content-Encoding", "gzip")
	}
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	var out struct {
		Code string `json:"code"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out.Code
}

// SECURITY: a gzip body that inflates past the read limit is refused before any credential is checked.
func TestServer_HandlerOptions_RefusesOversizedGzipBodyBeforeAuth(t *testing.T) {
	verifier := &countingVerifier{}
	url := readLimitServer(t, verifier)

	bomb := append([]byte("{}"), bytes.Repeat([]byte(" "), rpcReadMaxBytes+1)...)
	status, code := postJSON(t, url, bomb, true, "")

	require.Equal(t, connect.CodeResourceExhausted.String(), code, "HTTP %d", status)
	require.Zero(t, verifier.calls.Load(), "the body limit must refuse the request before authentication runs")
}

func TestServer_HandlerOptions_AcceptsNormalRequest(t *testing.T) {
	verifier := &countingVerifier{}
	url := readLimitServer(t, verifier)

	status, code := postJSON(t, url, []byte("{}"), true, "stub.token.value")

	require.Equal(t, http.StatusOK, status, code)
	require.EqualValues(t, 1, verifier.calls.Load())
}
