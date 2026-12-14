package cmd

import (
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"regexp"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/cdalar/onctl/internal/tools"
	"github.com/cdalar/onctl/internal/ui"
	"github.com/cdalar/onctl/pkg/box"
	"github.com/cdalar/onctl/pkg/cloud"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"
	"gopkg.in/yaml.v2"
)

// stackFile is a file with several VMs, made and destroyed together. A
// file with a single `vm:` is cmdCreateOptions instead.
type stackFile struct {
	Name string    `yaml:"name"`
	VMs  []stackVM `yaml:"vms"`
}

// stackVM is one VM of an stackFile. Its keys are the single-VM file's.
type stackVM struct {
	Name        string   `yaml:"name"`
	Type        string   `yaml:"type"`
	Image       string   `yaml:"image"`
	UploadFiles []string `yaml:"uploadFiles"`
	ApplyFiles  []string `yaml:"applyFiles"`
	DotEnvFile  string   `yaml:"dotEnvFile"`
	// Variables may hold ${NAME.ip}, the address of another VM here.
	Variables []string `yaml:"variables"`
}

var (
	stackNameRe = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?$`)
	stackRefRe  = regexp.MustCompile(`\$\{([^}]*)\}`)
)

// errSeveralVMs is for a command that takes a single-VM file only.
var errSeveralVMs = errors.New("the file has several VMs (vms:); use onctl stack create -f")

// isStackFile reports whether the file's data has a vms: key.
func isStackFile(data []byte) bool {
	var top map[string]any
	if err := yaml.Unmarshal(data, &top); err != nil {
		return false // the single-VM parser reports it
	}
	_, ok := top["vms"]
	return ok
}

// loadStack is the stack in file. Everything that can be wrong with the
// file is an error here, before any VM is made; an unknown key is one.
func loadStack(file string) (*stackFile, error) {
	data, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	if !isStackFile(data) {
		return nil, fmt.Errorf("%s has no vms: list; for one VM, use onctl create -f", file)
	}
	var st stackFile
	if err := yaml.UnmarshalStrict(data, &st); err != nil {
		return nil, fmt.Errorf("%s: %w", file, err)
	}
	if err := st.check(); err != nil {
		return nil, fmt.Errorf("%s: %w", file, err)
	}
	return &st, nil
}

func (st *stackFile) check() error {
	if !stackNameRe.MatchString(st.Name) {
		return fmt.Errorf("name %q: want lowercase letters, digits and dashes", st.Name)
	}
	if len(st.VMs) == 0 {
		return errors.New("vms is empty")
	}
	ips := map[string]string{}
	for _, v := range st.VMs {
		if !stackNameRe.MatchString(v.Name) {
			return fmt.Errorf("vm name %q: want lowercase letters, digits and dashes", v.Name)
		}
		if _, dup := ips[v.Name]; dup {
			return fmt.Errorf("two VMs are named %q", v.Name)
		}
		ips[v.Name] = ""
	}
	for _, v := range st.VMs {
		if _, err := expandVars(v.Variables, ips); err != nil {
			return fmt.Errorf("vm %s: %w", v.Name, err)
		}
	}
	return nil
}

// vmName is the VM's name on the provider: the stack's name in front keeps
// two stacks' VMs apart.
func (st *stackFile) vmName(v stackVM) string { return st.Name + "-" + v.Name }

// expandVars replaces each ${NAME.ip} in vars with ips[NAME].
func expandVars(vars []string, ips map[string]string) ([]string, error) {
	var err error
	out := make([]string, 0, len(vars))
	for _, s := range vars {
		out = append(out, stackRefRe.ReplaceAllStringFunc(s, func(ref string) string {
			name, isIP := strings.CutSuffix(ref[2:len(ref)-1], ".ip")
			ip, known := ips[name]
			if !isIP || !known {
				err = errors.Join(err, fmt.Errorf("%s isn't ${NAME.ip} of a VM in this file", ref))
			}
			return ip
		}))
	}
	return out, err
}

// createStack makes every VM first, so each one's address is known to
// all the others, then sets them up in the file's order. The first
// failure stops it and leaves what was made, to look at or destroy:
// made is how many VMs that is.
func createStack(c *box.Client, st *stackFile, out io.Writer) (made int, err error) {
	setups := make([]box.Setup, len(st.VMs))
	for i, v := range st.VMs {
		s := box.Setup{Uploads: parseUploads(v.UploadFiles), ReadyTimeout: cloudInitTimeout(), Out: out}
		for _, u := range s.Uploads {
			if _, err := os.Stat(u.Local); err != nil {
				return 0, fmt.Errorf("vm %s: %w", v.Name, err)
			}
		}
		for _, f := range v.ApplyFiles {
			path, err := box.ResolveFile(f)
			if err != nil {
				return 0, fmt.Errorf("vm %s: %w", v.Name, err)
			}
			s.ApplyFiles = append(s.ApplyFiles, path)
		}
		if v.DotEnvFile != "" {
			vars, err := tools.ParseDotEnvFile(v.DotEnvFile)
			if err != nil {
				return 0, fmt.Errorf("vm %s: %w", v.Name, err)
			}
			s.Vars = vars
		}
		if err := c.CheckSetup(cloud.Vm{Image: v.Image}, s); err != nil {
			return 0, fmt.Errorf("vm %s: %w", v.Name, err)
		}
		setups[i] = s
	}

	have, err := stackVMs(c, st)
	if err != nil {
		return 0, err
	}
	for _, v := range st.VMs {
		if vm, ok := have[v.Name]; ok && !c.IsDead(vm) {
			return 0, fmt.Errorf("VM %s exists; destroy the stack first (onctl stack destroy)", vm.Name)
		}
	}

	publicKey, privateKey := getSSHKeyFilePaths("")
	keyID, err := c.AddSSHKey(publicKey)
	if err != nil {
		return 0, err
	}
	vms := make([]cloud.Vm, len(st.VMs))
	ips := map[string]string{}
	for i, v := range st.VMs {
		if vms[i], err = createStackVM(c, st.vmName(v), keyID, v); err != nil {
			return made, fmt.Errorf("creating %s: %w", st.vmName(v), err)
		}
		made++
		ips[v.Name] = vmAddress(vms[i])
		_, _ = fmt.Fprintf(out, "\033[32m✔\033[0m VM: %s (%s)\n", vms[i].Name, ips[v.Name])
	}
	for i, v := range st.VMs {
		vars, err := expandVars(v.Variables, ips)
		if err != nil {
			return made, err
		}
		setups[i].Vars = append(setups[i].Vars, vars...)
		_, _ = fmt.Fprintf(out, "Setting up %s...\n", vms[i].Name)
		if err := setUpStackVM(vms[i], privateKey, setups[i]); err != nil {
			return made, fmt.Errorf("setting up %s: %w", vms[i].Name, err)
		}
	}
	return made, nil
}

// createStackVM creates one VM. Some providers read the size and image
// from the process-wide configuration: it's put back after, so the next
// VM starts from the configured defaults and not from this one's.
func createStackVM(c *box.Client, name, keyID string, v stackVM) (cloud.Vm, error) {
	caps, _ := cloud.CapabilitiesOf(c.ID())
	for _, choice := range []cloud.Source{caps.Size.Value, caps.Image.Value} {
		if choice.Kind == cloud.FromConfig {
			before := viper.Get(choice.Key)
			defer viper.Set(choice.Key, before)
		}
	}
	vm, err := c.WithSizeAndImage(cloud.Vm{Name: name, SSHKeyID: keyID, SSHPort: 22}, v.Type, v.Image)
	if err != nil {
		return cloud.Vm{}, err
	}
	return c.Create(vm)
}

// setUpStackVM is a variable so tests need no ssh server.
var setUpStackVM = func(vm cloud.Vm, privateKey string, setup box.Setup) error {
	s := ui.New()
	defer s.Stop()
	conn, err := connect(vm, privateKey, 22, s)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()
	printProgress(s, &setup)
	return boxClient().Provision(conn, setup)
}

// stackVMs is the stack's VMs the provider has, running or paused,
// by their name in the file.
func stackVMs(c *box.Client, st *stackFile) (map[string]cloud.Vm, error) {
	running, paused, err := c.List()
	if err != nil {
		return nil, err
	}
	have := map[string]cloud.Vm{}
	for _, vm := range append(running.List, paused.List...) {
		for _, v := range st.VMs {
			if vm.Name == st.vmName(v) {
				have[v.Name] = vm
			}
		}
	}
	return have, nil
}

// destroyStack destroys the stack's VMs, last to first, going on past
// a failure. One that's already gone is fine.
func destroyStack(c *box.Client, st *stackFile, out io.Writer) error {
	have, err := stackVMs(c, st)
	if err != nil {
		return err
	}
	for i := len(st.VMs) - 1; i >= 0; i-- {
		vm, ok := have[st.VMs[i].Name]
		if !ok {
			continue
		}
		if derr := c.Destroy(vm.Name); derr != nil {
			err = errors.Join(err, fmt.Errorf("destroying %s: %w", vm.Name, derr))
			continue
		}
		_, _ = fmt.Fprintf(out, "\033[32m✔\033[0m VM Destroyed: %s\n", vm.Name)
	}
	return err
}

// stackStatus is a row of `onctl stack status`.
type stackStatus struct {
	Name   string `json:"name"`
	VM     string `json:"vm"`
	Status string `json:"status"`
	IP     string `json:"ip"`
}

// stackStatuses has a row for every VM in the file; one the provider
// doesn't have is "missing".
func stackStatuses(c *box.Client, st *stackFile) ([]stackStatus, error) {
	have, err := stackVMs(c, st)
	if err != nil {
		return nil, err
	}
	var rows []stackStatus
	for _, v := range st.VMs {
		row := stackStatus{Name: v.Name, VM: st.vmName(v), Status: "missing"}
		if vm, ok := have[v.Name]; ok {
			row.Status, row.IP = vm.Status, vmAddress(vm)
		}
		rows = append(rows, row)
	}
	return rows, nil
}

func vmAddress(vm cloud.Vm) string {
	if vm.IP != "" {
		return vm.IP
	}
	return vm.PrivateIP
}

var (
	stackFilePath     string
	stackDestroyForce bool
)

var stackCmd = &cobra.Command{
	Use:   "stack",
	Short: "Create, show and destroy several VMs from one file",
	Long: `A stack is several VMs that belong together, described in one file and
created and destroyed together. For one VM, use onctl create.`,
}

var stackCreateCmd = &cobra.Command{
	Use:     "create",
	Aliases: []string{"start", "up"},
	Short:   "Create the VMs of a stack and set them up",
	Args:    cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		st, err := loadStack(stackFilePath)
		if err != nil {
			return err
		}
		start := time.Now()
		made, err := createStack(boxClient(), st, os.Stdout)
		if err != nil {
			ensureCursorVisible()
			if made > 0 {
				log.Printf("%d VM(s) were made and are still there; to remove them: onctl stack destroy -f %s", made, stackFilePath)
			}
			return err
		}
		fmt.Printf("\033[32m✔\033[0m Stack %s is up (%s)\n", st.Name, time.Since(start).Round(time.Second))
		return nil
	},
}

var stackStatusCmd = &cobra.Command{
	Use:   "status",
	Short: "Show the VMs of a stack",
	Args:  cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		asJSON, err := wantJSON(cmd)
		if err != nil {
			return err
		}
		st, err := loadStack(stackFilePath)
		if err != nil {
			return err
		}
		rows, err := stackStatuses(boxClient(), st)
		if err != nil {
			return err
		}
		if asJSON {
			return printJSON(rows)
		}
		w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
		_, _ = fmt.Fprintln(w, "NAME\tVM\tSTATUS\tIP")
		for _, r := range rows {
			_, _ = fmt.Fprintf(w, "%s\t%s\t%s\t%s\n", r.Name, r.VM, r.Status, r.IP)
		}
		return w.Flush()
	},
}

var stackDestroyCmd = &cobra.Command{
	Use:     "destroy",
	Aliases: []string{"down", "delete", "remove", "rm"},
	Short:   "Destroy the VMs of a stack",
	Args:    cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		st, err := loadStack(stackFilePath)
		if err != nil {
			return err
		}
		if !stackDestroyForce {
			fmt.Printf("Are you sure you want to destroy the stack '%s' and its %d VMs? This action cannot be undone.\n", st.Name, len(st.VMs))
			if !yesNo() {
				fmt.Println("Stack destruction cancelled.")
				return nil
			}
		}
		return destroyStack(boxClient(), st, os.Stdout)
	},
}

func init() {
	rootCmd.AddCommand(stackCmd)
	for _, c := range []*cobra.Command{stackCreateCmd, stackStatusCmd, stackDestroyCmd} {
		stackCmd.AddCommand(c)
		c.Flags().StringVarP(&stackFilePath, "file", "f", "", "the stack's file")
		_ = c.MarkFlagRequired("file")
	}
	addOutputFlag(stackStatusCmd)
	// No -f for it, unlike onctl destroy: here that's the file.
	stackDestroyCmd.Flags().BoolVar(&stackDestroyForce, "force", false, "destroy without confirmation")
}
