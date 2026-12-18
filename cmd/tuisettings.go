package cmd

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/cdalar/onctl/pkg/box"
	boxrun "github.com/cdalar/onctl/pkg/run"
	tea "github.com/charmbracelet/bubbletea"
	"gopkg.in/yaml.v3"
)

// `:settings`: where onctl makes boxes and what runs on them -- the
// provider, and the agent settings (agentsettings.go): the agent, its LLM
// server and model, the API key, the network, the agent binary, the
// rules. Each row says where its value comes from; enter changes it, in
// onctl.yaml's agent: section (the provider as :provider does). Azure
// DevOps' collections go in azureDevOps:, Repos from in repos:. The API key is only ever the
// environment's, and Azure DevOps' login this terminal's (azuredevops.go).

// settingRow is one of Settings' rows.
type settingRow struct {
	key, label string
	value      func(m *tuiModel) (v, from string)
	// change is enter on it.
	change func(m tuiModel) (tea.Model, tea.Cmd)
}

// agentRow is a row for the agent setting key, showing def when unset,
// changed by change.
func agentRow(key, label, def string, change func(m tuiModel) (tea.Model, tea.Cmd)) settingRow {
	return settingRow{key: key, label: label, change: change,
		value: func(*tuiModel) (string, string) {
			v, from := findAgentSetting(key).value(agentFileSettings())
			if v == "" {
				return def, "default"
			}
			return v, from
		}}
}

// askSetting is enter on a row typed in: the value, the current one to
// edit, empty for the default.
func askSetting(key, ask string) func(m tuiModel) (tea.Model, tea.Cmd) {
	return func(m tuiModel) (tea.Model, tea.Cmd) {
		v, _ := findAgentSetting(key).value(agentFileSettings())
		next, cmd := m.askText(taskForSetting, key, 0, ask+" (empty: the default)")
		nm := next.(tuiModel)
		nm.task.SetValue(v)
		nm.task.CursorEnd()
		return nm, cmd
	}
}

// chooseSetting is enter on a row with a few values to pick from.
func chooseSetting(key, title string, values ...string) func(m tuiModel) (tea.Model, tea.Cmd) {
	return func(m tuiModel) (tea.Model, tea.Cmd) {
		var choices []tuiChoice
		body := []string{title, ""}
		for i, v := range values {
			v, k := v, fmt.Sprint(i+1)
			body = append(body, k+"  "+v)
			choices = append(choices, tuiChoice{key: k, label: v, do: func(m tuiModel) (tea.Model, tea.Cmd) {
				if v == "direct" {
					v = ""
				}
				return m.saveSetting(key, v)
			}})
		}
		m.choose(title, body, choices...)
		return m, nil
	}
}

// settingGroup is a heading of Settings and the rows under it.
type settingGroup struct {
	title string
	rows  []settingRow
}

// settingGroups are Settings' rows, grouped by what they're about.
var settingGroups = []settingGroup{
	{"BOXES", []settingRow{
		{key: "provider", label: "Provider",
			value: func(*tuiModel) (string, string) {
				if cloudProvider == "" {
					return "- (enter picks one)", ""
				}
				return cloudProvider, providerSource()
			},
			change: func(m tuiModel) (tea.Model, tea.Cmd) {
				// Over Settings, so esc comes back to them, not Home.
				m.push(page{kind: pageTable, view: providersView})
				return m, nil
			}},
		agentRow("egress", "Network", "direct",
			chooseSetting("egress", "How does a box reach the internet?", "direct", egressProxy+" (fc: only through the host's sandbox-proxy)")),
		bootRow,
	}},
	{"AGENT", []settingRow{
		agentRow("name", "Agent", agentClaude,
			chooseSetting("name", "Which coding agent runs on a box?", agentClaude, agentOpenCode)),
		agentRow("mux", "Multiplexer", "herdr",
			chooseSetting("mux", "What keeps a session running on its box between attaches? (the Board reads an agent's status from herdr only)", "herdr", "tmux")),
		agentRow("harness", "Rules", "default (~/.onctl/harness/default, else pr-only for a task)",
			askSetting("harness", "The rules on the box: none, pr-only, a harness name or a directory")),
		agentRow("agentBin", "Agent binary", "- (installed on the box)",
			askSetting("agentBin", "The agent's binary, a path here, for boxes without internet")),
	}},
	{"LLM", []settingRow{
		agentRow("llmBaseURL", "LLM server", "- (Anthropic, on Claude's login)",
			askSetting("llmBaseURL", "Your LLM server, http://host:port (Claude Code and OpenCode use it in place of Anthropic's API)")),
		agentRow("llmModel", "LLM model", "- (the server's only one)",
			askSetting("llmModel", "Which of the LLM server's models?")),
		{key: "apiKey", label: "API key",
			value: func(*tuiModel) (string, string) {
				if os.Getenv(envLLMAPIKey) != "" {
					return "set", envLLMAPIKey
				}
				return "- (none: export " + envLLMAPIKey + " if the server wants one)", "default"
			},
			change: func(m tuiModel) (tea.Model, tea.Cmd) {
				return m, m.say("the API key is %s in your shell: it is never written to onctl.yaml", envLLMAPIKey)
			}},
	}},
	{"REPOS", []settingRow{
		{key: forgeSetting, label: "Repos from",
			value: func(m *tuiModel) (string, string) {
				_, from := loadForge()
				return forgeName(m.forge), from
			},
			change: func(m tuiModel) (tea.Model, tea.Cmd) { return m.chooseForge() }},
		{key: azureSetting, label: "Azure DevOps",
			value: func(*tuiModel) (string, string) {
				var from []string
				if strings.TrimSpace(os.Getenv(envAzureCollections)) != "" {
					from = append(from, envAzureCollections)
				}
				if len(azureFileCollections()) > 0 {
					from = append(from, "onctl.yaml")
				}
				if len(from) == 0 {
					return "- (the collections whose repositories to list)", "default"
				}
				return strings.Join(azureCollections(), ", "), strings.Join(from, " + ")
			},
			change: func(m tuiModel) (tea.Model, tea.Cmd) {
				next, cmd := m.askText(taskForSetting, azureSetting, 0, "Your Azure DevOps collections, https://dev.azure.com/org or https://server/collection, comma-separated (empty: none)")
				nm := next.(tuiModel)
				nm.task.SetValue(strings.Join(azureFileCollections(), ", "))
				nm.task.CursorEnd()
				return nm, cmd
			}},
		{key: "azureLogin", label: "Azure DevOps login",
			value: func(*tuiModel) (string, string) {
				for _, v := range azurePATVars {
					if strings.TrimSpace(os.Getenv(v)) != "" {
						return "set (enter checks it)", v
					}
				}
				return "this terminal's, git's or az's (enter checks it)", "default"
			},
			change: func(m tuiModel) (tea.Model, tea.Cmd) {
				cs := azureCollections()
				if len(cs) == 0 {
					return m, m.fail("name a collection on the Azure DevOps row first")
				}
				return m, tea.Batch(m.say("signing in to %s...", strings.Join(cs, ", ")), checkAzureLogin(cs))
			}},
	}},
	{"CONFIG", []settingRow{
		{key: "file", label: "File",
			value: func(*tuiModel) (string, string) {
				path, err := agentConfigPath()
				if err != nil {
					return "- (none: onctl init makes one)", ""
				}
				return path, ""
			},
			change: func(m tuiModel) (tea.Model, tea.Cmd) {
				path, err := agentConfigPath()
				if err != nil {
					return m, m.fail("no onctl.yaml to edit: %v (onctl init makes one)", err)
				}
				return m, editFile(path)
			}},
	}},
}

// settingRows are every group's rows, in order.
var settingRows = func() []settingRow {
	var rows []settingRow
	for _, g := range settingGroups {
		rows = append(rows, g.rows...)
	}
	return rows
}()

// azureSetting is the row of Azure DevOps' collections, in onctl.yaml's
// azureDevOps: section rather than agent:.
const azureSetting = "azureDevOps"

// The forge the tui works on, Settings' "Repos from" row: Repos and the
// Board show its repositories only, and the other isn't asked -- an
// on-prem host has no GitHub. repos.from in onctl.yaml; without it Azure
// DevOps when collections are set, else GitHub.
const (
	forgeSetting = "reposFrom"
	forgeGitHub  = "github"
	forgeAzure   = "azure"
)

// loadForge is the forge, and where that came from.
func loadForge() (forge, from string) {
	path, err := agentConfigPath()
	if err == nil {
		if b, err := os.ReadFile(path); err == nil {
			var f struct {
				Repos struct {
					From string `yaml:"from"`
				} `yaml:"repos"`
			}
			if yaml.Unmarshal(b, &f) == nil && (f.Repos.From == forgeGitHub || f.Repos.From == forgeAzure) {
				return f.Repos.From, "onctl.yaml"
			}
		}
	}
	if len(azureCollections()) > 0 {
		return forgeAzure, "default (collections set)"
	}
	return forgeGitHub, "default"
}

// saveForge writes the forge into onctl.yaml's repos: section.
func saveForge(forge string) error {
	return editConfigSection("repos", "---- Where the tui's repositories come from (Settings) ----", false, func(s *yaml.Node) {
		setMapping(s, "from", forge)
	})
}

// onForge reports whether repo is on the tui's forge; a session on no
// repository is on both.
func (m *tuiModel) onForge(repo string) bool {
	return repo == "" || boxrun.IsAzureDevOps(repo) == (m.forge == forgeAzure)
}

// forgeName is how Settings and the flash name forge.
func forgeName(forge string) string {
	if forge == forgeAzure {
		return "Azure DevOps"
	}
	return "GitHub"
}

// chooseForge is enter on Repos from.
func (m tuiModel) chooseForge() (tea.Model, tea.Cmd) {
	pick := func(forge string) func(m tuiModel) (tea.Model, tea.Cmd) {
		return func(m tuiModel) (tea.Model, tea.Cmd) {
			if err := saveForge(forge); err != nil {
				return m, m.fail("saving the setting: %v", err)
			}
			m.forge = forge
			return m, tea.Batch(m.say("Repos and the Board show %s's repositories", forgeName(forge)), m.listRepos(true))
		}
	}
	m.choose("Repos from", []string{"Whose repositories do Repos and the Board show?", "",
		"1  GitHub (gh's login)", "2  Azure DevOps (the collections on the Azure DevOps row)"},
		tuiChoice{key: "1", label: "GitHub", do: pick(forgeGitHub)},
		tuiChoice{key: "2", label: "Azure DevOps", do: pick(forgeAzure)})
	return m, nil
}

// checkAzureLogin says whether this terminal's login works on cs.
func checkAzureLogin(cs []string) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		said, ok := checkAzureCollections(ctx, cs)
		return tuiFlashMsg{text: said, isErr: !ok}
	}
}

// saveAzureSetting writes the collections typed into onctl.yaml, looks
// for projects in them, and says whether the login works there.
func (m tuiModel) saveAzureSetting(value string) (tea.Model, tea.Cmd) {
	cs, err := parseAzureCollections(value)
	if err != nil {
		return m, m.fail("%v", err)
	}
	if err := saveAzureCollections(cs); err != nil {
		return m, m.fail("saving the setting: %v", err)
	}
	if len(cs) == 0 {
		return m, tea.Batch(m.say("Azure DevOps: no collections in onctl.yaml"), m.listProjects(true))
	}
	return m, tea.Batch(m.say("saved; signing in to %s...", strings.Join(cs, ", ")), m.listProjects(true), checkAzureLogin(cs))
}

// editFile opens path in your editor -- $VISUAL, else $EDITOR, else vi --
// with the terminal handed over, and comes back to the tui when it quits.
// Settings read the file again as they show, so what you saved is what
// they say.
func editFile(path string) tea.Cmd {
	c := editorCommand(path)
	return tea.ExecProcess(c, func(err error) tea.Msg {
		if err != nil {
			return tuiFlashMsg{text: fmt.Sprintf("editing %s with %s: %v", path, c.Args[0], err), isErr: true}
		}
		return tuiFlashMsg{text: "edited " + path}
	})
}

// editorCommand is your editor on path: $VISUAL, else $EDITOR (either
// may carry flags, "code -w"), else vi.
func editorCommand(path string) *exec.Cmd {
	argv := strings.Fields(os.Getenv("VISUAL"))
	if len(argv) == 0 {
		argv = strings.Fields(os.Getenv("EDITOR"))
	}
	if len(argv) == 0 {
		argv = []string{"vi"}
	}
	return exec.Command(argv[0], append(argv[1:], path)...)
}

var settingsView = &tableView{
	name:     "settings",
	title:    "Settings",
	resource: "",
	columns:  []string{"SETTING", "VALUE", "FROM"},
	stateCol: -1,
	empty:    "No settings.",
	hotkeys:  []hotkey{{"enter", "change"}},
	// A group's heading stays over its rows that match the / filter.
	ownFilter: true,
	rows: func(m *tuiModel) []tableRow {
		var rows []tableRow
		for _, g := range settingGroups {
			var group []tableRow
			for _, r := range g.rows {
				v, from := r.value(m)
				group = append(group, tableRow{key: r.key, cells: []string{r.label, v, from}})
			}
			if group = filterRows(group, m.filter.Value()); len(group) > 0 {
				rows = append(rows, tableRow{key: "g:" + g.title, heading: true, cells: []string{g.title, "", ""}})
				rows = append(rows, group...)
			}
		}
		return rows
	},
}

// handleSettingsKey is :settings' enter; ok is false for the other keys.
func (m tuiModel) handleSettingsKey(key string) (tea.Model, tea.Cmd, bool) {
	r := m.currentRow()
	if key != "enter" || r == nil {
		return m, nil, false
	}
	for _, s := range settingRows {
		if s.key == r.key {
			next, cmd := s.change(m)
			return next, cmd, true
		}
	}
	return m, nil, true
}

// saveSetting writes the agent setting key into onctl.yaml, and says so --
// and when the environment's value still wins over it.
func (m tuiModel) saveSetting(key, value string) (tea.Model, tea.Cmd) {
	if key == azureSetting {
		return m.saveAzureSetting(value)
	}
	value = strings.TrimSpace(value)
	if strings.HasPrefix(value, egressProxy+" ") {
		value = egressProxy
	}
	if key == "llmBaseURL" && value != "" {
		if _, err := parseLLMServer(value); err != nil {
			return m, m.fail("%v", err)
		}
	}
	if err := saveAgentSetting(key, value); err != nil {
		return m, m.fail("saving the setting: %v", err)
	}
	s := findAgentSetting(key)
	shown := value
	if shown == "" {
		shown = "the default"
	}
	if s.env != "" && os.Getenv(s.env) != "" {
		return m, m.say("saved %s in onctl.yaml, but %s in your shell still wins", shown, s.env)
	}
	return m, m.say("%s: %s", key, shown)
}

// providerSource is where the tui's provider came from, in the order
// tuiProvider takes them: -p, the pick saved by the tui, or ONCTL_CLOUD.
func providerSource() string {
	switch {
	case cloudProvider == "":
		return ""
	case userProviderFlag == cloudProvider:
		return "-p"
	case loadTUIProvider() == cloudProvider:
		return "saved pick"
	case userOnctlCloud == cloudProvider:
		return "ONCTL_CLOUD"
	}
	return ""
}

// providerUnavailable is why this host can't run the provider name, ""
// when it can: fc and ch need Linux, ac a Mac.
func providerUnavailable(name string) string {
	if err := box.LocalVMMCheck(name, hostOS); err != nil {
		return "needs a Linux host"
	}
	if name == "ac" && hostOS != "darwin" {
		return "needs a Mac"
	}
	return ""
}

// currentAgent is the agent onctl agent runs, for the header's Agent line.
func currentAgent() string {
	agent, _ := findAgentSetting("name").value(agentFileSettings())
	if agent == "" {
		agent = agentClaude
	}
	return agent
}

// openSettings is , (and :settings): Settings over the page you're on,
// not a view of its own -- esc comes back to that page.
func (m *tuiModel) openSettings() tea.Cmd {
	if t := m.top(); t.kind == pageTable && t.view == settingsView {
		return nil
	}
	m.push(page{kind: pageTable, view: settingsView})
	m.filter.SetValue("")
	return m.list(settingsView.resource)
}
