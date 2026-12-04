package session

import (
	"encoding/json"
	"errors"
	"fmt"

	"altalune.id/yasaku/internal/platform/sealer"
)

// SECURITY: Principal.IDToken is a live IdP assertion, so the payload is sealed and AAD-bound to the sid.
func sealPrincipal(s sealer.Sealer, sid string, p Principal) ([]byte, error) {
	plain, err := json.Marshal(p)
	if err != nil {
		return nil, fmt.Errorf("session: marshal principal: %w", err)
	}
	blob, err := s.Seal(plain, []byte(sid))
	if err != nil {
		return nil, fmt.Errorf("session: seal principal: %w", err)
	}
	return blob, nil
}

func openPrincipal(s sealer.Sealer, sid string, blob []byte) (Principal, error) {
	plain, err := s.Open(blob, []byte(sid))
	if err != nil {
		return Principal{}, fmt.Errorf("session: open principal: %w", err)
	}
	var p Principal
	if uErr := json.Unmarshal(plain, &p); uErr != nil {
		return Principal{}, fmt.Errorf("session: unmarshal principal: %w", uErr)
	}
	if p.Source == SourceSystem {
		return Principal{}, &SystemSessionError{}
	}
	return p, nil
}

// SystemSessionError reports a stored session claiming the system principal, which only the stdio entry may hold.
type SystemSessionError struct{}

func (*SystemSessionError) Error() string {
	return "session: a stored session cannot be the system principal"
}

// IsSystemSessionError reports whether err is a *SystemSessionError.
func IsSystemSessionError(err error) bool {
	_, ok := errors.AsType[*SystemSessionError](err)
	return ok
}
