#!/bin/sh
# Install a verified Linux release. Keep all work inside main so a truncated
# download of this script cannot start an installation.
set -eu

fail() { printf 'kvm-eye: %s\n' "$*" >&2; exit 1; }

download() {
    curl --proto '=https' --proto-redir '=https' --fail --silent --show-error \
        --location --retry 3 --connect-timeout 15 --max-time 300 --output "$2" "$1"
}

main() {
    dir=${HOME:-}/.local/bin
    version=latest
    variant=nocv
    while [ "$#" -gt 0 ]; do
        case "$1" in
            --dir) [ "$#" -ge 2 ] || fail 'missing directory'; dir=$2; shift ;;
            --version) [ "$#" -ge 2 ] || fail 'missing version'; version=${2#v}; shift ;;
            --vision) variant=vision ;;
            -h|--help)
                echo 'Usage: sh install.sh [--dir /absolute/path] [--version vX.Y.Z] [--vision]'
                echo 'Defaults to the latest portable Linux build in $HOME/.local/bin.'
                return ;;
            *) fail "unknown option: $1 (see --help)" ;;
        esac
        shift
    done
    case "$dir" in
        /.local/bin) [ -n "${HOME:-}" ] || fail 'no HOME, specify --dir' ;;
        /*) ;;
        *) fail 'use an absolute install directory' ;;
    esac
    [ "$(uname -s)" = Linux ] || fail 'only Linux is supported'
    case "$(uname -m)" in
        x86_64|amd64) arch=amd64 ;;
        aarch64|arm64) arch=arm64 ;;
        *) fail 'expected a 64-bit x86 or ARM machine' ;;
    esac
    for cmd in curl tar awk sha256sum mktemp; do
        command -v "$cmd" >/dev/null || fail "missing dependency: $cmd"
    done
    base=https://github.com/gallez-tech/kvm-eye/releases
    if [ "$version" = latest ]; then
        manifest=$base/latest/download/checksums.txt
    else
        case "$version" in *[!0-9.]*|'') fail 'expected vX.Y.Z' ;; esac
        printf '%s\n' "$version" | awk -F. 'NF==3 && $1!="" && $2!="" && $3!="" {ok=1} END{exit !ok}' || fail 'expected vX.Y.Z'
        manifest=$base/download/v$version/checksums.txt
    fi
    mkdir -p "$dir"
    tmp=$(mktemp -d "$dir/.kvm-eye.XXXXXXXX")
    trap 'rm -rf "$tmp"' EXIT
    trap 'exit 1' INT TERM HUP
    download "$manifest" "$tmp/checksums.txt"
    # Resolve latest once. Never use an arbitrary filename from the manifest.
    release=$(awk -v suffix="_linux_${arch}_${variant}.tar.gz" '
        NF == 2 && $2 ~ /^kvm-eye_[0-9]+\.[0-9]+\.[0-9]+_/ {
            split($2, parts, "_")
            if ($2 == "kvm-eye_" parts[2] suffix && length($1)==64 && $1 ~ /^[a-f0-9]+$/) {
                count++; print parts[2]
            }
        }
        END {exit count != 1}
    ' "$tmp/checksums.txt") || fail "missing or ambiguous checksum for linux/$arch $variant"
    [ "$version" = latest ] || [ "$version" = "$release" ] || fail 'wrong release manifest'
    archive=kvm-eye_${release}_linux_${arch}_${variant}.tar.gz
    echo "Downloading $archive"
    download "$base/download/v$release/$archive" "$tmp/$archive"
    (
        cd "$tmp"
        awk -v file="$archive" '$2 == file {print $1 "  " file}' checksums.txt >expected
        sha256sum -c expected
        tar -xOzf "$archive" kvm-eye >kvm-eye
        chmod 755 kvm-eye
        ./kvm-eye version || fail 'cannot run the binary. Check OpenCV dependencies or use the portable build'
    )
    mv -fT "$tmp/kvm-eye" "$dir/kvm-eye"
    printf 'Installed %s/kvm-eye\nStart with "%s/kvm-eye" serve and open http://127.0.0.1:8090/\n' "$dir" "$dir"
}

main "$@"
