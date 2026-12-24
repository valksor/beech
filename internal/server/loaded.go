package server

import (
	"context"

	"github.com/valksor/beech/internal/catalog"
	sessions "github.com/valksor/beech/internal/session"
)

// record keeps that the session of a host loaded or called the reference, which the notices to the host name.
func record(ctx context.Context, view catalog.View, ref string) {
	if view.Session.Folder != "" {
		// reason: a sandbox can keep the folder read-only, and the call works without the record
		_ = sessions.Record(context.WithoutCancel(ctx), view.Session.Folder, ref)
	}
}

// recordItem is record for a command, a skill or an agent.
func recordItem(ctx context.Context, view catalog.View, item catalog.Item) {
	record(ctx, view, item.PackageName()+"/"+item.Info.Kind+"/"+item.Info.Name)
}
