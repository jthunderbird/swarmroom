# swarmroom in a container: `docker build -t swarmroom .` builds it from source;
# `docker run -d --hostname swarmroom -p 7878:7878 -v swarmroom-home:/home/swarmroom swarmroom`
# runs it (the hostname is the name swarmroom shows for this computer).
# The release workflow publishes it for linux/amd64 and linux/arm64 as
# ghcr.io/jthunderbird/swarmroom (see deploy/helm/swarmroom for Kubernetes).
#
# Sessions on this "host" run inside the container, with its home folder (logins, swarmroom's
# settings, ~/.ssh, your checkouts) on the volume at /home/swarmroom. Remote hosts are reached
# over ssh as usual.

ARG GO_VERSION=1.26
ARG NODE_VERSION=22

# ---- web UI (the same for every architecture) ----
FROM --platform=$BUILDPLATFORM node:${NODE_VERSION}-bookworm-slim AS web
WORKDIR /src/web
COPY web/package.json web/package-lock.json ./
RUN npm ci
COPY web/ ./
RUN npm run build

# ---- the binary, cross-compiled for the target architecture ----
FROM --platform=$BUILDPLATFORM golang:${GO_VERSION}-bookworm AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
COPY --from=web /src/internal/server/dist/ internal/server/dist/
ARG VERSION=dev
ARG TARGETOS=linux
ARG TARGETARCH=amd64
# promptpad's web build comes from its latest release (a token avoids GitHub's anonymous limit)
RUN --mount=type=secret,id=github_token,required=false \
    GITHUB_TOKEN="$(cat /run/secrets/github_token 2>/dev/null || true)" sh scripts/bundle-promptpad.sh
RUN make agents VERSION="$VERSION" && \
    GOOS=$TARGETOS GOARCH=$TARGETARCH make go VERSION="$VERSION" BINARY=/out/swarmroom

# ---- runtime ----
FROM debian:bookworm-slim
ARG CLAUDE_CODE=1
# tini reaps the processes sessions leave behind; ps finds a session's running commands;
# git and ssh are what coding agents and remote hosts need.
RUN apt-get update && apt-get install -y --no-install-recommends \
      bash ca-certificates curl git less openssh-client procps tini \
    && rm -rf /var/lib/apt/lists/* \
    && useradd --create-home --uid 1000 --shell /bin/bash swarmroom
# Claude Code (build with --build-arg CLAUDE_CODE=0 to leave it out). It lives outside the home
# volume, so a new image brings a new version; it does not update itself in the container.
RUN if [ "$CLAUDE_CODE" = 1 ]; then \
      su swarmroom -c 'curl -fsSL https://claude.ai/install.sh | bash' && \
      cp "$(readlink -f /home/swarmroom/.local/bin/claude)" /usr/local/bin/claude && \
      rm -rf /home/swarmroom/.local /home/swarmroom/.claude /home/swarmroom/.claude.json; \
    fi
COPY --from=build /out/swarmroom /usr/local/bin/swarmroom
USER swarmroom
WORKDIR /home/swarmroom
ENV HOME=/home/swarmroom \
    SWARMROOM_NO_UPDATE=1 \
    DISABLE_AUTOUPDATER=1
VOLUME /home/swarmroom
EXPOSE 7878
LABEL org.opencontainers.image.source=https://github.com/jthunderbird/swarmroom \
      org.opencontainers.image.description="One window for Claude Code sessions locally and over SSH" \
      org.opencontainers.image.licenses=Apache-2.0
ENTRYPOINT ["/usr/bin/tini", "--", "swarmroom", "-open=false"]
CMD ["-listen", "0.0.0.0:7878"]
