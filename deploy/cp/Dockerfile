# The control plane: sshd plus `jara cp run`. It runs no agents; it keeps
# the agent packages and the Jara binaries for every platform, which it hands
# to its machines. Build from the repository root, naming the version:
#   docker build -f deploy/cp/Dockerfile --build-arg JARA_RELEASE=1.2.3 -t jara-cp .
# or with deploy/compose/control-plane.yaml.
ARG GO_BUILD_VERSION=1.27.3
FROM golang:${GO_BUILD_VERSION}-bookworm AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd ./cmd
COPY internal ./internal
COPY deploy ./deploy
# A version names the release workers update to and clients are offered.
ARG JARA_RELEASE=
RUN for arch in amd64 arm64; do \
      CGO_ENABLED=0 GOOS=linux GOARCH=$arch go build -trimpath \
        -ldflags "-X krystof.liskovec/jara/internal/buildinfo.release=${JARA_RELEASE}" \
        -o /out/jara-linux-$arch ./cmd/jara || exit 1; \
    done \
 && cp /out/jara-linux-$(go env GOARCH) /out/jara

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
COPY --from=build /out/jara-linux-amd64 /out/jara-linux-arm64 /usr/local/lib/jara/
COPY deploy/cp/sshd.conf /etc/ssh/sshd_config.d/jara-cp.conf
COPY deploy/cp/entrypoint.sh /usr/local/bin/jara-cp-entrypoint
ENV JARA_CP_HOME=/var/lib/jara-cp \
    JARA_CP_ARTIFACTS=/usr/local/lib/jara \
    JARA_HOST_KEY_FILES=/var/lib/jara-ssh/ssh_host_*_key.pub
VOLUME ["/var/lib/jara-cp", "/var/lib/jara-ssh"]
EXPOSE 22
ENTRYPOINT ["/usr/bin/tini", "--", "/usr/local/bin/jara-cp-entrypoint"]
