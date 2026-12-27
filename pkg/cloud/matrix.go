package cloud

import (
	"errors"
	"fmt"
	"reflect"
	"slices"
)

// The capability matrix: what each provider does, declared in one place so
// callers read it instead of branching on provider ids or status strings.
// Every cell says whether the contract suite (go test -tags contract) checks
// it against the provider's fake. A cell that isn't checked is a claim taken
// from the provider's code, not yet proven; ProvenOnly drops those.

// Cell is one capability of one provider: its value, and whether the
// contract suite proves it.
type Cell[T any] struct {
	Value  T
	Proven bool
}

// PauseKind is what Pause does to a VM.
type PauseKind string

const (
	// PauseStop stops (or deallocates, or shelves) the VM; it keeps its disk.
	PauseStop PauseKind = "stop"
	// PauseSnapshotDelete snapshots the disk and deletes the server, so the
	// paused VM is only a snapshot (Hetzner, which bills stopped servers).
	PauseSnapshotDelete PauseKind = "snapshot-and-delete"
	// PauseSnapshotMemory snapshots the running VM, memory included, and
	// keeps it.
	PauseSnapshotMemory PauseKind = "snapshot-memory"
	// PauseUnsupported is a Pause that returns an error.
	PauseUnsupported PauseKind = "unsupported"
)

// Listing is where a stopped or paused VM shows up.
type Listing string

const (
	InList       Listing = "list"
	InListPaused Listing = "list-paused"
	InBoth       Listing = "both"
	InNeither    Listing = "neither" // the provider can't pause
)

// Readiness is how a provider knows a VM's ssh is up (Vm.SSHReady).
type Readiness string

const (
	ReadyProbe      Readiness = "probe"  // a TCP probe of the ssh port
	ReadyFromStatus Readiness = "status" // derived from the VM's status
	ReadyNever      Readiness = "never"  // SSHReady is never set
)

// SourceKind is how a requested size or image reaches a provider's Deploy.
type SourceKind string

const (
	FromRequest SourceKind = "request" // Deploy reads it off the Vm
	FromConfig  SourceKind = "config"  // Deploy reads it from a config key
	Unsupported SourceKind = "unsupported"
)

// Source is where a provider's Deploy takes a size or image from. Key is
// the config key, for FromConfig.
type Source struct {
	Kind SourceKind
	Key  string
}

// Capabilities is one provider's row of the matrix.
type Capabilities struct {
	Provider string

	Pause Cell[PauseKind]
	// StoppedIn is where a paused VM is listed, and PausedStatuses the
	// statuses that mean paused on a VM List returns.
	StoppedIn      Cell[Listing]
	PausedStatuses Cell[[]string]
	SSHReady       Cell[Readiness]
	// ReportsDead is whether List can report a VM with status "dead": a
	// local VMM process that died out of band, which Create replaces.
	ReportsDead Cell[bool]
	// ConfigOptional is whether the provider runs without an onctl.yaml.
	ConfigOptional Cell[bool]
	// HostOS is the OS of the machine onctl runs on that the provider
	// needs, for one that makes its VMs on that machine: "linux" for the
	// KVM monitors, "darwin" for Apple containers. Empty for a provider
	// that makes them elsewhere, which runs from any OS.
	HostOS Cell[string]
	Size   Cell[Source]
	Image  Cell[Source]

	// The optional interfaces the provider implements.
	ListImages      Cell[bool] // ImageLister
	ListSizes       Cell[bool] // SizeLister
	Restart         Cell[bool] // Restarter
	DestroySnapshot Cell[bool] // SnapshotDestroyer
	Dial            Cell[bool] // Dialer
	AuthorizeKey    Cell[bool] // KeyAuthorizer
}

// NamedCell is a cell with its name, for walking a row.
type NamedCell struct {
	Name   string
	Value  any
	Proven bool
}

// Cells is the row's cells by name, in a fixed order.
func (c Capabilities) Cells() []NamedCell {
	return []NamedCell{
		named("pause", c.Pause),
		named("stopped-in", c.StoppedIn),
		named("paused-statuses", c.PausedStatuses),
		named("ssh-ready", c.SSHReady),
		named("reports-dead", c.ReportsDead),
		named("config-optional", c.ConfigOptional),
		named("host-os", c.HostOS),
		named("size", c.Size),
		named("image", c.Image),
		named("list-images", c.ListImages),
		named("list-sizes", c.ListSizes),
		named("restart", c.Restart),
		named("destroy-snapshot", c.DestroySnapshot),
		named("dial", c.Dial),
		named("authorize-key", c.AuthorizeKey),
	}
}

func named[T any](name string, c Cell[T]) NamedCell {
	return NamedCell{Name: name, Value: c.Value, Proven: c.Proven}
}

// Cell is the row's cell called name.
func (c Capabilities) Cell(name string) (NamedCell, bool) {
	for _, nc := range c.Cells() {
		if nc.Name == name {
			return nc, true
		}
	}
	return NamedCell{}, false
}

// ProvenOnly is the row with every unproven cell set to its zero value --
// false, empty, or "" -- so a caller that trusts only what the contract
// suite checks reads an unproven capability as absent.
func (c Capabilities) ProvenOnly() Capabilities {
	return Capabilities{
		Provider:        c.Provider,
		Pause:           provenOnly(c.Pause),
		StoppedIn:       provenOnly(c.StoppedIn),
		PausedStatuses:  provenOnly(c.PausedStatuses),
		SSHReady:        provenOnly(c.SSHReady),
		ReportsDead:     provenOnly(c.ReportsDead),
		ConfigOptional:  provenOnly(c.ConfigOptional),
		HostOS:          provenOnly(c.HostOS),
		Size:            provenOnly(c.Size),
		Image:           provenOnly(c.Image),
		ListImages:      provenOnly(c.ListImages),
		ListSizes:       provenOnly(c.ListSizes),
		Restart:         provenOnly(c.Restart),
		DestroySnapshot: provenOnly(c.DestroySnapshot),
		Dial:            provenOnly(c.Dial),
		AuthorizeKey:    provenOnly(c.AuthorizeKey),
	}
}

func provenOnly[T any](c Cell[T]) Cell[T] {
	if c.Proven {
		return c
	}
	return Cell[T]{}
}

// ErrNoCapabilities is what CapabilitiesOf returns for an id with no row.
var ErrNoCapabilities = errors.New("no capabilities declared for this provider")

// CapabilitiesOf is the matrix row of the provider with this id (the ids
// box.Providers lists).
func CapabilitiesOf(id string) (Capabilities, error) {
	for _, c := range matrix {
		if c.Provider == id {
			return c, nil
		}
	}
	return Capabilities{}, fmt.Errorf("%s: %w", id, ErrNoCapabilities)
}

// Local reports whether the provider makes its VMs on the machine onctl
// runs on, not in a cloud or on another host.
func (c Capabilities) Local() bool { return c.HostOS.Value != "" }

// Matrix is every provider's row.
func Matrix() []Capabilities { return slices.Clone(matrix) }

// ProvidersWith is the ids of the providers whose cell called name has
// this value.
func ProvidersWith(name string, value any) []string {
	var ids []string
	for _, c := range matrix {
		if nc, ok := c.Cell(name); ok && reflect.DeepEqual(nc.Value, value) {
			ids = append(ids, c.Provider)
		}
	}
	return ids
}

// Verdict is how a declared cell compares with what a check observed.
type Verdict string

const (
	Agree      Verdict = "agree"       // proven, and the check agrees
	Disagree   Verdict = "disagree"    // proven, and the check sees otherwise
	Unbacked   Verdict = "unbacked"    // marked proven, but nothing checks it
	Stale      Verdict = "stale"       // checked, but still marked unproven
	NotChecked Verdict = "not-checked" // unproven and unchecked, as declared
)

// Compare is the verdict on cell, given whether a check ran and what it
// observed. Agree and NotChecked are the passing verdicts.
func Compare(cell NamedCell, checked bool, observed any) Verdict {
	switch {
	case !checked && cell.Proven:
		return Unbacked
	case !checked:
		return NotChecked
	case !cell.Proven:
		return Stale
	case reflect.DeepEqual(cell.Value, observed):
		return Agree
	default:
		return Disagree
	}
}

func declared[T any](v T) Cell[T] { return Cell[T]{Value: v} }

func request() Cell[Source]               { return declared(Source{Kind: FromRequest}) }
func config(key string) Cell[Source]      { return declared(Source{Kind: FromConfig, Key: key}) }
func unsupported() Cell[Source]           { return declared(Source{Kind: Unsupported}) }
func statuses(s ...string) Cell[[]string] { return declared(s) }

// matrix holds every provider's row, taken from its code. The contract
// cells it checks are listed in provenCells, below.
var matrix = []Capabilities{
	{
		Provider:       "ac",
		Pause:          declared(PauseStop),
		StoppedIn:      declared(InList),
		PausedStatuses: statuses("stopped"),
		SSHReady:       declared(ReadyFromStatus),
		HostOS:         declared("darwin"),
		Size:           request(),
		Image:          request(),
		ListImages:     declared(true),
	},
	{
		Provider:       "aws",
		Pause:          declared(PauseStop),
		StoppedIn:      declared(InList),
		PausedStatuses: statuses("stopped"),
		SSHReady:       declared(ReadyNever),
		Size:           request(),
		Image:          config("aws.vm.image"),
	},
	{
		Provider:       "azure",
		Pause:          declared(PauseStop),
		StoppedIn:      declared(InList),
		PausedStatuses: statuses("VM deallocated"),
		SSHReady:       declared(ReadyNever),
		Size:           config("azure.vm.type"),
		// The image is four keys (azure.vm.image.publisher, offer, sku,
		// version); a single image name has nowhere to go.
		Image: unsupported(),
	},
	{
		Provider:       "boxes",
		Pause:          declared(PauseSnapshotMemory),
		StoppedIn:      declared(InList),
		PausedStatuses: statuses("paused"),
		SSHReady:       declared(ReadyFromStatus),
		ConfigOptional: declared(true),
		Size:           request(),
		Image:          request(),
		ListImages:     declared(true),
		ListSizes:      declared(true),
		Dial:           declared(true),
		AuthorizeKey:   declared(true),
	},
	{
		Provider:       "ch",
		Pause:          declared(PauseSnapshotMemory),
		StoppedIn:      declared(InListPaused),
		PausedStatuses: statuses(),
		SSHReady:       declared(ReadyProbe),
		ReportsDead:    declared(true),
		HostOS:         declared("linux"),
		Size:           request(),
		Image:          request(),
	},
	{
		// fc's images come from a public catalog pkg/box reads, not from
		// an ImageLister on the provider.
		Provider:       "fc",
		Pause:          declared(PauseSnapshotMemory),
		StoppedIn:      declared(InListPaused),
		PausedStatuses: statuses(),
		SSHReady:       declared(ReadyFromStatus),
		ReportsDead:    declared(true),
		HostOS:         declared("linux"),
		Size:           request(),
		Image:          request(),
		Restart:        declared(true),
	},
	{
		Provider:       "gcp",
		Pause:          declared(PauseStop),
		StoppedIn:      declared(InList),
		PausedStatuses: statuses("TERMINATED"),
		SSHReady:       declared(ReadyNever),
		Size:           config("gcp.type"),
		Image:          unsupported(), // Deploy always uses its own image
		ListSizes:      declared(true),
	},
	{
		// A server powered off outside onctl stays in List as "off"; it has
		// no pause snapshot, so Resume can't bring it back.
		Provider:        "hetzner",
		Pause:           declared(PauseSnapshotDelete),
		StoppedIn:       declared(InListPaused),
		PausedStatuses:  statuses("off"),
		SSHReady:        declared(ReadyNever),
		Size:            request(),
		Image:           request(),
		ListImages:      declared(true),
		ListSizes:       declared(true),
		DestroySnapshot: declared(true),
	},
	{
		Provider:       "openshell",
		Pause:          declared(PauseStop),
		StoppedIn:      declared(InList),
		PausedStatuses: statuses("paused"),
		SSHReady:       declared(ReadyFromStatus),
		ConfigOptional: declared(true),
		Size:           unsupported(), // sandboxes have no size
		Image:          request(),
		Dial:           declared(true),
	},
	{
		// A shelved instance is in both List and ListPaused.
		Provider:       "ovh",
		Pause:          declared(PauseStop),
		StoppedIn:      declared(InBoth),
		PausedStatuses: statuses("SHELVED", "SHELVED_OFFLOADED"),
		SSHReady:       declared(ReadyNever),
		Size:           request(),
		Image:          request(),
		ListSizes:      declared(true),
	},
	{
		// Imported hosts: onctl doesn't make, pause or resume them.
		Provider:       "static",
		Pause:          declared(PauseUnsupported),
		StoppedIn:      declared(InNeither),
		PausedStatuses: statuses(),
		SSHReady:       declared(ReadyNever),
		Size:           unsupported(),
		Image:          unsupported(),
	},
}

// interfaceCells are the optional-interface cells, which the contract
// suite checks for every provider.
var interfaceCells = []string{"list-images", "list-sizes", "restart", "destroy-snapshot", "dial", "authorize-key"}

// provenCells are, per provider, the cells the contract suite checks
// against its fake. The suite fails when this list and its checks
// disagree in either direction.
var provenCells = map[string][]string{
	"ac":        {"pause", "stopped-in", "paused-statuses", "ssh-ready", "size", "image"},
	"aws":       {"pause", "stopped-in", "paused-statuses", "ssh-ready"},
	"azure":     {"pause", "stopped-in", "paused-statuses", "ssh-ready"},
	"boxes":     {"stopped-in", "paused-statuses", "ssh-ready", "size", "image"},
	"ch":        {"pause", "stopped-in", "paused-statuses", "reports-dead"},
	"fc":        {"pause", "stopped-in", "paused-statuses", "ssh-ready", "reports-dead"},
	"gcp":       {"pause"},
	"hetzner":   {"pause", "stopped-in", "paused-statuses"},
	"openshell": {"pause", "stopped-in", "paused-statuses", "ssh-ready"},
	"ovh":       {"pause", "stopped-in", "paused-statuses", "ssh-ready"},
	"static":    {"pause", "stopped-in", "size", "image"},
}

func init() {
	for i := range matrix {
		c := &matrix[i]
		for _, name := range interfaceCells {
			c.markProven(name)
		}
		for _, name := range provenCells[c.Provider] {
			c.markProven(name)
		}
	}
}

// markProven sets the Proven mark on the cell called name.
func (c *Capabilities) markProven(name string) {
	switch name {
	case "pause":
		c.Pause.Proven = true
	case "stopped-in":
		c.StoppedIn.Proven = true
	case "paused-statuses":
		c.PausedStatuses.Proven = true
	case "ssh-ready":
		c.SSHReady.Proven = true
	case "reports-dead":
		c.ReportsDead.Proven = true
	case "config-optional":
		c.ConfigOptional.Proven = true
	case "host-os":
		c.HostOS.Proven = true
	case "size":
		c.Size.Proven = true
	case "image":
		c.Image.Proven = true
	case "list-images":
		c.ListImages.Proven = true
	case "list-sizes":
		c.ListSizes.Proven = true
	case "restart":
		c.Restart.Proven = true
	case "destroy-snapshot":
		c.DestroySnapshot.Proven = true
	case "dial":
		c.Dial.Proven = true
	case "authorize-key":
		c.AuthorizeKey.Proven = true
	default:
		panic("capability matrix: no cell called " + name)
	}
}
