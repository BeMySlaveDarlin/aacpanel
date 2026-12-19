package executor

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

const (
	pluginMemoryMax  = "256M"
	pluginTasksMax   = "64"
	pluginCPUQuota   = "50%"
	pluginRuntimeMax = "3600"
	pluginStopWait   = "5s"
	envBinPath       = "/usr/bin/env"
)

func newPluginUnitName(instanceID string) string {
	var b strings.Builder
	for _, r := range instanceID {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			b.WriteRune(r)
		} else {
			b.WriteByte('-')
		}
	}
	slug := b.String()
	if len(slug) > 48 {
		slug = slug[:48]
	}
	var nonce [4]byte
	_, _ = rand.Read(nonce[:])
	return fmt.Sprintf("aacp-plugin-%s-%s.service", slug, hex.EncodeToString(nonce[:]))
}

// pluginUnitArgs builds the systemd-run invocation for a confined plugin process.
// The plugin sees only its read-only code copy, its writable state directory,
// its own read-only secrets directory, and its read-only contour context file.
// env -i strips every variable inherited from the user systemd manager.
func pluginUnitArgs(unitName, instanceID, copyDir, stateDir, secretsDir, contextDir, binPath string, binArgs, env []string, cores string) []string {
	args := []string{
		"--user",
		"--quiet",
		"--pipe",
		"--wait",
		"--collect",
		"--unit=" + unitName,
		"--description=aacpanel plugin " + instanceID,
		"--slice=" + AgentsSlice,
		"--property=MemoryMax=" + pluginMemoryMax,
		"--property=MemorySwapMax=0",
		"--property=TasksMax=" + pluginTasksMax,
		"--property=CPUQuota=" + pluginCPUQuota,
		"--property=RuntimeMaxSec=" + pluginRuntimeMax,
		"--property=TimeoutStopSec=" + pluginStopWait,
		"--property=KillMode=control-group",
		"--property=OOMPolicy=kill",
		"--property=LogLevelMax=notice",
		"--property=NoNewPrivileges=yes",
		"--property=RestrictSUIDSGID=yes",
		"--property=LockPersonality=yes",
		"--property=ProtectSystem=strict",
		"--property=ProtectHome=tmpfs",
		"--property=PrivateTmp=yes",
		"--property=PrivateDevices=yes",
		"--property=ProtectKernelTunables=yes",
		"--property=ProtectKernelModules=yes",
		"--property=ProtectKernelLogs=yes",
		"--property=ProtectControlGroups=yes",
		"--property=RestrictNamespaces=yes",
		"--property=UMask=0077",
		"--property=WorkingDirectory=" + copyDir,
		"--property=BindReadOnlyPaths=" + copyDir,
		"--property=BindPaths=" + stateDir,
		"--property=ReadWritePaths=" + stateDir,
		"--property=BindReadOnlyPaths=" + secretsDir,
		"--property=BindReadOnlyPaths=" + contextDir,
	}
	if cores != "" {
		args = append(args, affinity(cores)...)
	}
	args = append(args, "--", envBinPath, "-i")
	args = append(args, env...)
	args = append(args, binPath)
	return append(args, binArgs...)
}

func stopPluginUnit(unitName string) {
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, systemctlPath(), "--user", "stop", unitName)
	if run := os.Getenv("XDG_RUNTIME_DIR"); run != "" {
		cmd.Env = withBus(os.Environ(), "unix:path="+filepath.Join(run, "bus"))
	}
	_ = cmd.Run()
}

func pluginSystemdRunCmd(args []string) *exec.Cmd {
	cmd := exec.Command(systemdRunPath(), args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	// Pass the user bus only to systemd-run itself; env -i inside the unit
	// keeps DBUS_SESSION_BUS_ADDRESS out of the plugin process.
	if run := os.Getenv("XDG_RUNTIME_DIR"); run != "" {
		cmd.Env = withBus(os.Environ(), "unix:path="+filepath.Join(run, "bus"))
	}
	return cmd
}
