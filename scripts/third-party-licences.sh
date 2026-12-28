#!/usr/bin/env bash
# Prints the licences of everything that is built into ur, for the files of a release. Most of these licences ask
# for that. Those of URnetwork's modules also ask to say where the source code is, so there is a link for each module.
set -euo pipefail

cd "$(dirname "${BASH_SOURCE[0]}")/.."

# Prints the licence and notice files in some folders of a module, and fails if there are none. The first folder is
# the module itself. Code and data can have such names too, such as license_data.json in URnetwork's SDK.
print_licences() {
  local root=$1 files file
  files="$(find -L "$@" -maxdepth 1 -type f \( -iname 'licen[cs]e*' -o -iname 'copying*' -o -iname 'notice*' \
    -o -iname 'patents*' \) ! -name '*.go' ! -name '*.json*' ! -name '*.y*ml' | LC_ALL=C sort -u)"
  if [[ -z $files ]]; then
    echo "There is no licence in $root." >&2
    return 1
  fi
  while IFS= read -r file; do
    printf '\n--- %s\n\n' "${file#"$root/"}"
    cat "$file"
  done <<<"$files"
}

# Lists the folder of every package that is built into ur, after its module. Every system has some of its own.
list_packages() {
  local system
  for system in darwin linux windows; do
    GOOS=$system CGO_ENABLED=0 go list -deps -f \
      '{{with .Module}}{{if not .Main}}{{.Path}}{{"\t"}}{{.Version}}{{"\t"}}{{.Dir}}{{"\t"}}{{$.Dir}}{{end}}{{end}}' \
      ./cmd/ur || return 1
  done | sed '/^$/d'
}

# Code that a module copied from somebody else has its licence beside it, so the folders between a package and its
# module count too.
folders="$(list_packages | while IFS=$'\t' read -r path version root folder; do
  while [[ $folder == "$root"/* ]]; do
    printf '%s\t%s\t%s\t%s\n' "$path" "$version" "$root" "$folder"
    folder=${folder%/*}
  done
  printf '%s\t%s\t%s\t%s\n' "$path" "$version" "$root" "$root"
done | LC_ALL=C sort -u)"

divider="================================================================================"

echo "ur contains the Go standard library and the modules below. These are their licences."
printf '\n%s\n\n%s\n' "$divider" "Go: https://go.dev"
print_licences "$(go env GOROOT)"

module="" module_folders=()
while IFS=$'\t' read -r path version root folder; do
  # The module itself comes before the folders in it.
  if [[ $folder == "$root" ]]; then
    if [[ -n $module ]]; then print_licences "${module_folders[@]}"; fi
    module=$path module_folders=()
    printf '\n%s\n\n%s %s: %s\n' "$divider" "$path" "$version" "https://pkg.go.dev/$path@$version"
  fi
  module_folders+=("$folder")
done <<<"$folders"
print_licences "${module_folders[@]}"
