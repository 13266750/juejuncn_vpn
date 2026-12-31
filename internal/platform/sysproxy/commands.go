package sysproxy

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"strings"
	"time"
	"unicode/utf8"
)

type runCommand func(path string, args ...string) (string, bool)

// Do not embed bytes.Buffer. Its ReadFrom would bypass Write during io.Copy.
type boundedOutput struct{ buf bytes.Buffer }

func (b *boundedOutput) Write(p []byte) (int, error) {
	if b.buf.Len()+len(p) > 64<<10 {
		return 0, bytes.ErrTooLarge
	}
	return b.buf.Write(p)
}

// Only fixed system executables and individual arguments. Never pass a
// command line through a shell or include command output in public errors.
func systemCommand(ctx context.Context, keep ...string) runCommand {
	env := []string{"LC_ALL=C", "PATH=/usr/bin:/bin:/usr/sbin:/sbin"}
	for _, key := range keep {
		if v, ok := os.LookupEnv(key); ok {
			env = append(env, key+"="+v)
		}
	}
	return func(path string, args ...string) (string, bool) {
		c, cancel := context.WithTimeout(ctx, 4*time.Second)
		defer cancel()
		cmd := exec.CommandContext(c, path, args...)
		cmd.Env = env
		var out boundedOutput
		cmd.Stdout = &out
		cmd.WaitDelay = time.Second
		if cmd.Run() != nil || !utf8.Valid(out.buf.Bytes()) {
			return "", false
		}
		return strings.TrimSuffix(out.buf.String(), "\n"), true
	}
}
