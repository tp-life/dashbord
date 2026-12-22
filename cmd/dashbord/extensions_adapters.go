package main

import (
	"context"
	"errors"
	"io"

	"dashbord/internal/store"

	"github.com/tp-life/dashbord/modules/hostkit/cmdkit"
	"github.com/tp-life/workbench/extensions/connectors"
)

// cmdRunner adapts the flagship command runner (sudo password from 本机服务 · 设置) to the kernel
// connector host; a missing sudo grant keeps the flagship message and matches
// connectors.ErrSudoRequired.
type cmdRunner struct{ r cmdkit.Runner }

func (c cmdRunner) Run(ctx context.Context, cmd connectors.Cmd) ([]byte, error) {
	out, err := c.r.Run(ctx, cmdkit.Cmd{Name: cmd.Name, Args: cmd.Args, Stdin: cmd.Stdin, Sudo: cmd.Sudo})
	return out, sudoErr(err)
}

func (c cmdRunner) Stream(ctx context.Context, cmd connectors.Cmd) (io.ReadCloser, error) {
	rc, err := c.r.Stream(ctx, cmdkit.Cmd{Name: cmd.Name, Args: cmd.Args, Stdin: cmd.Stdin, Sudo: cmd.Sudo})
	return rc, sudoErr(err)
}

func (c cmdRunner) LookPath(name string) bool { return c.r.LookPath(name) }

type sudoRequired struct{ err error }

func (e sudoRequired) Error() string { return e.err.Error() }
func (e sudoRequired) Unwrap() []error {
	return []error{e.err, connectors.ErrSudoRequired}
}

func sudoErr(err error) error {
	if err != nil && errors.Is(err, cmdkit.ErrSudoRequired) {
		return sudoRequired{err}
	}
	return err
}

// connectorStore is the kernel connector store on the flagship database; connector IDs may not
// collide with installed plugins.
func connectorStore(st *store.Store) connectors.Store {
	return connectors.StoreWith(st.Connectors(), func(id string) bool {
		_, err := st.GetPlugin(id)
		return err == nil
	})
}
