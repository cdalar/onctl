package providerfc

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// One field takes a Dockerfile, a directory or an image, so which one was
// meant has to come out right, and a mistyped path must not be pulled from
// Docker Hub.
func TestParseImageSource(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	require.NoError(t, os.MkdirAll("web", 0755))
	require.NoError(t, os.WriteFile("web/Dockerfile", []byte("FROM debian"), 0644))
	require.NoError(t, os.WriteFile("web/Dockerfile.dev", []byte("FROM debian"), 0644))
	require.NoError(t, os.MkdirAll("nginx", 0755)) // only shares the image's name

	for source, want := range map[string]imageSource{
		"web":                    {dockerfile: "web/Dockerfile", context: "web"},
		"./web/Dockerfile.dev":   {dockerfile: "./web/Dockerfile.dev", context: "web"},
		"nginx":                  {ref: "nginx"},
		"ghcr.io/acme/api:1.2":   {ref: "ghcr.io/acme/api:1.2"},
		" localhost:5000/a@sha ": {ref: "localhost:5000/a@sha"},
	} {
		got, err := parseImageSource(source)
		require.NoError(t, err, source)
		assert.Equal(t, want, got, source)
	}
	for _, source := range []string{"", "./nginx", "./missing", "/no/such/Dockerfile", "--privileged", "two words"} {
		_, err := parseImageSource(source)
		assert.Error(t, err, source)
	}
}

func TestBuiltImage_Name(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "My App")
	require.NoError(t, os.MkdirAll(dir, 0755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "Dockerfile"), []byte("FROM debian"), 0644))
	t.Chdir(dir)
	for source, want := range map[string]string{
		".":                           "my-app",
		"Dockerfile":                  "my-app",
		"localhost:5000/acme/api:1.2": "api",
		"nginx@sha256:abc":            "nginx",
	} {
		got, err := BuiltImage(source, "")
		require.NoError(t, err, source)
		assert.Equal(t, "oci://localhost/onctl/"+want, got, source)
	}
	for _, name := range []string{"Web", "a/b", "web:1", "-web", "a..b"} {
		_, err := BuiltImage("nginx", name)
		assert.Error(t, err, name)
	}
}

// A VM starts an init, not the container's command: it must be carried
// over, and only when there is something to start.
func TestContainerUnit(t *testing.T) {
	unit := containerUnit(containerConfig{
		User: "app:web", WorkingDir: "/srv", StopSignal: "SIGQUIT",
		Env:        []string{"PATH=/opt/bin:/bin", `MSG=100% "$x"`, "bad name=1"},
		Entrypoint: []string{"/entry.sh"}, Cmd: []string{"serve", "$HOME 5%"},
	})
	for _, want := range []string{
		"User=app\n", "Group=web\n", "WorkingDirectory=/srv\n", "KillSignal=SIGQUIT\n",
		`Environment="PATH=/opt/bin:/bin"` + "\n", `Environment="MSG=100%% \"$x\""` + "\n",
		`"/entry.sh" "serve" "$$HOME 5%%"` + "\n",
	} {
		assert.Contains(t, unit, want)
	}
	assert.NotContains(t, unit, "bad name")
	assert.NotContains(t, unit, "HOME=/root", "systemd sets HOME from User=")

	for _, argv := range [][]string{nil, {"bash"}, {"/bin/sh"}, {"/sbin/init"}} {
		assert.Empty(t, containerUnit(containerConfig{Cmd: argv}), "%v starts nothing in a VM", argv)
	}
}

// A VM can't reach this host's loopback resolver, nor any IPv6 one, and
// libc reads only the first three: a provider's IPv6 servers listed first
// left a VM with no DNS at all.
func TestParseNameservers(t *testing.T) {
	assert.Equal(t, []string{"10.0.0.2"}, parseNameservers(
		"# local\nnameserver 127.0.0.53\nnameserver ::1\nnameserver 10.0.0.2\nnameserver 10.0.0.2\nnameserver fe80::1%eth0\nnameserver fd00::1\nsearch corp\n"))
	assert.Equal(t, []string{"192.0.2.1", "192.0.2.2", "10.0.0.1"}, parseNameservers(
		"nameserver 2001:db8::1\nnameserver 2001:db8::2\nnameserver 2001:db8::3\nnameserver 192.0.2.1\nnameserver 192.0.2.2\nnameserver 10.0.0.1\nnameserver 10.0.0.2\n"))
	assert.Empty(t, parseNameservers("nameserver 127.0.0.53\nnameserver 2001:db8::1\n"))
}

// fakePodman answers what BuildImage asks podman, logging each call. Its
// second build (the one that makes the image bootable) fails with refuse,
// when given, as bootable.sh does on Alpine.
func fakePodman(t *testing.T, search, refuse string) (log, stateDir string) {
	t.Helper()
	dir := t.TempDir()
	log, stateDir = filepath.Join(dir, "log"), filepath.Join(dir, "state")
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "fs/etc"), 0755))
	script := `#!/bin/sh
echo "$* conf=${CONTAINERS_REGISTRIES_CONF:+set}" >> ` + log + `
case "$1 $2" in
  "info --format") echo '{"search":` + search + `}' ;;
  "build --iidfile") echo sha256:` + fakeImageID + ` > "$3" ;;
  "build -t")
    if [ -n "` + refuse + `" ]; then echo "onctl: ` + refuse + `"; echo "Error: exit status 1"; exit 1; fi
    cp "$5" ` + dir + `/Containerfile ;;
  "image exists") exit 1 ;;
  "image inspect")
    case "$4" in
      *json*) echo '{"Id":"` + fakeImageID + `","Config":{"Cmd":["serve"]}}' ;;
      *) echo "` + fakeRebuiltImage + ` 1048576" ;;
    esac ;;
  "image mount") echo ` + dir + `/fs ;;
esac
`
	require.NoError(t, os.WriteFile(filepath.Join(dir, "podman"), []byte(script), 0755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "mkfs.ext4"), []byte("#!/bin/sh\n: > \"$5\"\n"), 0755))
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("CONTAINERS_REGISTRIES_CONF", "")
	return log, stateDir
}

func TestBuildImage_Dockerfile(t *testing.T) {
	log, state := fakePodman(t, "null", "")
	src := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(src, "Dockerfile"), []byte("FROM node:22"), 0644))

	var out strings.Builder
	image, err := BuildImage(src, "web", state, &out)
	require.NoError(t, err)
	assert.Equal(t, "oci://localhost/onctl/web", image)

	// Built on the Dockerfile's image, with its command as a service.
	recipe, err := os.ReadFile(filepath.Join(filepath.Dir(log), "Containerfile"))
	require.NoError(t, err)
	assert.Contains(t, string(recipe), "FROM "+fakeImageID+"\n")
	assert.Contains(t, string(recipe), `"/onctl-bootable.sh", "service"`)
	// The ext4 is made now, so the first create doesn't find out it can't be.
	assert.FileExists(t, filepath.Join(state, "images", fakeRebuiltImage+".ext4"))
	// `FROM node:22` needs Docker Hub, on a podman that searches nothing.
	assert.Contains(t, readLines(t, log)[1], "conf=set")
}

// A host's own registries (a closed network's mirror) must not be replaced
// by Docker Hub.
func TestBuildImage_KeepsTheHostsRegistries(t *testing.T) {
	log, state := fakePodman(t, `["registry.corp"]`, "")
	_, err := BuildImage("nginx", "", state, &strings.Builder{})
	require.NoError(t, err)
	lines := readLines(t, log)
	assert.Contains(t, strings.Join(lines, "\n"), "pull nginx")
	for _, line := range lines {
		assert.NotContains(t, line, "conf=set")
	}
}

func TestBuildImage_SaysWhyItCantBoot(t *testing.T) {
	_, state := fakePodman(t, "null", "can't be made bootable: no apt-get")
	_, err := BuildImage("alpine", "", state, &strings.Builder{})
	require.EqualError(t, err, "alpine: can't be made bootable: no apt-get")
}

// The name is what create --image takes as is; the source tells two images
// apart. An image rebuilt since is untagged, and not one to offer.
func TestParseBuiltImages(t *testing.T) {
	images := parseBuiltImages("localhost/onctl/web|209 MB|/srv/web/Dockerfile\n<none>|209 MB|/srv/web/Dockerfile\n")
	require.Len(t, images, 1)
	assert.Equal(t, "oci://localhost/onctl/web", images[0].Name)
	assert.Equal(t, "/srv/web/Dockerfile", images[0].Description)
	assert.Empty(t, parseBuiltImages(""))
}
