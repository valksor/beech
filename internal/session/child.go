package session

import (
	"errors"
	"fmt"
	"slices"

	"github.com/valksor/beech/internal/store"
)

// maxParents is how many parents a session can have.
const maxParents = 16

// Inherit gives a child the values of its parents as they are now, with its own limits. A session without a parent
// stays as it is. With an error, a parent gives nothing any more, so the child gets nothing either.
func Inherit(home store.Store, own Session) (Session, error) {
	chain := []Session{own}
	var failed error
	for at := own; at.Parent != "" && failed == nil; {
		if len(chain) > maxParents {
			failed = errors.New("the session has too many parents")
			break
		}
		folder := home.SessionDir(at.Parent)
		parent, err := Load(folder)
		if err == nil {
			err = parent.Over(folder)
			chain = append(chain, parent)
			at = parent
		}
		if err != nil {
			failed = fmt.Errorf("the parent session: %w", err)
			break
		}
		// A child that is used keeps its parent.
		Used(folder)
	}

	result := chain[len(chain)-1]
	for _, child := range slices.Backward(chain[:len(chain)-1]) {
		if child.ID != "" {
			result.ID = child.ID
		}
		result.Off = slices.Concat(result.Off, child.Off)
		result.ReadOnly = result.ReadOnly || child.ReadOnly
		if child.Agent != "" {
			result.Agents = append(result.Agents, child.Agent)
		}
		result.KeyDigest, result.Created, result.Ended, result.Parent = child.KeyDigest, child.Created, child.Ended,
			child.Parent
		result.Agent = child.Agent
		if child.HookFailure != "" {
			result.HookFailure = child.HookFailure
		}
		if child.Sandbox != "" {
			result.Sandbox, result.MaxGrants = child.Sandbox, child.MaxGrants
		}
	}
	return result, failed
}
