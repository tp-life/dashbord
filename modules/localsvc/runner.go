package localsvc

import (
	"errors"

	"github.com/tp-life/dashbord/modules/hostkit/cmdkit"
)

// Command execution lives in internal/cmdkit (shared with CLI integrations); these aliases keep
// the module's existing names.
type (
	Cmd    = cmdkit.Cmd
	Runner = cmdkit.Runner
)

// ErrSudoRequired is returned when a privileged command could not obtain root.
var ErrSudoRequired = cmdkit.ErrSudoRequired

// ErrUnsupported is returned for actions a provider cannot perform.
var ErrUnsupported = errors.New("该类型的服务不支持此操作")

func newExecRunner(sudoPassword func() string) Runner { return cmdkit.NewExecRunner(sudoPassword) }
