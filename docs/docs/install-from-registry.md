---
sidebar_position: 8
---
# Install from a registry

For networks that can't reach GitHub but do reach a mirror of Docker Hub,
such as Artifactory, Nexus or Harbor. Releases from v0.1.43 on are on
Docker Hub as the image `cdalar/onctl`, and both the first install and
`onctl update` can read them from there.

It is one multi-arch image: Linux, macOS and Windows, each on amd64 and
arm64. Each platform's part holds just that binary, about 30 MB. The image
only carries the binary; it isn't for running onctl in a container.

| Tag | What it is |
|---|---|
| `latest` | the latest release |
| `v0.1.43` | that release |
| `edge` | the newest build of `main`, replaced on every push |
| `v0.1.44-edge` | the same build, under the release it leads up to |
| `edge-a09b30c` | the edge build of that commit, never replaced |

To install the edge build, use `cdalar/onctl:edge` in the commands below.
For a newer one, run `onctl update --edge`: it reads `:edge` from the
mirror and installs it unless it is already the commit you run. If the
mirror keeps serving a cached `:edge`, ask for a build by its commit:
every edge build is also pushed as `cdalar/onctl:edge-<commit>`, which
never changes, and `onctl update --edge=a09b30c` installs that one. Plain
`onctl update` leaves an edge build as it is until the release it leads up
to is out.

## When podman already goes to the mirror

If `podman pull nginx/nginx:latest` works on the host, its podman is set up
to use the mirror, and `cdalar/onctl` works the same way:

```bash
podman pull cdalar/onctl:latest
id=$(podman create cdalar/onctl:latest)
mkdir -p ~/.local/bin
podman cp $id:/onctl ~/.local/bin/onctl
podman rm $id

onctl version
```

The same commands update it later. To use `onctl update` instead, it needs
the mirror's address, since it doesn't read podman's settings. podman shows
it on the `Trying to pull ...` line, or, when it is set up as a mirror of
docker.io, in its configuration:

```bash
podman info --format '{{json .Registries}}'
cat /etc/containers/registries.conf /etc/containers/registries.conf.d/*.conf
```

Put `/cdalar/onctl` after the address (`location`) found there, and see
[Configure `onctl update`](#configure-onctl-update).

## Find the image's name on your mirror

It is your mirror's address, then `cdalar/onctl`. In Artifactory, with a
remote repository `docker-hub` that points at Docker Hub, it is one of:

- `artifactory.example.com/docker-hub/cdalar/onctl`
- `docker-hub.artifactory.example.com/cdalar/onctl`, when Artifactory gives
  each repository its own host name

The same form that works for any other Docker Hub image on your network
works here. The examples below use the first one.

## Install

Docker or podman copies the binary out of the image (for podman, put
`podman` where it says `docker`):

```bash
image=artifactory.example.com/docker-hub/cdalar/onctl

docker login artifactory.example.com     # only if the mirror needs it
docker pull $image:latest                # or :v0.1.43
id=$(docker create $image:latest)
mkdir -p ~/.local/bin
docker cp $id:/onctl ~/.local/bin/onctl
docker rm $id

onctl version
```

`~/.local/bin` has to be on your PATH. For tab completion, see
[Tab completion](index.md#tab-completion).

**macOS:** Docker there defaults to Linux, so name the platform
(`darwin/amd64` on an Intel Mac):

```bash
docker pull --platform darwin/arm64 $image:latest
id=$(docker create --platform darwin/arm64 $image:latest)
```

**Windows**, or without docker: with
[crane](https://github.com/google/go-containerregistry/tree/main/cmd/crane),

```bash
crane export --platform windows/amd64 $image:latest - | tar -xf - onctl.exe
```

**A host with neither:** copy the binary from another host with the same OS
and architecture. It is a single file, and `onctl update` needs nothing
else.

## Configure `onctl update`

Set `ONCTL_UPDATE_IMAGE` to the image's name, without a tag:

```bash
export ONCTL_UPDATE_IMAGE=artifactory.example.com/docker-hub/cdalar/onctl
onctl update
```

Put the `export` line in `~/.bashrc` or `~/.zshrc` to keep it, or in a file
in `/etc/profile.d/` for everyone on the host. Without the variable,
`onctl update` uses GitHub.

`onctl update` then looks up which release `latest` is, and installs it
when it is newer than the one you have. It picks your OS and architecture,
and checks the download against its digest before it replaces anything. It
needs neither docker nor podman.

| Variable | What it does |
|---|---|
| `ONCTL_UPDATE_IMAGE` | the image to update from, instead of GitHub |
| `ONCTL_NO_UPDATE_NOTIFIER=1` | turns off the daily check for a newer release, which asks the same image |
| `HTTPS_PROXY`, `NO_PROXY` | the proxy to reach the mirror through, and the hosts to reach without it |
| `SSL_CERT_FILE` | on Linux: a CA bundle to trust instead of the system's |

There is no onctl.yaml setting for the image, on purpose. That file can
come with a repository you cloned, and it must not choose which binary gets
installed.

### A mirror that needs a login

Log in once with `docker login` or `podman login`; `onctl update` uses the
credentials they store for that host. Without either, write
`~/.docker/config.json` yourself, with an access token rather than your
password:

```bash
mkdir -p ~/.docker
auth=$(printf '%s' 'USER:TOKEN' | base64 | tr -d '\n')
printf '{"auths":{"artifactory.example.com":{"auth":"%s"}}}\n' "$auth" > ~/.docker/config.json
chmod 600 ~/.docker/config.json
```

This replaces the file, so only do it where there is none yet.

### A mirror with a certificate from your own CA

Add the CA to the operating system's trust store, as for any other
program. onctl reads it from there.

## When it doesn't work

- **A new release doesn't show up:** mirrors keep a copy of `latest` for a
  while, often a few hours, before they ask Docker Hub again.
- **`UNAUTHORIZED` or `DENIED`:** log in, as above. Some mirrors also
  answer this way for a wrong repository name.
- **`MANIFEST_UNKNOWN` or `NAME_UNKNOWN`:** the name is wrong, or the mirror
  isn't allowed to fetch `cdalar/onctl`. `docker pull` of the same name
  shows whether it is onctl or the mirror.
- **`is for linux/amd64, not darwin/arm64`:** the image was copied to your
  registry with `docker pull` and `docker push`, which keeps one platform.
  Copy all of them: `crane copy docker.io/cdalar/onctl:latest <your image>:latest`,
  and the same for the release's own tag, such as `v0.1.43`, which
  `onctl update` downloads.
- **`must be an image without a tag`:** take `:latest` off
  `ONCTL_UPDATE_IMAGE`.

## Other things onctl downloads

This covers onctl itself. For templates, box images and a whole host
without internet, see
[ONPREM.md](https://github.com/cdalar/onctl/blob/main/docs/ONPREM.md#install-without-internet).
