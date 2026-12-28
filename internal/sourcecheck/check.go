// Package sourcecheck connects the store to the source scanner chosen at process startup.
package sourcecheck

import "context"

// Scan is set by the Beech entry point or by the Git repository test fixtures before use.
var Scan func(ctx context.Context, root string) ([]string, error)
