package identity

import "context"

type clientKey struct{}

// WithClient records the network address a request came from, as resolved by the
// server. Password failures are counted against it.
func WithClient(ctx context.Context, address string) context.Context {
	return context.WithValue(ctx, clientKey{}, address)
}

// Client returns that address, or an empty string for a local operation.
func Client(ctx context.Context) string {
	address, _ := ctx.Value(clientKey{}).(string)
	return address
}
