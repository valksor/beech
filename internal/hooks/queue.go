package hooks

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sync"
	"syscall"
	"time"

	"github.com/valksor/beech/internal/catalog"
	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/launch"
	"github.com/valksor/beech/internal/scope"
	"github.com/valksor/beech/internal/selfupdate"
	"github.com/valksor/beech/internal/session"
	"github.com/valksor/beech/internal/store"
)

// WorkerCommand is the argument of Beech that runs the hooks of one queue.
const WorkerCommand = "hook-worker"

// WorkerBundleLock tells the worker that it also inherited a bundle lock.
const WorkerBundleLock = "--bundle-lock"

const (
	// queueLimit is how many hooks of one package and session can wait.
	queueLimit = 32
	// workerDescriptor is the lock that a worker gets, which is the first one after the standard streams.
	workerDescriptor = 3
	// watchEvery is how often a worker looks whether the running hook is still on.
	watchEvery = time.Second
)

// queued is one async hook that waits, with what the worker needs to start it later.
type queued struct {
	Client  string `json:"client"`
	Package string `json:"package"`
	Name    string `json:"name"`
	// Digest is that of the declaration, so that another one of the same name does not run in its place.
	Digest  string `json:"digest"`
	Event   string `json:"event"`
	Session string `json:"session,omitzero"`
	// Host is the folder of the session of a host, and HostID the ID that the host gave.
	Host   string `json:"host,omitzero"`
	HostID string `json:"host_id,omitzero"`
	// Maximum is that of the session, so that the sandbox also holds when the session cannot be read later.
	Maximum *config.Grant `json:"max_grants,omitzero"`
	// Project and Directory are the two directories of the event.
	Project   string `json:"project"`
	Directory string `json:"directory"`
	// Profile is that of the caller, and OwnProjectHooks that the client runs those of the project itself.
	Profile         string    `json:"profile,omitzero"`
	OwnProjectHooks bool      `json:"own_project_hooks,omitzero"`
	Input           []byte    `json:"input"`
	Env             []string  `json:"env"`
	Time            time.Time `json:"time"`
}

// apart splits off the async hooks, which run after the answer and have no effect on it.
func apart(jobs []job) (now, later []job) {
	for _, j := range jobs {
		if j.hook.Async {
			later = append(later, j)
		} else {
			now = append(now, j)
		}
	}
	return now, later
}

// enqueue puts the async hooks into their queues. It returns those that will not run, with what a person should
// know.
func (r *runner) enqueue(jobs []job) []job {
	var failed []job
	for _, j := range jobs {
		err := r.add(j)
		if err == nil {
			r.worked(j.hook)
			continue
		}
		h := j.hook
		j.answer = answer{
			person:  []string{fmt.Sprintf("Beech: the hook %s of %s did not run: %s", h.Name, h.Package, err)},
			failure: &Failure{h.Package, h.Name, err.Error()},
		}
		r.lastFailure = j.answer.failure
		failed = append(failed, j)
	}
	return failed
}

func (r *runner) add(j job) error {
	input, err := r.input(j)
	if err != nil {
		return err
	}
	h := j.hook
	data, err := json.Marshal(queued{
		Client: r.request.Client, Package: h.Package, Name: h.Name, Digest: h.Digest, Event: r.event.name,
		Session: r.event.session, Project: r.projectDir, Directory: r.event.directory, Input: input,
		Env: launch.Kept(r.request.Env), Time: time.Now().UTC(),
		Host: r.project.Session.Folder, HostID: r.project.Session.ID, Maximum: r.project.Session.Maximum,
		Profile: r.request.Caller.Profile, OwnProjectHooks: r.ownProjectHooks,
	}, json.Deterministic(true), lenient)
	if err != nil {
		return fmt.Errorf("encode the entry of the queue: %w", err)
	}
	home, err := store.Open()
	if err != nil {
		return err
	}
	owner := h.Package
	if h.project {
		owner = r.project.Directory
	}
	queue := home.Queue(owner + "\x00" + r.event.session)
	worker, full, err := queue.Add(r.ending, data, queueLimit)
	if worker != nil {
		err = errors.Join(err, startWorker(queue.Folder(), worker, selfupdate.HeldLock(r.ending)))
	}
	if err != nil {
		return fmt.Errorf("it cannot be queued: %w", err)
	}
	if full {
		return fmt.Errorf("%d hooks of its package already wait", queueLimit)
	}
	return nil
}

// startWorker starts the worker of a queue apart from this process, its terminal and its pipes, and gives it the lock.
func startWorker(folder string, lock, bundle *os.File) (err error) {
	defer func() { err = errors.Join(err, lock.Close()) }()
	program, err := os.Executable()
	if err != nil {
		return fmt.Errorf("find the Beech program: %w", err)
	}
	worker := exec.Command(program, WorkerCommand, folder)
	worker.Dir = string(filepath.Separator)
	worker.ExtraFiles = []*os.File{lock}
	if bundle != nil {
		worker.Args = append(worker.Args, WorkerBundleLock)
		worker.ExtraFiles = append(worker.ExtraFiles, bundle)
	}
	worker.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := worker.Start(); err != nil {
		return fmt.Errorf("start the worker: %w", err)
	}
	// reason: the worker reports to nobody, and a long-lived caller must not keep it as an ended process
	go func() { _ = worker.Wait() }()
	return nil
}

// Work runs the hooks of one queue, one after the other, until it is empty or ctx ends.
func Work(ctx context.Context, folder string, bundleLock bool) (err error) {
	if bundleLock {
		bundle, err := selfupdate.InheritLock(workerDescriptor + 1)
		if err != nil {
			return err
		}
		defer func() { err = errors.Join(err, bundle.Close()) }()
	}
	home, err := store.Open()
	if err != nil {
		return err
	}
	queue, err := home.QueueAt(folder)
	if err != nil {
		return err
	}
	lock, err := queue.Inherited(workerDescriptor)
	if err != nil {
		return err
	}
	for ctx.Err() == nil {
		data, ok, err := queue.Take(ctx, lock)
		if err != nil || !ok {
			return err
		}
		var entry queued
		// reason: an entry that cannot be read is gone already, and nobody can be told
		if json.Unmarshal(data, &entry, lenient) == nil {
			entry.run(ctx, home.Dir())
		}
	}
	return nil
}

// find resolves the rules of now, and returns the hook of the entry if it is still on.
func (q queued) find(ctx context.Context) (*runner, *found) {
	// Roles do not filter hooks, so the entry keeps none.
	r := &runner{
		request: Request{
			Client: q.Client, Env: q.Env, Caller: catalog.Caller{Dir: q.Project, Role: scope.DefaultRole, Profile: q.Profile},
		},
		event:  event{name: q.Event, session: q.Session, directory: q.Directory},
		ending: ctx, projectDir: q.Project, ownProjectHooks: q.OwnProjectHooks,
	}
	if q.Host != "" || q.Maximum != nil {
		later := session.Later(q.Host, q.HostID)
		later.Maximum = q.Maximum
		r.request.Caller.Session = func() catalog.Session { return later }
	}
	r.find()
	// Not loaded: that was so when the event came, and the end of the session or its one run has taken the mark away.
	i := slices.IndexFunc(r.hooks, func(h *found) bool {
		return h.Package == q.Package && h.Name == q.Name && h.Digest == q.Digest && h.Async &&
			h.on(r.event) && r.allowed(h)
	})
	if i < 0 {
		return r, nil
	}
	return r, r.hooks[i]
}

// run starts the hook of the entry and waits for it. Its output and its result have no use.
func (q queued) run(ctx context.Context, home string) {
	// A fault in one entry must not leave the others without a worker.
	defer func() { _ = recover() }()
	before := stamps(home)
	r, h := q.find(ctx)
	if h == nil {
		return
	}
	ending, end := context.WithCancel(ctx)
	var watch sync.WaitGroup
	defer watch.Wait()
	defer end()
	command, directory, err := r.prepare(ending, h)
	if err != nil {
		return
	}
	watch.Go(func() { q.watch(ending, end, home, before) })
	limited, cancel := context.WithTimeout(ending, timeout(q.Event, h.Timeout))
	defer cancel()
	started := time.Now()
	out, err := launch.RunHook(limited, ending, command, directory, string(q.Input))
	outcome := store.ActivityResult(err)
	if out != nil && out.ExitCode != 0 {
		outcome = store.ActivityFailed
	}
	store.RecordActivityAt(home, store.HookActivity, outcome, started)
}

// watch ends the running hook when a change of the configuration turns it off.
func (q queued) watch(ctx context.Context, end context.CancelFunc, home, before string) {
	defer func() { _ = recover() }()
	tick := time.NewTicker(watchEvery)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		now := stamps(home)
		if now == before {
			continue
		}
		before = now
		if _, h := q.find(ctx); h == nil {
			end()
			return
		}
	}
}

// stamps say when the two files of the configuration changed.
func stamps(home string) string {
	var result string
	for _, name := range []string{"config.json", "state.json"} {
		if info, err := os.Stat(filepath.Join(home, name)); err == nil {
			result += fmt.Sprintf("%s %d %d;", name, info.ModTime().UnixNano(), info.Size())
		}
	}
	return result
}
