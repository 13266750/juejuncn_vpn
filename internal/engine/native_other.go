//go:build !windows

package engine

import "context"

// Desktop execution outside Windows is outside the M1 capability table.
func (native) launch(context.Context, command) (process, Code) { return nil, Unsupported }
func (native) reserve(context.Context, []Listener) Problem     { return problem(Unsupported) }
func (native) sockets(context.Context) ([]socket, Code)        { return nil, Unsupported }
