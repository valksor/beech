package host

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/valksor/beech/internal/hooks"
	"github.com/valksor/beech/internal/secrets"
	"github.com/valksor/beech/internal/session"
	"github.com/valksor/beech/internal/store"
)

// watchStep is how often Beech looks for changes. A test shortens it.
var watchStep = time.Second

// watchedFiles are the files of the home folder whose change can change what a session gets, or a login.
var watchedFiles = []string{"config.json", "state.json", "credentials.json"}

// followed is what the host of a session was last told.
type followed struct {
	handle string
	refs   []string
	send   hooks.Send
}

// sessionChange is what became of one session since the host last heard of it.
type sessionChange struct {
	Handle           string     `json:"handle"`
	Added            []string   `json:"added"`
	Removed          []string   `json:"removed"`
	LoadedAndRemoved []string   `json:"loaded_and_removed"`
	Send             hooks.Send `json:"send"`
}

// loginChange is one login that came, or that ended.
type loginChange struct {
	Server string `json:"server"`
	Ended  bool   `json:"ended"`
}

// news are what "changed" tells.
type news struct {
	Sessions []sessionChange `json:"sessions,omitzero"`
	Logins   []loginChange   `json:"logins,omitzero"`
}

// watch sends "changed" until the connection ends. The logins of its start are no news.
func (c *connection) watch() {
	ticker := time.NewTicker(watchStep)
	defer ticker.Stop()
	c.noticing.Lock()
	if home, err := store.Open(); err == nil { // reason: the requests report the same problem
		c.stamp, c.logins = c.stampOf(home), logins(home)
	}
	c.noticing.Unlock()
	for {
		select {
		case <-c.life.Done():
			return
		case <-ticker.C:
			c.noticing.Lock()
			c.look()
			c.noticing.Unlock()
		}
	}
}

// look tells the host what changed, if a file did. The caller holds c.noticing.
func (c *connection) look() {
	home, err := store.Open()
	if err != nil {
		return // reason: the next look tries again, and the requests report the problem
	}
	stamp := c.stampOf(home)
	if stamp == c.stamp {
		return
	}
	c.stamp = stamp
	var told news
	for _, folder := range slices.Sorted(maps.Keys(c.followed)) {
		was := c.followed[folder]
		refs, send := standing(home, folder)
		change := sessionChange{
			Handle: was.handle, Added: without(refs, was.refs), Removed: without(was.refs, refs), Send: send,
		}
		if len(change.Added) == 0 && len(change.Removed) == 0 &&
			slices.Equal(send.Events, was.send.Events) && slices.Equal(send.Tools, was.send.Tools) {
			continue
		}
		// reason: without the record, Beech cannot say which of them the session loaded
		loaded, _ := session.Loaded(folder)
		change.LoadedAndRemoved = slices.DeleteFunc(slices.Clone(change.Removed), func(ref string) bool {
			return !slices.Contains(loaded, ref)
		})
		was.refs, was.send = refs, send
		told.Sessions = append(told.Sessions, change)
	}
	now := logins(home)
	for _, server := range slices.Sorted(maps.Keys(now)) {
		if was, had := c.logins[server]; !had && !now[server].ended || had && was != now[server] {
			told.Logins = append(told.Logins, loginChange{server, now[server].ended})
		}
	}
	for _, server := range slices.Sorted(maps.Keys(c.logins)) {
		if _, has := now[server]; !has {
			told.Logins = append(told.Logins, loginChange{server, true})
		}
	}
	c.logins = now
	if len(told.Sessions) > 0 || len(told.Logins) > 0 {
		c.notify("changed", told)
	}
}

// without are the values of all that are not in taken.
func without(all, taken []string) []string {
	return slices.DeleteFunc(append([]string{}, all...), func(v string) bool { return slices.Contains(taken, v) })
}

// standing is what the session in the folder gives now, and what its host must send. One that is over gives nothing.
func standing(home store.Store, folder string) ([]string, hooks.Send) {
	nothing := hooks.Send{Events: []string{}, Tools: []string{}}
	content, err := session.Load(folder)
	if err == nil {
		err = content.Over(folder)
	}
	if err == nil {
		content, err = session.Inherit(home, content)
	}
	if err != nil {
		return []string{}, nothing
	}
	view := viewOf(content, content.Off)
	send, _, _ := reach(home, content, view)
	return refs(view), send
}

// follow keeps what the host now knows of a session, so that only later changes are news. The caller holds
// c.noticing.
func (c *connection) follow(home store.Store, handle, folder string) {
	refs, send := standing(home, folder)
	c.followed[folder] = &followed{handle, refs, send}
}

// stampOf changes when a file that counts for a followed session or for the logins changes.
func (c *connection) stampOf(home store.Store) string {
	var files []string
	for _, name := range watchedFiles {
		files = append(files, filepath.Join(home.Dir(), name))
	}
	for _, folder := range slices.Sorted(maps.Keys(c.followed)) {
		// The end of a parent changes what a child gets.
		for range 1 + maxChain {
			files = append(files, filepath.Join(folder, store.SessionFile))
			content, err := session.Load(folder)
			if err != nil || content.Parent == "" {
				break
			}
			folder = home.SessionDir(content.Parent)
		}
	}
	var stamp strings.Builder
	for _, file := range files {
		if info, err := os.Stat(file); err == nil {
			fmt.Fprintf(&stamp, "%s %d %d\n", file, info.Size(), info.ModTime().UnixNano())
		}
	}
	return stamp.String()
}

// maxChain is more than the parents that a session can have.
const maxChain = 32

type loginState struct {
	set   time.Time
	ended bool
}

// logins are the stored logins by the name of their server. It reads no value and needs no key.
func logins(home store.Store) map[string]loginState {
	// reason: a file that cannot be read has no logins to tell of, and "status" reports it
	entries, _ := secrets.Open(home, "").Entries()
	result := map[string]loginState{}
	for _, e := range entries {
		if e.Login {
			result[loginName(e.Binding)] = loginState{e.Set, e.Expired()}
		}
	}
	return result
}

// loginName is how "login" and "beech server login" take the server of a login.
func loginName(of secrets.Binding) string {
	if of.Own() {
		return of.Server
	}
	return of.Package + ":" + of.Server
}
