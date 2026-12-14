// Package gitmarket reads a single remote tree on explicit request. Nothing
// from that tree becomes a worktree, Git configuration, hook or executable.
package gitmarket

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/coachpo/meltica/internal/domain/marketplace"
)

type repository struct {
	dir string
	env []string
}

func environment(dir, protocol, config string) []string {
	if config == "" {
		config = os.DevNull
	}
	env := []string{
		"PATH=" + os.Getenv("PATH"), "LC_ALL=C",
		"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=" + config,
		"GIT_DIR=" + filepath.Join(dir, "objects.git"), "GIT_CEILING_DIRECTORIES=" + dir,
		"GIT_ALLOW_PROTOCOL=" + protocol, "GIT_TERMINAL_PROMPT=0", "SSH_ASKPASS_REQUIRE=never",
	}
	if protocol == "ssh" {
		for _, key := range []string{"SSH_AUTH_SOCK", "GIT_SSH_COMMAND", "GIT_SSH"} {
			if val, ok := os.LookupEnv(key); ok {
				env = append(env, key+"="+val)
			}
		}
	}
	return env
}

type output struct{ data bytes.Buffer }

func (w *output) Write(p []byte) (int, error) {
	if w.data.Len()+len(p) > marketplace.MaxFileBytes {
		return 0, marketplace.Diagnostic{Message: "oversized Git response"}
	}
	n, err := w.data.Write(p)
	if err != nil {
		return n, fmt.Errorf("buffer git reply: %w", err)
	}
	return n, nil
}

// These subcommands only accept a protocol-checked URL after --, validated
// refs, Git object IDs or literal paths. No command line is passed to a shell.
func (r repository) run(ctx context.Context, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "git", "--literal-pathspecs", "--no-replace-objects", "-c", "core.hooksPath="+os.DevNull, "-c", "credential.interactive=false")
	cmd.Args = append(cmd.Args, args...)
	cmd.Dir, cmd.Env = r.dir, r.env
	// Detach the controlling terminal: both Git and SSH must fail rather
	// than prompt. A timeout also terminates this fetch's SSH/helper group.
	var attr syscall.SysProcAttr
	attr.Setsid = true
	cmd.SysProcAttr = &attr
	cmd.WaitDelay = 2 * time.Second
	cmd.Cancel = func() error {
		err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		if errors.Is(err, syscall.ESRCH) {
			return os.ErrProcessDone
		}
		if err != nil {
			return fmt.Errorf("stop Git process: %w", err)
		}
		return nil
	}
	var stdout, stderr output
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return nil, fmt.Errorf("strategy source sync: %w", ctx.Err())
		}
		if errors.Is(err, exec.ErrNotFound) {
			return nil, marketplace.Diagnostic{Message: "git executable unavailable on gateway"}
		}
		if args[0] == "ls-remote" || args[0] == "fetch" {
			return nil, transportError(stderr.data.String())
		}
		return nil, marketplace.Diagnostic{Message: "could not read the temporary repository"}
	}
	return stdout.data.Bytes(), nil
}

// Credential helpers and remote hosts control stderr. Never include it or
// the raw command in an API response, log, or persisted failure reason.
func transportError(detail string) error {
	detail = strings.ToLower(detail)
	switch {
	case strings.Contains(detail, "not our ref"), strings.Contains(detail, "unadvertised object"), strings.Contains(detail, "couldn't find remote ref"):
		return marketplace.Diagnostic{Message: "could not find the requested Git ref or commit"}
	case strings.Contains(detail, "authentication failed"), strings.Contains(detail, "permission denied"), strings.Contains(detail, "terminal prompts disabled"), strings.Contains(detail, "error: 401"), strings.Contains(detail, "error: 403"):
		return marketplace.Diagnostic{Message: "access to the Git source was denied; check the gateway credentials"}
	case strings.Contains(detail, "certificate"), strings.Contains(detail, "host key verification failed"):
		return marketplace.Diagnostic{Message: "could not verify the repository host"}
	default:
		return marketplace.Diagnostic{Message: "could not read the Git repository; check its address, ref and gateway access"}
	}
}
