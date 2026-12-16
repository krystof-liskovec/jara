# A v2 worker. For now it only joins and keeps the link; the agent CLIs and
# toolchains of deploy/Dockerfile join it when workers run sessions (phase 2).
# Build from the repository root:
#   docker build -f deploy/worker/Dockerfile -t jara-worker .
ARG GO_BUILD_VERSION=1.27.3
FROM golang:${GO_BUILD_VERSION}-bookworm AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd ./cmd
COPY internal ./internal
# A release build names its version (jara cp release publish checks it).
ARG JARA_RELEASE=
RUN CGO_ENABLED=0 go build -tags jara_server -trimpath \
      -ldflags "-X krystof.liskovec/jara/internal/buildinfo.release=${JARA_RELEASE}" -o /out/jara ./cmd/jara

FROM debian:bookworm-slim
RUN apt-get update \
 && apt-get install -y --no-install-recommends openssh-client tini ca-certificates git \
 && rm -rf /var/lib/apt/lists/* \
 && useradd --create-home --uid 1000 --shell /bin/bash agent \
 && mkdir -p /var/lib/jara && chown agent:agent /var/lib/jara && chmod 0700 /var/lib/jara
COPY --from=build /out/jara /usr/local/bin/jara
COPY deploy/worker/entrypoint.sh /usr/local/bin/jara-worker-entrypoint
# The machine's identity lives here; a container joins once.
ENV JARA_DATA=/var/lib/jara
VOLUME ["/var/lib/jara"]
USER agent
ENTRYPOINT ["/usr/bin/tini", "--", "/usr/local/bin/jara-worker-entrypoint"]
