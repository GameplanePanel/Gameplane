package handlers

import "context"

type apiVersionKey struct{}

// WithAPIVersion records which version of the API a request asked for.
func WithAPIVersion(ctx context.Context, version int) context.Context {
	return context.WithValue(ctx, apiVersionKey{}, version)
}

// APIVersion returns the version of the API a request asked for. An address
// without a version means v1. Only a route that differs between versions needs
// it: that handler compares with >=, so later versions inherit its newest
// behaviour. Every other route serves all versions with the same code.
func APIVersion(ctx context.Context) int {
	if version, ok := ctx.Value(apiVersionKey{}).(int); ok {
		return version
	}
	return 1
}
