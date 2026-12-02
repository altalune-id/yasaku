package ratelimit

import (
	"context"
	"sync/atomic"

	"github.com/google/uuid"
)

type failureNoteKey struct{}

const (
	noteNone int32 = iota
	noteFailed
	noteGenuine
)

// WithFailureNote returns ctx carrying a note NoteFailedCredential marks, and a func that reports whether it was marked.
func WithFailureNote(ctx context.Context) (noted context.Context, failed func() bool) {
	note := new(atomic.Int32)
	return context.WithValue(ctx, failureNoteKey{}, note), func() bool { return note.Load() == noteFailed }
}

// NoteFailedCredential marks the request on ctx as refused, so the per-IP gate keeps its token; without a note it does nothing.
func NoteFailedCredential(ctx context.Context) {
	if note, ok := ctx.Value(failureNoteKey{}).(*atomic.Int32); ok {
		note.CompareAndSwap(noteNone, noteFailed)
	}
}

// NoteGenuineCredential marks the request's credential as real, so no later NoteFailedCredential keeps the per-IP gate's token.
func NoteGenuineCredential(ctx context.Context) {
	if note, ok := ctx.Value(failureNoteKey{}).(*atomic.Int32); ok {
		note.Store(noteGenuine)
	}
}

type orgChargeKey struct{}

// WithOrgCharge returns ctx carrying charge, which ChargeOrg calls for an org bound after authentication.
func WithOrgCharge(ctx context.Context, charge func(context.Context, uuid.UUID) error) context.Context {
	return context.WithValue(ctx, orgChargeKey{}, charge)
}

// ChargeOrg spends orgID's budget through the charge on ctx; without one it spends nothing.
func ChargeOrg(ctx context.Context, orgID uuid.UUID) error {
	charge, ok := ctx.Value(orgChargeKey{}).(func(context.Context, uuid.UUID) error)
	if !ok {
		return nil
	}
	return charge(ctx, orgID)
}
