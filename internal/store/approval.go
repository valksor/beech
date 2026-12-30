package store

import (
	"cmp"
	"crypto/sha256"
	"errors"
	"fmt"
	"regexp"
	"strings"
)

var (
	approvalHash = regexp.MustCompile(`^[0-9a-f]{64}$`)
	generationID = regexp.MustCompile(`^[A-Z2-7]{26,64}$`)
)

// ErrSnapshotApprovalMissing means an older snapshot has no independent approval evidence.
var ErrSnapshotApprovalMissing = errors.New("the active snapshot has no separate approval record")

// snapshotApproval belongs to the source state, independently of the files it verifies.
type snapshotApproval struct {
	Header     string `json:"header"`
	Generation string `json:"generation,omitempty"`
}

func (a snapshotApproval) folder(id string) string { return cmp.Or(a.Generation, id) }

func (a snapshotApproval) valid(id string) bool {
	if a == (snapshotApproval{}) {
		return true
	}
	suffix, numbered := strings.CutPrefix(a.Generation, id+".rev-")
	return id != "" && approvalHash.MatchString(a.Header) &&
		(a.Generation == "" || numbered && generationID.MatchString(suffix))
}

func headerDigest(data []byte) string {
	return fmt.Sprintf("%x", sha256.Sum256(data))
}

func (s Source) swapSnapshots() Source {
	s.Active, s.Previous = s.Previous, s.Active
	s.ActiveApproval, s.PreviousApproval = s.PreviousApproval, s.ActiveApproval
	return s
}

// CheckSnapshot verifies the approved header and installed payload without writing or fetching.
func (s Store) CheckSnapshot(name string, source Source) (Snapshot, error) {
	snapshot, err := s.Snapshot(name, source)
	if err == nil {
		err = checkSnapshotFiles(source, snapshot)
	}
	return snapshot, err
}

func checkSnapshotFiles(source Source, snapshot Snapshot) error {
	if source.ActiveApproval.Header == "" {
		return ErrSnapshotApprovalMissing
	}
	found, err := digest(snapshot.Dir)
	if err != nil {
		return err
	}
	if found != snapshot.Digest {
		return fmt.Errorf("the installed files of snapshot %s differ from the approved files", snapshot.ID)
	}
	return nil
}

// SnapshotFolder is the directory name of the active generation in the marketplace store.
func (s Source) SnapshotFolder() string { return s.ActiveApproval.folder(s.Active) }
