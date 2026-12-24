package store

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/valksor/beech/internal/pkgformat"
)

const (
	maxPublicName = 40
	hashLength    = 8
	// serverMark stands between the package and the declared name in the reference of a server.
	serverMark = "/server/"
	// ownMark starts the reference of a server that a person added.
	ownMark = "server/"
)

var (
	publicForm    = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)
	ownForm       = regexp.MustCompile(`^[A-Za-z0-9-]([A-Za-z0-9_-]*[A-Za-z0-9-])?$`)
	outsidePublic = regexp.MustCompile(`[^A-Za-z0-9-]+`)
)

// ServerName is the server that a public name stands for.
type ServerName struct {
	// Server is "<package>@<marketplace>/server/<declared name>", or "server/<name>" for one that a person added.
	Server string `json:"server"`
	// Source is empty for a server that a person added.
	Source string `json:"source"`
}

// ServerRef is the reference of a server.
func ServerRef(pkg, market, name string) string { return pkg + "@" + market + serverMark + name }

// OwnRef is the reference of a server that a person added.
func OwnRef(name string) string { return ownMark + name }

// CheckOwnName refuses a name that a server which a person adds cannot have. The name is its public name.
func CheckOwnName(name string) error { return checkGivenName("server", name) }

// CheckProgramName refuses a name that a program which a person declares cannot have. Its tool is "program_<name>",
// so without "__" no tool of a server can have that name.
func CheckProgramName(name string) error { return checkGivenName("program", name) }

func checkGivenName(what, name string) error {
	if len(name) > maxPublicName || !ownForm.MatchString(name) || strings.Contains(name, "__") {
		return fmt.Errorf("%q cannot be the name of a %s: use letters, digits, '_' and '-', at most %d characters, "+
			"no \"__\", and no '_' at the start or the end", name, what, maxPublicName)
	}
	return nil
}

// NameTaken says which other server has or had the name of one that a person adds, without regard to letter case.
func NameTaken(kept map[string]ServerName, name string) error {
	for _, other := range slices.Sorted(maps.Keys(kept)) {
		server := kept[other]
		if strings.EqualFold(other, name) && (other != name || server != (ServerName{Server: OwnRef(name)})) {
			return fmt.Errorf("the name %q is taken: %q is the name of %s", name, other, server.Server)
		}
	}
	return nil
}

// ServersOf lists the servers of one marketplace in its order. source is its address.
func ServersOf(market, source string, content pkgformat.Marketplace) []ServerName {
	var result []ServerName
	for _, pkg := range content.Packages {
		if pkg.Unavailable != "" {
			continue
		}
		for _, component := range pkg.Components {
			if component.Kind == pkgformat.KindServer {
				result = append(result, ServerName{ServerRef(pkg.Name, market, component.Name), source})
			}
		}
	}
	return result
}

// NameServers keeps a kept name, so that no other server ever takes it, also not with other letter case.
func NameServers(kept map[string]ServerName, servers []ServerName) map[ServerName]string {
	taken, names := map[string]bool{}, map[ServerName]string{}
	for name, server := range kept {
		taken[strings.ToLower(name)], names[server] = true, name
	}
	for _, server := range servers {
		if _, ok := names[server]; ok {
			continue
		}
		name := freeName(server.Server, taken)
		kept[name], taken[strings.ToLower(name)], names[server] = server, true, name
	}
	return names
}

func freeName(ref string, taken map[string]bool) string {
	key, declared, _ := strings.Cut(ref, serverMark)
	pkg, market, _ := strings.Cut(key, "@")
	full := pkg + "_" + market + "_" + declared
	for i, text := 0, []string{declared, pkg + "_" + declared, full}; ; i++ {
		next := ""
		if i < len(text) {
			next = publicName(text[i])
		} else {
			next = publicName(full + "_" + strconv.Itoa(i-len(text)+2))
		}
		if !taken[strings.ToLower(next)] {
			return next
		}
	}
}

// publicName has only characters that the name of a tool can have.
func publicName(text string) string {
	// "_" is outside the kept ones, so that several of them become one.
	text = strings.Trim(outsidePublic.ReplaceAllString(text, "_"), "_")
	switch {
	case text == "":
		return "server"
	case len(text) <= maxPublicName:
		return text
	}
	sum := sha256.Sum256([]byte(text))
	return text[:maxPublicName-hashLength] + hex.EncodeToString(sum[:])[:hashLength]
}

// checkNames refuses what would give one server two names, or one name two servers.
func checkNames(names map[string]ServerName) error {
	seen, servers := map[string]bool{}, map[ServerName]bool{}
	for _, name := range slices.Sorted(maps.Keys(names)) {
		server := names[name]
		own := CheckOwnName(name) == nil && server == ServerName{Server: OwnRef(name)}
		packaged := strings.Contains(server.Server, serverMark) && server.Source != ""
		if !publicForm.MatchString(name) || len(name) > maxPublicName || seen[strings.ToLower(name)] ||
			!own && !packaged || servers[server] {
			return fmt.Errorf("%q: not a valid or unique server name", "servers."+name)
		}
		seen[strings.ToLower(name)], servers[server] = true, true
	}
	return nil
}

// keepNames names the installed servers first, so that a name that was only in memory does not move.
func (s Store) keepNames(current *state, market string, activated Snapshot) {
	s.nameInstalled(current)
	NameServers(current.Servers, ServersOf(market, activated.Source, activated.Marketplace))
}

func (s Store) nameInstalled(current *state) {
	if current.Servers == nil {
		current.Servers = map[string]ServerName{}
	}
	var installed []ServerName
	for _, name := range slices.Sorted(maps.Keys(current.Marketplaces)) {
		source := current.Marketplaces[name]
		// reason: a snapshot that cannot be read gives no server, and each reader says why
		if snapshot, err := s.Snapshot(name, source); err == nil {
			installed = append(installed, ServersOf(name, source.Address, snapshot.Marketplace)...)
		}
	}
	NameServers(current.Servers, installed)
}

// CheckOwnServer refuses the name that another server has or had, before a person is asked.
func (s Store) CheckOwnServer(name string) error {
	if err := CheckOwnName(name); err != nil {
		return err
	}
	current, err := s.state()
	if err != nil {
		return err
	}
	s.nameInstalled(&current)
	return NameTaken(current.Servers, name)
}

// ReserveName keeps the name of a server that a person adds, so that no package gets it later.
func (s Store) ReserveName(ctx context.Context, name string) (err error) {
	if err := CheckOwnName(name); err != nil {
		return err
	}
	unlock, err := s.Lock(ctx)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, unlock()) }()

	current, err := s.state()
	if err != nil {
		return err
	}
	s.nameInstalled(&current)
	if err := NameTaken(current.Servers, name); err != nil {
		return err
	}
	current.Servers[name] = ServerName{Server: OwnRef(name)}
	return WriteJSON(s.stateFile(), current)
}
