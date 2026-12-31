package business

import (
	"context"

	"github.com/13266750/juejuncn_vpn/internal/sidecar"
	throne "github.com/throneproj/Throne-api"
)

func (s *Session) Connect(ctx context.Context, profileID int, restart bool) (sidecar.Node, Issue) {
	if profileID < 0 {
		return sidecar.Node{}, issue(throne.CodeBadRequest)
	}
	return s.connection(ctx, intent{op: "connect", id: profileID, restart: restart})
}

func (s *Session) Disconnect(ctx context.Context) (sidecar.Node, Issue) {
	return s.connection(ctx, intent{op: "disconnect"})
}

func (s *Session) connection(ctx context.Context, key intent) (sidecar.Node, Issue) {
	return write(s, ctx, key, func(ctx context.Context) (sidecar.Node, Issue) {
		before, p := s.Status(ctx)
		if p.Code != "" {
			return before, p
		}
		if transitioning(before) {
			return before, issue(sidecar.Busy)
		}
		start := key.op == "connect"
		if !start && before.State == throne.StateIdle || start && before.Running && before.ProfileID == key.id && !key.restart {
			return before, Issue{}
		}
		_, p = submit(s, ctx, func(ctx context.Context) (*throne.Status, error) {
			if !start {
				return s.api.Disconnect(ctx)
			}
			if key.restart {
				return s.api.Connect(ctx, key.id, throne.Restart())
			}
			return s.api.Connect(ctx, key.id)
		})
		if p.Code == sidecar.StaleGeneration {
			return sidecar.Node{}, p
		}
		check, cancel := s.verification()
		defer cancel()
		after, readback := s.waitStable(check)
		// Even if the desired node now runs, a timeout cannot prove this request
		// completed (especially a restart). Return the observed state separately.
		if p.Code != "" {
			return after, p
		}
		if readback.Code != "" {
			return after, readback
		}
		if start && (!after.Running || after.ProfileID != key.id || key.restart && after.RestartNeeded) ||
			!start && after.State != throne.StateIdle {
			return after, issue(Unconfirmed)
		}
		return after, Issue{}
	})
}
