package cmd

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"
)

// Version of CLI set by go build command
// go build -ldflags "-X main.Version=`git rev-parse HEAD`"
var Version = "Not Set"

// mainCommitsURL lists the newest commits on onctl's main branch.
var mainCommitsURL = "https://api.github.com/repos/cdalar/onctl/commits?sha=main&per_page=5"

var versionCmd = &cobra.Command{
	Use:   "version",
	Short: "Print the version number of onctl",
	Run: func(cmd *cobra.Command, args []string) {
		fmt.Println("Version: " + Version)
		commits, err := latestMainCommits(mainCommitsURL)
		if err != nil {
			// The version itself is already printed; the commit list is a nicety.
			fmt.Fprintln(os.Stderr, "Could not fetch the latest commits on main:", err)
			return
		}
		fmt.Println()
		fmt.Println("Latest on main:")
		now := time.Now()
		for _, c := range commits {
			fmt.Printf("  %s  %-14s  %s\n", c.SHA, humanAgo(now.Sub(c.When)), c.Subject)
		}
	},
}

type mainCommit struct {
	SHA     string
	When    time.Time
	Subject string
}

// latestMainCommits reads the GitHub commits API response at url.
func latestMainCommits(url string) ([]mainCommit, error) {
	client := &http.Client{Timeout: 5 * time.Second}
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return nil, fmt.Errorf("GitHub returned %s: %s", resp.Status, strings.TrimSpace(string(body)))
	}

	var raw []struct {
		SHA    string `json:"sha"`
		Commit struct {
			Message   string `json:"message"`
			Committer struct {
				Date time.Time `json:"date"`
			} `json:"committer"`
		} `json:"commit"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&raw); err != nil {
		return nil, err
	}
	commits := make([]mainCommit, 0, len(raw))
	for _, r := range raw {
		sha := r.SHA
		if len(sha) > 7 {
			sha = sha[:7]
		}
		subject, _, _ := strings.Cut(r.Commit.Message, "\n")
		commits = append(commits, mainCommit{SHA: sha, When: r.Commit.Committer.Date, Subject: subject})
	}
	return commits, nil
}

// humanAgo renders d as "just now", "15 mins ago", "3 hours ago", "6 days ago".
func humanAgo(d time.Duration) string {
	plural := func(n int, unit string) string {
		if n == 1 {
			return fmt.Sprintf("1 %s ago", unit)
		}
		return fmt.Sprintf("%d %ss ago", n, unit)
	}
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return plural(int(d.Minutes()), "min")
	case d < 24*time.Hour:
		return plural(int(d.Hours()), "hour")
	case d < 30*24*time.Hour:
		return plural(int(d.Hours()/24), "day")
	case d < 365*24*time.Hour:
		return plural(int(d.Hours()/(24*30)), "month")
	}
	return plural(int(d.Hours()/(24*365)), "year")
}
