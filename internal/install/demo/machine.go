package demo

import (
	"io/fs"
	"time"

	"aacpanel/internal/install"
)

const (
	home  = "/home/demo"
	clone = home + "/aacpanel"
	gb    = 1 << 30
)

// pythonVersion is how the check asks python3 for its version: a table
// answers a command spelled the way the check spells it.
const pythonVersion = `import sys; print("%d.%d.%d" % sys.version_info[:3])`

// helios is the made-up machine the demo installs on, as a person would
// bring it: a desktop with docker, claude signed in to one account, codex
// with its home and agy with its own profile, two repositories under ~/code,
// and no tmux yet, which the root step offers to install. Nothing of it is
// read from the computer the demo runs on, so a screenshot of the demo gives
// nothing of the owner away; and a table writes nowhere.
func helios(now time.Time) *install.Table {
	cmd := install.Command
	says := install.Says
	return &install.Table{
		EUID:  1000,
		Acct:  install.Account{Name: "demo", UID: 1000, GID: 1000, Home: home},
		Uname: "x86_64",
		Vars:  map[string]string{"HOME": home, "LANG": "en_US.UTF-8"},
		Files: map[string]string{
			"/etc/os-release":                   "PRETTY_NAME=\"Ubuntu 24.04.3 LTS\"\nNAME=\"Ubuntu\"\nID=ubuntu\nID_LIKE=debian\n",
			"/proc/sys/kernel/osrelease":        "6.8.0-45-generic\n",
			"/proc/sys/kernel/hostname":         "helios\n",
			"/proc/1/comm":                      "systemd\n",
			"/proc/meminfo":                     "MemTotal:       32603412 kB\nMemFree:         9000000 kB\n",
			"/proc/net/tcp":                     "  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode\n",
			"/proc/net/tcp6":                    "  sl  local_address                         remote_address                        st\n",
			"/etc/passwd":                       "root:x:0:0:root:/root:/bin/bash\ndemo:x:1000:1000::/home/demo:/bin/bash\n",
			clone + "/install.sh":               "#!/usr/bin/env bash\n",
			clone + "/docker-compose.yml":       "name: aacpanel\n",
			home + "/.local/bin/claude":         "\x7fELF\x02\x01\x01",
			home + "/.claude/.credentials.json": "{}",
			home + "/.claude.json":              `{"hasCompletedOnboarding":true}`,
			home + "/code/shop/.git/HEAD":       "ref: refs/heads/main\n",
			home + "/code/landing/.git/HEAD":    "ref: refs/heads/main\n",
		},
		Stats: map[string]install.Stat{
			clone:                  {Mode: fs.ModeDir | 0o755, UID: 1000},
			"/var/run/docker.sock": {Mode: fs.ModeSocket | 0o660},
			"/var/lib":             {Mode: fs.ModeDir | 0o755},
			"/tmp/.X11-unix/X0":    {Mode: fs.ModeSocket | 0o777},
			home + "/.claude/projects/-home-demo-code-shop": {Mode: fs.ModeDir | 0o700, Mod: now.Add(-50 * time.Hour)},
			home + "/.codex":  {Mode: fs.ModeDir | 0o700, UID: 1000},
			home + "/.gemini": {Mode: fs.ModeDir | 0o700, UID: 1000},
		},
		Path: map[string]string{
			"apt-get": "/usr/bin/apt-get", "dpkg": "/usr/bin/dpkg", "docker": "/usr/bin/docker",
			"python3": "/usr/bin/python3", "sudo": "/usr/bin/sudo", "curl": "/usr/bin/curl",
			"konsole": "/usr/bin/konsole",
			"claude":  home + "/.local/bin/claude",
			"codex":   "/usr/local/bin/codex",
			"agy":     home + "/.local/bin/agy",
		},
		Cmds: map[string]install.Reply{
			cmd("git", "-C", clone, "rev-parse", "--short", "HEAD"):                                    says("3f1c2ab\n"),
			cmd("git", "-C", clone, "config", "user.email"):                                            says("demo@helios.example\n"),
			cmd("systemctl", "--version"):                                                              says("systemd 255 (255.4-1ubuntu8)\n+PAM +AUDIT\n"),
			cmd("systemctl", "--user", "show-environment"):                                             says("DISPLAY=:0\nLANG=en_US.UTF-8\n"),
			cmd("docker", "version", "--format", "{{.Server.Version}}"):                                says("27.5.1\n"),
			cmd("docker", "info", "--format", "{{json .}}"):                                            says(`{"SecurityOptions":["name=apparmor","name=seccomp,profile=builtin"],"OperatingSystem":"Ubuntu 24.04.3 LTS","DockerRootDir":"/var/lib/docker"}`),
			cmd("docker", "compose", "version", "--short"):                                             says("2.33.1\n"),
			cmd("docker", "volume", "ls", "--format", "{{.Name}}"):                                     says(""),
			cmd(home+"/.local/bin/claude", "--version"):                                                says("2.1.283 (Claude Code)\n"),
			cmd("python3", "-c", pythonVersion):                                                        says("3.12.3\n"),
			cmd("sudo", "-n", "true"):                                                                  install.FailsWith("sudo: a password is required"),
			cmd("ss", "-Hltnp"):                                                                        says(""),
			cmd("apt-cache", "policy", "docker-compose-v2", "docker-compose-plugin", "docker-compose"): says(""),
			cmd("locale", "-a"):                                                                        says("C\nC.utf8\nen_US.utf8\nPOSIX\n"),
			cmd("ip", "-4", "-o", "addr"): says("1: lo    inet 127.0.0.1/8 scope host lo\n" +
				"2: enp3s0    inet 192.168.1.20/24 brd 192.168.1.255 scope global enp3s0\n" +
				"3: docker0    inet 172.17.0.1/16 brd 172.17.255.255 scope global docker0\n"),
		},
		Spaces: map[string]install.Space{
			clone:             {Free: 180 * gb},
			"/var/lib/docker": {Free: 212 * gb},
			"/var/lib":        {Free: 212 * gb},
		},
		Web: map[string]int{
			"https://registry-1.docker.io/v2/": 401,
			"https://proxy.golang.org/":        302,
		},
		Tty: true,
	}
}
