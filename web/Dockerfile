# Gameplane dashboard image: build the Vite SPA, serve it with nginx.
#
# Build context is the repo root (matches the other components: the
# publish/release workflows pass `context: .` and `file: web/Dockerfile`).
# Everything this stage needs lives under web/, so only web/ is copied in.

# ---- compute the language manifest ----
# The language listing rule (which locales are shown in pickers) lives in the
# shared Go checker (i18n/), so the manifest is produced by that checker here
# rather than re-implemented in TypeScript. Only i18n/ is needed for this stage.
FROM --platform=$BUILDPLATFORM golang:1.27-alpine AS i18n
WORKDIR /src
COPY i18n/ ./i18n/
WORKDIR /src/i18n
# i18n-check exit 1 = findings: it still writes the filtered packs and manifest,
# so the image build accepts exit 1. CI fails on findings separately. Exit 2+ is a
# real failure and still fails the build. The manifest must exist either way.
RUN mkdir -p /out && go build -o /tmp/i18n-check ./cmd/i18n-check && { /tmp/i18n-check --manifest /out/languages.json --valid-out /out/valid locales || [ $? -eq 1 ]; } && test -f /out/languages.json

# ---- build the SPA ----
# The SPA output (static JS, CSS, wasm) is the same for every target platform,
# so build it once on the runner's native platform. Running npm under QEMU for
# linux/arm64 crashed intermittently with "Illegal instruction" (exit 132).
FROM --platform=$BUILDPLATFORM node:26-bookworm-slim AS build
WORKDIR /src/web

# Install deps first (cached until the lockfile changes), then build.
COPY web/package.json web/package-lock.json* ./
RUN npm ci

# Shared locale catalogs live outside web/; the i18n scripts and Vite alias
# read them from ../i18n/locales relative to /src/web.
COPY i18n/locales ../i18n/locales
# Filtered packs (only entries the checker accepts), written by the i18n stage.
# The compile script reads them through GAMEPLANE_I18N_VALID, so no Go is needed here.
COPY --from=i18n /out/valid ../i18n/valid
ENV GAMEPLANE_I18N_VALID=../i18n/valid

COPY web/ ./
# Generated language manifest (computed by the i18n stage above).
COPY --from=i18n /out/languages.json ./src/generated/i18n/languages.json
# Vite emits to web/dist. tsc + vite build run via `npm run build`.
RUN npm run build && gzip -9 -n -k dist/assets/tsc-*.wasm dist/assets/monaco-ts-worker-*.js

# ---- serve with a non-root nginx ----
# nginx-unprivileged listens on 8080 and runs as uid 101 (nginx), so it needs
# no root and satisfies runAsNonRoot/readOnlyRootFilesystem in the chart.
FROM nginxinc/nginx-unprivileged:1.31-alpine

# The publish/release workflows pass --build-arg VERSION=…; consume it as a
# provenance label (and to avoid a BuildKit "unconsumed build arg" warning).
ARG VERSION=dev
LABEL org.opencontainers.image.version="${VERSION}"

# API_UPSTREAM is substituted into the config at container start by the base
# image's envsubst step (it templates /etc/nginx/templates/*.template into
# /etc/nginx/conf.d/). The chart sets it to the in-cluster API service; this
# default keeps a bare `docker run` from failing to start.
ENV API_UPSTREAM=http://gameplane-api.gameplane-system.svc.cluster.local
# Body-size limit for dashboard file uploads (bytes), rendered into
# conf.d/files-upload-limit.inc. The chart sets it from files.maxUploadSize.
ENV FILES_MAX_UPLOAD_BYTES=21474836480
# Body-size limit for backup archive uploads (bytes), rendered into
# conf.d/backups-upload-limit.inc. The chart sets it from backups.maxUploadSize.
ENV BACKUPS_MAX_UPLOAD_BYTES=21474836480

# The base image (last rebuilt 2026-10-19) ships brotli-libs 1.2.0-r1
# (CVE-2026-111497) and curl/libcurl 8.22.0-r0 (CVE-2026-92392); Trivy fails
# the publish on both. It also ships libexpat 2.9.0-r0 (CVE-2026-113351,
# CVE-2026-115506, CVE-2026-117610, CVE-2026-118370), musl/musl-utils 1.2.6-r2
# (CVE-2026-107891), zlib 1.3.2-r0 (CVE-2026-85091), libxslt 1.1.43-r3
# (CVE-2026-87636, CVE-2026-9947), libxml2 2.13.9-r2 (CVE-2026-86144),
# libcrypto3/libssl3 3.5.9-r0 (CVE-2026-124709) and busybox, busybox-binsh,
# ssl_client 1.37.0-r31 (CVE-2026-140044, CVE-2026-38754 fixed in r33). Upgrade them all to the
# Alpine 3.24 fixes as root, then drop back to the base image's unprivileged
# nginx user (uid 101).
#
# Alpine 3.24 has BusyBox 1.37.0-r33 or later for x86_64 only: aarch64 is
# still at r32 (CVE-2026-38754). arm64 takes busybox, busybox-binsh and
# ssl_client 1.38.0-r9 from Alpine 3.25 instead, which fixes both CVEs and
# needs only musl and libcrypto3/libssl3 from 3.24. Drop this branch once
# Alpine 3.24 aarch64 ships 1.37.0-r33 or later.
ARG TARGETARCH
USER root
RUN apk add --no-cache brotli-libs~=1.2.1 curl~=8.23.0 libcurl~=8.23.0 \
      'libexpat>=2.10.0-r0' 'musl>=1.2.6-r3' 'musl-utils>=1.2.6-r3' \
      'zlib>=1.3.2-r1' 'libxslt>=1.1.43-r4' 'libxml2>=2.13.9-r3' \
      'libcrypto3>=3.5.9-r2' 'libssl3>=3.5.9-r2' \
    && if [ "$TARGETARCH" = "arm64" ]; then \
      apk add --no-cache --repository=https://dl-cdn.alpinelinux.org/alpine/v3.25/main \
        'busybox>=1.38.0-r9' 'busybox-binsh>=1.38.0-r9' 'ssl_client>=1.38.0-r9'; \
    else \
      apk add --no-cache \
        'busybox>=1.37.0-r33' 'busybox-binsh>=1.37.0-r33' 'ssl_client>=1.37.0-r33'; \
    fi
USER 101

# Replace the base image's default server block with ours.
RUN rm -f /etc/nginx/conf.d/default.conf
COPY web/nginx.conf.template /etc/nginx/templates/gameplane.conf.template
# Rendered by the same envsubst step to conf.d/files-upload-limit.inc (the
# base image strips ".template"; only *.conf is auto-included by nginx).
COPY web/files-upload-limit.inc.template /etc/nginx/templates/files-upload-limit.inc.template
COPY web/backups-upload-limit.inc.template /etc/nginx/templates/backups-upload-limit.inc.template

# Sourced at start (before envsubst) to export NGINX_RESOLVER from the pod's
# /etc/resolv.conf — see the file and nginx.conf.template for why. The nginx
# entrypoint sources *.envsh ONLY if it's executable; the file is committed
# mode 0755 and COPY preserves it, so no chmod is needed. (A RUN chmod fails
# here: the base image runs as the non-root nginx user, which can't chmod a
# root-owned COPY — that broke the first build.)
COPY web/docker-entrypoint.d/15-resolver.envsh /docker-entrypoint.d/15-resolver.envsh

# Static assets.
COPY --from=build /src/web/dist /usr/share/nginx/html
# Content-Security-Policy for the SPA shell, generated by the build with the
# hashes of index.html's inline boot scripts (see vite.config.ts cspHeader).
COPY --from=build /src/web/build/csp.conf /etc/nginx/gameplane/csp.conf

EXPOSE 8080
