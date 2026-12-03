package run

// Names is what the CLI using this package calls things: where it keeps
// its files here, the command it tells people to run, and what it marks
// as its own. The box side is the same for every CLI (/root/.boxctl,
// /run/boxctl, refs/boxctl/wip).
type Names struct {
	// Dir is the CLI's directory under $HOME: <Dir>/claude holds the key
	// boxes are reached with, ssh's control sockets and the Claude token
	// file; <Dir>/agents.json is the run registry.
	Dir string
	// Command is the agent's command, for what errors say to run.
	Command string
	// Keychain is the macOS Keychain service older versions kept the
	// Claude token under; LoadClaudeToken moves it to its file.
	Keychain string
	// Branch is the prefix of a branch the agent works on (<Branch>/<id>),
	// and the name a wip commit falls back to when git has no identity.
	Branch string
}

// CLI is the names in use: onctl's, unless the CLI sets its own before
// using the package.
var CLI = Names{Dir: ".onctl", Command: "onctl claude", Keychain: "onctl-claude-oauth-token", Branch: "onctl"}
