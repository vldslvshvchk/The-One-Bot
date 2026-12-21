package ndmc

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"
)

// Client executes commands against KeeneticOS /bin/ndmc.
type Client struct {
	Path    string
	Timeout time.Duration
}

// New returns a Client with sensible defaults.
func New(path string) *Client {
	if path == "" {
		path = "/bin/ndmc"
	}
	return &Client{
		Path:    path,
		Timeout: 8 * time.Second,
	}
}

// Run executes `ndmc -c <cmd>` with LD_LIBRARY_PATH stripped so Entware
// shared libraries cannot interfere with KeeneticOS binaries.
func (c *Client) Run(ctx context.Context, cmd string) (string, error) {
	timeout := c.Timeout
	if timeout <= 0 {
		timeout = 8 * time.Second
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	execCmd := exec.CommandContext(runCtx, c.Path, "-c", cmd)
	execCmd.Env = envWithoutLDLibraryPath()

	var stdout, stderr bytes.Buffer
	execCmd.Stdout = &stdout
	execCmd.Stderr = &stderr

	if err := execCmd.Run(); err != nil {
		errText := strings.TrimSpace(stderr.String())
		if errText == "" {
			errText = strings.TrimSpace(stdout.String())
		}
		if errText != "" {
			return stdout.String(), fmt.Errorf("ndmc %q: %w (%s)", cmd, err, errText)
		}
		return stdout.String(), fmt.Errorf("ndmc %q: %w", cmd, err)
	}
	return stdout.String(), nil
}

func envWithoutLDLibraryPath() []string {
	env := os.Environ()
	out := make([]string, 0, len(env))
	for _, entry := range env {
		if strings.HasPrefix(entry, "LD_LIBRARY_PATH=") {
			continue
		}
		out = append(out, entry)
	}
	return out
}
