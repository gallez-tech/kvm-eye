#!/bin/sh
# Install optional offline English Tesseract.js assets for the service user.
set -eu
umask 077
dest=${XDG_DATA_HOME:-"$HOME/.local/share"}/kvm-eye/ocr
mkdir -p "$dest"
tmp=$(mktemp -d "$dest/.install.XXXXXXXX")
trap 'rm -rf "$tmp"' EXIT
cd "$tmp"
fetch() {
  curl -fsSL --proto '=https' --proto-redir '=https' "https://registry.npmjs.org/$1" -o pkg.tgz
  printf '%s  pkg.tgz\n' "$2" | sha256sum -c -
}
fetch tesseract.js/-/tesseract.js-6.0.1.tgz 4a208f2560a527ea9fc339ba2fdf125c13bca6638c194a149379601a1418d0ed
tar -xOf pkg.tgz package/dist/tesseract.min.js > tesseract.min.js
tar -xOf pkg.tgz package/dist/worker.min.js > worker.min.js
fetch tesseract.js-core/-/tesseract.js-core-6.1.2.tgz 1b5863e7d912de9fc639222a38ede7876b2344565f8ad8d9527b242b0d793e24
tar -xOf pkg.tgz package/tesseract-core-lstm.wasm.js > tesseract-core-lstm.wasm.js
fetch @tesseract.js-data/eng/-/eng-1.0.0.tgz c9bddf2e2f0a214ac7918f3f4a3caf45e09ce8674fe26662ae7787ac8927f7bb
tar -xOf pkg.tgz package/4.0.0_best_int/eng.traineddata.gz > eng.traineddata.gz
mv ./*.js eng.traineddata.gz "$dest/"
echo "Browser OCR installed in $dest"
