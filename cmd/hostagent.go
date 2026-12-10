package cmd

import (
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/cdalar/onctl/pkg/hostagent"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"
)

var hostAgentCmd = &cobra.Command{
	Use:   "host-agent",
	Short: "Run this machine as a box host for a control plane (boxctl, onctl-runners)",
	Long: `Registers this host with a control plane, heartbeats its facts (memory,
CPU, disk, images, KVM), pushes its VM list, and runs the jobs the control
plane sends it, until stopped. Meant to run under systemd. It replaces the
bash agents (boxctl-hostd.sh, onctl-host-agent.sh) and reads the same
environment:

  CONTROLLER_URL               the control plane, e.g. https://boxctl.example (required)
  HOST_NAME                    this host's name there (required)
  AGENT_TOKEN                  its bearer token (required)
  HEARTBEAT_INTERVAL_SECONDS   default 15
  VMS_REPORT_INTERVAL_SECONDS  default 5; 0 never pushes the VM list
  MAX_CONCURRENT_JOBS          default 4 (MAX_PARALLEL_JOBS also read)
  STATE_DIR                    default fc.stateDir from onctl.yaml, else /opt/fc
  IMAGE_DIRS                   default "/opt/fc/images /opt/win-images"
  HOST_LABELS                  k=v,k=v reported as labels
  AGENT_VERSION                reported as the agent's version (default onctl's)

The same variables can come from a file: ` + "`onctl host-agent init`" + ` writes one
with every setting explained, and --env-file reads it. A variable set in the
environment wins over the file.`,
	Example: `  # Write the config file, fill in CONTROLLER_URL and AGENT_TOKEN, run:
  sudo onctl host-agent init
  sudo $EDITOR /etc/onctl/host-agent.env
  sudo onctl host-agent --env-file /etc/onctl/host-agent.env`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		if err := ReadConfig(); err != nil {
			log.Println("[DEBUG] host-agent: no onctl.yaml, using defaults:", err)
		}
		getenv := os.Getenv
		if hostAgentEnvFile != "" {
			data, err := os.ReadFile(hostAgentEnvFile)
			if err != nil {
				return err
			}
			getenv = envOverFile(parseEnvFile(string(data)))
		}
		cfg, err := hostAgentConfig(getenv)
		if err != nil {
			return err
		}
		ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		_ = hostagent.New(cfg).Run(ctx)
		return nil
	},
}

var (
	hostAgentEnvFile   string
	hostAgentInitForce bool
)

// defaultHostAgentEnvFile is where `host-agent init` writes by default.
const defaultHostAgentEnvFile = "/etc/onctl/host-agent.env"

var hostAgentInitCmd = &cobra.Command{
	Use:   "init [file]",
	Short: "Write a host-agent config file to fill in (default " + defaultHostAgentEnvFile + ")",
	Long: `Writes an env file with every host-agent setting: the three required ones
to fill in (HOST_NAME already holds this machine's name) and the optional
ones commented out at their defaults. The file is a systemd EnvironmentFile
too, and is written 0600 since it holds the agent's token. It never
overwrites an existing file unless --force is given.`,
	Example: `  sudo onctl host-agent init
  onctl host-agent init ./host-agent.env`,
	Args: cobra.MaximumNArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		path := defaultHostAgentEnvFile
		if len(args) == 1 {
			path = args[0]
		}
		host, _ := os.Hostname()
		if err := writeHostAgentEnvFile(path, host, hostAgentInitForce); err != nil {
			return err
		}
		if abs, err := filepath.Abs(path); err == nil {
			path = abs // the systemd unit needs an absolute path
		}
		_, _ = fmt.Fprintf(cmd.OutOrStdout(), hostAgentInitNextSteps, path, path, path, path)
		return nil
	},
}

func init() {
	hostAgentCmd.Flags().StringVarP(&hostAgentEnvFile, "env-file", "e", "", "read settings from this file (see `onctl host-agent init`)")
	hostAgentInitCmd.Flags().BoolVarP(&hostAgentInitForce, "force", "f", false, "overwrite the file if it exists")
	hostAgentCmd.AddCommand(hostAgentInitCmd)
	rootCmd.AddCommand(hostAgentCmd)
}

const hostAgentEnvTemplate = `# onctl host-agent configuration.
# Fill in the three required settings, then run:
#   onctl host-agent --env-file <this file>
# or point a systemd unit's EnvironmentFile= at it.
# A variable set in the environment wins over this file.

# --- Required ---------------------------------------------------------------

# The control plane's URL, e.g. https://boxctl.example
CONTROLLER_URL=

# This host's name on the control plane.
HOST_NAME=%s

# The bearer token the control plane issued for this host.
AGENT_TOKEN=

# --- Optional (shown at their defaults) ---------------------------------------

# Seconds between heartbeats (memory, CPU, disk, images, KVM).
#HEARTBEAT_INTERVAL_SECONDS=15

# Seconds between VM-list pushes; 0 never pushes it.
#VMS_REPORT_INTERVAL_SECONDS=5

# Jobs run at once.
#MAX_CONCURRENT_JOBS=4

# Where VM state lives (default fc.stateDir from onctl.yaml, else /opt/fc).
#STATE_DIR=/opt/fc

# Space-separated directories scanned for images.
#IMAGE_DIRS="/opt/fc/images /opt/win-images"

# Labels reported to the control plane, k=v,k=v.
#HOST_LABELS=zone=dc1,gpu=none

# The version the agent reports (default onctl's own).
#AGENT_VERSION=
`

const hostAgentInitNextSteps = `Wrote %s

Next:
  1. Fill in CONTROLLER_URL and AGENT_TOKEN (and check HOST_NAME):
       $EDITOR %s
  2. Try it in the foreground:
       onctl host-agent --env-file %s
  3. Or run it under systemd, /etc/systemd/system/onctl-host-agent.service:
       [Unit]
       Description=onctl host-agent
       After=network-online.target
       Wants=network-online.target

       [Service]
       EnvironmentFile=%s
       ExecStart=/usr/local/bin/onctl host-agent
       Restart=always
       RestartSec=5

       [Install]
       WantedBy=multi-user.target
     then: systemctl daemon-reload && systemctl enable --now onctl-host-agent
`

// writeHostAgentEnvFile writes the config template to path, 0600 since it
// will hold the token, refusing to replace an existing file unless force.
func writeHostAgentEnvFile(path, host string, force bool) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return hostAgentInitErr(path, err)
	}
	flags := os.O_WRONLY | os.O_CREATE | os.O_EXCL
	if force {
		flags = os.O_WRONLY | os.O_CREATE | os.O_TRUNC
	}
	f, err := os.OpenFile(path, flags, 0o600)
	if errors.Is(err, fs.ErrExist) {
		return fmt.Errorf("%s already exists; edit it, or pass --force to start over", path)
	}
	if err != nil {
		return hostAgentInitErr(path, err)
	}
	if _, err := fmt.Fprintf(f, hostAgentEnvTemplate, host); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

func hostAgentInitErr(path string, err error) error {
	if errors.Is(err, fs.ErrPermission) {
		return fmt.Errorf("%w: run it with sudo, or give a path you can write, e.g. `onctl host-agent init ./host-agent.env`", err)
	}
	return err
}

// envOverFile is a getenv that reads the process environment first, then file.
func envOverFile(file map[string]string) func(string) string {
	return func(k string) string {
		if v, ok := os.LookupEnv(k); ok {
			return v
		}
		return file[k]
	}
}

// parseEnvFile reads KEY=VALUE lines the way systemd's EnvironmentFile and
// shells do for simple files: blank lines and # comments are skipped, an
// "export " prefix is allowed, and a value in matching quotes loses them.
func parseEnvFile(s string) map[string]string {
	out := map[string]string{}
	for _, line := range strings.Split(s, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(strings.TrimPrefix(line, "export "), "=")
		k = strings.TrimSpace(k)
		if !ok || k == "" {
			continue
		}
		v = strings.TrimSpace(v)
		if len(v) >= 2 && (v[0] == '"' || v[0] == '\'') && v[len(v)-1] == v[0] {
			v = v[1 : len(v)-1]
		}
		out[k] = v
	}
	return out
}

// hostAgentConfig is the agent's Config from the environment getenv reads.
func hostAgentConfig(getenv func(string) string) (hostagent.Config, error) {
	cfg := hostagent.Config{
		ServerURL:       strings.TrimRight(getenv("CONTROLLER_URL"), "/"),
		Host:            getenv("HOST_NAME"),
		Token:           getenv("AGENT_TOKEN"),
		Version:         firstSet(getenv("AGENT_VERSION"), Version),
		OnctlVersion:    Version,
		ReportProviders: []string{"fc", "ch"},
		StateDir:        firstSet(getenv("STATE_DIR"), expandHome(viper.GetString("fc.stateDir")), "/opt/fc"),
		ImageDirs:       strings.Fields(firstSet(getenv("IMAGE_DIRS"), "/opt/fc/images /opt/win-images")),
		BinDir:          "/usr/local/bin",
		Labels:          parseLabels(getenv("HOST_LABELS")),
		Logf: func(format string, args ...any) {
			fmt.Fprintf(os.Stderr, "[onctl host-agent] "+format+"\n", args...)
		},
	}
	var missing []string
	for _, r := range []struct {
		name string
		v    string
	}{{"CONTROLLER_URL", cfg.ServerURL}, {"HOST_NAME", cfg.Host}, {"AGENT_TOKEN", cfg.Token}} {
		if r.v == "" {
			missing = append(missing, r.name)
		}
	}
	if len(missing) > 0 {
		// Usually someone trying the command by hand: say what it is,
		// not just which variable is unset.
		return cfg, fmt.Errorf("%s not set. host-agent runs this machine as a box host for a control plane "+
			"(boxctl, onctl-runners), normally under systemd from the host installer, which writes "+
			"CONTROLLER_URL, HOST_NAME and AGENT_TOKEN to its env file. To set it up by hand, "+
			"`onctl host-agent init` writes a config file to fill in; see `onctl host-agent --help`",
			strings.Join(missing, ", "))
	}
	var err error
	if cfg.HeartbeatInterval, err = seconds(getenv, "HEARTBEAT_INTERVAL_SECONDS", 15); err != nil {
		return cfg, err
	}
	if cfg.ReportInterval, err = seconds(getenv, "VMS_REPORT_INTERVAL_SECONDS", 5); err != nil {
		return cfg, err
	}
	jobs := firstSet(getenv("MAX_CONCURRENT_JOBS"), getenv("MAX_PARALLEL_JOBS"), "4")
	if cfg.MaxJobs, err = strconv.Atoi(jobs); err != nil || cfg.MaxJobs < 1 {
		return cfg, fmt.Errorf("MAX_CONCURRENT_JOBS: %q isn't a positive number", jobs)
	}
	return cfg, nil
}

func seconds(getenv func(string) string, name string, def int) (time.Duration, error) {
	v := getenv(name)
	if v == "" {
		return time.Duration(def) * time.Second, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 0 {
		return 0, fmt.Errorf("%s: %q isn't a number of seconds", name, v)
	}
	return time.Duration(n) * time.Second, nil
}

// parseLabels is HOST_LABELS' k=v,k=v (a value may hold "="; entries
// without one, or with an empty key, are skipped).
func parseLabels(s string) map[string]string {
	out := map[string]string{}
	for _, kv := range strings.Split(s, ",") {
		k, v, ok := strings.Cut(kv, "=")
		if ok && k != "" {
			out[k] = v
		}
	}
	return out
}

// firstSet is the first of vals that isn't empty.
func firstSet(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

func expandHome(p string) string {
	if strings.HasPrefix(p, "~") {
		if home, err := os.UserHomeDir(); err == nil {
			return home + p[1:]
		}
	}
	return p
}
