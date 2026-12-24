package session

import (
	"errors"

	"github.com/valksor/beech/internal/config"
)

// Required is the "sandbox" of a session whose programs must all be confined.
const Required = "required"

// Maximum is the largest grant that the host accepts, or nil when the session does not require the sandbox.
func (s Session) Maximum() *config.Grant {
	if s.Sandbox == "" {
		return nil
	}
	return &s.MaxGrants
}

// unreadable is the maximum of a session that gave this error. It can be one that requires the sandbox, and then
// nothing extra counts.
func unreadable(err error) *config.Grant {
	if errors.Is(err, ErrUnknown) {
		return nil
	}
	return &config.Grant{}
}

// refusedMaximum is the maximum of a caller whose values give no session: nothing, if one of them can require the
// sandbox.
func refusedMaximum(values ...*string) *config.Grant {
	if anyFits(func(s Session) bool { return s.Sandbox != "" }, values...) {
		return &config.Grant{}
	}
	return nil
}
