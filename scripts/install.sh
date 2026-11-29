#!/bin/sh
# Install flagtop from the latest GitHub release.
#
#   curl -fsSL https://raw.githubusercontent.com/mrwhats-it/flagtop/main/scripts/install.sh | sh
#
# What it does, and nothing else:
#   1. picks the file for your OS and CPU (Linux/macOS, amd64/arm64)
#   2. downloads it and its checksum from github.com/mrwhats-it/flagtop/releases
#   3. checks the SHA-256 checksum
#   4. copies the flagtop program to ~/.local/bin (no sudo; FLAGTOP_INSTALL_DIR to change)
# Remove it later with: rm ~/.local/bin/flagtop
set -eu
# Everything runs inside main(), called on the last line: if the download of
# this script is cut off, nothing runs.
fetch() { curl -fsSL --connect-timeout 15 --max-time 180 --retry 3 --retry-delay 2 "$@"; }

main() {
  REPO=mrwhats-it/flagtop
  DIR=${FLAGTOP_INSTALL_DIR:-$HOME/.local/bin}
  VERSION=${FLAGTOP_VERSION:-latest}

  os=$(uname -s | tr '[:upper:]' '[:lower:]')
  case "$os" in linux|darwin) ;; *) echo "flagtop: this script supports Linux and macOS. On Windows, download the .zip from https://github.com/$REPO/releases"; exit 1 ;; esac
  arch=$(uname -m)
  case "$arch" in x86_64|amd64) arch=amd64 ;; aarch64|arm64) arch=arm64 ;; *) echo "flagtop: unsupported CPU $arch"; exit 1 ;; esac
  name=flagtop_${os}_${arch}

  if [ "$VERSION" = latest ]; then base=https://github.com/$REPO/releases/latest/download
  else base=https://github.com/$REPO/releases/download/$VERSION; fi

  tmp=$(mktemp -d); trap 'rm -rf "$tmp"' EXIT
  echo "flagtop: downloading $name ($VERSION)"
  fetch "$base/$name.tar.gz" -o "$tmp/$name.tar.gz" || { echo "flagtop: download failed (is there a release? https://github.com/$REPO/releases)"; exit 1; }
  fetch "$base/checksums.txt" -o "$tmp/checksums.txt"

  want=$(grep " $name.tar.gz\$" "$tmp/checksums.txt" | cut -d' ' -f1)
  if command -v sha256sum >/dev/null; then got=$(sha256sum "$tmp/$name.tar.gz" | cut -d' ' -f1)
  else got=$(shasum -a 256 "$tmp/$name.tar.gz" | cut -d' ' -f1); fi
  [ -n "$want" ] && [ "$want" = "$got" ] || { echo "flagtop: checksum mismatch, not installing"; exit 1; }
  echo "flagtop: checksum ok"

  tar -xzf "$tmp/$name.tar.gz" -C "$tmp"
  mkdir -p "$DIR"
  # copy next to the target, then rename: this also works while an old flagtop is running
  cp "$tmp/$name/flagtop" "$DIR/.flagtop.new"
  chmod +x "$DIR/.flagtop.new"
  mv -f "$DIR/.flagtop.new" "$DIR/flagtop"
  echo "flagtop: installed $("$DIR/flagtop" --version) to $DIR/flagtop"
  case ":$PATH:" in *":$DIR:"*) ;; *) echo "flagtop: add $DIR to your PATH, e.g.  export PATH=\"$DIR:\$PATH\"" ;; esac
  echo "next:  flagtop --demo   (no server needed)   or   flagtop   (connects to your Flagsmith)"
}

main "$@"
