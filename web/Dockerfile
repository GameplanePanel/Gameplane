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
# nginx-unprivileged runs as uid 101 (nginx) and our config listens above port
# 1024 (8443 over HTTPS, 8081 for the kubelet), so it needs
# no root and satisfies runAsNonRoot/readOnlyRootFilesystem in the chart.
FROM nginxinc/nginx-unprivileged:1.31

# The publish/release workflows pass --build-arg VERSION=…; consume it as a
# provenance label (and to avoid a BuildKit "unconsumed build arg" warning).
ARG VERSION=dev
LABEL org.opencontainers.image.version="${VERSION}"

# API_UPSTREAM lands in the config at container start through the base image's
# envsubst step (it templates /etc/nginx/templates/*.template into
# /etc/nginx/conf.d/). The chart sets it to the in-cluster API service. It must
# be an https address.
ENV API_UPSTREAM=https://gameplane-api.gameplane-system.svc.cluster.local:8443
# The folder with the web front end's certificate: tls.crt, tls.key and ca.crt.
# The container does not start without it.
ENV PKI_DIR=/etc/nginx/pki
# Body-size limit for dashboard file uploads (bytes), rendered into
# conf.d/files-upload-limit.inc. The chart sets it from files.maxUploadSize.
ENV FILES_MAX_UPLOAD_BYTES=21474836480
# Body-size limit for backup archive uploads (bytes), rendered into
# conf.d/backups-upload-limit.inc. The chart sets it from backups.maxUploadSize.
ENV BACKUPS_MAX_UPLOAD_BYTES=21474836480

# The Debian (trixie) base: Alpine's BusyBox, which the Alpine variant needs
# for /bin/sh, had no fixed arm64 build for CVE-2026-38754 and four later
# CVEs (2026-12), so the publish scan could not pass on arm64. The base image
# is rebuilt only now and then, so its Debian packages lag behind
# trixie-security (it shipped brotli, glibc, krb5, OpenSSL, zlib, apt and
# others with fixed HIGH/CRITICAL CVEs). Apply every Debian update as root,
# then drop back to the base image's unprivileged nginx user (uid 101).
USER root
RUN apt-get update \
    && DEBIAN_FRONTEND=noninteractive apt-get upgrade -y \
    && rm -rf /var/lib/apt/lists/*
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
# Waits for the certificate and reloads nginx when it is renewed.
COPY web/docker-entrypoint.d/30-cert-reload.sh /docker-entrypoint.d/30-cert-reload.sh

# Static assets.
COPY --from=build /src/web/dist /usr/share/nginx/html
# Content-Security-Policy for the SPA shell, generated by the build with the
# hashes of index.html's inline boot scripts (see vite.config.ts cspHeader).
COPY --from=build /src/web/build/csp.conf /etc/nginx/gameplane/csp.conf

EXPOSE 8443 8081
