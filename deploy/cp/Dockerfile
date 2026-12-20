# The control plane: sshd plus `jara-cp run`. It runs no agents; it keeps
# the agent packages and the Jara binaries for every platform, which it hands
# to its machines. Build from the repository root (JARA_RELEASE optional):
#   docker build -f deploy/cp/Dockerfile [--build-arg JARA_RELEASE=1.2.3] -t jara-cp .
# or with deploy/compose/control-plane.yaml.
ARG GO_BUILD_VERSION=1.27.3
# The version this build is named (deploy/version.sh): JARA_RELEASE, or the
# Git commit, so that a change to the code always reaches the machines.
FROM golang:${GO_BUILD_VERSION}-bookworm AS version
WORKDIR /src
COPY . .
ARG JARA_RELEASE=
RUN JARA_RELEASE="$JARA_RELEASE" sh deploy/version.sh > /version && cat /version

FROM golang:${GO_BUILD_VERSION}-bookworm AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd ./cmd
COPY internal ./internal
COPY deploy ./deploy
# The version names the release workers update to and clients are offered.
# -s -w leave out the symbol table and debug information, which only a
# debugger reads: the binaries are a third smaller to store and to send.
COPY --from=version /version /version
RUN for arch in amd64 arm64; do \
      CGO_ENABLED=0 GOOS=linux GOARCH=$arch go build -trimpath \
        -ldflags "-s -w -X krystof.liskovec/jara/internal/buildinfo.release=$(cat /version)" \
        -o /out/jara-linux-$arch ./cmd/jara || exit 1; \
    done

FROM debian:bookworm-slim
RUN apt-get update \
 && apt-get install -y --no-install-recommends openssh-server tini ca-certificates git \
 && rm -rf /var/lib/apt/lists/* \
 && useradd --create-home --uid 1000 --shell /bin/bash cp \
 && passwd -d cp \
 && mkdir -p /run/sshd /var/lib/jara-cp /var/lib/jara-ssh \
 && chown cp:cp /var/lib/jara-cp && chmod 0700 /var/lib/jara-cp \
 && rm -f /etc/ssh/ssh_host_* \
 && echo 'JARA_CP_HOME=/var/lib/jara-cp' >> /etc/environment
# The control plane's own binary is the one for this platform, not a copy.
COPY --from=build /out/jara-linux-amd64 /out/jara-linux-arm64 /usr/local/lib/jara/
# Started as jara-cp, the same binary runs the control plane's commands.
RUN ln -s "/usr/local/lib/jara/jara-linux-$(dpkg --print-architecture)" /usr/local/bin/jara \
 && ln -s jara /usr/local/bin/jara-cp \
 && /usr/local/bin/jara _version
COPY deploy/cp/sshd.conf /etc/ssh/sshd_config.d/jara-cp.conf
COPY deploy/cp/entrypoint.sh /usr/local/bin/jara-cp-entrypoint
ENV JARA_CP_HOME=/var/lib/jara-cp \
    JARA_CP_ARTIFACTS=/usr/local/lib/jara \
    JARA_HOST_KEY_FILES=/var/lib/jara-ssh/ssh_host_*_key.pub
VOLUME ["/var/lib/jara-cp", "/var/lib/jara-ssh"]
EXPOSE 22
ENTRYPOINT ["/usr/bin/tini", "--", "/usr/local/bin/jara-cp-entrypoint"]
