# A v2 worker: the Jara binary, the agent CLIs and the toolchain helpers of
# Jara 1's image, without sshd (a worker accepts no connections; it keeps its
# link to the control plane). Build from the repository root:
#   docker build -f deploy/worker/Dockerfile -t jara-worker .
# Run it with deploy/seccomp/codex.json (Codex's sandbox needs it) and a
# stop timeout of 30 seconds, as deploy/compose/worker.yaml does. The agent
# CLIs installed here serve until the control plane hands out its own.
ARG GO_BUILD_VERSION=1.27.3
ARG NODE_VERSION=22.22.0
ARG MISE_VERSION=2026.10.24
# The version this build is named (deploy/version.sh): JARA_RELEASE, or the
# Git commit, so that a change to the code always reaches the machines.
FROM golang:${GO_BUILD_VERSION}-bookworm AS version
WORKDIR /src
COPY . .
ARG JARA_RELEASE=
RUN JARA_RELEASE="$JARA_RELEASE" sh deploy/version.sh > /version && cat /version

FROM ghcr.io/jdx/mise:${MISE_VERSION} AS mise
FROM golang:${GO_BUILD_VERSION}-bookworm AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd ./cmd
COPY internal ./internal
COPY deploy ./deploy
# The version the control plane knows this binary by.
COPY --from=version /version /version
RUN CGO_ENABLED=0 go build -trimpath \
      -ldflags "-s -w -X krystof.liskovec/jara/internal/buildinfo.release=$(cat /version)" -o /out/jara ./cmd/jara \
 && /out/jara _worker-image > /out/worker-image

FROM node:${NODE_VERSION}-bookworm-slim
# Exact versions pin the agents; "latest" takes the newest at build time.
ARG CODEX_VERSION=latest
ARG CLAUDE_CODE_VERSION=latest
RUN apt-get update \
 && apt-get install -y --no-install-recommends openssh-client git bubblewrap bash ca-certificates curl tar xz-utils \
      libatomic1 tzdata python3 python3-pip python3-venv tini \
 && rm -rf /var/lib/apt/lists/* \
 && npm install --global "@openai/codex@${CODEX_VERSION}" "@anthropic-ai/claude-code@${CLAUDE_CODE_VERSION}" \
 && mkdir -p /opt/jara \
 && ln -s "$(readlink -f /usr/local/bin/claude)" /opt/jara/claude-cli \
 && rm /usr/local/bin/claude /usr/local/bin/codex \
 && npm cache clean --force \
 && useradd --uid 1001 --create-home --shell /bin/bash agent \
 && mkdir -p /var/lib/jara && chown agent:agent /var/lib/jara && chmod 0700 /var/lib/jara \
 && mkdir -p /tmp/jara-cache && chown agent:agent /tmp/jara-cache
COPY --from=build /out/jara /usr/local/bin/jara
# The recipe this image was built from: a worker reports it, so the control
# plane shows when a release needs a newer image.
COPY --from=build /out/worker-image /etc/jara/worker-image
COPY --from=mise /usr/local/bin/mise /usr/local/bin/mise
COPY deploy/codex-launcher.sh /usr/local/bin/codex
COPY deploy/claude-launcher.sh /usr/local/bin/claude
COPY deploy/mise.toml /etc/mise/config.toml
COPY deploy/profile.sh /etc/profile.d/jara-tools.sh
COPY deploy/worker/entrypoint.sh /usr/local/bin/jara-worker-entrypoint
RUN chmod 755 /usr/local/bin/codex /usr/local/bin/claude \
 && mkdir -p /usr/local/share/mise/shims \
 && for tool in node npm npx corepack go gofmt; do ln -s /usr/local/bin/mise "/usr/local/share/mise/shims/$tool"; done
ENV LANG=C.UTF-8 \
    LC_CTYPE=C.UTF-8 \
    PATH="/home/agent/.local/share/mise/shims:/usr/local/share/mise/shims:${PATH}" \
    GOTOOLCHAIN=local \
    GOCACHE=/tmp/jara-cache/go-build \
    GOMODCACHE=/tmp/jara-cache/go-mod \
    NPM_CONFIG_CACHE=/tmp/jara-cache/npm \
    JARA_DATA=/var/lib/jara
# The machine's identity and its workspaces live here; a container joins
# once. The agents' own files (sessions, caches) live in the home volume.
VOLUME ["/var/lib/jara", "/home/agent"]
USER agent
ENTRYPOINT ["/usr/bin/tini", "--", "/usr/local/bin/jara-worker-entrypoint"]
