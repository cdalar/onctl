package cmd

import (
	"fmt"
	"strconv"

	boxrun "github.com/cdalar/onctl/pkg/run"
)

// reposToUse is the --repo values, or without any this directory's
// repository on GitHub or Azure DevOps.
func reposToUse() ([]string, error) {
	if len(claudeRepos) > 0 {
		return parseRepos(claudeRepos)
	}
	dir, err := projectDir()
	if err != nil {
		return nil, err
	}
	if repo := boxrun.ProjectRepo(dir); repo != "" {
		return []string{repo}, nil
	}
	return nil, fmt.Errorf("--pr and --project need a repository: pass --repo owner/name, or run it in a git repository whose origin is on GitHub or Azure DevOps (%s isn't)", dir)
}

// runLabels are the labels of a --pr or --bootstrap session's box: the
// repositories and branch, and the pull request it's on.
func runLabels(repos []string, branch string, pr int) map[string]string {
	labels := boxrun.RunLabels(boxrun.RunRepo, claudeAgent.Name, "", repos, branch)
	if pr > 0 {
		labels[boxrun.LabelPR] = strconv.Itoa(pr)
	}
	return labels
}
