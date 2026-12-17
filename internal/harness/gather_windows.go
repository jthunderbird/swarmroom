package harness

import "context"

// gatherWindows: live sessions on Windows come in a later change.
func gatherWindows(ctx context.Context, listOC bool) []byte { return []byte("@@NOPROC@@\n@@END@@\n") }
