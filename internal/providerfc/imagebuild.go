package providerfc

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"

	"github.com/cdalar/onctl/pkg/cloud"
)

// Building an image to boot from a Dockerfile or a container image
// (`onctl images build`). podman builds or pulls it, and a second build
// adds what a VM needs on top (bootable.sh). The result is an ordinary
// image in the host's podman store, which ResolveOCIImage makes an ext4
// of, as for any other oci:// image.
//
// A container image also says what to run in it (ENTRYPOINT, CMD, ENV,
// USER, WORKDIR), which an init never reads. That is carried over as a
// systemd unit and a login profile, the way boxctl-images' `boxctl-image
// convert` does it.

const (
	// builtImageRepo is where built images go in the podman store.
	builtImageRepo = "localhost/onctl/"
	// builtImageLabel marks them, and says what they were built from.
	builtImageLabel = "sh.onctl.source"
)

//go:embed bootable.sh
var bootableScript string

const sshHostKeysUnit = `[Unit]
Description=Generate SSH host keys on first boot
ConditionPathExists=!/etc/ssh/ssh_host_ed25519_key
Before=ssh.service sshd.service

[Service]
Type=oneshot
ExecStart=/usr/bin/ssh-keygen -A
RemainAfterExit=yes

[Install]
WantedBy=multi-user.target
`

var (
	// containerRef is what is accepted as an image reference: podman
	// rejects the rest, this only keeps it from being read as a flag.
	containerRef  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/:@-]*$`)
	builtName     = regexp.MustCompile(`^[a-z0-9]+([._-][a-z0-9]+)*$`)
	notNameChars  = regexp.MustCompile(`[^a-z0-9]+`)
	containerEnvN = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
)

// imageSource is what an image is built from: a Dockerfile and its
// context directory, or a container image.
type imageSource struct {
	dockerfile, context string
	ref                 string
}

// parseImageSource reads source as a Dockerfile, a directory with one, or
// else a container image.
func parseImageSource(source string) (imageSource, error) {
	source = strings.TrimSpace(source)
	if source == "" {
		return imageSource{}, errors.New("give a Dockerfile, a directory with one, or a container image")
	}
	path := expandHome(source)
	asPath := strings.HasPrefix(source, ".") || strings.HasPrefix(source, "/") || strings.HasPrefix(source, "~")
	info, err := os.Stat(path)
	switch {
	case err == nil && info.IsDir():
		for _, name := range []string{"Dockerfile", "Containerfile"} {
			if f := filepath.Join(path, name); isFile(f) {
				return imageSource{dockerfile: f, context: path}, nil
			}
		}
		// A directory that only shares an image's name ("nginx") isn't it.
		if asPath {
			return imageSource{}, fmt.Errorf("no Dockerfile in %s", source)
		}
	case err == nil:
		return imageSource{dockerfile: path, context: filepath.Dir(path)}, nil
	case asPath:
		return imageSource{}, err
	}
	if !containerRef.MatchString(source) {
		return imageSource{}, fmt.Errorf("%q is neither a Dockerfile here nor a container image's name", source)
	}
	return imageSource{ref: source}, nil
}

func isFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}

// defaultName is the name of an image built from s when none is given:
// the Dockerfile's directory, or the last part of the image's own name.
func (s imageSource) defaultName() string {
	name := s.ref
	if s.dockerfile != "" {
		name = s.context
		if abs, err := filepath.Abs(s.context); err == nil {
			name = abs
		}
	} else {
		name, _, _ = strings.Cut(name, "@")
	}
	name = filepath.Base(name)
	if s.ref != "" {
		name, _, _ = strings.Cut(name, ":")
	}
	name = strings.Trim(notNameChars.ReplaceAllString(strings.ToLower(name), "-"), "-")
	if name == "" {
		return "image"
	}
	return name
}

// BuiltImage checks source and name and returns the image BuildImage
// would make of them, as `onctl create --image` takes it.
func BuiltImage(source, name string) (string, error) {
	s, err := parseImageSource(source)
	if err != nil {
		return "", err
	}
	if name == "" {
		name = s.defaultName()
	}
	if !builtName.MatchString(name) {
		return "", fmt.Errorf("%q can't be an image's name: use lowercase letters, digits, and single dots, dashes or underscores between them", name)
	}
	return cloud.OCIImagePrefix + builtImageRepo + name, nil
}

// BuildImage builds an image fc microVMs can boot from source (a
// Dockerfile, a directory with one, or a container image) and returns it
// as `onctl create --image` takes it. What podman prints goes to out.
func BuildImage(source, name, stateDir string, out io.Writer) (string, error) {
	image, err := BuiltImage(source, name)
	if err != nil {
		return "", err
	}
	s, err := parseImageSource(source)
	if err != nil {
		return "", err
	}
	if _, err := exec.LookPath("podman"); err != nil {
		return "", errors.New("building an image needs podman on this host (apt-get install podman, or dnf install podman)")
	}
	work, err := os.MkdirTemp("", "onctl-image-*")
	if err != nil {
		return "", err
	}
	defer func() { _ = os.RemoveAll(work) }()
	p := podman{out: out}
	if err := p.useDockerHub(work); err != nil {
		return "", err
	}

	base := s.ref
	from := s.ref
	if s.dockerfile != "" {
		idFile := filepath.Join(work, "id")
		if err := p.run("build", "--iidfile", idFile, "-f", s.dockerfile, s.context); err != nil {
			return "", fmt.Errorf("building %s: %w", s.dockerfile, err)
		}
		id, err := os.ReadFile(idFile)
		if err != nil {
			return "", err
		}
		base = strings.TrimPrefix(strings.TrimSpace(string(id)), "sha256:")
		if from, err = filepath.Abs(s.dockerfile); err != nil {
			return "", err
		}
	} else if p.command("image", "exists", s.ref).Run() != nil {
		if err := p.run("pull", s.ref); err != nil {
			return "", fmt.Errorf("pulling %s: %w", s.ref, err)
		}
	}

	var info struct {
		ID     string `json:"Id"`
		Config containerConfig
	}
	data, err := p.command("image", "inspect", "--format", "{{json .}}", base).Output()
	if err != nil {
		return "", fmt.Errorf("podman image inspect %s: %w%s", base, err, stderrOf(err))
	}
	if err := json.Unmarshal(data, &info); err != nil {
		return "", fmt.Errorf("reading the config of %s: %w", base, err)
	}

	boot := filepath.Join(work, "boot")
	if err := writeBootContext(boot, info.ID, from, info.Config, hostNameservers()); err != nil {
		return "", err
	}
	tag := strings.TrimPrefix(image, cloud.OCIImagePrefix)
	var said bytes.Buffer
	p.out = io.MultiWriter(out, &said)
	if err := p.run("build", "-t", tag, "-f", filepath.Join(boot, "Containerfile"), boot); err != nil {
		// bootable.sh's own reason, when it gave one, over podman's "exit
		// status 1": the tui shows only the error.
		for _, line := range strings.Split(said.String(), "\n") {
			if reason, ok := strings.CutPrefix(line, "onctl: "); ok {
				err = errors.New(strings.TrimSpace(reason))
			}
		}
		return "", fmt.Errorf("%s: %w", from, err)
	}
	// Now rather than at the first create, so what's wrong with it shows here.
	if _, err := (DebugfsRootfsPreparer{}).ResolveOCIImage(tag, filepath.Join(stateDir, "images")); err != nil {
		return "", err
	}
	return image, nil
}

// writeBootContext writes the build that makes image id bootable to dir.
func writeBootContext(dir, id, from string, c containerConfig, nameservers []string) error {
	var resolv strings.Builder
	for _, ns := range nameservers {
		fmt.Fprintf(&resolv, "nameserver %s\n", ns)
	}
	files := map[string]string{
		"bootable.sh":                 bootableScript,
		"hosts":                       "127.0.0.1\tlocalhost\n::1\tlocalhost ip6-localhost ip6-loopback\n",
		"resolv.conf":                 resolv.String(),
		"onctl-ssh-host-keys.service": sshHostKeysUnit,
	}
	label, err := json.Marshal(from)
	if err != nil {
		return err
	}
	run := `RUN ["/bin/sh", "/onctl-bootable.sh"]`
	// hosts and resolv.conf are copied: what a RUN writes to them is lost,
	// since podman mounts its own over them.
	b := "FROM " + id + "\nUSER root\nLABEL " + builtImageLabel + "=" + strings.ReplaceAll(string(label), "$", `\$`) + "\n" +
		"COPY hosts resolv.conf /etc/\n" +
		"COPY onctl-ssh-host-keys.service /etc/systemd/system/\n" +
		"COPY bootable.sh /onctl-bootable.sh\n"
	if env := containerProfile(c); env != "" {
		files["onctl-container-env.sh"] = env
		b += "COPY onctl-container-env.sh /etc/profile.d/\n"
	}
	if unit := containerUnit(c); unit != "" {
		files["onctl-container.service"] = unit
		b += "COPY onctl-container.service /etc/systemd/system/\n"
		run = `RUN ["/bin/sh", "/onctl-bootable.sh", "service"]`
	}
	files["Containerfile"] = b + run + "\nRUN [\"/bin/rm\", \"/onctl-bootable.sh\"]\n"

	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0644); err != nil {
			return err
		}
	}
	return nil
}

// containerConfig is the part of an image's config that says what to run.
type containerConfig struct {
	User       string
	Env        []string
	Entrypoint []string
	Cmd        []string
	WorkingDir string
	StopSignal string
}

// command is what the container runs, or nil when that is nothing to
// start in a VM: no command, a shell (a base image's), or an init.
func (c containerConfig) command() []string {
	argv := append(append([]string{}, c.Entrypoint...), c.Cmd...)
	if len(argv) == 1 {
		switch filepath.Base(argv[0]) {
		case "sh", "bash", "ash", "dash", "zsh", "init", "systemd":
			return nil
		}
	}
	return argv
}

// containerLauncher runs the command as a container runtime would where
// systemd differs: it is looked up on the image's PATH, and its output is a
// pipe rather than journal sockets, which can't be reopened by path as
// images that log to /dev/stderr do (nginx).
const containerLauncher = `exec "$@" > >(exec systemd-cat -t onctl-container) 2>&1`

// unitQuote quotes s as one word of a unit's setting. $ is expanded in
// ExecStart= only.
func unitQuote(s string, execLine bool) string {
	r := []string{`\`, `\\`, `"`, `\"`, "\n", `\n`, "\t", `\t`, "\r", `\r`, "%", "%%"}
	if execLine {
		r = append(r, "$", "$$")
	}
	return `"` + strings.NewReplacer(r...).Replace(s) + `"`
}

// containerUnit is the systemd unit that runs the container's command, or
// "" when it has none.
func containerUnit(c containerConfig) string {
	argv := c.command()
	if len(argv) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("# Written by `onctl images build`. Logs: journalctl -u onctl-container\n" +
		"[Unit]\nDescription=The container image's command\nAfter=network.target\n\n[Service]\n")
	user, group, _ := strings.Cut(c.User, ":")
	root := user == "" || user == "root" || user == "0"
	if !root {
		fmt.Fprintf(&b, "User=%s\n", user)
	}
	if group != "" {
		fmt.Fprintf(&b, "Group=%s\n", group)
	}
	if c.WorkingDir != "" {
		fmt.Fprintf(&b, "WorkingDirectory=%s\n", strings.ReplaceAll(c.WorkingDir, "%", "%%"))
	}
	if root {
		// systemd sets it for any other user; the image's own, below, wins.
		b.WriteString("Environment=HOME=/root\n")
	}
	for _, kv := range c.Env {
		if name, _, ok := strings.Cut(kv, "="); ok && containerEnvN.MatchString(name) {
			fmt.Fprintf(&b, "Environment=%s\n", unitQuote(kv, false))
		}
	}
	words := []string{"/bin/bash", "-c", unitQuote(containerLauncher, true), "onctl-container"}
	for _, a := range argv {
		words = append(words, unitQuote(a, true))
	}
	fmt.Fprintf(&b, "ExecStart=%s\nKillMode=mixed\n", strings.Join(words, " "))
	if c.StopSignal != "" {
		fmt.Fprintf(&b, "KillSignal=%s\n", c.StopSignal)
	}
	b.WriteString("Restart=on-failure\n\n[Install]\nWantedBy=multi-user.target\n")
	return b.String()
}

// containerProfile gives login shells the image's ENV: without its PATH, a
// golang image has no `go` over ssh.
func containerProfile(c containerConfig) string {
	var b strings.Builder
	for _, kv := range c.Env {
		if name, value, ok := strings.Cut(kv, "="); ok && containerEnvN.MatchString(name) {
			fmt.Fprintf(&b, "export %s='%s'\n", name, strings.ReplaceAll(value, `'`, `'\''`))
		}
	}
	return b.String()
}

// hostNameservers are the DNS servers of this host, for the VM to use: on
// a closed network public ones don't answer. A loopback one is this host's
// own resolver, which a VM can't reach, so systemd-resolved's list of real
// ones is read first.
func hostNameservers() []string {
	for _, path := range []string{"/run/systemd/resolve/resolv.conf", "/etc/resolv.conf"} {
		data, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		if ns := parseNameservers(string(data)); len(ns) > 0 {
			return ns
		}
	}
	return []string{"8.8.8.8", "1.1.1.1"}
}

// parseNameservers is the servers in a resolv.conf a microVM can use. It
// has IPv4 only, and libc reads no more than three: with a host's IPv6 ones
// first, none it can reach would be among them.
func parseNameservers(conf string) []string {
	var ns []string
	for _, line := range strings.Split(conf, "\n") {
		f := strings.Fields(line)
		if len(f) < 2 || f[0] != "nameserver" {
			continue
		}
		if a, err := netip.ParseAddr(f[1]); err == nil && a.Is4() && !a.IsLoopback() && !a.IsLinkLocalUnicast() && !slices.Contains(ns, f[1]) {
			ns = append(ns, f[1])
		}
	}
	return ns[:min(len(ns), 3)]
}

// podman runs podman, with its output to out.
type podman struct {
	out io.Writer
	env []string
}

func (p podman) command(args ...string) *exec.Cmd {
	cmd := exec.Command("podman", args...)
	if p.env != nil {
		cmd.Env = append(os.Environ(), p.env...)
	}
	return cmd
}

func (p podman) run(args ...string) error {
	cmd := p.command(args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, p.out, p.out
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("podman %s: %w", args[0], err)
	}
	return nil
}

// useDockerHub makes short names ("node:22", in nearly every Dockerfile)
// mean Docker Hub's, as docker has them, on a host whose podman isn't
// configured to search any registry. A host that is keeps its own.
func (p *podman) useDockerHub(work string) error {
	out, err := p.command("info", "--format", "{{json .Registries}}").Output()
	if err != nil {
		return fmt.Errorf("podman info: %w%s", err, stderrOf(err))
	}
	var registries struct {
		Search []string `json:"search"`
	}
	if err := json.Unmarshal(out, &registries); err != nil {
		return fmt.Errorf("reading podman's registries: %w", err)
	}
	if len(registries.Search) > 0 || os.Getenv("CONTAINERS_REGISTRIES_CONF") != "" {
		return nil
	}
	// On top of the host's own file, which may name mirrors.
	conf, err := os.ReadFile("/etc/containers/registries.conf")
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	path := filepath.Join(work, "registries.conf")
	if err := os.WriteFile(path, append([]byte("unqualified-search-registries = [\"docker.io\"]\n"), conf...), 0644); err != nil {
		return err
	}
	p.env = []string{"CONTAINERS_REGISTRIES_CONF=" + path}
	return nil
}

// ListBuiltImages lists the images BuildImage made on this host; none
// when there is no podman, or this can't be an fc host (a Mac's podman
// may not even be running).
func ListBuiltImages() ([]cloud.CloudImage, error) {
	if runtime.GOOS != "linux" {
		return nil, nil
	}
	if _, err := exec.LookPath("podman"); err != nil {
		return nil, nil
	}
	out, err := exec.Command("podman", "images", "--filter", "reference="+builtImageRepo+"*",
		"--format", `{{.Repository}}|{{.Size}}|{{index .Labels "`+builtImageLabel+`"}}`).Output()
	if err != nil {
		return nil, fmt.Errorf("listing podman's images: %w%s", err, stderrOf(err))
	}
	return parseBuiltImages(string(out)), nil
}

func parseBuiltImages(out string) []cloud.CloudImage {
	var images []cloud.CloudImage
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		f := strings.SplitN(line, "|", 3)
		if len(f) < 3 || !strings.HasPrefix(f[0], builtImageRepo) {
			continue
		}
		images = append(images, cloud.CloudImage{Name: cloud.OCIImagePrefix + f[0], Type: "built here", Size: f[1], Description: f[2]})
	}
	return images
}
