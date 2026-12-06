# syntax=docker/dockerfile:1

# Candidate container image for the Juniper Tally personal fork.
#
# Build from the repository root so the Go module, Vue workspace, README, and
# LICENSE are all in the build context:
#
#   docker build -f deploy/pocketbase/Dockerfile -t juniper-tally:local .
#
# The build pins match the source of truth:
#   * Go version comes from go.mod (currently 1.27.4).
#   * Node version comes from web/.nvmrc (currently 24.22.1).
#
# The runtime image contains only the compiled binary, the built SPA, CA
# certificates, and license/source notices. It has no PHP, MySQL, Node, Go
# toolchain, package manager cache, or build tooling.

ARG GO_VERSION=1.27.4
ARG NODE_VERSION=24.22.1
ARG ALPINE_VERSION=3.23

############################################################
# Stage 1: Vue assets
############################################################
FROM node:${NODE_VERSION}-bookworm-slim AS web-build

WORKDIR /src/web

# Fail the build if the image and the checked-in Node pin disagree.
COPY web/.nvmrc ./
RUN test "$(node --version)" = "v$(cat .nvmrc)"

COPY web/package.json web/package-lock.json ./
RUN npm ci --no-audit --no-fund

COPY web/tsconfig.json web/vite.config.ts web/index.html ./
COPY web/public ./public
COPY web/src ./src
# The frontend's prebuild step copies the help screenshots from the repo.
COPY web/scripts/copy-docs.mjs ./scripts/copy-docs.mjs
COPY old/public/docs/screenshots /src/old/public/docs/screenshots
ARG SOURCE_URL=https://github.com/compdani/lineledger
# Vue type checking can exceed Node's default heap in container builders.
RUN NODE_OPTIONS=--max-old-space-size=2048 \
    VITE_JUNIPER_TALLY_SOURCE_URL="${SOURCE_URL}" npm run build

############################################################
# Stage 2: Go backend
############################################################
FROM golang:${GO_VERSION}-alpine AS go-build

# Never silently download a different Go toolchain. The base image must match
# the go.mod pin above.
ENV GOTOOLCHAIN=local \
    CGO_ENABLED=0 \
    GOFLAGS=-mod=readonly

WORKDIR /src
COPY go.mod go.sum ./
RUN test "$(go env GOVERSION)" = "go$(awk '$1 == "go" { print $2; exit }' go.mod)" \
    && go mod download

COPY cmd ./cmd
COPY internal ./internal
COPY migrations ./migrations
COPY api ./api
# Replace the placeholder SPA with the Vite build so production does not need --webDir.
COPY --from=web-build /src/web/dist ./internal/webassets/dist

ARG VERSION=dev
ARG TARGETOS
ARG TARGETARCH
RUN GOOS="${TARGETOS:-linux}" \
    GOARCH="${TARGETARCH:-$(go env GOARCH)}" \
    go build \
      -buildvcs=false \
      -trimpath \
      -tags timetzdata \
      -ldflags "-s -w -X main.buildVersion=${VERSION}" \
      -o /out/juniper-tally \
      ./cmd/lineledger

############################################################
# Stage 3: minimal non-root runtime
############################################################
FROM alpine:${ALPINE_VERSION} AS runtime

ARG VERSION=dev
ARG SOURCE_URL=https://github.com/compdani/lineledger

LABEL org.opencontainers.image.title="Juniper Tally" \
      org.opencontainers.image.description="Self-hosted double-entry accounting on PocketBase" \
      org.opencontainers.image.version="${VERSION}" \
      org.opencontainers.image.source="${SOURCE_URL}" \
      org.opencontainers.image.licenses="AGPL-3.0-only"

# ca-certificates is required for SMTP TLS and outbound HTTPS. poppler-utils
# supplies pdftotext for bank-statement PDF import; without it PDF uploads
# return a clear dependency error. BusyBox already provides wget for the
# healthcheck. Time zone data is embedded in the binary with -tags timetzdata,
# so the runtime does not need a tzdata package.
# Storage is attached at runtime. On Railway, configure the persistent mount
# in the service settings and keep the Dockerfile free of a VOLUME instruction.
RUN apk add --no-cache ca-certificates poppler-utils \
    && addgroup -S -g 10001 juniper-tally \
    && adduser -S -D -H -u 10001 -G juniper-tally juniper-tally \
    && install -d -m 0700 -o 10001 -g 10001 /pb/pb_data \
    && install -d -m 0755 -o root -g root /pb /usr/share/doc/juniper-tally /usr/share/licenses/juniper-tally \
    && ln -s /pb/pocketbase /usr/local/bin/juniper-tally

COPY --from=go-build /out/juniper-tally /pb/pocketbase
COPY --chmod=755 deploy/pocketbase/entrypoint.sh /pb/entrypoint.sh

# Keep the AGPL notice and the source offer discoverable inside the image. The
# operator must still publish the corresponding source for a network service;
# set SOURCE_URL to the published fork when building a release image.
#
COPY LICENSE README.md NOTICE.md /usr/share/doc/juniper-tally/
COPY LICENSE /usr/share/licenses/juniper-tally/LICENSE
RUN printf '%s\n' \
        'Juniper Tally is a personal, independently maintained fork of LineLedger.' \
        'Upstream project: https://github.com/lineledger/lineledger' \
        "Corresponding source: ${SOURCE_URL}" \
        'License: GNU Affero General Public License v3.0 (see LICENSE).' \
        'See NOTICE.md in the corresponding source for attribution and source-offer details.' \
        > /usr/share/doc/juniper-tally/SOURCE

ENV HOME=/tmp \
    TZ=UTC

USER 10001:10001
WORKDIR /pb

EXPOSE 8090
STOPSIGNAL SIGTERM

# Readiness checks the database, applied migrations, and data version. The
# endpoint is anonymous and returns 503 until the installation can serve
# traffic, so a failed probe never reports a half-bootstrapped instance ready.
HEALTHCHECK --interval=15s --timeout=5s --start-period=60s --retries=5 \
    CMD wget -q -T 5 -O /dev/null http://127.0.0.1:8090/api/lineledger/health/ready || exit 1

# The Vue build is compiled into the binary. --dev=false keeps production
# logging and SQL tracing off. PocketBase listens on all container interfaces;
# compose publishes it on loopback only. No superuser, SMTP, settings key, or
# other credential is created at startup. Run `ops bootstrap` separately.
ENTRYPOINT ["/pb/entrypoint.sh"]
CMD ["serve"]
