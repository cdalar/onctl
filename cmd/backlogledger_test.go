package cmd

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// onctl backlog ledger names the project repository, says which it is,
// and "none" stops it.
func TestBacklogLedgerCommand(t *testing.T) {
	stubBacklogHere(t, &mergeForge{})
	out, err := stdout(t, func() error { return backlogLedgerCmd.RunE(backlogLedgerCmd, []string{"acme/shop"}) })
	require.NoError(t, err)
	assert.Contains(t, out, "the ledger in acme/shop's issues")
	ledger, err := backlogLocal().Ledger()
	require.NoError(t, err)
	assert.Equal(t, "acme/shop", ledger)

	_, err = stdout(t, func() error { return backlogLedgerCmd.RunE(backlogLedgerCmd, []string{"not a repo"}) })
	assert.Error(t, err)

	out, err = stdout(t, func() error { return backlogLedgerCmd.RunE(backlogLedgerCmd, []string{"none"}) })
	require.NoError(t, err)
	assert.Contains(t, out, "isn't a project's ledger")
}
