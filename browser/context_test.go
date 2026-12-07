package browser

import "context"

// contextWithCancel is a thin alias so tests read without importing context
// just for this.
func contextWithCancel() (context.Context, context.CancelFunc) {
	return context.WithCancel(context.Background())
}
