FROM --platform=$BUILDPLATFORM golang:1.27-alpine AS build
WORKDIR /src

# netguard and gameaction are in-repo modules the agent depends on via local
# replaces (../netguard, ../gameaction); copy them first so `go mod download`
# and the build resolve them.
COPY netguard/ ./netguard/
COPY gameaction/ ./gameaction/
COPY gp-module/ ./gp-module/
COPY i18n/ ./i18n/
COPY themepkg/ ./themepkg/
COPY agent/go.mod agent/go.sum* ./agent/
WORKDIR /src/agent
RUN go mod download

WORKDIR /src
COPY agent/ ./agent/
WORKDIR /src/agent

ARG VERSION=dev
# Cross-compile on the build host ($BUILDPLATFORM above) rather than under
# QEMU emulation: multi-arch release builds of the arm64 image were slow
# enough to hit the release job timeout.
ARG TARGETARCH
RUN CGO_ENABLED=0 GOOS=linux GOARCH=${TARGETARCH} go build \
    -trimpath \
    -ldflags="-s -w -X main.Version=${VERSION}" \
    -o /out/agent ./cmd

# /agent-chown is the same binary with the CHOWN file capability. The operator
# starts it instead of /agent only outside the restricted workload profile,
# where the pod adds CHOWN: a capability the pod adds is lost when a non-root
# process starts unless the binary carries it. Starting it in a pod that does
# not add CHOWN fails, so /agent stays the default.
RUN apk add --no-cache libcap-setcap~=2 \
    && cp /out/agent /out/agent-chown \
    && setcap cap_chown+ep /out/agent-chown

FROM gcr.io/distroless/static:nonroot
WORKDIR /
COPY --from=build /out/agent /agent
COPY --from=build /out/agent-chown /agent-chown
USER 65532:65532
EXPOSE 8090
ENTRYPOINT ["/agent"]
