// Package protect connects a qualified adapter's wire boundary to one Reckon attempt.
package protect

import (
	"context"
	"sync/atomic"
)

// Key prevents arbitrary application models from qualifying themselves.
type Key struct{ private bool }

var key = &Key{true}

func AdapterKey() *Key  { return key }
func Valid(k *Key) bool { return k == key }

type Operation struct {
	Admit                 func(context.Context, []byte) error
	ResponseBytes         int64
	Started, Acknowledged bool
	Written               atomic.Bool
}

type operationKey struct{}

func WithOperation(ctx context.Context, op *Operation) context.Context {
	return context.WithValue(ctx, operationKey{}, op)
}

func From(ctx context.Context) *Operation {
	op, _ := ctx.Value(operationKey{}).(*Operation)
	return op
}
