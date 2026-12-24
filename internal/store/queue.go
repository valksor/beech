package store

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"syscall"
)

// The folder of the queues has one lock for adding and taking. Each queue has the lock that its worker holds.
const (
	queuesFolder = "queue"
	queuesLock   = "lock"
	workerLock   = "worker"
)

// Queue is the folder of the hooks that wait to run for one package and session.
type Queue struct{ dir string }

func (s Store) queues() string { return filepath.Join(s.dir, queuesFolder) }

// Queue is that of the key. It makes nothing.
func (s Store) Queue(key string) Queue {
	sum := sha256.Sum256([]byte(key))
	return Queue{filepath.Join(s.queues(), hex.EncodeToString(sum[:16]))}
}

// QueueAt is the queue in the folder, which must be directly below that of the queues.
func (s Store) QueueAt(folder string) (Queue, error) {
	if name := filepath.Base(folder); !idForm.MatchString(name) || folder != filepath.Join(s.queues(), name) {
		return Queue{}, fmt.Errorf("%q is not a queue of %s", folder, s.queues())
	}
	return Queue{folder}, nil
}

// Folder is where the queue is.
func (q Queue) Folder() string { return q.dir }

func lockQueues(ctx context.Context, queues string) (func() error, error) {
	if err := os.MkdirAll(queues, 0o700); err != nil {
		return nil, fmt.Errorf("make %s: %w", queues, err)
	}
	return Flock(ctx, filepath.Join(queues, queuesLock))
}

// Add puts the entry at the end of the queue, unless limit entries wait already. worker is set when no worker lives:
// the caller starts one and gives it this lock.
func (q Queue) Add(ctx context.Context, data []byte, limit int) (worker *os.File, full bool, err error) {
	unlock, err := lockQueues(ctx, filepath.Dir(q.dir))
	if err != nil {
		return nil, false, err
	}
	defer func() { err = errors.Join(err, unlock()) }()
	if err := os.MkdirAll(q.dir, 0o700); err != nil {
		return nil, false, fmt.Errorf("make %s: %w", q.dir, err)
	}
	waiting, err := q.waiting()
	if err != nil {
		return nil, false, err
	}
	if full = len(waiting) >= limit; !full {
		var next uint64 = 1
		if len(waiting) > 0 {
			next = waiting[len(waiting)-1] + 1
		}
		if err := WriteFile(q.entry(next), data); err != nil {
			return nil, false, err
		}
	}
	// Also for a full queue, because its worker can have been killed.
	worker, err = q.claim()
	return worker, full, err
}

func (q Queue) entry(number uint64) string { return filepath.Join(q.dir, fmt.Sprintf("%020d", number)) }

// waiting are the numbers of the entries, the first one first.
func (q Queue) waiting() ([]uint64, error) {
	entries, err := os.ReadDir(q.dir)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", q.dir, err)
	}
	var result []uint64
	for _, entry := range entries {
		// The lock and a file that is being written have other names.
		if number, err := strconv.ParseUint(entry.Name(), 10, 64); err == nil {
			result = append(result, number)
		}
	}
	slices.Sort(result)
	return result, nil
}

// claim takes the lock of the worker, or returns nil while a worker holds it.
func (q Queue) claim() (*os.File, error) {
	file, err := os.OpenFile(filepath.Join(q.dir, workerLock), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open the lock of the worker: %w", err)
	}
	switch err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); {
	case errors.Is(err, syscall.EWOULDBLOCK):
		return nil, file.Close()
	case err != nil:
		return nil, errors.Join(fmt.Errorf("lock %s: %w", file.Name(), err), file.Close())
	}
	return file, nil
}

// Inherited is the lock that the starter of a worker gave it as the descriptor. A program that the worker starts
// does not get it, or a process that stays would hold the queue.
func (q Queue) Inherited(descriptor int) (*os.File, error) {
	refused := fmt.Errorf("only beech hook starts the worker of %s", q.dir)
	var given, wanted syscall.Stat_t
	if syscall.Fstat(descriptor, &given) != nil || syscall.Stat(filepath.Join(q.dir, workerLock), &wanted) != nil ||
		given.Dev != wanted.Dev || given.Ino != wanted.Ino {
		return nil, refused
	}
	syscall.CloseOnExec(descriptor)
	if err := syscall.Flock(descriptor, syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return nil, refused
	}
	return os.NewFile(uintptr(descriptor), workerLock), nil
}

// Take removes the first entry and returns it, so that it cannot run twice. Without one, it removes the queue, gives
// the lock of the worker back and returns false.
func (q Queue) Take(ctx context.Context, worker *os.File) (data []byte, ok bool, err error) {
	unlock, err := lockQueues(ctx, filepath.Dir(q.dir))
	if err != nil {
		return nil, false, err
	}
	defer func() { err = errors.Join(err, unlock()) }()
	waiting, err := q.waiting()
	if err != nil {
		return nil, false, err
	}
	// The lock goes back while no entry can be added, so none is left without a worker.
	if len(waiting) == 0 {
		return nil, false, errors.Join(removeAll(q.dir), worker.Close())
	}
	path := q.entry(waiting[0])
	data, readErr := os.ReadFile(path)
	if err := os.Remove(path); err != nil {
		return nil, false, fmt.Errorf("remove the entry: %w", err)
	}
	if readErr != nil {
		return nil, false, fmt.Errorf("read the entry: %w", readErr)
	}
	return data, true, nil
}

// cleanQueues removes the queues that no worker serves and that nothing was added to for a day.
func (s Store) cleanQueues(ctx context.Context) (err error) {
	names, err := folders(s.queues())
	if err != nil || len(names) == 0 {
		return err
	}
	unlock, err := lockQueues(ctx, s.queues())
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, unlock()) }()
	var failed []error
	for _, name := range names {
		q := Queue{filepath.Join(s.queues(), name)}
		info, err := os.Stat(q.dir)
		switch {
		case errors.Is(err, fs.ErrNotExist) || !idForm.MatchString(name): // reason: its worker has just removed it
		case err != nil:
			failed = append(failed, err)
		case now().Sub(info.ModTime()) >= keepFetch:
			worker, err := q.claim()
			failed = append(failed, err)
			if worker != nil {
				failed = append(failed, removeAll(q.dir), worker.Close())
			}
		}
	}
	return errors.Join(failed...)
}
