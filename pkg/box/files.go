package box

import (
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/cdalar/onctl/internal/files"
	"github.com/spf13/viper"
)

// TemplatesURL is where ResolveFile looks for a name it finds neither on
// disk nor among onctl's own files (onctl create -a docker/docker.sh),
// unless TemplatesBase says otherwise.
const TemplatesURL = "https://templates.onctl.com/"

// TemplatesBase is where templates come from: ONCTL_TEMPLATES_URL, else
// templates.url in onctl.yaml, else TemplatesURL. An http(s) URL, or a
// directory: a host without internet keeps a copy of onctl-templates.
func TemplatesBase() string {
	if v := strings.TrimSpace(os.Getenv("ONCTL_TEMPLATES_URL")); v != "" {
		return v
	}
	if v := strings.TrimSpace(viper.GetString("templates.url")); v != "" {
		return v
	}
	return TemplatesURL
}

// ReadTemplate is the template name (index.yaml, docker/docker.sh) from
// TemplatesBase, and where it was read.
func ReadTemplate(name string) (content []byte, from string, err error) {
	base := TemplatesBase()
	if !strings.HasPrefix(base, "http://") && !strings.HasPrefix(base, "https://") {
		from = filepath.Join(base, filepath.FromSlash(name))
		content, err = os.ReadFile(from)
		return content, from, err
	}
	content, err = download(strings.TrimRight(base, "/") + "/" + name)
	return content, strings.TrimRight(base, "/") + "/" + name, err
}

// download is url's body, an error unless it is 200 OK.
func download(url string) ([]byte, error) {
	client := http.Client{Timeout: 60 * time.Second}
	resp, err := client.Get(url)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("http %d", resp.StatusCode)
	}
	return io.ReadAll(resp.Body)
}

// ResolveFile is a local path to the apply file, cloud-init file or
// template name: name itself when it's on disk, else a copy of onctl's
// embedded file of that name, else a download of name (an http(s) URL,
// or a path under TemplatesBase).
func ResolveFile(name string) (string, error) {
	if name == "" {
		return "", nil
	}
	if _, err := os.Stat(name); err == nil {
		return name, nil
	}
	if content, err := files.EmbededFiles.ReadFile(name); err == nil {
		log.Println("[DEBUG]", name, "found in onctl's embedded files")
		return writeTemp(name, content)
	}
	if strings.HasPrefix(name, "http://") || strings.HasPrefix(name, "https://") {
		content, err := download(name)
		if err != nil {
			return "", fmt.Errorf("%s isn't on disk or among onctl's files, and downloading it failed: %w", name, err)
		}
		log.Println("[DEBUG]", name, "downloaded")
		return writeTemp(filepath.Base(name), content)
	}
	content, from, err := ReadTemplate(name)
	if err != nil {
		return "", fmt.Errorf("%s isn't on disk, among onctl's files, or at %s: %w", name, from, err)
	}
	log.Println("[DEBUG]", name, "read from", from)
	return writeTemp(filepath.Base(name), content)
}

// writeTemp writes content to name (which may hold directories) in a new
// temporary directory, so the file keeps its name on the VM.
func writeTemp(name string, content []byte) (string, error) {
	dir, err := os.MkdirTemp("", "onctl")
	if err != nil {
		return "", err
	}
	path := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return "", err
	}
	if err := os.WriteFile(path, content, 0o644); err != nil {
		return "", err
	}
	return path, nil
}
