#!/usr/bin/env bash
set -euo pipefail

# Test versioned installs from the exact checkout, including a private or
# unpublished commit. Resolve the project's Git URL locally without credentials.
module=$(go list -m)
ref=$(git rev-parse HEAD)
if [[ ${GITHUB_REF_TYPE:-} == tag ]]; then
  ref=$GITHUB_REF_NAME
fi
export GIT_CONFIG_COUNT=1 GIT_CONFIG_KEY_0="url.file://$PWD.insteadOf"
export GIT_CONFIG_VALUE_0="https://$module" GOPRIVATE="$module" GOWORK=off
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
cd "$tmp"
export GOBIN="$tmp/bin"

check_install() {
  local vision=$1 embedded
  shift
  go install "$@" "$module/cmd/kvm-eye@$ref"
  embedded=$(go version -m "$GOBIN/kvm-eye" | awk -v mod="$module" '$1 == "mod" && $2 == mod {print $3}')
  [[ $embedded == v* ]]
  if [[ ${GITHUB_REF_TYPE:-} == tag ]]; then
    [[ $embedded == "$ref" ]]
  fi
  "$GOBIN/kvm-eye" version | grep -Fx "kvm-eye ${embedded#v} (vision: $vision)"
  "$GOBIN/kvm-eye" --help > /dev/null
}

CGO_ENABLED=0 check_install false
CGO_ENABLED=1 check_install true "$@"
