package cmd

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"
)

// The agent settings: which coding agent `onctl agent` runs, on which
// model, through which network, with which rules. Each is a flag of
// `onctl agent`, an environment variable, and a key in onctl.yaml's
// agent: section -- the flag beats the variable, the variable the file.
// The tui's Settings screen (tuisettings.go) shows where each comes from
// and writes the file; the tui's runs get them as flags (tuiAgentArgs).

// agentSetting is one of them.
type agentSetting struct {
	key  string  // under agent: in onctl.yaml
	env  string  // "" for none
	flag string  // `onctl agent`'s
	arg  *string // the flag's variable
}

var agentSettings = []agentSetting{
	{"name", envTUIAgent, "agent", &claudeAgentArg},
	{"llmBaseURL", envTUILLM, "llm-base-url", &claudeLLMBaseURL},
	{"llmModel", envTUILLMName, "llm-model", &claudeLLMModel},
	{"egress", envTUIEgress, "egress", &claudeEgress},
	{"agentBin", envTUIAgBin, "agent-bin", &claudeAgentBin},
	{"harness", "", "harness", &claudeHarnessArg},
	{"mux", muxEnv, "mux", &muxArg},
}

// The LLM the agent talks to, Settings' LLM row: agent: llm in onctl.yaml,
// anthropic for Anthropic's API on Claude's login, server for the LLM
// server llmBaseURL names. Unset, the server when one is set. Picking
// Anthropic leaves the server's URL and model in the file -- left out of
// the run, not deleted -- so switching back is a pick, not typing them in
// again. anthropic is the word board restart --llm takes too.
const (
	llmKey           = "llm"
	llmPickAnthropic = "anthropic"
	llmPickServer    = "server"
)

// llmPickedAnthropic says whether the LLM row picks Anthropic over the LLM
// server onctl.yaml's agent: section (file) may name.
func llmPickedAnthropic(file map[string]string) bool {
	return strings.TrimSpace(file[llmKey]) == llmPickAnthropic
}

// leftOut says whether s is left out of a run: the LLM server's URL and
// model are when the LLM row picks Anthropic.
func (s agentSetting) leftOut(file map[string]string) bool {
	return (s.key == "llmBaseURL" || s.key == "llmModel") && llmPickedAnthropic(file)
}

// findAgentSetting is the setting stored under key.
func findAgentSetting(key string) agentSetting {
	for _, s := range agentSettings {
		if s.key == key {
			return s
		}
	}
	panic("no agent setting " + key)
}

// agentConfigPath is the onctl.yaml onctl reads: --config's, else the
// one in the .onctl directory onctl uses (./.onctl before ~/.onctl). A
// variable for tests, which keep away from the developer's own.
var agentConfigPath = func() (string, error) {
	if flagConfigFile != "" {
		return flagConfigFile, nil
	}
	dir, err := resolveConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "onctl.yaml"), nil
}

// agentFileSettings is onctl.yaml's agent: section; empty when the file
// or the section is missing.
func agentFileSettings() map[string]string {
	path, err := agentConfigPath()
	if err != nil {
		return nil
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var f struct {
		Agent map[string]string `yaml:"agent"`
	}
	if yaml.Unmarshal(b, &f) != nil {
		return nil
	}
	return f.Agent
}

// value is s as the environment, else onctl.yaml, says, and where it
// came from: the variable's name, "onctl.yaml", or "" for neither.
func (s agentSetting) value(file map[string]string) (v, from string) {
	if s.env != "" {
		if v := strings.TrimSpace(os.Getenv(s.env)); v != "" {
			return v, s.env
		}
	}
	if v := strings.TrimSpace(file[s.key]); v != "" {
		return v, "onctl.yaml"
	}
	return "", ""
}

// applyAgentSettings gives each agent flag not given on the command line
// the environment's or onctl.yaml's value -- but not the LLM server's
// when the LLM row picks Anthropic.
func applyAgentSettings(cmd *cobra.Command) {
	file := agentFileSettings()
	for _, s := range agentSettings {
		if f := cmd.Flags().Lookup(s.flag); f != nil && f.Changed {
			continue
		}
		if s.leftOut(file) {
			continue
		}
		if v, _ := s.value(file); v != "" {
			*s.arg = v
		}
	}
}

// tuiAgentArgs is the flags the tui's runs get: each agent setting the
// environment or onctl.yaml gives, none when neither does, which is
// Claude Code on Claude's login. The tui starts `onctl agent` itself,
// which would read them too; given as flags they show in its command
// line.
func tuiAgentArgs() []string {
	file := agentFileSettings()
	var args []string
	for _, s := range agentSettings {
		if s.leftOut(file) {
			continue
		}
		if v, _ := s.value(file); v != "" {
			args = append(args, "--"+s.flag, v)
		}
	}
	return args
}

// agentImageKey is the agent: key of the image a box for an agent is made
// from on provider: acImage, fcImage. One per provider, since each has
// its own images -- an OCI reference on ac, a cloud's image elsewhere.
func agentImageKey(provider string) string { return provider + "Image" }

// agentImageSetting is that image for the provider in use as onctl.yaml
// has it, "" for none: the provider's default then.
func agentImageSetting() string {
	if cloudProvider == "" {
		return ""
	}
	return strings.TrimSpace(agentFileSettings()[agentImageKey(cloudProvider)])
}

// agentSizeKey is the agent: key of the size a box for an agent is made
// in on provider: fcSize, boxesSize. One per provider, as the image: each
// names its sizes its own way -- vCPUs and memory on fc, ch and ac,
// small/medium/large on boxes, a VM type on a cloud.
func agentSizeKey(provider string) string { return provider + "Size" }

// agentSizeSetting is that size for the provider in use as onctl.yaml has
// it, "" for none: the default then (boxSize).
func agentSizeSetting() string {
	if cloudProvider == "" {
		return ""
	}
	return strings.TrimSpace(agentFileSettings()[agentSizeKey(cloudProvider)])
}

// saveAgentSetting writes key's value into onctl.yaml's agent: section,
// "" removing it, and leaves the rest of the file -- its comments too --
// as it was.
func saveAgentSetting(key, value string) error {
	return editConfigSection("agent", "---- The coding agent (onctl agent; the tui's Settings) ----", value == "", func(agent *yaml.Node) {
		setMapping(agent, key, value)
	})
}

// editConfigSection has edit change onctl.yaml's section name, and leaves
// the rest of the file as it was. A missing section is made, under
// heading -- but not when edit only removes.
func editConfigSection(name, heading string, removing bool, edit func(section *yaml.Node)) error {
	path, err := agentConfigPath()
	if err != nil {
		return err
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(b, &doc); err != nil {
		return fmt.Errorf("reading %s: %w", path, err)
	}
	if doc.Kind == 0 { // an empty file
		doc = yaml.Node{Kind: yaml.DocumentNode, Content: []*yaml.Node{{Kind: yaml.MappingNode}}}
	}
	if doc.Kind != yaml.DocumentNode || len(doc.Content) == 0 || doc.Content[0].Kind != yaml.MappingNode {
		return fmt.Errorf("%s isn't a mapping", path)
	}
	section := mappingValue(doc.Content[0], name)
	if section == nil {
		if removing {
			return nil
		}
		section = &yaml.Node{Kind: yaml.MappingNode}
		doc.Content[0].Content = append(doc.Content[0].Content,
			&yaml.Node{Kind: yaml.ScalarNode, Value: name, HeadComment: heading}, section)
	}
	if section.Kind != yaml.MappingNode {
		return errors.New(name + ": in " + path + " isn't a mapping")
	}
	edit(section)
	var out bytes.Buffer
	enc := yaml.NewEncoder(&out)
	enc.SetIndent(2)
	if err := enc.Encode(&doc); err != nil {
		return err
	}
	if err := enc.Close(); err != nil {
		return err
	}
	return os.WriteFile(path, out.Bytes(), 0o644)
}

// mappingValue is key's value in the mapping m, nil without one.
func mappingValue(m *yaml.Node, key string) *yaml.Node {
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			return m.Content[i+1]
		}
	}
	return nil
}

// setMapping sets key to value in the mapping m; "" removes it.
func setMapping(m *yaml.Node, key, value string) {
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value != key {
			continue
		}
		if value == "" {
			m.Content = append(m.Content[:i], m.Content[i+2:]...)
		} else {
			m.Content[i+1] = &yaml.Node{Kind: yaml.ScalarNode, Value: value}
		}
		return
	}
	if value != "" {
		m.Content = append(m.Content, &yaml.Node{Kind: yaml.ScalarNode, Value: key}, &yaml.Node{Kind: yaml.ScalarNode, Value: value})
	}
}
