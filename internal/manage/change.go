// Package manage has each change that a person approves: what they read before the question, and what a yes does.
// The commands of a terminal and the page of Beech use it.
package manage

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"time"

	"github.com/valksor/beech/internal/catalog"
	"github.com/valksor/beech/internal/store"
)

// Lines are text for a person. Each one is a line, and can have text of a package that is not safe for a terminal.
type Lines []string

// line adds one line.
func line(out *Lines, format string, args ...any) { *out = append(*out, fmt.Sprintf(format, args...)) }

// Manager makes changes of one Beech home.
type Manager struct {
	Home store.Store
	// Caller says which rules give values, as for a command in that folder.
	Caller catalog.Caller
}

// Open is the manager of the Beech home.
func Open(caller catalog.Caller) (Manager, error) {
	home, err := store.Open()
	return Manager{Home: home, Caller: caller}, err
}

// The values that a change can need from a person.
const (
	InputValue  = "value"
	InputSecret = "secret"
)

// Preview is all that a person sees of a change before the yes.
type Preview struct {
	// Access is what a change of a marketplace newly lets run or reach. The page shows it first.
	Access Lines `json:"access,omitzero"`
	// Diff is the whole difference of the files of a marketplace.
	Diff  Lines `json:"diff,omitzero"`
	Lines Lines `json:"lines"`
	// Question is what a terminal asks. It is empty when the value of Input is the answer.
	Question string `json:"question,omitzero"`
	// Offer is a second question, which a person can also answer with no.
	Offer string `json:"offer,omitzero"`
	// Input is InputValue or InputSecret when the change needs a value of the person.
	Input string `json:"input,omitzero"`
	// Nothing means that there is nothing to change, and Lines says why.
	Nothing bool `json:"nothing,omitzero"`
}

// Answer is what a person gave with the yes.
type Answer struct {
	Value string
	// Yes answers the offer with yes, or accepts an empty value.
	Yes bool
}

// Report is what a change says after the yes. It can have lines also when the change returns an error.
type Report struct {
	Lines    Lines    `json:"lines"`
	Warnings []string `json:"warnings,omitzero"`
	// After are the lines that come after the warnings.
	After Lines `json:"after,omitzero"`
	// Address is that of a login service, which the person has to open.
	Address string `json:"address,omitzero"`
	// Wait stores the login that the person makes at Address. The caller of Apply has to call it.
	Wait func(context.Context) error `json:"-"`
}

// Change waits for the yes of a person.
type Change struct {
	Preview
	// OnlyValues means that a change of names is done but for the stored values, which a person can leave as they are.
	OnlyValues bool
	// basis is what the change stands on and the preview does not show.
	basis []string
	apply func(context.Context, Answer) (Report, error)
	// again is the same change on the state of now.
	again func(context.Context) (*Change, error)
	close func() error
	// historyHome marks changes that approve a source revision.
	historyHome string
}

// ID is over all that the preview shows, and over what it stands on.
func (c *Change) ID() string {
	data, err := json.Marshal(struct {
		Preview Preview
		Basis   []string
	}{c.Preview, c.basis}, json.Deterministic(true), jsontext.AllowInvalidUTF8(true))
	if err != nil {
		return "" // reason: these types can be encoded, and no ID is that of a change that cannot be applied
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// ErrChanged means that the preview that a person saw is not that of the state any more.
var ErrChanged = errors.New("what you saw is not the state any more, so nothing changed: look at it again")

// Apply makes the change after the yes. Each change checks again, under its lock, what it replaces.
func (c *Change) Apply(ctx context.Context, answer Answer) (_ Report, err error) {
	if c.Nothing {
		return Report{}, errors.New("there is nothing to change")
	}
	started := time.Now()
	defer func() {
		store.RecordActivityAt(c.historyHome, store.SourceApproval, store.ActivityResult(err), started)
	}()
	return c.apply(ctx, answer)
}

// Decline records an explicit refusal of a source review.
func (c *Change) Decline(started time.Time) {
	store.RecordActivityAt(c.historyHome, store.SourceApproval, store.ActivityDeclined, started)
}

// Confirm is Apply for a preview that was shown a while ago: it makes the preview again, and applies only if a person
// would see the same.
func (c *Change) Confirm(ctx context.Context, id string, answer Answer) (Report, error) {
	now, err := c.again(ctx)
	if err != nil {
		return Report{}, fmt.Errorf("%w: %w", ErrChanged, err)
	}
	if id == "" || now.ID() != id {
		return Report{}, ErrChanged
	}
	return now.Apply(ctx, answer)
}

// Close removes what the change holds, such as fetched files.
func (c *Change) Close() error {
	if c.close == nil {
		return nil
	}
	return c.close()
}

// repeatable is a change that look makes from the state of now.
func repeatable(ctx context.Context, look func(context.Context) (*Change, error)) (*Change, error) {
	c, err := look(ctx)
	if err != nil {
		return nil, err
	}
	c.again = func(ctx context.Context) (*Change, error) { return repeatable(ctx, look) }
	return c, nil
}

// holding is repeatable for a change that keeps something open, such as fetched files, which each look shares.
func holding(ctx context.Context, held func() error, look func(context.Context) (*Change, error)) (*Change, error) {
	c, err := repeatable(ctx, look)
	if err != nil {
		return nil, errors.Join(err, held())
	}
	c.close = held
	return c, nil
}
