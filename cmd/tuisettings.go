package cmd

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/cdalar/onctl/pkg/box"
	"github.com/cdalar/onctl/pkg/cloud"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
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
		next, cmd := m.askText(taskForSetting, key, ask+" (empty: the default)")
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

// imageSetting is the row of the image an agent's box is made from. Its
// value is in agent: under the provider's own key (agentImageKey).
const imageSetting = "image"

// defaultAgentImage is what an agent's box is made from on the provider in
// use when Settings names no image.
func defaultAgentImage() string {
	switch {
	case onBoxes():
		return claudeDefaultImage + " (" + claudeGoImage + " for a Go project)"
	case vmClaudeImage() != "":
		return vmClaudeImage() + " (its -go image for a Go project)"
	}
	return "- (" + cloudProvider + "'s own default)"
}

var imageRow = settingRow{key: imageSetting, label: "Default image",
	value: func(*tuiModel) (string, string) {
		if cloudProvider == "" {
			return "- (pick a provider first)", ""
		}
		if v := agentImageSetting(); v != "" {
			return v, "onctl.yaml"
		}
		return defaultAgentImage(), "default"
	},
	change: func(m tuiModel) (tea.Model, tea.Cmd) {
		if cloudProvider == "" {
			return m, m.fail("pick a provider first: each has its own images")
		}
		if !box.ListsImages(cloudProvider) {
			return m.askImage() // nothing to pick from
		}
		// Over Settings, as the provider pick is: esc comes back to them.
		m.imageFor = 0
		m.push(page{kind: pageTable, view: imagePickView})
		m.filter.SetValue("")
		return m, tea.Batch(m.list("images"), m.spinIfBusy())
	}}

// sizeSetting is the row of the size an agent's box is made in. Its value
// is in agent: under the provider's own key (agentSizeKey).
const sizeSetting = "size"

// defaultAgentSize is the size an agent's box gets on the provider in use
// when Settings names none (boxSize).
func defaultAgentSize() string {
	switch {
	case onBoxes():
		return claudeDefaultSize
	case sizedInVCPUs(cloudProvider):
		return microVMDefaultSize + " (2 vCPUs, 8 GiB)"
	}
	return "- (" + cloudProvider + "'s own default)"
}

// sizeHint says how provider names a size.
func sizeHint(provider string) string {
	switch {
	case provider == "boxes":
		return "small, medium or large"
	case sizedInVCPUs(provider):
		return "<vcpus>vcpu-<MiB>mb, like " + microVMDefaultSize
	}
	return "its VM type (onctl sizes lists them)"
}

var agentSizeRow = settingRow{key: sizeSetting, label: "Default size",
	value: func(*tuiModel) (string, string) {
		if cloudProvider == "" {
			return "- (pick a provider first)", ""
		}
		if v := agentSizeSetting(); v != "" {
			return v, "onctl.yaml"
		}
		return defaultAgentSize(), "default"
	},
	change: func(m tuiModel) (tea.Model, tea.Cmd) {
		if cloudProvider == "" {
			return m, m.fail("pick a provider first: each has its own sizes")
		}
		next, cmd := m.askText(taskForSetting, sizeSetting, "The size a new agent's box is made in on "+cloudProvider+": "+sizeHint(cloudProvider)+". Boxes that exist keep theirs. (empty: the default)")
		nm := next.(tuiModel)
		nm.task.SetValue(agentSizeSetting())
		nm.task.CursorEnd()
		return nm, cmd
	}}

// saveSizeSetting writes the agent size for the provider in use. On fc,
// ch and ac it has to be vCPUs and memory: anything else they'd silently
// take as their defaults.
func (m tuiModel) saveSizeSetting(value string) (tea.Model, tea.Cmd) {
	if value != "" && sizedInVCPUs(cloudProvider) && !vcpuSizePattern.MatchString(strings.ToLower(value)) {
		return m, m.fail("a size on %s is <vcpus>vcpu-<MiB>mb, like %s", cloudProvider, microVMDefaultSize)
	}
	if err := saveAgentSetting(agentSizeKey(cloudProvider), value); err != nil {
		return m, m.fail("saving the setting: %v", err)
	}
	if value == "" {
		return m, m.say("new agents on %s get the default size, %s", cloudProvider, defaultAgentSize())
	}
	return m, m.say("new agents on %s get %s", cloudProvider, value)
}

// The image pick's rows that aren't one of the provider's images.
const (
	imagePickDefault = "<default>"
	imagePickOther   = "<other>"
)

// imagePickView is the image pick, where the provider lists its images:
// enter on Settings' Default image, which it sets, and enter on a Board
// task with no box (imageFor), whose box alone is made from the one
// picked. The default, a name typed in, then what the provider has, the
// default marked; enter picks the row's.
var imagePickView = &tableView{
	name:     "image",
	title:    "Image",
	resource: "images",
	columns:  []string{"IMAGE", "DESCRIPTION", "CURRENT"},
	stateCol: -1,
	hotkeys:  []hotkey{{"enter", "pick"}},
	rows: func(m *tuiModel) []tableRow {
		set := agentImageSetting()
		mark := func(on bool) string {
			if on {
				return "*"
			}
			return ""
		}
		listed := false
		var images []tableRow
		for _, img := range m.images {
			if img.Type == "kernel" { // fc's catalog lists it: not an image to boot
				continue
			}
			listed = listed || img.Name == set
			images = append(images, tableRow{key: img.Name, cells: []string{img.Name, img.Description, mark(img.Name == set)}})
		}
		other := "an image the list doesn't have: type its name"
		if m.imageFor != 0 {
			// For one task: the default is Settings', and what's marked.
			def := set
			if def == "" {
				def = defaultAgentImage()
			}
			return append([]tableRow{
				{key: imagePickDefault, cells: []string{"default", def, "*"}},
				{key: imagePickOther, cells: []string{"other…", other, ""}},
			}, images...)
		}
		if set != "" && !listed {
			other = set
		}
		return append([]tableRow{
			{key: imagePickDefault, cells: []string{"default", defaultAgentImage(), mark(set == "")}},
			{key: imagePickOther, cells: []string{"other…", other, mark(set != "" && !listed)}},
		}, images...)
	},
}

// askImage asks for the agent image by name.
func (m tuiModel) askImage() (tea.Model, tea.Cmd) {
	next, cmd := m.askText(taskForSetting, imageSetting, "The image a new agent's box is made from on "+cloudProvider+", used as it is (onctl images lists what the provider has). Boxes that exist keep theirs. (empty: the default)")
	nm := next.(tuiModel)
	nm.task.SetValue(agentImageSetting())
	nm.task.CursorEnd()
	return nm, cmd
}

// pickImage is enter on the image pick's row key.
func (m tuiModel) pickImage(key string) (tea.Model, tea.Cmd) {
	forTask := m.imageFor != 0
	switch {
	case key == imagePickOther && forTask:
		return m.askText(taskForImage, strconv.Itoa(m.imageFor), "The image #"+strconv.Itoa(m.imageFor)+"'s box is made from on "+cloudProvider+" (empty: the default)")
	case key == imagePickOther:
		return m.askImage()
	case key == imagePickDefault:
		key = ""
	}
	if forTask {
		return m.startTaskWith(key)
	}
	return m.saveImageSetting(key)
}

// saveImageSetting writes the agent image for the provider in use.
func (m tuiModel) saveImageSetting(value string) (tea.Model, tea.Cmd) {
	if err := saveAgentSetting(agentImageKey(cloudProvider), value); err != nil {
		return m, m.fail("saving the setting: %v", err)
	}
	if m.top().view == imagePickView {
		m.pop() // picked: back to Settings
		m.filter.SetValue("")
	}
	if value == "" {
		return m, m.say("agents on %s get the default image again", cloudProvider)
	}
	return m, m.say("new agents on %s get %s", cloudProvider, value)
}

// The LLM row's two picks (llmKey), as the row and its dialog name them.
const (
	llmAnthropicLabel = "Anthropic (Claude's login)"
	llmServerLabel    = "LLM server (the LLM server row's)"
)

// llmRow is the row of which LLM the agent talks to: Anthropic's API, or
// the LLM server row's server, which stays in onctl.yaml either way.
var llmRow = settingRow{key: llmKey, label: "LLM",
	value: func(*tuiModel) (string, string) {
		file := agentFileSettings()
		base, _ := findAgentSetting("llmBaseURL").value(file)
		switch strings.TrimSpace(file[llmKey]) {
		case llmPickAnthropic:
			return llmAnthropicLabel, "onctl.yaml"
		case llmPickServer:
			if base == "" {
				return llmAnthropicLabel + " (no LLM server is set)", "onctl.yaml"
			}
			return llmServerLabel, "onctl.yaml"
		}
		if base != "" {
			return llmServerLabel, "default (a server is set)"
		}
		return llmAnthropicLabel, "default"
	},
	change: func(m tuiModel) (tea.Model, tea.Cmd) {
		m.choose("LLM", []string{"Which LLM does the agent talk to? The LLM server's URL and model stay in onctl.yaml either way.", "",
			"1  " + llmAnthropicLabel, "2  " + llmServerLabel + " (OpenCode talks to it only)"},
			tuiChoice{key: "1", label: "Anthropic", do: func(m tuiModel) (tea.Model, tea.Cmd) { return m.saveLLMPick(llmPickAnthropic) }},
			tuiChoice{key: "2", label: "LLM server", do: func(m tuiModel) (tea.Model, tea.Cmd) { return m.saveLLMPick(llmPickServer) }})
		return m, nil
	}}

// saveLLMPick writes the LLM row's pick. The server can't be picked before
// there is one, nor Anthropic while the agent is OpenCode, which talks to
// an LLM server only.
func (m tuiModel) saveLLMPick(pick string) (tea.Model, tea.Cmd) {
	file := agentFileSettings()
	base, _ := findAgentSetting("llmBaseURL").value(file)
	switch {
	case pick == llmPickServer && base == "":
		return m, m.fail("no LLM server to pick: enter its URL on the LLM server row first")
	case pick == llmPickAnthropic && currentAgent() == agentOpenCode:
		return m, m.fail("OpenCode talks to an LLM server only: pick %s on the Agent row first", agentClaude)
	}
	if err := saveAgentSetting(llmKey, pick); err != nil {
		return m, m.fail("saving the setting: %v", err)
	}
	if pick == llmPickServer {
		return m, m.say("the agent talks to the LLM server at %s", base)
	}
	if base != "" {
		return m, m.say("the agent talks to Anthropic; %s is kept for when you pick the LLM server again", base)
	}
	return m, m.say("the agent talks to Anthropic")
}

// settingGroup is a heading of Settings and the rows under it.
type settingGroup struct {
	title string
	rows  []settingRow
}

// settingGroups are Settings' rows, grouped by what they're about.
var settingGroups = []settingGroup{
	{"Boxes", []settingRow{
		{key: "provider", label: "Provider",
			value: func(*tuiModel) (string, string) {
				if cloudProvider == "" {
					return "- (enter picks one)", ""
				}
				return cloudProvider, providerSource()
			},
			change: func(m tuiModel) (tea.Model, tea.Cmd) {
				// Over Settings, so esc comes back to them, not the Board.
				m.push(page{kind: pageTable, view: providersView})
				return m, nil
			}},
		agentRow("egress", "Network", "direct",
			chooseSetting("egress", "How does a box reach the internet?", "direct", egressProxy+" (fc: only through the host's sandbox-proxy)")),
		{key: idlePauseKey, label: "Pause idle sessions",
			value: func(*tuiModel) (string, string) {
				v, from := strings.TrimSpace(agentFileSettings()[idlePauseKey]), "onctl.yaml"
				if v == "" {
					v, from = "after 10m", "default"
				}
				if !idlePauses(cloudProvider) {
					v += " (fc and ch only)"
				}
				return v, from
			},
			change: func(m tuiModel) (tea.Model, tea.Cmd) {
				next, cmd := m.askText(taskForSetting, idlePauseKey, "Pause the box of an AI session after it is idle for how long? 10m, 2h, ..., or off (empty: 10m). It is resumed when you open it.")
				nm := next.(tuiModel)
				nm.task.SetValue(agentFileSettings()[idlePauseKey])
				nm.task.CursorEnd()
				return nm, cmd
			}},
		bootRow,
	}},
	{"Agent", []settingRow{
		agentRow("name", "Agent", agentClaude,
			chooseSetting("name", "Which coding agent runs on a box?", agentClaude, agentOpenCode)),
		agentRow("mux", "Multiplexer", "herdr",
			chooseSetting("mux", "What keeps a session running on its box between attaches? (the Board reads an agent's status from herdr only)", "herdr", "tmux")),
		agentRow("harness", "Harness", "default ("+defaultHarnessDescription+")",
			func(m tuiModel) (tea.Model, tea.Cmd) { return m.openHarnessPick(0) }),
		agentRow("agentBin", "Agent binary", "- (installed on the box)",
			askSetting("agentBin", "The agent's binary, a path here, for boxes without internet")),
		imageRow,
		agentSizeRow,
	}},
	{"LLM", []settingRow{
		llmRow,
		{key: "llmBaseURL", label: "LLM server",
			value: func(*tuiModel) (string, string) {
				file := agentFileSettings()
				v, from := findAgentSetting("llmBaseURL").value(file)
				switch {
				case v == "":
					return "- (none: Anthropic, on Claude's login)", "default"
				case llmPickedAnthropic(file):
					return v + " (not in use: Anthropic is picked)", from
				}
				return v, from
			},
			change: askSetting("llmBaseURL", "Your LLM server, http://host:port (Claude Code and OpenCode use it in place of Anthropic's API when the LLM row picks it)")},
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
	{"Repos", []settingRow{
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
				next, cmd := m.askText(taskForSetting, azureSetting, "Your Azure DevOps collections, https://dev.azure.com/org or https://server/collection, comma-separated (empty: none)")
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
	{"Config", []settingRow{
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
	hotkeys:  []hotkey{{"enter", "change"}, {"←↑↓→", "move"}},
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

// handleSettingsKey is :settings' enter and arrows; ok is false for the
// other keys.
func (m tuiModel) handleSettingsKey(key string) (tea.Model, tea.Cmd, bool) {
	switch key {
	case "up", "k", "down", "j", "left", "h", "right", "l", "tab", "shift+tab":
		m.moveSetting(key)
		return m, nil, true
	}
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
	if key == idlePauseKey {
		return m.saveIdlePause(value)
	}
	if key == imageSetting {
		return m.saveImageSetting(value)
	}
	if key == sizeSetting {
		return m.saveSizeSetting(value)
	}
	if key == "harness" {
		return m.saveHarnessSetting(value)
	}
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
	if said, cmd := m.keepLLMInStep(key, value); said {
		return m, cmd
	}
	return m, m.say("%s: %s", key, shown)
}

// keepLLMInStep follows a save of key with what the LLM row needs: an
// LLM server typed in while it picks Anthropic isn't used until it is
// picked, so that is said; a server removed takes its pick with it; and
// OpenCode picked as the agent talks to the server only, so that is
// picked too -- or asked for. said is false when key is none of these.
func (m *tuiModel) keepLLMInStep(key, value string) (said bool, cmd tea.Cmd) {
	file := agentFileSettings()
	switch {
	case key == "llmBaseURL" && value != "" && llmPickedAnthropic(file):
		return true, m.say("llmBaseURL: %s; the LLM row still picks Anthropic: enter on it to use the server", value)
	case key == "llmBaseURL" && value == "" && strings.TrimSpace(file[llmKey]) == llmPickServer:
		if err := saveAgentSetting(llmKey, ""); err != nil {
			return true, m.fail("saving the setting: %v", err)
		}
		return true, m.say("llmBaseURL: the default; the LLM is Anthropic, on Claude's login")
	case key == "name" && value == agentOpenCode && llmPickedAnthropic(file):
		base, _ := findAgentSetting("llmBaseURL").value(file)
		pick := llmPickServer
		if base == "" {
			pick = "" // the default: the server, once one is set
		}
		if err := saveAgentSetting(llmKey, pick); err != nil {
			return true, m.fail("saving the setting: %v", err)
		}
		if base == "" {
			return true, m.say("name: %s; it talks to an LLM server only: enter one on the LLM server row", agentOpenCode)
		}
		return true, m.say("name: %s, on the LLM server at %s (OpenCode talks to it only)", agentOpenCode, base)
	}
	return false, nil
}

// saveIdlePause writes the idle limit; the watch reads it at its next
// check, and is started when it was off.
func (m tuiModel) saveIdlePause(value string) (tea.Model, tea.Cmd) {
	limit, err := parseIdlePause(value)
	if err != nil {
		return m, m.fail("%v", err)
	}
	if err := saveAgentSetting(idlePauseKey, value); err != nil {
		return m, m.fail("saving the setting: %v", err)
	}
	if limit == 0 {
		return m, m.say("idle sessions keep running")
	}
	startIdleWatch()
	return m, m.say("idle sessions are paused after %s", limit)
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
	caps, err := cloud.CapabilitiesOf(name)
	if err != nil || !caps.Local() || caps.HostOS.Value == hostOS {
		return ""
	}
	if caps.HostOS.Value == "darwin" {
		return "needs a Mac"
	}
	return "needs a Linux host"
}

// currentAgent is the agent onctl agent runs, for the header's Agent line.
func currentAgent() string {
	agent, _ := findAgentSetting("name").value(agentFileSettings())
	if agent == "" {
		agent = agentClaude
	}
	return agent
}

// currentLLM is the model the agent talks to, as Settings' LLM rows
// say: Anthropic's, or the LLM server's -- which Claude Code uses too, in
// place of Anthropic's API, so it is said wherever a session starts.
func currentLLM() string {
	file := agentFileSettings()
	base, _ := findAgentSetting("llmBaseURL").value(file)
	if base == "" || llmPickedAnthropic(file) {
		return "Anthropic"
	}
	if model, _ := findAgentSetting("llmModel").value(file); model != "" {
		return model + " at " + base
	}
	return base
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

// Settings are drawn as the Board's cards are: a box per group, laid out in
// columns as the width allows, the arrows moving across them.
const (
	settingsBoxMin = 80 // a box's narrowest, borders included: room for a value and where it is from
	settingsBoxGap = 2
)

// settingsGroup is a group as shown: its title and its rows (filtered).
type settingsGroup struct {
	title string
	rows  []tableRow
}

// settingsLayout is the groups shown, from rows (headings and their rows),
// and where the cursor is among them: group gi, row ri.
func settingsLayout(rows []tableRow, cursor int) (groups []settingsGroup, gi, ri int) {
	for i, r := range rows {
		if r.heading {
			groups = append(groups, settingsGroup{title: r.cells[0]})
			continue
		}
		if len(groups) == 0 {
			groups = append(groups, settingsGroup{})
		}
		g := &groups[len(groups)-1]
		if i == cursor {
			gi, ri = len(groups)-1, len(g.rows)
		}
		g.rows = append(g.rows, r)
	}
	return groups, gi, ri
}

// settingsCols is how many boxes fit across w.
func settingsCols(w int) int {
	return max(1, (w-2+settingsBoxGap)/(settingsBoxMin+settingsBoxGap))
}

// moveSetting moves the cursor: up and down within a box and on to the
// one above or below, left and right to the box beside, tab to the next.
func (m *tuiModel) moveSetting(key string) {
	rows := m.rows()
	t := m.top()
	groups, gi, ri := settingsLayout(rows, t.cursor)
	if len(groups) == 0 {
		return
	}
	cols := settingsCols(max(m.width-2, 1))
	to := func(g, r int) {
		if g < 0 || g >= len(groups) || len(groups[g].rows) == 0 {
			return
		}
		t.selected = groups[g].rows[min(max(r, 0), len(groups[g].rows)-1)].key
		m.rows() // puts the cursor on it
	}
	switch key {
	case "down", "j":
		if ri+1 < len(groups[gi].rows) {
			to(gi, ri+1)
		} else {
			to(gi+cols, 0)
		}
	case "up", "k":
		if ri > 0 {
			to(gi, ri-1)
		} else if gi-cols >= 0 {
			to(gi-cols, len(groups[gi-cols].rows)-1)
		}
	case "right", "l":
		if gi%cols < cols-1 {
			to(gi+1, ri)
		}
	case "left", "h":
		if gi%cols > 0 {
			to(gi-1, ri)
		}
	case "tab":
		to((gi+1)%len(groups), 0)
	case "shift+tab":
		to((gi+len(groups)-1)%len(groups), 0)
	}
}

// settingsBoxes renders Settings: the groups' boxes, row by row of the
// grid, scrolled as a table is (the window stays until the cursor leaves
// it).
func (m tuiModel) settingsBoxes(w, inner int) (string, []string) {
	t := m.top()
	rows := m.rows()
	title := k9s.title.Render(t.view.title)
	if f := m.filter.Value(); f != "" {
		title += k9s.title.Render("</" + f + ">")
	}
	groups, gi, ri := settingsLayout(rows, t.cursor)
	if len(groups) == 0 {
		return title, []string{"", " " + k9s.dim.Render("No rows match the filter.")}
	}
	cols := settingsCols(w)
	labelW := 0
	for _, g := range groups {
		for _, r := range g.rows {
			labelW = max(labelW, lipgloss.Width(r.cells[0]))
		}
	}
	lines := []string{""}
	selLine := 0
	for start := 0; start < len(groups); start += cols {
		end := min(start+cols, len(groups))
		// The boxes of a line share its width: the last line's fewer
		// boxes get more of it, File's long path with them.
		n := end - start
		boxW := (w - 2 - settingsBoxGap*(n-1)) / n
		height := 0
		for _, g := range groups[start:end] {
			height = max(height, len(g.rows))
		}
		var boxes [][]string
		for i := start; i < end; i++ {
			sel := -1
			if i == gi {
				sel = ri
				selLine = len(lines) + 1 + ri
			}
			boxes = append(boxes, settingsBox(groups[i], boxW, labelW, height, sel))
		}
		for l := 0; l < height+2; l++ {
			var parts []string
			for _, b := range boxes {
				parts = append(parts, b[l])
			}
			lines = append(lines, " "+strings.Join(parts, strings.Repeat(" ", settingsBoxGap)))
		}
	}
	top := min(max(t.offset, 0), max(len(lines)-inner, 0))
	switch {
	case selLine < top+1:
		top = max(selLine-1, 0) // with the box's top border
	case selLine >= top+inner:
		top = selLine - inner + 2 // and its bottom one
	}
	top = min(top, max(len(lines)-inner, 0))
	t.offset = top
	return title, lines[top:]
}

// settingsBox is one group's box, w wide, height rows high inside; the
// row sel is highlighted, -1 for none.
func settingsBox(g settingsGroup, w, labelW, height, sel int) []string {
	inner := w - 2
	border := k9s.border
	name := k9s.header.Render(" " + g.title + " ")
	if sel >= 0 {
		border = selectedBorder
		name = k9s.selected.Render(" " + g.title + " ")
	}
	out := []string{border.Render("╭─") + name + border.Render(strings.Repeat("─", max(inner-1-lipgloss.Width(name), 0))+"╮")}
	for i := 0; i < height; i++ {
		line := ""
		if i < len(g.rows) {
			c := g.rows[i].cells
			label, value, from := c[0], c[1], c[2]
			valueW := inner - 1 - labelW - 2
			if from != "" {
				valueW -= lipgloss.Width(from) + 2
			}
			plain := " " + padRight(label, labelW) + "  " + padRight(fit(value, max(valueW, 1)), max(valueW, 1))
			if i == sel {
				if from != "" {
					plain += "  " + from
				}
				line = k9s.selected.Render(padRight(fit(plain, inner), inner))
			} else {
				line = plain
				if from != "" {
					line += "  " + k9s.dim.Render(from)
				}
			}
		}
		out = append(out, border.Render("│")+padRight(fit(line, inner), inner)+border.Render("│"))
	}
	return append(out, border.Render("╰"+strings.Repeat("─", inner)+"╯"))
}
