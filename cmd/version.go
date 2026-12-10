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

// BuildTime is when the binary was built, in UTC as 2006-01-02T15:04:05Z,
// set at build time (scripts/release-build.sh, Makefile). Empty in a plain
// `go build`, and then not printed.
var BuildTime = ""

var versionCmd = &cobra.Command{
	Use:   "version",
	Short: "Print the version number of onctl",
	Long: `Print the version number of onctl.

Example:
  onctl version`,
	Run: func(cmd *cobra.Command, args []string) {
		fmt.Println("Version: " + Version)
		if line := builtLine(BuildTime, time.Now()); line != "" {
			fmt.Println(line)
		}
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

// builtLine is the "Built:" line for BuildTime, with how long ago that was
// when it parses; "" when BuildTime is unset.
func builtLine(buildTime string, now time.Time) string {
	if buildTime == "" {
		return ""
	}
	t, err := time.Parse(time.RFC3339, buildTime)
	if err != nil {
		return "Built: " + buildTime
	}
	return fmt.Sprintf("Built: %s (%s)", buildTime, humanAgo(now.Sub(t)))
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
