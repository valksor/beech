package session

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/valksor/beech/internal/catalog"
	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/scope"
	"github.com/valksor/beech/internal/store"
	"github.com/valksor/beech/internal/testrepo"
)

// garden installs a package with one skill, turned on in a project that is a Git repository.
func garden(t *testing.T) (home store.Store, project string) {
	t.Helper()
	beech := testrepo.Isolate(t)
	project = testrepo.Dir(t)
	testrepo.Write(t, project, map[string]string{"beds/note": "x"})
	testrepo.Commit(t, project)
	home, err := store.Open()
	if err != nil {
		t.Fatal(err)
	}
	found, err := home.Prepare(context.Background(), testrepo.New(t, testrepo.Market("garden")), "")
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(home.Activate(context.Background(), found), found.Close()); err != nil {
		t.Fatal(err)
	}
	testrepo.Write(t, beech, map[string]string{"config.json": `{"version":1,
		"rules":[{"name":"beds","directory":"` + project + `","packages":["a@garden"]}],
		"roles":{"sowing":{"packages":["a@garden"]},"idle":{}}}`})
	return home, project
}

func made(t *testing.T, home store.Store, content Session) (handle, key, folder string) {
	t.Helper()
	handle, key, folder, err := New(home, content)
	if err != nil {
		t.Fatal(err)
	}
	return handle, key, folder
}

// offered is the number of items that a caller in dir gets with the flag and the environment value, and the problems.
func offered(dir string, role, flag, env *string) (int, string) {
	caller := catalog.Caller{Dir: dir}
	caller.Role, caller.RoleErr = scope.Role(role, nil)
	caller.RoleGiven = role != nil
	view := catalog.Resolve(Bind(caller, flag, env))
	count := 0
	for _, item := range view.Items {
		if item.Offered() {
			count++
		}
	}
	return count, strings.Join(view.Problems, "; ")
}

func text(value string) *string { return &value }

// at sets the clock of this package.
func at(t *testing.T, moment time.Time) {
	t.Helper()
	now = func() time.Time { return moment }
	t.Cleanup(func() { now = time.Now })
}

func TestStoredWithoutSecrets(t *testing.T) {
	home, project := garden(t)
	handle, key, folder := made(t, home, Session{Directory: project})
	if !strings.HasPrefix(handle, "bs_") || len(handle) != 29 || !strings.HasPrefix(key, "bk_") || len(key) != 29 {
		t.Errorf("forms: %d %d", len(handle), len(key))
	}
	Used(folder)
	for file, mode := range map[string]os.FileMode{folder: 0o700, filepath.Join(folder, store.SessionFile): 0o600} {
		info, err := os.Stat(file)
		if err != nil || info.Mode().Perm() != mode {
			t.Errorf("%s: %v %v", file, info.Mode(), err)
		}
	}
	content := testrepo.Read(t, filepath.Join(folder, store.SessionFile))
	if strings.Contains(content+folder, handle[3:]) || strings.Contains(content+folder, key[3:]) {
		t.Errorf("the handle or the key is stored: %s", content)
	}
	found, err := Load(folder)
	if err != nil || !found.HasKey(key) || found.HasKey("") || found.HasKey(handle) {
		t.Errorf("key: %v", err)
	}
	_, other, _ := made(t, home, Session{Directory: project})
	if found.HasKey(other) {
		t.Error("the key of another session fits")
	}
}

func TestWhichSession(t *testing.T) {
	home, project := garden(t)
	plain, _, _ := made(t, home, Session{Directory: project})
	sowing, _, _ := made(t, home, Session{Directory: project, Role: "sowing"})
	idle, _, _ := made(t, home, Session{Directory: project, Role: "idle"})
	for name, test := range map[string]struct {
		role, flag, env *string
		items           int
		problem         string
	}{
		"no session":                    {items: 1},
		"none":                          {env: text(None), items: 1},
		"none twice":                    {flag: text(None), env: text(None), items: 1},
		"empty environment":             {env: text(""), problem: "the session handle is empty"},
		"empty flag":                    {flag: text(""), env: text(plain), problem: "the session handle is empty"},
		"two values":                    {flag: text(plain), env: text(sowing), problem: "differ: use one value"},
		"none and a handle":             {flag: text(None), env: text(plain), problem: "differ: use one value"},
		"unknown":                       {env: text("bs_no"), problem: "no session has this handle"},
		"the flag":                      {flag: text(plain), items: 1},
		"both the same":                 {flag: text(plain), env: text(plain), items: 1},
		"the role of the session":       {env: text(idle)},
		"the same role":                 {role: text("sowing"), env: text(sowing), items: 1},
		"another role":                  {role: text("sowing"), env: text(idle), problem: "use one value"},
		"a role of the client":          {role: text("idle"), env: text(plain)},
		"a session with a default role": {role: text("default"), env: text(sowing), problem: "use one value"},
	} {
		items, problem := offered(project, test.role, test.flag, test.env)
		if items != test.items || (test.problem == "") != (problem == "") || !strings.Contains(problem, test.problem) {
			t.Errorf("%s: %d items, %q", name, items, problem)
		}
		for _, handle := range []string{plain, sowing, idle} {
			if strings.Contains(problem, handle) {
				t.Errorf("%s: the handle is in %q", name, problem)
			}
		}
	}
}

func TestWhereAHandleWorks(t *testing.T) {
	home, project := garden(t)
	tree := filepath.Join(testrepo.Dir(t), "tree")
	testrepo.Git(t, project, "", "worktree", "add", "--quiet", tree)
	handle, _, _ := made(t, home, Session{Directory: project, ID: "spring"})
	for _, dir := range []string{project, filepath.Join(project, "beds"), tree, filepath.Join(tree, "beds")} {
		if items, problem := offered(dir, nil, nil, text(handle)); items != 1 || problem != "" {
			t.Errorf("%s: %d items, %q", dir, items, problem)
		}
	}
	for _, dir := range []string{testrepo.Dir(t), filepath.Dir(project)} {
		items, problem := offered(dir, nil, nil, text(handle))
		if items != 0 || !strings.Contains(problem, "for another directory") {
			t.Errorf("%s: %d items, %q", dir, items, problem)
		}
		if got := Read(handle, dir); got.ID != "" || got.Folder != "" || got.ClientID("own") != "" {
			t.Errorf("%s: %+v", dir, got)
		}
	}
	got := Read(handle, project)
	if got.ID != "spring" || got.ClientID("own") != "spring" || (catalog.Session{}).ClientID("") != "" {
		t.Errorf("%+v", got)
	}
}

func TestEndAndExpiry(t *testing.T) {
	home, project := garden(t)
	start := time.Now()
	at(t, start)
	handle, _, folder := made(t, home, Session{Directory: project, HookFailure: DenyFailures})
	other, _, _ := made(t, home, Session{Directory: project})

	// A use moves the end.
	day := 24 * time.Hour
	at(t, start.Add(20*day))
	if got := Read(handle, project); got.Err != nil || !got.DenyFailures {
		t.Fatalf("%+v", got)
	}
	at(t, start.Add(45*day))
	if got := Read(handle, project); got.Err != nil {
		t.Errorf("used 25 days ago: %v", got.Err)
	}
	if got := Read(other, project); !errors.Is(got.Err, ErrExpired) || got.DenyFailures {
		t.Errorf("never used: %+v", got)
	}
	at(t, start.Add(76*day))
	if got := Read(handle, project); !errors.Is(got.Err, ErrExpired) || !got.DenyFailures {
		t.Errorf("expired: %+v", got)
	}
	if count, err := Open(home); count != 0 || err != nil {
		t.Errorf("open: %d %v", count, err)
	}

	at(t, start.Add(46*day))
	if count, err := Open(home); count != 1 || err != nil {
		t.Errorf("open: %d %v", count, err)
	}
	if err := End(context.Background(), folder); err != nil {
		t.Fatal(err)
	}
	if got := Read(handle, project); !errors.Is(got.Err, ErrEnded) || !got.DenyFailures {
		t.Errorf("ended: %+v", got)
	}
	if items, problem := offered(project, nil, nil, text(handle)); items != 0 || !strings.Contains(problem, "has ended") {
		t.Errorf("%d items, %q", items, problem)
	}
	// Two values that differ give nothing, and keep what one of them is strict about.
	bound := Bind(catalog.Caller{Dir: project, Role: scope.DefaultRole}, text(handle), text(other))
	if got := bound.Session(); got.Err == nil || !got.DenyFailures {
		t.Errorf("%+v", got)
	}
	if got := Later(folder, "spring"); got.ID != "spring" || got.Err != nil {
		t.Errorf("a queued hook: %+v", got)
	}
}

func TestOffOnlyRemoves(t *testing.T) {
	home, project := garden(t)
	full, _, _ := made(t, home, Session{Directory: project})
	less, _, folder := made(t, home, Session{Directory: project, Off: []string{"a@garden/skill/s"}})
	added, _, _ := made(t, home, Session{Directory: project, Role: "idle", Off: []string{"a@garden"}})
	for handle, want := range map[string]int{full: 1, less: 0, added: 0} {
		if items, _ := offered(project, nil, nil, text(handle)); items != want {
			t.Errorf("%d items, want %d", items, want)
		}
	}
	err := Change(context.Background(), folder, func(s *Session) error { s.Off = nil; return nil })
	if items, _ := offered(project, nil, nil, text(less)); err != nil || items != 1 {
		t.Errorf("turned on again: %d %v", items, err)
	}
	failed := errors.New("no")
	err = Change(context.Background(), folder, func(s *Session) error { s.Role = "idle"; return failed })
	if found, _ := Load(folder); !errors.Is(err, failed) || found.Role != "" {
		t.Errorf("a refused change is written: %v %+v", err, found)
	}
	settings, err := config.Load(home.Dir())
	if err != nil || len(settings.Rules) != 1 {
		t.Fatal(err)
	}
}

// A session that requires the sandbox keeps that for a handle that gives no items any more.
func TestMaximumOfAHandle(t *testing.T) {
	home, project := garden(t)
	other := testrepo.Dir(t)
	most := config.Grant{Git: true}
	strict, _, _ := made(t, home, Session{Directory: project, Sandbox: Required, MaxGrants: most})
	ended, _, folder := made(t, home, Session{Directory: project, Sandbox: Required, MaxGrants: most})
	if err := End(context.Background(), folder); err != nil {
		t.Fatal(err)
	}
	plain, _, _ := made(t, home, Session{Directory: project})
	broken, _, spoiled := made(t, home, Session{Directory: project})
	testrepo.Write(t, spoiled, map[string]string{store.SessionFile: "{"})

	const none = "{}"
	given := func(grant *config.Grant) string {
		switch {
		case grant == nil:
			return ""
		case grant.Flags() == "":
			return none
		}
		return grant.Flags()
	}
	for name, test := range map[string]struct {
		dir       string
		flag, env *string
		want      string
	}{
		"no session":                 {},
		"none":                       {env: text(None)},
		"unknown":                    {env: text("bs_no")},
		"not strict":                 {env: text(plain)},
		"strict":                     {env: text(strict), want: "--git"},
		"ended":                      {env: text(ended), want: "--git"},
		"another directory":          {dir: other, env: text(strict), want: "--git"},
		"a file that cannot be read": {env: text(broken), want: none},
		// Values that give no session accept nothing, if one of them can require the sandbox.
		"two values":              {flag: text(plain), env: text(strict), want: none},
		"a handle and none":       {flag: text(strict), env: text(None), want: none},
		"a broken one and none":   {flag: text(broken), env: text(None), want: none},
		"an empty value":          {flag: text(""), env: text(strict), want: none},
		"two that are not strict": {flag: text(plain), env: text(None)},
	} {
		dir := test.dir
		if dir == "" {
			dir = project
		}
		view := catalog.Resolve(Bind(catalog.Caller{Dir: dir, Role: scope.DefaultRole}, test.flag, test.env))
		if got := given(view.Session.Maximum); got != test.want {
			t.Errorf("%s: %q, want %q", name, got, test.want)
		}
	}
}
