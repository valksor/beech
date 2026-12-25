package main

import (
	"os"

	"github.com/valksor/beech/internal/catalog"
	"github.com/valksor/beech/internal/manage"
	"github.com/valksor/beech/internal/scope"
)

// installedView gives the installed packages and their hooks. Rules and roles do not change which there are.
func installedView() catalog.View {
	caller := catalog.Caller{Role: scope.DefaultRole}
	caller.Dir, caller.DirErr = os.Getwd()
	return catalog.Resolve(caller)
}

// asyncNote says what an async hook cannot do.
const asyncNote = manage.AsyncNote
