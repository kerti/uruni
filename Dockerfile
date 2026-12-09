# syntax=docker/dockerfile:1

# Multi-arch (linux/amd64 + linux/arm64) without QEMU: every build stage runs on
# the *build* platform, and the Go compiler cross-compiles to the target. That is
# only possible because CGO is off (pure-Go SQLite driver, ADR-004) - emulating
# the `npm ci` stage under QEMU instead would cost tens of minutes per release.

# 1) Build the React PWA -> web/dist
FROM --platform=$BUILDPLATFORM node:26.13.1-alpine@sha256:6bd9ab43c0ec0190ca7b2d193906cb8b7edf6e7f4afa43ddeccd6452710bffb5 AS web
WORKDIR /web
COPY web/package*.json ./
RUN npm ci
COPY web/ ./
# Where the signed-out footer's "Kode sumber" and licence links point (#521).
# AGPL-3.0 section 13 owes a network user the source of the version they are
# using, so a fork that distributes a modified build must set this to its own
# repository (CONTRIBUTING.md). Upstream is the default.
ARG URUNI_SOURCE_URL=https://github.com/kerti/uruni
ENV VITE_SOURCE_URL=${URUNI_SOURCE_URL}
RUN npm run build

# 2) Build the Go binary with the SPA embedded via embed.FS.
#    CGO_ENABLED=0 requires the pure-Go SQLite driver (modernc.org/sqlite) so the
#    final image can be static/distroless.
FROM --platform=$BUILDPLATFORM golang:1.27.4-alpine@sha256:70bd7ddea8b6cbe5d6943cde279d6b67feb10cc924fb9100d1d8757c1575b280 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
COPY --from=web /web/dist ./web/dist
# VERSION and COMMIT are what `uruni version` reports, and that line is the
# operator's half of the upgrade contract (ADR-018) - an image that says `dev`
# makes the contract unverifiable. release.yml fills both from the pushed tag.
# COMMIT needs its own build-arg because .dockerignore keeps .git out of the
# build context, so Go's own VCS stamping has nothing to read here.
ARG VERSION=dev
ARG COMMIT=""
ARG TARGETOS
ARG TARGETARCH
RUN CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} go build -trimpath \
    -ldflags="-s -w -X main.version=${VERSION} -X main.commit=${COMMIT}" \
    -o /out/uruni ./cmd/uruni

# 2b) Stage the writable data directories. Docker seeds a fresh named volume from
#     the image's directory at that path - including its ownership. If the path
#     does not exist in the image, the volume is created root:root and the
#     nonroot runtime user cannot write it (SQLite opens read-only, receipt
#     uploads fail). Distroless has no shell, so mkdir must happen here.
FROM build AS dirs
RUN mkdir -p /stage/data /stage/uploads /stage/backups

# 3) Minimal runtime
FROM gcr.io/distroless/static-debian12:nonroot@sha256:afa5c872c891853ca7fcf1f12c3edb23f7eeef36189728842dd51042ff57f7ab
# 65532 is distroless' `nonroot` uid/gid - numeric so the chown never depends on
# name lookup in the target image.
COPY --from=dirs --chown=65532:65532 /stage/data /data
COPY --from=dirs --chown=65532:65532 /stage/uploads /uploads
COPY --from=dirs --chown=65532:65532 /stage/backups /backups
COPY --from=build /out/uruni /uruni
# The licence notices that must travel with the binary (#521): the project's own
# licence and notice, and the third-party notices, which the binary also serves
# at /third-party-notices.
COPY --from=build /src/LICENSE /src/NOTICE /src/THIRD-PARTY-NOTICES /licenses/
EXPOSE 16720
USER nonroot:nonroot
# No shell and no curl in distroless, so the binary checks itself (ADR-019).
HEALTHCHECK --interval=30s --timeout=3s --start-period=10s --retries=3 \
    CMD ["/uruni", "healthcheck"]
ENTRYPOINT ["/uruni"]
CMD ["serve"]
