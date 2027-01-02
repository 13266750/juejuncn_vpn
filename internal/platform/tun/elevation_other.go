//go:build !windows

package tun

import (
	"context"
	"errors"
)

func (Native) inspect(context.Context, Target) Snapshot { return Snapshot{} }

func probeTraffic(context.Context, Snapshot) TrafficProof { return TrafficProof{} }

func (Native) RemoveOwned(context.Context, Target, Snapshot) error { return errors.ErrUnsupported }
