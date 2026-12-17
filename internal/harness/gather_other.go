//go:build !windows

package harness

import "context"

func gatherWindows(ctx context.Context, listOC bool) []byte { return nil }
