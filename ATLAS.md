# ATLAS — ur

Last updated: 2026-12-28

## Where to Look

| I want to...                                           | Open                             | Why                                                                                                |
| ------------------------------------------------------ | -------------------------------- | -------------------------------------------------------------------------------------------------- |
| Add a command, or see all of them                      | `internal/cli/root.go`           | Registers every command. Each one is in the file with its name                                     |
| Change what an error says, or its advice               | `internal/cli/errors.go`         | Turns every error into sentences, and adds what to do next                                         |
| Change how tables, cards, JSON, sizes or dates print   | `internal/cli/output.go`         | All commands share these helpers                                                                   |
| Change a prompt                                        | `internal/cli/prompt.go`         | The `Prompter` interface, and how it is drawn with huh                                             |
| Change signing in or out                               | `internal/cli/login.go`          | Auth codes and API keys. `internal/credentials/store.go` saves the result                          |
| Change what Ctrl-C or a closed pipe does               | `internal/cli/signals.go`        | How a command is cancelled. `internal/cli/closed_pipe.go` is for a reader that has gone            |
| Change what `ur version` says                          | `internal/cli/version.go`        | What GoReleaser set, or what Go recorded. `ur --version` says the same                             |
| Change when a sign-in is renewed                       | `internal/cli/app.go`            | `clientFor` renews it. `internal/credentials/token.go` says when it is due                         |
| Call another API route                                 | `internal/api/client.go`         | `do` has the retries and the check for refusals. The routes are in the files beside it, by subject |
| Give the tests an API route or a failure               | `internal/api/apitest/server.go` | The stand-in that the command tests talk to                                                        |
| Change how a typed place is understood                 | `internal/location/location.go`  | Fuzzy search, and what is ambiguous. `names.go` beside it has common names and state codes         |
| Change `--locations`, or the Free plan's one place     | `internal/cli/locations.go`      | `choosePlaces` and `allowsSeveralPlaces`, for `ur mux` and `ur check`                              |
| Change how hosted proxies are made, listed or removed  | `internal/cli/proxy.go`          | All of `ur proxy`                                                                                  |
| Change a proxy's name, stored place or URLs            | `internal/proxy/proxy.go`        | Reads and writes the note that holds the place, and completes the URLs                             |
| Change how pages are requested                         | `internal/fetch/fetch.go`        | Redirects, time limits, `User-Agent` and certificate errors                                        |
| Change where a fetched page is saved or shown          | `internal/cli/page_output.go`    | Files, pipes, links and terminals behind `--out`                                                   |
| Change what counts as working in `ur check`            | `internal/check/report.go`       | Sums the tries up. `internal/check/check.go` makes them                                            |
| Change whose turn it is in `ur mux`                    | `internal/mux/rotation.go`       | The places, and which of them are in use                                                           |
| Change the proxy on localhost                          | `internal/mux/socks.go`          | SOCKS 5 with UDP. `internal/mux/http.go` is the one for HTTP                                       |
| Change the live display of `ur mux`                    | `internal/cli/mux_screen.go`     | The Bubble Tea model. It draws a `muxSnapshot`                                                     |
| Change what `n` does, or what happens to a lost device | `internal/cli/mux_session.go`    | Renews places, connects again and watches the device                                               |
| Change the device that `ur` adds to the account        | `internal/cli/device_link.go`    | Adds and removes it for `fetch`, `check` and `mux`, and cleans up after a crash                    |
| Change how `ur` connects through the SDK               | `internal/exit/sdk.go`           | The only file for TCP and UDP that knows the SDK                                                   |
| Change when a place is ready, or gets new people       | `internal/exit/exit.go`          | `Status`, `Wait` and `Renew`                                                                       |
| Change pings                                           | `internal/exit/ping.go`          | Finds somebody who carries them. `internal/exit/sdk_ping.go` sends them                            |
| Change how UDP is carried                              | `internal/exit/udp.go`           | One flow for each server                                                                           |
| Allow or refuse an address or a port                   | `internal/websites/host.go`      | Local addresses and port 25, for everything in `ur`                                                |
| Show something else about a device                     | `internal/fleet/fleet.go`        | What is known about it. Then `internal/cli/device_card.go` and `internal/cli/devices_json.go`      |
| Change weeks or wallets in `ur earnings`               | `internal/earnings/weeks.go`     | Puts the weeks together. `wallets.go` is beside it, and `internal/cli/earnings.go` prints          |
| Clean text that a stranger wrote                       | `internal/text/text.go`          | `Printable`, `EscapeInJSON` and `NewTerminalWriter`                                                |
| Keep another file, or take a lock                      | `internal/settings/settings.go`  | The settings folder. `internal/atomicfile/atomicfile.go` replaces files                            |
| Test a command from start to end                       | `internal/cli/cli_test.go`       | The `fixture`. `internal/cli/linked_fixture_test.go` adds a connection to URnetwork                |
| Change what CI checks                                  | `.github/workflows/ci.yml`       | The linters and the modules. `test.yml` beside it has the tests, for CI and for releases           |
| Change a release, or what is in its files              | `.github/workflows/release.yml`  | Builds, tries out, signs and publishes the files. `.goreleaser.yaml` says what they are            |
| Know what URnetwork's API and SDK really do            | `AGENTS.md`                      | What was measured or read in their source, and the conventions                                     |
| See what is left to do                                 | `TODO.md`                        | The open questions                                                                                 |

## Entry Points

| File                     | Role                 | Starts                                                                                 |
| ------------------------ | -------------------- | -------------------------------------------------------------------------------------- |
| `cmd/ur/main.go`         | CLI                  | `cli.NewApp`, then `App.Run` with the arguments                                        |
| `internal/cli/app.go`    | CLI                  | The command tree, the signals that end it, and the exit code (0, 1 or 130)             |
| `internal/cli/mux.go`    | Long-running command | `runMux`: the listeners, the session, its two watchers and the display                 |
| `internal/mux/server.go` | Local server         | `Server.Serve`: SOCKS (from port 6800) or HTTP (from port 6880), on this computer only |
| `.trunk/trunk.yaml`      | Git hooks            | Formatting before a commit, and the linters before a push                              |
| `.github/workflows/`     | CI                   | `ci.yml` for a pull request and for `main`, and `release.yml` for a tag with a version |

## Module Map

| Directory                        | One-line purpose                                          | Key files                                                                                |
| -------------------------------- | --------------------------------------------------------- | ---------------------------------------------------------------------------------------- |
| `cmd/ur/`                        | The program                                               | `main.go`                                                                                |
| `internal/cli/`                  | Commands, and everything that people read                 | `app.go`, `root.go`, `errors.go`, `output.go`, `device_link.go`, `mux_session.go`        |
| `internal/api/`                  | Client for URnetwork's API                                | `client.go`, `errors.go`, `list.go`, `proxies.go`, `devices.go`, `sharing.go`            |
| `internal/api/apitest/`          | Stand-in for the API, for tests                           | `server.go`, `places.go`                                                                 |
| `internal/settings/`             | The settings folder and its locks                         | `settings.go`                                                                            |
| `internal/credentials/`          | The saved sign-in                                         | `store.go`, `token.go`                                                                   |
| `internal/atomicfile/`           | Files that are replaced whole or not at all               | `atomicfile.go`, `in_use_windows.go`                                                     |
| `internal/location/`             | From typed words to one place                             | `location.go`, `names.go`, `testdata/`                                                   |
| `internal/proxy/`                | Hosted proxies, as people see them                        | `proxy.go`                                                                               |
| `internal/websites/`             | Which addresses are allowed, and what failures are called | `host.go`, `websites.go`                                                                 |
| `internal/websites/websitetest/` | Stand-in for websites, for tests                          | `network.go`, `dial.go`                                                                  |
| `internal/exit/`                 | Connections and pings through people on URnetwork         | `exit.go`, `sdk.go`, `ping.go`, `sdk_ping.go`, `udp.go`                                  |
| `internal/exit/exittest/`        | Stand-in for the SDK, for tests                           | `exittest.go`, `ping.go`                                                                 |
| `internal/socks5/`               | The messages of SOCKS 5                                   | `socks5.go`                                                                              |
| `internal/fetch/`                | Gets web pages                                            | `fetch.go`, `address.go`                                                                 |
| `internal/check/`                | Tries a page, a port or a ping several times              | `check.go`, `target.go`, `report.go`, `ping.go`, `dialer.go`                             |
| `internal/mux/`                  | The proxy on localhost                                    | `rotation.go`, `server.go`, `socks.go`, `http.go`, `monitor.go`, `relay.go`, `listen.go` |
| `internal/fleet/`                | The account's devices, from three API routes              | `fleet.go`                                                                               |
| `internal/earnings/`             | Weeks and wallets                                         | `weeks.go`, `wallets.go`, `devices.go`                                                   |
| `internal/text/`                 | Comparing names, and cleaning text                        | `text.go`                                                                                |
| `internal/mum/`                  | Never you mind                                            | `screen.go`, `show.go`, `draw.go`, `words.go`                                            |
| `_context/`                      | Other people's code to read, as git submodules            | `README.md`                                                                              |
| `.trunk/`                        | Linters, formatters and git hooks                         | `trunk.yaml`, `configs/`                                                                 |
| `.github/`                       | CI, releases, reviews and Dependabot                      | `workflows/`, `dependabot.yml`                                                           |
| `scripts/`                       | What the workflows run                                    | `third-party-licences.sh`, `source-archive.sh`                                           |

## Key Symbols

(The 30 to know first. Chosen by hand, not a full index.)

| Symbol                    | File:line-range                          | Kind      |
| ------------------------- | ---------------------------------------- | --------- |
| `App`                     | `internal/cli/app.go:39-68`              | struct    |
| `App.Run`                 | `internal/cli/app.go:100-128`            | method    |
| `App.clientFor`           | `internal/cli/app.go:200-222`            | method    |
| `App.rootCommand`         | `internal/cli/root.go:11-39`             | method    |
| `App.explain`             | `internal/cli/errors.go:36-56`           | method    |
| `App.choosePlaces`        | `internal/cli/locations.go:223-247`      | method    |
| `Prompter`                | `internal/cli/prompt.go:28-37`           | interface |
| `deviceKeeper`            | `internal/cli/device_link.go:53-62`      | struct    |
| `muxSession`              | `internal/cli/mux_session.go:35-55`      | struct    |
| `api.Client`              | `internal/api/client.go:51-59`           | struct    |
| `api.Client.do`           | `internal/api/client.go:135-185`         | method    |
| `api.Location`            | `internal/api/locations.go:19-35`        | struct    |
| `api.RefusalError`        | `internal/api/errors.go:17-24`           | struct    |
| `api.UnknownOutcomeError` | `internal/api/errors.go:57-59`           | struct    |
| `apitest.Server`          | `internal/api/apitest/server.go:113-135` | struct    |
| `credentials.Store`       | `internal/credentials/store.go:31-34`    | struct    |
| `credentials.Token`       | `internal/credentials/token.go:25-34`    | struct    |
| `location.Resolve`        | `internal/location/location.go:128-165`  | function  |
| `proxy.Proxy`             | `internal/proxy/proxy.go:40-57`          | struct    |
| `fleet.Device`            | `internal/fleet/fleet.go:17-35`          | struct    |
| `earnings.Week`           | `internal/earnings/weeks.go:31-43`       | struct    |
| `websites.Dialer`         | `internal/websites/websites.go:14-16`    | interface |
| `websites.CheckAddress`   | `internal/websites/websites.go:45-61`    | function  |
| `exit.Exit`               | `internal/exit/exit.go:112-124`          | struct    |
| `exit.Network`            | `internal/exit/exit.go:72-81`            | interface |
| `exit.OpenNetwork`        | `internal/exit/sdk.go:59-73`             | function  |
| `fetch.Client`            | `internal/fetch/fetch.go:42-45`          | struct    |
| `check.Report`            | `internal/check/report.go:29-37`         | struct    |
| `mux.Rotation`            | `internal/mux/rotation.go:71-82`         | struct    |
| `text.Printable`          | `internal/text/text.go:110-121`          | function  |

## Integration Points

| System                                   | Config key                                                          | Path                                                   |
| ---------------------------------------- | ------------------------------------------------------------------- | ------------------------------------------------------ |
| URnetwork's API                          | `UR_API_URL`, or `DefaultBaseURL`                                   | `internal/api/client.go`                               |
| URnetwork sign-in                        | `UR_TOKEN`, or `credentials.json` in the settings folder            | `internal/cli/app.go`, `internal/credentials/store.go` |
| URnetwork's servers for devices          | None. The address comes from `UR_API_URL`, with `connect` for `api` | `internal/exit/sdk.go`                                 |
| URnetwork's lower layer, for pings       | The same                                                            | `internal/exit/sdk_ping.go`                            |
| URnetwork's own rule for local addresses | None                                                                | `internal/websites/host.go`                            |
| A proxy in front of the API              | `HTTPS_PROXY`, which Go's `net/http` reads                          | `internal/api/client.go`                               |
| Settings folder                          | `XDG_CONFIG_HOME`, or `%AppData%` on Windows                        | `internal/settings/settings.go`                        |
| Programs that use `ur mux`               | `--port` and `--http`                                               | `internal/cli/mux.go`, `internal/mux/listen.go`        |
| Go toolchain                             | `go` under `[tools]`                                                | `mise.toml`                                            |

## Conventions & Gotchas

- `AGENTS.md` has the conventions, and the traps in URnetwork's API and SDK. This list only has what it leaves out.
- "Proxy" means two things: `internal/proxy` is about proxies that URnetwork hosts, and `internal/mux` is the one on this computer. They share no code.
- Five types are called `Device`: `api.Device` (what the API lists), `fleet.Device` (that and how its sharing goes), `exit.Device` (a connection to one place), and the stand-ins in `apitest` and `exittest`.
- A nil `*api.Location` isn't a mistake. It means the best available (`internal/cli/locations.go:222`).
- `sdkDevice.DialContext` is safe despite its name, because it calls the SDK's `DialTunnelOnlyContext` (`internal/exit/sdk.go:210`).
- `internal/fetch` and `internal/mux` don't import `internal/exit`. They take any `websites.Dialer`, and `mux` finds out by a type assertion whether it carries UDP (`internal/mux/socks.go:236`).
- Three refusals are only recognised by URnetwork's words: `saysDeviceIsGone` (`internal/cli/device_link.go:38`), `saysAgentKey` (`internal/cli/login.go:22`) and `notSharing` (`internal/api/sharing.go:206`). If URnetwork changes them, they become ordinary errors.
- `ur devices` and `ur earnings` take their words for how sharing goes from `sharingStates` in `internal/cli/device_card.go:94`, for people and for the JSON. So a change there shows in both commands.
- In `apitest`, proxies and devices have the same routes, so a `Fault` for `PathCreateProxy` also hits `PathCreateDevice` (`internal/api/apitest/server.go:44`).
- `internal/location/testdata/` has answers that the real API gave. A few tests about file permissions only run on Unix (`umask_test.go`).
- Trunk's hooks only format and lint. The tests run in CI, and nowhere else by themselves.
- `.goreleaser.yaml` sets `version` in `cmd/ur/main.go` for the files of a release and of a rehearsal. The source archive sets it in a file that `scripts/source-archive.sh` adds. Every other build shows what Go recorded.
- The folders in `_context/` are empty until `git submodule update --init`. The build doesn't need them, because `go.mod` has the SDK.
- `go build ./cmd/ur` leaves `ur` in the root. Git ignores it, but the hash below counts it, so this file can look out of date when it isn't.

<!-- 📌-prefixed lines are manual notes, preserved across atlas updates -->
<!-- atlas-hash:4d4a818b20a1 -->
