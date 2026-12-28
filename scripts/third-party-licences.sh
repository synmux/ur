#!/usr/bin/env bash
# Prints the licences of everything that is built into ur, for the files of a release. Most of these licences ask
# for that. Those of URnetwork's modules also ask to say where the source code is, so there is a link for each module.
set -euo pipefail

cd "$(dirname "${BASH_SOURCE[0]}")/.."

# Prints the licence and notice files in a folder, and fails if there are none.
print_licences() {
  local folder=$1 found=false file
  while IFS= read -r file; do
    found=true
    printf '\n'
    cat "$file"
  done < <(find -L "$folder" -maxdepth 1 -type f \( -iname 'licen[cs]e' -o -iname 'licen[cs]e-*' -o -iname 'licen[cs]e.md' \
    -o -iname 'licen[cs]e.txt' -o -iname 'copying*' -o -iname 'notice*' -o -iname 'patents*' \) | LC_ALL=C sort)
  if [[ $found == false ]]; then
    echo "There is no licence in $folder." >&2
    return 1
  fi
}

# Every system has some modules of its own.
modules="$(
  for system in darwin linux windows; do
    GOOS=$system CGO_ENABLED=0 go list -deps -f \
      '{{with .Module}}{{if not .Main}}{{.Path}} {{.Version}} {{.Dir}}{{end}}{{end}}' ./cmd/ur
  done | LC_ALL=C sort -u | sed '/^$/d'
)"

echo "ur contains the Go standard library and the modules below. These are their licences."
printf '\n%s\n\n%s\n' "================================================================================" "Go: https://go.dev"
print_licences "$(go env GOROOT)"
while read -r path version folder; do
  printf '\n%s\n\n%s %s: %s\n' "================================================================================" \
    "$path" "$version" "https://pkg.go.dev/$path@$version"
  print_licences "$folder"
done <<<"$modules"
