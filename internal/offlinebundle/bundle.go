// Package offlinebundle makes and reads the one file an air-gapped KVM host
// is set up from: onctl, Firecracker, the egress proxy, the guest kernel,
// the box images, OpenCode and the harnesses. It is made where there is internet
// (`onctl offline-bundle build`) and installed where there is none.
package offlinebundle

import (
	"archive/tar"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"
)

// schema is the bundle format's version: an install refuses a newer one.
const schema = 2

const manifestName = "manifest.json"

// packed ends the name of a zstd-compressed file; it is installed unpacked,
// without it. onctl itself isn't packed: it is what does the unpacking, taken
// out with tar on a host that may have no zstd.
const packed = ".zst"

// What a file in a bundle is, which decides where it is installed.
const (
	KindBinary = "binary" // goes in /usr/local/bin under its own name
	KindKernel = "kernel" // a zstd-compressed guest kernel
	KindImage  = "image"  // a zstd-compressed root filesystem
	KindAgent  = "agent"  // a coding agent's binary, for onctl's cache
	// KindHarnesses is a tarball of onctl's harness cache: an unattended
	// run gets a harness from there when it can't ask GitHub.
	KindHarnesses = "harnesses"
)

// File is one file of a bundle.
type File struct {
	Name string `json:"name"`
	Kind string `json:"kind"`
	// SHA256 is the file's checksum, as it is in the bundle.
	SHA256 string `json:"sha256"`
	// Version says what it is to a person; may be empty.
	Version string `json:"version,omitempty"`

	// path is where the file is while a bundle is being made.
	path string
}

// Manifest is a bundle's first entry.
type Manifest struct {
	Schema  int       `json:"schema"`
	Arch    string    `json:"arch"` // uname -m
	Onctl   string    `json:"onctl"`
	Created time.Time `json:"created"`
	// Files, in the order they are in the bundle. The first image is the
	// one boxes boot by default.
	Files []File `json:"files"`
}

// Has reports whether the bundle holds a file called name.
func (m Manifest) Has(name string) bool {
	for _, f := range m.Files {
		if f.Name == name {
			return true
		}
	}
	return false
}

// write writes the bundle to w, checksumming m's files first.
func write(w io.Writer, m Manifest) error {
	for i, f := range m.Files {
		sum, err := fileSHA256(f.path)
		if err != nil {
			return err
		}
		m.Files[i].SHA256 = sum
	}
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	tw := tar.NewWriter(w)
	if err := tw.WriteHeader(&tar.Header{Name: manifestName, Mode: 0o644, Size: int64(len(b)), ModTime: m.Created}); err != nil {
		return err
	}
	if _, err := tw.Write(b); err != nil {
		return err
	}
	for _, f := range m.Files {
		if err := addFile(tw, f, m.Created); err != nil {
			return fmt.Errorf("%s: %w", f.Name, err)
		}
	}
	return tw.Close()
}

func addFile(tw *tar.Writer, f File, mod time.Time) error {
	in, err := os.Open(f.path)
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()
	info, err := in.Stat()
	if err != nil {
		return err
	}
	mode := int64(0o644)
	if f.Kind == KindBinary || f.Kind == KindAgent {
		mode = 0o755
	}
	if err := tw.WriteHeader(&tar.Header{Name: f.Name, Mode: mode, Size: info.Size(), ModTime: mod}); err != nil {
		return err
	}
	_, err = io.Copy(tw, in)
	return err
}

// walk reads the bundle at path, calling each with every file in it. The
// files have to be the manifest's, in its order.
func walk(path string, each func(f File, r io.Reader) error) (Manifest, error) {
	var m Manifest
	in, err := os.Open(path)
	if err != nil {
		return m, err
	}
	defer func() { _ = in.Close() }()
	tr := tar.NewReader(in)
	hdr, err := tr.Next()
	if err != nil || hdr.Name != manifestName {
		return m, fmt.Errorf("%s is not an onctl offline bundle", path)
	}
	if err := json.NewDecoder(tr).Decode(&m); err != nil {
		return m, fmt.Errorf("%s: reading %s: %w", path, manifestName, err)
	}
	if m.Schema != schema {
		return m, fmt.Errorf("%s has bundle format %d, this onctl reads %d: install it with the onctl inside it", path, m.Schema, schema)
	}
	for _, f := range m.Files {
		// Names become paths on the host.
		if f.Name == "" || strings.ContainsAny(f.Name, `/\`) || f.Name[0] == '.' {
			return m, fmt.Errorf("%s: bad file name %q", path, f.Name)
		}
		hdr, err := tr.Next()
		if err != nil {
			if errors.Is(err, io.EOF) {
				err = io.ErrUnexpectedEOF
			}
			return m, fmt.Errorf("%s is incomplete, %s is missing: %w", path, f.Name, err)
		}
		if hdr.Name != f.Name {
			return m, fmt.Errorf("%s: found %s where %s should be", path, hdr.Name, f.Name)
		}
		if err := each(f, tr); err != nil {
			return m, fmt.Errorf("%s: %w", f.Name, err)
		}
	}
	return m, nil
}

// Verify reads the whole bundle at path and checks every file in it
// against the manifest.
func Verify(path string) (Manifest, error) {
	return walk(path, func(f File, r io.Reader) error {
		h := sha256.New()
		if _, err := io.Copy(h, r); err != nil {
			return err
		}
		return checkSum(h.Sum(nil), f.SHA256)
	})
}

func checkSum(got []byte, want string) error {
	if g := hex.EncodeToString(got); g != want {
		return fmt.Errorf("wrong checksum: SHA-256 %s, not %s", g, want)
	}
	return nil
}

func fileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
