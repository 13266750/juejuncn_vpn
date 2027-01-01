package corestore

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"net/http"
	"os"
)

func copyAsset(ctx context.Context, res *http.Response, dst *os.File, size int64, want []byte, report notify) Issue {
	if res.ContentLength >= 0 && res.ContentLength != size {
		return issue(InvalidSize)
	}
	sum := sha256.New()
	var done int64
	body := io.LimitReader(res.Body, size+1)
	buf := make([]byte, 128<<10)
	for {
		if ctx.Err() != nil {
			return interrupted(ctx)
		}
		n, err := body.Read(buf)
		if n > 0 {
			done += int64(n)
			if done > size {
				return issue(InvalidSize)
			}
			if _, writeErr := dst.Write(buf[:n]); writeErr != nil {
				return storage(writeErr)
			}
			sum.Write(buf[:n])
			report(Downloading, done)
		}
		if err == io.EOF {
			break
		}
		if errors.Is(err, io.ErrUnexpectedEOF) && ctx.Err() == nil {
			return issue(InvalidSize)
		}
		if err != nil {
			return network(ctx, err)
		}
	}
	if ctx.Err() != nil {
		return interrupted(ctx)
	}
	report(Verifying, done)
	if done != size {
		return issue(InvalidSize)
	}
	if want != nil && !bytes.Equal(want, sum.Sum(nil)) {
		return issue(InvalidDigest)
	}
	if err := dst.Sync(); err != nil {
		return storage(err)
	}
	return interrupted(ctx)
}
