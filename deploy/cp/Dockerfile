# The v2 control plane: sshd plus `jara cp serve`. It runs no agents, so it
# has no agent CLIs. Build from the repository root:
#   docker build -f deploy/cp/Dockerfile -t jara-cp .
ARG GO_BUILD_VERSION=1.27.3
FROM golang:${GO_BUILD_VERSION}-bookworm AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd ./cmd
COPY internal ./internal
COPY deploy ./deploy
RUN CGO_ENABLED=0 go build -tags jara_server -trimpath -o /out/jara ./cmd/jara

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
COPY --from=build /out/jara /usr/local/bin/jara
COPY deploy/cp/sshd.conf /etc/ssh/sshd_config.d/jara-cp.conf
COPY deploy/cp/entrypoint.sh /usr/local/bin/jara-cp-entrypoint
ENV JARA_CP_HOME=/var/lib/jara-cp \
    JARA_HOST_KEY_FILES=/var/lib/jara-ssh/ssh_host_*_key.pub
VOLUME ["/var/lib/jara-cp", "/var/lib/jara-ssh"]
EXPOSE 22
ENTRYPOINT ["/usr/bin/tini", "--", "/usr/local/bin/jara-cp-entrypoint"]
