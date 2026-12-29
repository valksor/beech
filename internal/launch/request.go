package launch

import (
	"context"
	"fmt"
	"net"

	"github.com/valksor/beech/internal/catalog"
	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/sandbox"
)

// Sender is what a hook gets for which Beech itself sends a request, in place of a program.
type Sender struct {
	// Env has the variables that a command of the same hook would get, and Values only those of rules, stored ones and
	// options. A header gets no others, so nothing of the shell of a person leaves the computer.
	Env, Values []string
	// Decides is as that of a command.
	Decides bool
	// Dial connects. For a confined package it reaches only the network of the grant, and Refused are the other hosts.
	Dial    func(ctx context.Context, network, address string) (net.Conn, error)
	Refused func() []string
}

// PrepareSender is PrepareHook for a hook without a program.
func PrepareSender(ctx context.Context, view catalog.View, client []string, pkg catalog.Package) (Sender, error) {
	values, _, err := packageValues(ctx, view.Home, pkg)
	if err != nil {
		return Sender{}, err
	}
	command, _, _, _, err := forHook(ctx, view, client, pkg)
	if err != nil {
		return Sender{}, err
	}
	result, err := command.sender()
	result.Values = withValues(nil, values)
	return result, err
}

// PrepareProjectSender is PrepareProjectHook for a hook without a program.
func PrepareProjectSender(view catalog.View, client []string) (Sender, error) {
	trusted := trustedPath(client, view.Directory, view.MainDirectory)
	command, _, _, err := environment(view, view.ProjectPackage(), trusted)
	if err != nil {
		return Sender{}, err
	}
	return command.sender()
}

func (c Command) sender() (Sender, error) {
	network := config.Network{All: true}
	if c.limits != nil {
		network = c.limits.Grant.Network
	}
	dial, refused, err := sandbox.Dialer(network)
	if err != nil {
		return Sender{}, fmt.Errorf("read the network of the grant: %w", err)
	}
	return Sender{Env: c.Env, Decides: c.Decides(), Dial: dial, Refused: refused}, nil
}
