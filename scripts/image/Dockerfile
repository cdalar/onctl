# onctl's release binaries as an image, for networks that reach a mirror of
# Docker Hub but not GitHub. It carries the binary, one per platform; it is
# not meant for running onctl in a container. Built by
# scripts/release-image.sh, read by `onctl update` (internal/update/image.go).
FROM scratch
ARG TARGETOS TARGETARCH
COPY ${TARGETOS}-${TARGETARCH}/ /
ENTRYPOINT ["/onctl"]
