package sidecar

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"strconv"

	throne "github.com/throneproj/Throne-api"
)

// The official SDK owns transport, authentication and framing. Keep Call
// private here, with no caller-supplied method, path, query or arbitrary body.
type archiveClient struct {
	businessSDK
	call func(context.Context, string, string, map[string]string, any, any) error
}

// Backup silently discards the DELETE result. A missing backup is the expected
// readback. Request only one byte and never decode the response into a DTO.
func (a archiveClient) ProbeBackup(ctx context.Context, id int) error {
	return a.call(ctx, "GET", "/v1/backups/"+strconv.Itoa(id), map[string]string{"length": "1"}, nil, nil)
}

// UploadRestore requires a seeker, computes its own digest and hides the ID
// until inspection finishes. These two fixed v0.4 requests allow streaming a
// reader once, checking each acknowledgement and cancelling during inspection.
type RestoreStart struct {
	ID         int `json:"id"`
	ChunkLimit int `json:"chunk_limit"`
}

func (a archiveClient) OpenRestore(ctx context.Context, size int64, sum [sha256.Size]byte) (*RestoreStart, error) {
	result := &RestoreStart{ID: -1}
	body := map[string]any{"size": size, "sha256": hex.EncodeToString(sum[:])}
	err := a.call(ctx, "POST", "/v1/restores", nil, body, result)
	return result, err
}

func (a archiveClient) PutRestore(ctx context.Context, id int, offset int64, data []byte, last bool) (*throne.RestoreUpload, error) {
	body := map[string]any{"offset": offset, "data": data}
	if last {
		// Release the write queue immediately. RestoreStatus follows the
		// inspection, and a user can still discard it with CancelRestore.
		body["wait"] = false
	}
	result := &throne.RestoreUpload{ID: -1}
	err := a.call(ctx, "PUT", "/v1/restores/"+strconv.Itoa(id), nil, body, result)
	return result, err
}
