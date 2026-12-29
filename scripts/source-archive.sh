#!/usr/bin/env bash
# Prepares what the source archive of a release has besides the files in Git, in a folder that GoReleaser adds to it:
# the source of every dependency, so that ur can still be built when one of them has vanished, and the version, which
# Go can't find out without Git. The first argument is the version, without a "v".
set -euo pipefail

version="${1:?"Say which version the archive is for, such as 1.2.3."}"

cd "$(dirname "${BASH_SOURCE[0]}")/.."

# Go ignores folders that start with a dot, so none of this becomes part of the programs in the release.
folder=.source
rm -rf "$folder"
mkdir -p "$folder/cmd/ur"

# Go only builds from a folder called vendor that is beside go.mod, which is where this one is in the archive.
go mod vendor -o "$folder/vendor"

cat >"$folder/cmd/ur/archive_version.go" <<GO
package main

import "cmp"

// This file is only in the source archive of a release, and not in Git. Without it, ur
// couldn't say which version it is. Setting main.version with -ldflags still works.
func init() { version = cmp.Or(version, "$version") }
GO
