package store

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"time"
)

const historyLimit = 200

type ActivityKind string

const (
	SourceApproval   ActivityKind = "source.approval"
	SourceActivation ActivityKind = "source.activation"
	HookActivity     ActivityKind = "hook"
	UpstreamConnect  ActivityKind = "upstream.connect"
	UpstreamCall     ActivityKind = "upstream.call"
)

type ActivityOutcome string

const (
	ActivityOK       ActivityOutcome = "ok"
	ActivityFailed   ActivityOutcome = "failed"
	ActivityDenied   ActivityOutcome = "denied"
	ActivityDeclined ActivityOutcome = "declined"
	ActivityAsk      ActivityOutcome = "ask"
)

// Activity is a local record of an operation and its outcome. It carries no input or output values.
type Activity struct {
	Time       time.Time       `json:"time"`
	Kind       ActivityKind    `json:"kind"`
	Outcome    ActivityOutcome `json:"outcome"`
	DurationMS int64           `json:"duration_ms"`
}

type ActivityHistory struct {
	Recording bool       `json:"recording"`
	Events    []Activity `json:"events"`
}

type activityFile struct {
	Events []Activity `json:"events"`
}

func ActivityResult(err error) ActivityOutcome {
	if err != nil {
		return ActivityFailed
	}
	return ActivityOK
}

func (s Store) historyPath(name string) string { return filepath.Join(s.dir, "activity", name) }

func (s Store) recording() bool {
	if marker, err := os.Lstat(s.historyPath("enabled")); err == nil {
		return marker.Mode() == 0o600
	}
	return false
}

// History reads the retained activity without changing the store.
func (s Store) History() (ActivityHistory, error) {
	result := ActivityHistory{Recording: s.recording(), Events: []Activity{}}
	file := s.historyPath("history.json")
	info, err := os.Lstat(file)
	if errors.Is(err, fs.ErrNotExist) {
		return result, nil
	}
	var stored activityFile
	if err != nil || !info.Mode().IsRegular() || info.Size() > 128<<10 || ReadJSON(file, &stored) != nil {
		return ActivityHistory{}, errors.New("cannot read the local activity history")
	}
	result.Events = append(result.Events, stored.Events...)
	if len(result.Events) > historyLimit {
		return ActivityHistory{}, errors.New("the local activity history exceeds its record limit")
	}
	for _, event := range result.Events {
		if !validActivity(event.Kind, event.Outcome) {
			return ActivityHistory{}, errors.New("the local activity history has an unknown event")
		}
	}
	return result, nil
}

func validActivity(kind ActivityKind, outcome ActivityOutcome) bool {
	switch kind {
	case SourceApproval, SourceActivation, HookActivity, UpstreamConnect, UpstreamCall:
	default:
		return false
	}
	switch outcome {
	case ActivityOK, ActivityFailed, ActivityDenied, ActivityDeclined, ActivityAsk:
		return true
	default:
		return false
	}
}

func (s Store) changeHistory(ctx context.Context, change func() error) (err error) {
	dir := s.historyPath("")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if info, err := os.Lstat(dir); err != nil || !info.IsDir() || info.Mode().Perm() != 0o700 {
		return errors.New("the activity history directory must be private")
	}
	unlock, err := Flock(ctx, s.historyPath("lock"))
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, unlock()) }()
	return change()
}

// SetRecording changes whether Beech records new events. It retains existing events.
func (s Store) SetRecording(ctx context.Context, enabled bool) error {
	return s.changeHistory(ctx, func() error {
		path := s.historyPath("enabled")
		if enabled {
			return WriteFile(path, nil)
		}
		return removeHistoryFile(path)
	})
}

// ClearHistory drops retained events under the same lock as append.
func (s Store) ClearHistory(ctx context.Context) error {
	return s.changeHistory(ctx, func() error { return removeHistoryFile(s.historyPath("history.json")) })
}

func removeHistoryFile(path string) error {
	if err := os.Remove(path); !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// RecordActivity records an event if the operator enabled history. An activity failure never changes the operation.
func (s Store) RecordActivity(kind ActivityKind, outcome ActivityOutcome, start time.Time) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	s.recordActivity(ctx, kind, outcome, start)
}

func (s Store) recordActivity(ctx context.Context, kind ActivityKind, outcome ActivityOutcome, start time.Time) {
	if s.dir == "" || !validActivity(kind, outcome) || !s.recording() {
		return
	}
	event := Activity{Time: time.Now().UTC(), Kind: kind, Outcome: outcome, DurationMS: max(0, time.Since(start).Milliseconds())}
	_ = s.changeHistory(ctx, func() error {
		report, err := s.History()
		if err != nil || !report.Recording {
			return err
		}
		kept := report.Events[max(0, len(report.Events)-historyLimit+1):]
		return WriteJSON(s.historyPath("history.json"), activityFile{Events: append(kept, event)})
	})
}

// RecordActivityAt records an event in the Beech home already captured by a session or catalog view.
func RecordActivityAt(home string, kind ActivityKind, outcome ActivityOutcome, start time.Time) {
	(Store{dir: home}).RecordActivity(kind, outcome, start)
}

// TryRecordActivityAt skips a contended history lock on a synchronous request path.
func TryRecordActivityAt(home string, kind ActivityKind, outcome ActivityOutcome, start time.Time) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	(Store{dir: home}).recordActivity(ctx, kind, outcome, start)
}
