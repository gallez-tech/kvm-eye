#!/usr/bin/env bash
# Exercise the public installer without depending on an existing release.
set -euo pipefail

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
export FIXTURE=$tmp HOME="$tmp/home dir"
mkdir -p "$tmp/bin"
export PATH="$tmp/bin:$PATH"

cat > "$tmp/bin/curl" <<'CURL'
#!/bin/sh
set -eu
while [ "$1" != --output ]; do shift; done
case "$3" in
    https://github.com/gallez-tech/kvm-eye/releases/latest/download/checksums.txt|\
    https://github.com/gallez-tech/kvm-eye/releases/download/v1.2.3/*) cp "$FIXTURE/${3##*/}" "$2" ;;
    *) exit 1 ;;
esac
CURL
chmod +x "$tmp/bin/curl"
case $(uname -m) in
  x86_64) arch=amd64 ;;
  aarch64) arch=arm64 ;;
  *) exit 1 ;;
esac
(
  cd "$tmp"
  for build in nocv vision; do
    printf '#!/bin/sh\necho "%s"\n' "$build" >kvm-eye
    tar czf "kvm-eye_1.2.3_linux_${arch}_$build.tar.gz" kvm-eye
  done
  sha256sum ./*.tar.gz | sed 's#  \./#  #' >checksums.txt
)
bin="$HOME/.local/bin/kvm-eye"
sh < install.sh
[[ $("$bin") == nocv ]]
sh install.sh --version v1.2.3 --vision --dir "$HOME/.local/bin"
[[ $("$bin") == vision ]]
reject() {
  if sh install.sh "$@" > /dev/null 2>&1; then
    echo "Expected failure with arguments $*" >&2
    exit 1
  fi
  [[ $("$bin") == vision ]]
}
reject --version ../bad
reject --version v1.2.4
reject --dir relative
reject --unknown
printf 'corrupt' >> "$tmp/kvm-eye_1.2.3_linux_${arch}_nocv.tar.gz"
reject
cat "$tmp/checksums.txt" "$tmp/checksums.txt" > "$tmp/duplicate"
mv "$tmp/duplicate" "$tmp/checksums.txt"
reject --vision
[[ -z $(find "$HOME" -name '.kvm-eye.*' -print -quit) ]]
