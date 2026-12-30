package cmd

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/cdalar/onctl/pkg/board"
	boxrun "github.com/cdalar/onctl/pkg/run"
)

// A task's conversation is kept on this machine, so it outlives the box
// it was had on: ~/.onctl/conversations/<box>/ holds what Claude Code
// wrote on that box (boxrun.SaveConversations), copied each time its
// agent's turn ends and before the box is destroyed. A task whose box is
// gone is then opened on a new box with the conversation put back
// (onctl agent --conversation), not started over.

// conversationDir is where the conversations of the box named box are
// kept; "" for a name that isn't one, or without a home directory.
func conversationDir(box string) string {
	home, err := onctlHome()
	if err != nil || box == "" || box != filepath.Base(box) || box == "." || box == ".." {
		return ""
	}
	return filepath.Join(home, "conversations", box)
}

// savedConversation is the conversation kept for box: its ID, "" for none.
func savedConversation(box string) string {
	dir := conversationDir(box)
	if dir == "" {
		return ""
	}
	return boxrun.LatestConversation(dir)
}

// savedConversations is, for each task's box, the conversation kept for it.
func savedConversations(tasks []*board.Task) map[string]string {
	saved := map[string]string{}
	for _, t := range tasks {
		if t.Box == "" {
			continue
		}
		if id := savedConversation(t.Box); id != "" {
			saved[t.Box] = id
		}
	}
	return saved
}

// isTaskBox says whether a task of the Board is on the box named name.
func isTaskBox(name string) bool {
	f, err := loadBoard()
	if err != nil {
		return false
	}
	for _, t := range f.Tasks {
		if t.Box == name {
			return true
		}
	}
	return false
}

// conversationSaveTimeout is how long one copy from a box may take.
const conversationSaveTimeout = 2 * time.Minute

// savingConversations are the boxes being copied from: one copy at a time each.
var savingConversations sync.Map

// saveConversation copies the conversations on the box behind b to this
// machine. It never stops its caller: one that fails is only logged, and
// the copy from before stays.
func saveConversation(ctx context.Context, b *boxSSH) {
	if b == nil {
		return
	}
	dir := conversationDir(b.Name)
	if dir == "" {
		return
	}
	if _, busy := savingConversations.LoadOrStore(b.Name, true); busy {
		return
	}
	defer savingConversations.Delete(b.Name)
	ctx, cancel := context.WithTimeout(ctx, conversationSaveTimeout)
	defer cancel()
	if err := boxrun.SaveConversations(ctx, b, dir); err != nil {
		log.Println("[DEBUG]", err)
	}
}

// saveConversationOf is saveConversation for the box named name. A
// variable for tests.
var saveConversationOf = func(name string) {
	saveConversation(context.Background(), agentConn(context.Background(), name))
}

// moveConversation gives the conversation kept for the box from to the
// box to, which carries on with it: what to's agent says next is saved
// over it.
func moveConversation(from, to string) error {
	src, dst := conversationDir(from), conversationDir(to)
	if src == "" || dst == "" || src == dst {
		return nil
	}
	if err := os.RemoveAll(dst); err != nil {
		return err
	}
	return os.Rename(src, dst)
}

// checkConversation refuses --conversation with what starts something
// else, with an agent that can't resume it, and with nothing saved there.
// --prompt goes with it: it is what the agent is told as it carries on.
func checkConversation() error {
	if claudeConversation == "" {
		return nil
	}
	for flag, set := range map[string]bool{"--handoff": claudeHandoff != "", "--continue": claudeContinue} {
		if set {
			return fmt.Errorf("--conversation carries on with a saved conversation, so it can't be combined with %s", flag)
		}
	}
	if claudeAgent != boxrun.Claude {
		return errors.New("--conversation continues a Claude Code conversation, so it works with --agent claude-code only")
	}
	if boxrun.LatestConversation(claudeConversation) == "" {
		return fmt.Errorf("no conversation is saved in %s", claudeConversation)
	}
	return nil
}
