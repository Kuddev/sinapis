package cli

import "context"

type jsonKey struct{}

func wantsJSON(ctx context.Context) bool { value, _ := ctx.Value(jsonKey{}).(bool); return value }
