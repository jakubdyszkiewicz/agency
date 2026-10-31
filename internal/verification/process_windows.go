package verification

import (
	"context"
	"os/exec"
	"time"
)

func shellCommand(ctx context.Context, script string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "cmd.exe", "/C", script)
	cmd.WaitDelay = time.Second
	return cmd
}
func cleanupCommand(cmd *exec.Cmd) {}
