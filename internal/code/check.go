package code

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

const checkTimeout = 2 * time.Minute

// CheckArgv is the command /code runs after an edit, as argv (never a shell
// line). nil means there is no check.
func CheckArgv(configured, dir string) ([]string, error) {
	if c := strings.TrimSpace(configured); c != "" {
		if strings.ContainsAny(c, "|&;<>$`()\"'*") {
			return nil, fmt.Errorf("check must be a plain command (no shell): %s", c)
		}
		return strings.Fields(c), nil
	}
	if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
		return []string{"go", "build", "./..."}, nil
	}
	return nil, nil
}

// CheckResult is one run of the check. Err is set only when the command
// couldn't run to the end (not found, timed out, cancelled).
type CheckResult struct {
	OK     bool
	Output string
	Err    error
}

// Verdict is whether the check passed, or nil when it couldn't run to the end.
func (c CheckResult) Verdict() *bool {
	if c.Err != nil {
		return nil
	}
	ok := c.OK
	return &ok
}

// RunCheck runs argv in dir for at most 2 minutes.
func RunCheck(parent context.Context, argv []string, dir string) CheckResult {
	ctx, cancel := context.WithTimeout(parent, checkTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Dir = dir
	cmd.WaitDelay = time.Second
	out, err := cmd.CombinedOutput()
	r := CheckResult{Output: TrimCheckOutput(string(out))}
	var exit *exec.ExitError
	switch {
	case parent.Err() != nil:
		r.Err = parent.Err()
	case ctx.Err() != nil:
		r.Err = fmt.Errorf("the check took over %s", checkTimeout)
	case err == nil:
		r.OK = true
	case errors.As(err, &exit):
	default:
		r.Err = err
	}
	return r
}
