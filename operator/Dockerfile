FROM --platform=$BUILDPLATFORM golang:1.27-alpine AS build
WORKDIR /src

# netguard is an in-repo module the operator depends on via a local replace
# (../netguard); copy it first so `go mod download` and the build resolve it.
# i18n (module locales, spec 019) is copied ahead of the operator importing it.
# bundlefetch (spec 043, shared OCI/cosign/fetch code) is copied after netguard,
# which it replaces against as well. gameversion (spec 050, custom game
# versions) and addon (spec 058, add-on presence records) are stdlib-only. pki
# (spec 057) issues the certificates of the internal connections.
COPY netguard/ ./netguard/
COPY i18n/ ./i18n/
COPY bundlefetch/ ./bundlefetch/
COPY gameversion/ ./gameversion/
COPY addon/ ./addon/
COPY pki/ ./pki/
COPY gp-module/ ./gp-module/
COPY themepkg/ ./themepkg/
COPY operator/go.mod operator/go.sum* ./operator/
WORKDIR /src/operator
RUN go mod download

WORKDIR /src
COPY operator/ ./operator/
WORKDIR /src/operator
# VERSION is injected into main.Version so the operator reports its real build
# version (it compares this against a module bundle's gameplaneMinVersion). Keep
# this consistent with api/Dockerfile and agent/Dockerfile, which do the same.
ARG VERSION=dev
# Cross-compile on the build host ($BUILDPLATFORM above) rather than under
# QEMU emulation: multi-arch release builds of the arm64 image were slow
# enough to hit the release job timeout.
ARG TARGETARCH
RUN CGO_ENABLED=0 GOOS=linux GOARCH=${TARGETARCH} go build -trimpath \
    -ldflags="-s -w -X main.Version=${VERSION}" -o /out/manager ./cmd

FROM gcr.io/distroless/static:nonroot
WORKDIR /
COPY --from=build /out/manager /manager
USER 65532:65532
ENTRYPOINT ["/manager"]
