package session

import (
	"bytes"
	"testing"

	"github.com/google/uuid"

	"altalune.id/yasaku/internal/platform/sealer"
)

func TestOpenPrincipal_RefusesTheSystemSource(t *testing.T) {
	s, err := sealer.New(bytes.Repeat([]byte{7}, 32))
	if err != nil {
		t.Fatal(err)
	}
	blob, err := sealPrincipal(s, "sid", System(uuid.New(), uuid.Nil, []string{"yasaku:write"}))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := openPrincipal(s, "sid", blob); !IsSystemSessionError(err) {
		t.Fatalf("openPrincipal = %v, want SystemSessionError", err)
	}

	blob, err = sealPrincipal(s, "sid", Principal{Source: SourceOIDC, UserID: uuid.New()})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := openPrincipal(s, "sid", blob); err != nil {
		t.Fatalf("openPrincipal of a person: %v", err)
	}
}
