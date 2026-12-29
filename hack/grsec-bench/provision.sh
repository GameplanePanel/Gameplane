#!/usr/bin/env bash
# Runs inside the VM on the stock kernel: installs the kernel build toolchain
# and the tools the e2e suite needs. Usage: provision.sh <versions.toml>
set -euo pipefail
pin() { sed -nE "s/^$1 = \"([^\"]+)\"$/\1/p" "$VERSIONS"; }
VERSIONS="$1"

export DEBIAN_FRONTEND=noninteractive
sudo systemctl disable --now unattended-upgrades apt-daily.timer apt-daily-upgrade.timer
sudo apt-get -o DPkg::Lock::Timeout=300 update -q
# grsecurity's compiler plugins need the plugin headers and a C++ compiler of
# the same version; GCC 10 matches the 5.8 to 5.10 kernels.
sudo apt-get -o DPkg::Lock::Timeout=300 install -y -q --no-install-recommends \
    build-essential gcc-10 g++-10 gcc-10-plugin-dev flex bison bc cpio kmod \
    libelf-dev libssl-dev xz-utils patch \
    docker.io docker-buildx golang-go git make jq openssl python3 curl ca-certificates

# Go modules are checked against the Go checksum database.
export GOTOOLCHAIN="go$(pin go)" GOFLAGS=-modcacherw
go version
helm="$(pin helm)"
GOBIN="$HOME/bin" go install "sigs.k8s.io/kind@$(pin kind)"
GOBIN="$HOME/bin" go install "helm.sh/helm/v${helm%%.*}/cmd/helm@v$helm"
kubectl="$(curl -fsSL --retry 3 "https://dl.k8s.io/release/stable-$(pin kubectl).txt")"
curl -fsSL --retry 3 -o "$HOME/bin/kubectl" "https://dl.k8s.io/release/$kubectl/bin/linux/amd64/kubectl"
echo "$(curl -fsSL --retry 3 "https://dl.k8s.io/release/$kubectl/bin/linux/amd64/kubectl.sha256")  $HOME/bin/kubectl" | sha256sum -c -
sudo install -m 0755 "$HOME"/bin/{kind,helm,kubectl} /usr/local/bin/

# Docker Hub rate-limits anonymous pulls; CI uses the same mirror.
echo '{"registry-mirrors": ["https://mirror.gcr.io"]}' | sudo tee /etc/docker/daemon.json >/dev/null
sudo usermod -aG docker "$USER"
# Several kind nodes exhaust the default inotify limits.
printf 'fs.inotify.max_user_watches = 1048576\nfs.inotify.max_user_instances = 8192\n' |
    sudo tee /etc/sysctl.d/90-grsec-bench.conf >/dev/null
kind version; helm version; kubectl version --client
