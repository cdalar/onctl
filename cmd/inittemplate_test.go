package cmd

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/cdalar/onctl/internal/files"
	"gopkg.in/yaml.v3"
)

// TestInitTemplateHasEverySetting: every onctl.yaml setting the code
// reads is in the onctl.yaml `onctl init` writes, set or as a commented
// example. That file is where users learn what they can set, so a new
// setting without its line there is one nobody finds.
func TestInitTemplateHasEverySetting(t *testing.T) {
	raw, err := files.EmbededFiles.ReadFile("init/onctl.yaml")
	if err != nil {
		t.Fatal(err)
	}
	documented := templateKeys(t, string(raw))

	read := map[string]string{} // key -> a file that reads it
	key := regexp.MustCompile(`viper\.(?:Get\w*|IsSet|BindPFlag|UnmarshalKey|SetDefault)\("([A-Za-z][\w-]*(?:\.[\w-]+)+)"`)
	err = filepath.WalkDir("..", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && (d.Name() == ".git" || d.Name() == "node_modules" || d.Name() == "docs") {
			return filepath.SkipDir
		}
		if d.IsDir() || !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
			return nil
		}
		src, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		for _, m := range key.FindAllStringSubmatch(string(src), -1) {
			read[m[1]] = p
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range agentSettings {
		read["agent."+s.key] = "cmd/agentsettings.go"
	}
	if len(read) < 50 {
		t.Fatalf("found only %d settings read: the scan is broken", len(read))
	}
	for k, where := range read {
		if !documented[k] {
			t.Errorf("%s (read in %s) isn't in internal/files/init/onctl.yaml", k, where)
		}
	}
}

// commentedKey is a commented-out "key:" line, kept indented.
var commentedKey = regexp.MustCompile(`(?m)^(\s*)# ?(\s*[a-z][\w-]*:(?:\s|$))`)

// templateKeys is every dotted key in the template, with its commented
// examples uncommented.
func templateKeys(t *testing.T, text string) map[string]bool {
	t.Helper()
	var doc map[string]any
	if err := yaml.Unmarshal([]byte(commentedKey.ReplaceAllString(text, "$1$2")), &doc); err != nil {
		t.Fatalf("the template with its examples uncommented isn't YAML: %v", err)
	}
	keys := map[string]bool{}
	var walk func(prefix string, v any)
	walk = func(prefix string, v any) {
		m, ok := v.(map[string]any)
		if !ok {
			return
		}
		for k, child := range m {
			full := k
			if prefix != "" {
				full = prefix + "." + k
			}
			keys[full] = true
			walk(full, child)
		}
	}
	walk("", doc)
	return keys
}
