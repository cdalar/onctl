package cmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"text/tabwriter"
	"time"

	"github.com/cdalar/onctl/pkg/forge"
	"github.com/cdalar/onctl/pkg/project"
	boxrun "github.com/cdalar/onctl/pkg/run"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

// Projects found with the credentials there are (docs/plans/projects.md):
// a repository named <name>-project nominates the project <name>, and its
// project.yaml, readable and naming the same project, confirms it. The
// repositories are the ones :repos lists (gh api user/repos, cached in
// repos.json); what was found is cached in ~/.onctl/projects.json, asked
// of GitHub again when an hour old, as :repos is. `onctl project ls`,
// `project use` and :repos (tuiprojects.go) show it, and `claude
// --project shop` looks a short name up in it.

// projectSuffix ends a project repository's name.
const projectSuffix = "-project"

// foundProject is a project found: its repository and what project.yaml
// says of it.
type foundProject struct {
	Repo        string    `json:"repo"`  // owner/name-project
	Name        string    `json:"name"`  // name
	Repos       []string  `json:"repos"` // project.yaml's repositories: owner/name on GitHub, else the URL
	Modules     int       `json:"modules"`
	Private     bool      `json:"private"`
	Description string    `json:"description"`
	PushedAt    time.Time `json:"pushed_at"`
	HTMLURL     string    `json:"html_url"`
}

// Owner is the account the project's repository belongs to.
// On Azure DevOps it is collection/project.
func (p foundProject) Owner() string {
	if boxrun.IsAzureDevOps(p.Repo) {
		collection, repo, err := forge.AzureRepoURL(p.Repo)
		if err != nil {
			return "-"
		}
		project, _, _ := strings.Cut(repo, "/")
		return path.Base(collection) + "/" + project
	}
	owner, _, _ := strings.Cut(p.Repo, "/")
	return owner
}

// Has reports whether repo (owner/name) is one of the project's, or its
// project repository.
func (p foundProject) Has(repo string) bool {
	if strings.EqualFold(repo, p.Repo) {
		return true
	}
	for _, r := range p.Repos {
		if strings.EqualFold(repo, r) {
			return true
		}
	}
	return false
}

// projectCache is ~/.onctl/projects.json: the projects found, and the
// repositories named like one that aren't, each with why.
type projectCache struct {
	FetchedAt   time.Time         `json:"fetched_at"`
	Projects    []foundProject    `json:"projects"`
	Unconfirmed map[string]string `json:"unconfirmed,omitempty"`
	// AzureRepos is every repository of the Azure DevOps collections, in a
	// project or not, as --repo takes it: :repos lists them, as gh lists
	// GitHub's.
	AzureRepos []string `json:"azure_repos,omitempty"`
	// Failed is where projects couldn't be looked for, with why: GitHub,
	// or an Azure DevOps collection, when another one worked.
	Failed []string `json:"failed,omitempty"`
}

// projectCachePath is where the projects found are kept. A variable for
// tests.
var projectCachePath = func() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".onctl", "projects.json"), nil
}

func readProjectCache() *projectCache {
	p, err := projectCachePath()
	if err != nil {
		return nil
	}
	data, err := os.ReadFile(p)
	if err != nil {
		return nil
	}
	var c projectCache
	if err := json.Unmarshal(data, &c); err != nil || c.FetchedAt.IsZero() {
		return nil
	}
	return &c
}

// writeProjectCache saves what was found; failing only means the next
// look asks GitHub again.
func writeProjectCache(c *projectCache) {
	p, err := projectCachePath()
	if err != nil {
		return
	}
	data, err := json.Marshal(c)
	if err != nil {
		return
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return
	}
	_ = os.WriteFile(p, data, 0o600)
}

// projectFiles reads project.yaml from GitHub: a variable so tests stand
// in for it.
var projectFiles = func(ctx context.Context) (projectSource, error) {
	token, err := forge.GitHubToken(ctx, "github.com")
	if err != nil {
		if t := strings.TrimSpace(os.Getenv("ONCTL_GITHUB_TOKEN")); t != "" {
			return projectGitHub(t), nil
		}
		return nil, fmt.Errorf("reading project.yaml from GitHub: %w (or set ONCTL_GITHUB_TOKEN)", err)
	}
	return projectGitHub(token), nil
}

// loadProjects is the projects found: the cache when it is less than an
// hour old and !force, else looked for again (the repositories listed
// again too with force) and cached.
func loadProjects(ctx context.Context, force bool) (*projectCache, error) {
	if c := readProjectCache(); c != nil && !force && time.Since(c.FetchedAt) < repoCacheMaxAge {
		return c, nil
	}
	return refreshProjects(ctx, force, "")
}

// refreshProjects looks for the projects again, past the projects cache:
// in the repositories cached (gh's listing again when it is an hour old,
// or always with forceRepos), and in the Azure DevOps collections. only
// asks one of them, forgeGitHub or forgeAzure (the tui's Repos from); the
// other's, found before, stay in the cache: not being asked isn't being
// gone.
func refreshProjects(ctx context.Context, forceRepos bool, only string) (*projectCache, error) {
	collections := azureCollections()
	if only == forgeGitHub {
		collections = nil
	}
	var c *projectCache
	var err error
	if only != forgeAzure {
		if c, err = findGitHubProjects(ctx, forceRepos); err != nil && len(collections) == 0 {
			return nil, err
		}
	}
	old := readProjectCache()
	if c == nil {
		// Azure DevOps' projects are worth listing all the same.
		c = &projectCache{FetchedAt: time.Now(), Unconfirmed: map[string]string{}}
		if err != nil {
			c.Failed = []string{"GitHub: " + err.Error()}
		}
		if old != nil {
			for _, p := range old.Projects {
				if !boxrun.IsAzureDevOps(p.Repo) {
					c.Projects = append(c.Projects, p)
				}
			}
		}
	}
	if only == forgeGitHub && old != nil {
		for _, p := range old.Projects {
			if boxrun.IsAzureDevOps(p.Repo) {
				c.Projects = append(c.Projects, p)
			}
		}
		c.AzureRepos = old.AzureRepos
	}
	for _, col := range collections {
		ps, unconfirmed, repos, err := findAzureProjects(ctx, col)
		if err != nil {
			c.Failed = append(c.Failed, col+": "+err.Error())
			continue
		}
		c.Projects = append(c.Projects, ps...)
		c.AzureRepos = append(c.AzureRepos, repos...)
		for r, why := range unconfirmed {
			c.Unconfirmed[r] = why
		}
	}
	asked := len(collections)
	if only != forgeAzure {
		asked++
	}
	if asked > 0 && len(c.Failed) == asked {
		// Every place failed: nothing to cache.
		return nil, errors.New(strings.Join(c.Failed, "; "))
	}
	writeProjectCache(c)
	return c, nil
}

// findGitHubProjects is the projects among the repositories gh's account
// can reach.
func findGitHubProjects(ctx context.Context, force bool) (*projectCache, error) {
	var repos []ghRepo
	if c := readRepoCache(); c != nil && !force && time.Since(c.FetchedAt) < repoCacheMaxAge {
		repos = c.Repos
	} else {
		var err error
		if repos, err = listGitHubRepos(ctx); err != nil {
			return nil, err
		}
		writeRepoCache(repos)
	}
	src, err := projectFiles(ctx)
	if err != nil {
		return nil, err
	}
	return findProjects(ctx, repos, src), nil
}

// azureCollections are the Azure DevOps collections projects are looked
// for in: ONCTL_ADO_COLLECTIONS (comma-separated), and azureDevOps.collections
// in onctl.yaml -- a PAT doesn't say which it is for.
func azureCollections() []string {
	var cs []string
	seen := map[string]bool{}
	for _, c := range append(strings.Split(os.Getenv(envAzureCollections), ","), azureFileCollections()...) {
		c = strings.TrimRight(strings.TrimSpace(c), "/")
		if c != "" && !seen[strings.ToLower(c)] {
			seen[strings.ToLower(c)] = true
			cs = append(cs, c)
		}
	}
	return cs
}

// listAzureRepos is the repositories of collection, read with the PAT. A
// variable for tests.
var listAzureRepos = func(ctx context.Context, collection string) ([]forge.AzureRepo, error) {
	pat, err := azureDevOpsPAT("listing projects", collection)
	if err != nil {
		return nil, err
	}
	return forge.NewAzureDevOps(collection, pat).Repos(ctx)
}

// findAzureProjects is collection's projects, and the repositories named
// like one that aren't, with why: as findProjects, by URL. all is every
// repository there, by name.
func findAzureProjects(ctx context.Context, collection string) (found []foundProject, unconfirmed map[string]string, all []string, err error) {
	repos, err := listAzureRepos(ctx, collection)
	if err != nil {
		return nil, nil, nil, err
	}
	var candidates []ghRepo
	for _, r := range repos {
		id := project.RepoID(r.WebURL)
		if id == "" {
			continue
		}
		candidates = append(candidates, ghRepo{FullName: id, HTMLURL: r.WebURL, Private: true})
		all = append(all, id)
	}
	sort.Strings(all)
	var src projectSource // one for the collection: finding the login can take a second
	unconfirmed = map[string]string{}
	for _, r := range candidates {
		short := strings.TrimSuffix(strings.ToLower(path.Base(r.FullName)), projectSuffix)
		if short == strings.ToLower(path.Base(r.FullName)) || short == "" {
			continue
		}
		if src == nil {
			if src, err = projectSourceFor(ctx, r.FullName, ""); err != nil {
				return nil, nil, nil, err
			}
		}
		p, why := confirmProject(ctx, src, r, short)
		if why != "" {
			unconfirmed[r.FullName] = why
			continue
		}
		found = append(found, *p)
	}
	return found, unconfirmed, all, nil
}

// findProjects reads the project.yaml of each repository named like a
// project repository, side by side.
func findProjects(ctx context.Context, repos []ghRepo, src projectSource) *projectCache {
	c := &projectCache{FetchedAt: time.Now(), Unconfirmed: map[string]string{}}
	var mu sync.Mutex
	var wg sync.WaitGroup
	for _, r := range repos {
		_, name, _ := strings.Cut(r.FullName, "/")
		short := strings.TrimSuffix(strings.ToLower(name), projectSuffix)
		if r.Archived || short == strings.ToLower(name) || short == "" {
			continue
		}
		wg.Add(1)
		go func(r ghRepo, short string) {
			defer wg.Done()
			p, why := confirmProject(ctx, src, r, short)
			mu.Lock()
			defer mu.Unlock()
			if why != "" {
				c.Unconfirmed[r.FullName] = why
				return
			}
			c.Projects = append(c.Projects, *p)
		}(r, short)
	}
	wg.Wait()
	// Newest push first; found in any order, so ties go by name.
	sort.Slice(c.Projects, func(i, j int) bool {
		a, b := c.Projects[i], c.Projects[j]
		if !a.PushedAt.Equal(b.PushedAt) {
			return a.PushedAt.After(b.PushedAt)
		}
		return a.Repo < b.Repo
	})
	return c
}

// confirmProject is r as a project, or why it isn't one.
func confirmProject(ctx context.Context, src projectSource, r ghRepo, short string) (*foundProject, string) {
	data, err := src.File(ctx, r.FullName, project.ProjectFile)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, "no " + project.ProjectFile + " yet"
	}
	if err != nil {
		return nil, err.Error()
	}
	p, err := project.Parse(data)
	if err != nil {
		return nil, err.Error()
	}
	if !strings.EqualFold(p.Name, short) {
		return nil, fmt.Sprintf("%s names the project %s, the repository %s", project.ProjectFile, p.Name, short)
	}
	f := &foundProject{Repo: r.FullName, Name: p.Name, Private: r.Private, Description: r.Description, PushedAt: r.PushedAt, HTMLURL: r.HTMLURL}
	for _, pr := range p.Repos {
		name := project.RepoID(pr.URL)
		if name == "" {
			name = pr.URL
		}
		f.Repos = append(f.Repos, name)
		f.Modules += len(pr.Modules)
	}
	return f, ""
}

// lookupProject is the project repository name means: a project's short
// name (shop) or owner/shop, looked up among the projects found, or a
// repository in full (owner/shop-project), taken as it is. Looked up in
// the cache first, then on GitHub when it isn't there.
func lookupProject(ctx context.Context, name string) (string, error) {
	owner, short, full := strings.Cut(name, "/")
	if !full {
		owner, short = "", name
	}
	if full && strings.HasSuffix(strings.ToLower(short), projectSuffix) {
		return name, nil
	}
	short = strings.TrimSuffix(short, projectSuffix)
	var found []string
	var c *projectCache
	for _, force := range []bool{false, true} {
		var err error
		c, err = loadProjects(ctx, force)
		if err != nil && full {
			return name, nil // project.yaml, read next, says whether it is one
		}
		if err != nil {
			return "", fmt.Errorf("looking for the project %s: %w (owner/%s%s in full needs no list)", name, err, short, projectSuffix)
		}
		found = matchProjects(c.Projects, owner, short)
		if len(found) > 0 {
			break
		}
	}
	switch {
	case len(found) == 1:
		return found[0], nil
	case len(found) > 1:
		return "", fmt.Errorf("there are %d projects called %s: %s; say which, as owner/%s", len(found), short, strings.Join(found, ", "), short)
	case full:
		return name, nil // a repository named otherwise (an overlay's): project.yaml says if it is one
	}
	for repo, why := range c.Unconfirmed {
		if strings.EqualFold(path.Base(repo), short+projectSuffix) {
			return "", fmt.Errorf("%s isn't a project yet: %s (merge its bootstrap pull request, or run onctl agent --project %s --bootstrap --repo ...)", repo, why, repo)
		}
	}
	return "", fmt.Errorf("no project called %s among those your GitHub account (and Azure DevOps collections) can reach (onctl project ls); a repository beyond the 500 most recently pushed needs naming in full, owner/%s%s", short, short, projectSuffix)
}

// matchProjects are the repositories of the projects called short, of
// owner when it isn't "".
func matchProjects(ps []foundProject, owner, short string) []string {
	var found []string
	for _, p := range ps {
		if strings.EqualFold(p.Name, short) && (owner == "" || strings.EqualFold(p.Owner(), owner)) {
			found = append(found, p.Repo)
		}
	}
	return found
}

// projectShortName is how a project is called on the screen: its name,
// owner/name when another project has the same name.
func projectShortName(ps []foundProject, repo string) string {
	var name string
	n := 0
	for _, p := range ps {
		if p.Repo == repo {
			name = p.Name
		}
	}
	for _, p := range ps {
		if strings.EqualFold(p.Name, name) {
			n++
		}
	}
	if name == "" {
		return repo
	}
	if n > 1 {
		owner, _, _ := strings.Cut(repo, "/")
		return owner + "/" + name
	}
	return name
}

// tuiProjectPath, ~/.onctl/tui-project, holds the active project's
// repository (owner/name-project): set by `onctl project use` and u on
// a project in :repos. A variable for tests.
var tuiProjectPath = func() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".onctl", "tui-project"), nil
}

// loadActiveProject is the active project's repository; "" for none.
func loadActiveProject() string {
	path, err := tuiProjectPath()
	if err != nil {
		return ""
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

// saveActiveProject makes repo the active project; "" makes none.
func saveActiveProject(repo string) error {
	path, err := tuiProjectPath()
	if err == nil {
		err = os.MkdirAll(filepath.Dir(path), 0o755)
	}
	if err == nil {
		err = os.WriteFile(path, []byte(repo+"\n"), 0o644)
	}
	return err
}

// useProject makes p the active project (nil: none), what both
// `project use` and the tui do.
func useProject(p *foundProject) error {
	repo := ""
	if p != nil {
		repo = p.Repo
	}
	if err := saveActiveProject(repo); err != nil {
		return fmt.Errorf("saving the active project: %w", err)
	}
	return nil
}

// find is repo among c's projects, nil when it isn't one.
func (c *projectCache) find(repo string) *foundProject {
	for i := range c.Projects {
		if strings.EqualFold(c.Projects[i].Repo, repo) {
			return &c.Projects[i]
		}
	}
	return nil
}

var (
	projectLsRefresh bool
	projectUseNone   bool
)

var projectCmd = &cobra.Command{
	Use:   "project",
	Short: "List projects and pick the active one",
	Long: `A project is a private repository named <name>-project, with a project.yaml
listing its code repositories, notes for agents, and its backlog as issues.
The ones your GitHub account (gh) can reach are found by that name and
confirmed by their project.yaml. Work on one with onctl agent --project <name>.`,
}

var projectLsCmd = &cobra.Command{
	Use:     "ls",
	Aliases: []string{"list"},
	Short:   "List the projects your GitHub account can reach",
	Args:    cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		c, err := loadProjects(cmd.Context(), projectLsRefresh)
		if err != nil {
			return err
		}
		printProjects(os.Stdout, c, loadActiveProject())
		return nil
	},
}

// printProjects is project ls's table, the active one marked with ●,
// then the repositories named like a project that aren't one.
func printProjects(out io.Writer, c *projectCache, active string) {
	w := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(w, "  PROJECT\tOWNER\tREPOS\tPUSHED")
	for _, p := range c.Projects {
		mark := " "
		if strings.EqualFold(p.Repo, active) {
			mark = "●"
		}
		_, _ = fmt.Fprintf(w, "%s %s\t%s\t%d\t%s\n", mark, projectShortName(c.Projects, p.Repo), p.Owner(), len(p.Repos), vmAge(p.PushedAt))
	}
	_ = w.Flush()
	if len(c.Projects) == 0 {
		_, _ = fmt.Fprintln(out, "No projects: a project is a repository named <name>-project with a project.yaml.")
	}
	if len(c.Unconfirmed) > 0 {
		var names []string
		for r := range c.Unconfirmed {
			names = append(names, r)
		}
		sort.Strings(names)
		_, _ = fmt.Fprintf(out, "\n%s named like a project but not one:\n", plural(len(names), "repository"))
		for _, r := range names {
			_, _ = fmt.Fprintf(out, "  %s: %s\n", r, c.Unconfirmed[r])
		}
	}
	for _, f := range c.Failed {
		_, _ = fmt.Fprintf(out, "\nNot looked for in %s\n", f)
	}
	_, _ = fmt.Fprintf(out, "\nListed %s ago; --refresh asks again.\n", vmAge(c.FetchedAt))
}

var projectUseCmd = &cobra.Command{
	Use:   "use [name]",
	Short: "Make a project the active one (:backlog and the tui follow it), or show which is",
	Long: `Makes a project the active one, as u on :repos does: the tui's
header shows it, :repos opens its group, :backlog is its backlog. Without
a name it says which is active;
--none makes none active. onctl agent doesn't follow it: name the project
with --project.`,
	Args: cobra.MaximumNArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		if projectUseNone {
			if len(args) > 0 {
				return errors.New("give a project or --none, not both")
			}
			if err := useProject(nil); err != nil {
				return err
			}
			fmt.Println("No project is active.")
			return nil
		}
		if len(args) == 0 {
			if a := loadActiveProject(); a != "" {
				fmt.Println(a)
				return nil
			}
			return errors.New("no project is active: onctl project use <name>")
		}
		repo, err := lookupProject(cmd.Context(), args[0])
		if err != nil {
			return err
		}
		c, err := loadProjects(cmd.Context(), false)
		if err != nil {
			return err
		}
		p := c.find(repo)
		if p == nil {
			return fmt.Errorf("%s isn't among the projects found (onctl project ls --refresh)", repo)
		}
		if err := useProject(p); err != nil {
			return err
		}
		fmt.Printf("%s (%s) is the active project.\n", p.Name, p.Repo)
		return nil
	},
}

func init() {
	projectLsCmd.Flags().BoolVar(&projectLsRefresh, "refresh", false, "ask GitHub again instead of using the list found in the last hour")
	projectUseCmd.Flags().BoolVar(&projectUseNone, "none", false, "make no project active")
	projectMigrateCmd.Flags().BoolVar(&projectMigrateYes, "yes", false, "rename the repository without asking")
	projectInitCmd.Flags().StringSliceVarP(&projectInitRepos, "repo", "R", nil, "a repository of the project (owner/name); repeat or comma-separate")
	projectInitCmd.Flags().StringVar(&projectInitOwner, "owner", "", "the account or organization the project repository is created under (default: the first --repo's owner)")
	projectCmd.AddCommand(projectLsCmd, projectUseCmd, projectMigrateCmd, projectInitCmd)
	rootCmd.AddCommand(projectCmd)
}

// projectNamePattern is a project's name: one folder name, as project.yaml's.
var projectNamePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]*$`)

// ownerPattern is a GitHub account's or organization's name.
var ownerPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]*$`)

var (
	projectInitRepos []string
	projectInitOwner string
)

// createProjectRepo creates owner/name on GitHub, private, with a README.
// A variable for tests.
var createProjectRepo = func(ctx context.Context, owner, name, description string) error {
	token, err := forge.GitHubToken(ctx, "github.com")
	if err != nil {
		return fmt.Errorf("creating %s/%s: %w", owner, name, err)
	}
	return forge.NewGitHub("github.com", token).CreateRepo(ctx, owner, name, description)
}

// runBootstrap runs `onctl agent --project repo --bootstrap --repo ...`
// in this terminal. A variable for tests.
var runBootstrap = func(args []string) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	c := exec.Command(exe, args...)
	c.Stdin, c.Stdout, c.Stderr = os.Stdin, os.Stdout, os.Stderr
	return c.Run()
}

// projectInitWait is how long init waits for a repository it created to
// have its first commit, which the bootstrap starts from.
var projectInitWait = 20 * time.Second

var projectInitCmd = &cobra.Command{
	Use:   "init <name> --repo owner/name [--repo ...]",
	Short: "Start a project: create its repository and have its first notes written",
	Long: `Creates the private repository <name>-project (under --owner, else the
first --repo's owner), with a README, unless it exists already, then runs
onctl agent --project <owner>/<name>-project --bootstrap --repo ...: a
run that reads the repositories' code and opens a pull request on the new
repository with its project.yaml and first notes for agents. Once you
merge that, <name> is a project (onctl project ls).

  onctl project init shop --repo acme/shop --repo acme/shop-web`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		ctx, cancel := context.WithTimeout(cmd.Context(), 2*time.Minute)
		defer cancel()
		repo, err := initProject(ctx, args[0], projectInitOwner, projectInitRepos, os.Stdout)
		if err != nil {
			return err
		}
		boot := append([]string{"agent", "--project", repo, "--bootstrap"}, repoArgs(projectInitRepos)...)
		// The root flags given (-p ...): the run picks its provider as
		// onctl agent does.
		rootCmd.PersistentFlags().VisitAll(func(f *pflag.Flag) {
			if f.Changed {
				boot = append(boot, "--"+f.Name, f.Value.String())
			}
		})
		if err := runBootstrap(boot); err != nil {
			return fmt.Errorf("the bootstrap run: %w (again: onctl %s)", err, strings.Join(boot, " "))
		}
		short := strings.TrimSuffix(path.Base(repo), projectSuffix)
		fmt.Printf("\nWhen you merge the notes pull request on %s, %s is a project: onctl project use %s.\n", repo, short, short)
		return nil
	},
}

func repoArgs(repos []string) []string {
	var args []string
	for _, r := range repos {
		args = append(args, "--repo", r)
	}
	return args
}

// initProject is project init up to the bootstrap: the project repository
// name means, created when it doesn't exist, and checked to be one the
// bootstrap can write the first notes in.
func initProject(ctx context.Context, name, owner string, repos []string, out io.Writer) (string, error) {
	if len(repos) == 0 {
		return "", errors.New("--repo owner/name: the repositories the project is made of (repeat or comma-separate)")
	}
	for i, r := range repos {
		parsed, err := boxrun.ParseRepo(r)
		if err != nil || boxrun.IsAzureDevOps(parsed) {
			return "", fmt.Errorf("--repo %s: a GitHub repository, owner/name", r)
		}
		repos[i] = parsed
	}
	if o, n, ok := strings.Cut(name, "/"); ok {
		if owner != "" && !strings.EqualFold(owner, o) {
			return "", fmt.Errorf("%s names the owner %s, and --owner %s: give one", name, o, owner)
		}
		owner, name = o, n
	}
	short := strings.TrimSuffix(strings.ToLower(name), projectSuffix)
	if !projectNamePattern.MatchString(short) || strings.Contains(short, "..") {
		return "", fmt.Errorf("%q: a project's name is letters, digits, ., _ and -", name)
	}
	if owner == "" {
		owner, _, _ = strings.Cut(repos[0], "/")
	}
	if !ownerPattern.MatchString(owner) {
		return "", fmt.Errorf("%q isn't a GitHub account or organization", owner)
	}
	repo := owner + "/" + short + projectSuffix
	src, err := projectFiles(ctx)
	if err != nil {
		return "", err
	}
	if _, err := src.File(ctx, repo, project.ProjectFile); err == nil {
		return "", fmt.Errorf("%s already has a %s: it's a project (onctl project use %s)", repo, project.ProjectFile, short)
	}
	if _, _, err := src.Head(ctx, repo); err != nil {
		_, _ = fmt.Fprintf(out, "Creating %s, private, with a README...\n", repo)
		if err := createProjectRepo(ctx, owner, short+projectSuffix, "Project "+short+": notes for agents and the backlog (onctl)"); err != nil {
			return "", fmt.Errorf("creating %s: %w (if it exists, push a first commit to it: a README will do)", repo, err)
		}
		// Its README commit, which the notes pull request starts from,
		// shows a moment after.
		deadline := time.Now().Add(projectInitWait)
		for {
			if _, _, err = src.Head(ctx, repo); err == nil {
				break
			}
			if time.Now().After(deadline) {
				return "", fmt.Errorf("%s was created, but has no commit yet: %w", repo, err)
			}
			time.Sleep(time.Second)
		}
	} else {
		_, _ = fmt.Fprintf(out, "%s exists, with no %s: writing its first notes.\n", repo, project.ProjectFile)
	}
	if c, err := projectCachePath(); err == nil {
		_ = os.Remove(c) // found again once its notes are merged
	}
	return repo, nil
}
