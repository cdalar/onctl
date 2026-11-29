package run

import (
	"bytes"
	"context"
	"os/exec"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A directory that isn't a git repository is usually not one project (a
// folder of them, a home directory): it's refused unless --force, and
// the message says how to go on. A repository, even without an origin,
// is copied as git sees it.
func TestCheckCopyRefusesANonRepositoryWithoutForce(t *testing.T) {
	plain := t.TempDir()
	err := CheckCopy(plain, false)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "isn't a git repository")
	assert.Contains(t, err.Error(), "--force")
	assert.NoError(t, CheckCopy(plain, true))

	repo := t.TempDir()
	require.NoError(t, exec.Command("git", "-C", repo, "init", "-q").Run())
	assert.NoError(t, CheckCopy(repo, false))
}

// boxesSpy is Boxes that records whether a box was asked for.
type boxesSpy struct{ opened bool }

func (b *boxesSpy) Open(context.Context, string, BoxSpec, bool) (*SSH, bool, error) {
	b.opened = true
	return nil, false, ErrNoBox
}
func (*boxesSpy) Destroy(context.Context, string) error   { return nil }
func (*boxesSpy) List(context.Context) ([]BoxInfo, error) { return nil, nil }

// An ephemeral run's box would be made only to find the project can't be
// copied, then deleted again: the check comes first, and no box is made.
func TestOpenChecksTheCopyBeforeMakingAnEphemeralBox(t *testing.T) {
	spy := &boxesSpy{}
	_, err := Open(t.Context(), spy, Options{Dir: t.TempDir(), Box: "b", Create: true, Ephemeral: true})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "isn't a git repository")
	assert.False(t, spy.opened)
}

func TestFormatBytes(t *testing.T) {
	assert.Equal(t, "512 B", FormatBytes(512))
	assert.Equal(t, "2.0 KB", FormatBytes(2048))
	assert.Equal(t, "1.0 GB", FormatBytes(MaxProjectCopy))
}

// The bar is finished full when the upload went through, on a line of
// its own, so what's said next doesn't land on it.
func TestBarFinishesFull(t *testing.T) {
	var out bytes.Buffer
	b := &bar{w: &out, label: "Copying /p", total: 100}
	_, _ = b.Write(make([]byte, 10))
	b.Finish(true)
	assert.Contains(t, out.String(), "Copying /p [########################] 100 B / 100 B 100%\n")
}
