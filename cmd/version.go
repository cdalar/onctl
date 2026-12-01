package cmd

import (
	"encoding/base64"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"
)

// Version of CLI set by go build command
// go build -ldflags "-X main.Version=`git rev-parse HEAD`"
var Version = "Not Set"

// Commits is the build's newest commits, set at build time so `onctl version`
// never needs the network: base64 of
//
//	git log -5 --format='%h%x09%ct%x09%s'
//
// (scripts/release-build.sh, Makefile). Empty in a plain `go build`.
var Commits = ""

var versionCmd = &cobra.Command{
	Use:   "version",
	Short: "Print the version number of onctl",
	Run: func(cmd *cobra.Command, args []string) {
		fmt.Println("Version: " + Version)
		commits := buildCommits(Commits)
		if len(commits) == 0 {
			return
		}
		fmt.Println()
		fmt.Println("Latest commits in this build:")
		now := time.Now()
		for _, c := range commits {
			fmt.Printf("  %s  %-14s  %s\n", c.SHA, humanAgo(now.Sub(c.When)), c.Subject)
		}
	},
}

type buildCommit struct {
	SHA     string
	When    time.Time
	Subject string
}

// buildCommits decodes Commits; anything malformed is skipped, since the
// list is a nicety next to the version itself.
func buildCommits(encoded string) []buildCommit {
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(encoded))
	if err != nil {
		return nil
	}
	var commits []buildCommit
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		parts := strings.SplitN(line, "\t", 3)
		if len(parts) != 3 {
			continue
		}
		secs, err := strconv.ParseInt(parts[1], 10, 64)
		if err != nil {
			continue
		}
		commits = append(commits, buildCommit{SHA: parts[0], When: time.Unix(secs, 0), Subject: parts[2]})
	}
	return commits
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
