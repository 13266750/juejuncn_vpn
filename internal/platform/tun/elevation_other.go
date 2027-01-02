//go:build !windows

package tun

import "context"

func (Native) inspect(context.Context, Target) Snapshot { return Snapshot{} }
