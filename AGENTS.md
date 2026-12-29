# `ur` for AI Agents

`ur` is a URnetwork command line for everyday people. The other tools are too close to the wire, so plain language and safe defaults matter more here than exposing every option. `README.md` describes what it does.

## Scope

1. Hosted proxies: sign in, find a location, create, list, remove, and print HTTP and SOCKS URLs. **Done.**
2. Account stats: plan, data used and data left. **Done.**
3. `ur fetch`: get a page. It connects through URnetwork's SDK and not through a hosted proxy. **Done.**
4. `ur mux`: a SOCKS or HTTP proxy on localhost that takes turns between places, with a live display. It connects as `ur fetch` does. **Done.** It also does what `ur socks` was planned for.
5. `ur earnings`: what sharing a connection earned, and how the devices that share it are doing. It prints once. **Done.**
6. `ur devices`: everything about the devices that are signed in to the account, on a card for each. **Done.**
7. `ur check`: whether a website, a port or a ping works from each of some places, and how long it takes. It connects as `ur fetch` does. **Done.**

WireGuard and OpenVPN are out of scope. `TODO.md` has what is left to do.

## Layout

| Path                            | What it holds                                                                                                                                                                                    |
| ------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| `cmd/ur`                        | The entry point, and nothing else                                                                                                                                                                |
| `internal/cli`                  | Commands, prompts, output and error wording                                                                                                                                                      |
| `internal/api`                  | HTTP client for the few API routes that `ur` uses, with retries                                                                                                                                  |
| `internal/api/apitest`          | A stand-in for the API, for tests only                                                                                                                                                           |
| `internal/settings`             | The folder for `ur`'s files, and locks between several `ur`s                                                                                                                                     |
| `internal/credentials`          | The saved sign-in, and reading a token's expiry                                                                                                                                                  |
| `internal/atomicfile`           | Replaces a file in one step, or not at all, and removes what a crash left. `CommitOrCopy` is for a file that can't be replaced, such as one that is mounted in a container                       |
| `internal/location`             | Turns what a person types into one place                                                                                                                                                         |
| `internal/proxy`                | Names, locations and usable URLs for proxies                                                                                                                                                     |
| `internal/websites`             | What every connection to a website has in common: which addresses are refused, and what failures are called. Refuses local addresses and port 25 for everything in `ur`                          |
| `internal/websites/websitetest` | A stand-in for websites, as somebody reaches them through URnetwork, for tests only                                                                                                              |
| `internal/exit`                 | Connections through URnetwork's SDK, one `Exit` for each place, with TCP and UDP. Also pings. Only `sdk.go` and `sdk_ping.go` know the SDK, and `internal/websites` its rule for local addresses |
| `internal/exit/exittest`        | A stand-in for the SDK, for tests only                                                                                                                                                           |
| `internal/socks5`               | Reads and writes the messages of SOCKS 5                                                                                                                                                         |
| `internal/fleet`                | Joins what the API says in three places about the account's devices                                                                                                                              |
| `internal/earnings`             | Joins what the API says about weeks and wallets, and picks the devices that share a connection                                                                                                   |
| `internal/fetch`                | Gets pages through whatever connects it, which is an `Exit`                                                                                                                                      |
| `internal/check`                | Tries a page, a port or a ping several times, and sums the tries up                                                                                                                              |
| `internal/mux`                  | The proxy on localhost: whose turn it is, live connections and failures                                                                                                                          |
| `internal/text`                 | Comparing names, telling whether one can be seen, and cleaning untrusted text for the terminal                                                                                                   |
| `internal/mum`                  | Never you mind. It is hidden on purpose, so keep it out of the help, the completions and the README                                                                                              |
| `_context`                      | Other people's code, as reference. Don't import from it or lint it                                                                                                                               |
| `.github/workflows`             | CI, releases, and the reviews by Claude and DevSkim. `test.yml` has the tests, for CI and for releases                                                                                           |
| `.goreleaser.yaml`              | Which files a release consists of, and how they are built                                                                                                                                        |
| `scripts`                       | What the workflows run                                                                                                                                                                           |

`ATLAS.md` says which file to open for which job, and where the main types and functions are. It has line numbers, so bring it up to date after you move, add or remove something that it lists. `/turbocharge:atlas` does that too.

## Checks

```bash
go vet ./...
go test ./...
trunk check
```

`mise.toml` pins the Go version. Use `mise exec -- go` if `go` isn't that version. The workflows take it from `go.mod`, so change both.

`ci.yml` runs these too, with the tests on Linux, macOS and Windows and with `-race`. It also checks that `go.mod` is tidy, and looks for known vulnerabilities with `govulncheck`.

## Releases

A tag such as `v1.2.3` or `v1.2.3-foo` publishes a release (`.github/workflows/release.yml`). Only ever push one when syn has asked for that release. To try the workflow without a release, run it by hand, or change it in a pull request.

- The tags under `on` are GitHub's patterns, not regular expressions. The `build` job checks the rest, such as a number with a leading zero.
- `publish` is the only job that can write to the repository, and `sign` the only one that can sign for it. They run nothing but GitHub's own tools. Keep it like that: GoReleaser builds, but it never signs or publishes.
- `sign` attests where the archives and the `ur` in each of them come from, for `gh attestation verify`. It does that for a rehearsal too, so `--repo synmux/ur` alone also accepts a test build, and only `--source-ref refs/tags/v1.2.3` insists on a release. That is why a rehearsal for a tag isn't signed. Every attestation stays in a public log for ever. The archives of 1.0.0 have one, but the `ur` in them doesn't.
- The programs are built without C (`CGO_ENABLED=0`), which is why one Linux computer can build all six. A module that needs C would break that.
- `ur version` and `ur --version` say the same, without the "v" of the tag. For `v1.2.3`, GoReleaser sets `1.2.3`. In a rehearsal it sets `0.0.0-ci-` and the first 12 characters of the commit, which in a pull request is GitHub's merge of the branch into `main`. A build from the source archive shows the same as the files beside it. Any other build shows what Go recorded: the tag or the commit after `go install` and `go build`, and nothing after `go run ./cmd/ur`, which `ur` shows as `unknown (built from source)`.
- `ur_source_with_dependencies.tar.gz` is what Git has, apart from the link `CLAUDE.md` (`.gitattributes` says why), with three things from `scripts/source-archive.sh` and `scripts/third-party-licences.sh`: `vendor/`, `third-party-licences.txt`, and `cmd/ur/archive_version.go`, which sets the version, because Go can't find it out without Git. The `try` job builds it without a network and without a module cache, so keep both out of that step. Don't commit `vendor/`: it is 95 MB, and Go would build from it without saying so. If you have one, `third-party-licences.sh` fails, and GoReleaser with it.
- The README names the files, so renaming them breaks its instructions.
- `scripts/third-party-licences.sh` collects the licences of all modules for the files. It fails if a module has none.
- Dependabot updates the actions, but not the versions of GoReleaser and `govulncheck`, which are in the workflows.

## Conventions

- UK English in text, comments and names. No single-letter names.
- Results go to stdout. Prompts, progress and errors go to stderr. A secret is only printed by a command that was asked for it, so `proxy list` never shows a URL.
- Error text starts in lower case. `internal/cli/errors.go` turns it into a sentence and adds what to do next.
- The exit codes, the flags and the JSON are promises from 1.0.0 on. The codes are 0, 1 for a failure, 130 for a cancelled command, and 141 when the program that reads the output has gone. A list in JSON is inside an object, so that something can be added beside it, and times are UTC in whole seconds.
- `Run` prints every error, and fang none (`catchErrors`), because fang first asks the terminal for its background colour, and some never answer.
- Text that comes from the API goes through `text.Printable` before it reaches a terminal, because other apps can write it. A fetched page goes through `text.NewTerminalWriter`, but only when it goes to a terminal, including one that `--out` names, such as `/dev/tty`. A pipe or a file gets the exact bytes.
- Prompts go through the `Prompter` interface. Tests answer them from a script. After changing `prompt.go`, `mux_screen.go` or `internal/mum`, try them in a real terminal, because the tests don't cover how huh and Bubble Tea draw.
- Every command that prompts must also work without a terminal, either from its arguments or by failing with what to add.
- `ur` must run under any file name. URnetwork has announced its own command line tool called `ur` (<https://ur.io/cli>, not launched in December 2026), and the README tells people who want both to rename this one. So nothing may depend on what the file is called. Only the scripts from `ur completion` do, and the README says so.

## About the API

The specification is at <https://ur.io/openapi.yml>. These points are easy to get wrong:

- A refusal is an HTTP 200 with an `error` object, or an `error` that is a text, which `api.Client` checks for on every call. An answer without the list that it should have is an error, and a list that is `null` is empty (`internal/api/list.go`). Other failures are plain text, with two exceptions: those about an idempotency key are JSON with `error` and `code` strings, and those of `/sn/ledger/account` are problem details (RFC 9457) with `title` and `detail`.
- `/network/auth-client` creates a proxy or a device. Send an `Idempotency-Key`, and the same one on every retry, or a lost answer leaves a second one behind. A 409 with `idempotency_in_progress` means that the first request still runs, so `api.Client` waits and doesn't count it as a try. `/network/remove-client` takes no key, but removing the same proxy or device again succeeds for about two days, so it is safe to retry.
- Hosted proxies are part of URnetwork's Pro plan since 26 December 2026 (<https://ur.io/docs/hosted-proxies#limits>). Older Free accounts keep one until 25 January 2027. A device doesn't need Pro, so `ur proxy create` points Free users to `ur mux`.
- `/network/proxies` doesn't return a proxy's location or exit class, except in `exit` for a proxy that has an exit of its own. `ur` stores `ur: <place>` or `ur residential: <place>` as the proxy's `principal` when it creates one. URnetwork gives that no meaning, never changes it, and shows it only inside the account. It allows 256 bytes there. `description` holds 256 characters, and more than that is a 500.
- `device_spec` can't be empty, so `ur` always sends `ur`. Don't keep anything there, because URnetwork overwrites it with `resident proxy` when a proxy is first used.
- `https_proxy_url` usually has the token in its host name, so the DNS lookup and the start of the TLS connection show it to the user's own network. `ur` prints it anyway, because many programs can't send a user name to an HTTPS proxy, which is the other way to give the token. `https_require_auth` only changes the URL that the API returns, so `ur` doesn't need it. `socks_proxy_url` never has the token, and is empty when the plan leaves SOCKS out. `internal/proxy` adds what is missing.
- `net/http` resends a request that has an `Idempotency-Key` by itself when a reused connection breaks, and reports only the last answer. `api.Client` counts the sends, so that it can still say when a change may have been made.
- `proxy_config.exit_class` makes a proxy residential only, and `residential` is its only value. It needs UR Pro, can't be changed afterwards, and has no fallback: a location without a residential exit is a refusal, and a proxy that loses its last one stops working. The location lists don't say which places have one.
- Location search is fuzzy, unsorted, and returns the surroundings of each match. `match_distance` is missing for an exact match and for the places inside one. A leading "the" can stop it from finding anything. A few cities have `(geoname N)` at the end of their name, which nobody would type. `location.WithoutNumber` takes it away.
- `/subscription/balance` covers only the data that the account holds now. Used is the start balance less the balance and the open transfers, and never below 0, as in URnetwork's own apps (`UsedBalanceByteCount` in its SDK). No route has a history of data used: `/account/usage` is only about agent keys, and `/transfer/stats` is data provided to others.
- Free data is renewed every day at 00:00 UTC, on Pro too, and a plan's data once per cycle. The old data stays usable for a while after that (an hour for free data, a day for a plan's). `active_transfer_balances` lists it, but the totals leave it out, so the list can add up to more. An entry has `pro` for a plan's data and `paid` for data that brought in money, but nothing tells the free kinds apart.
- Best available always means the United States for a hosted proxy. A device, such as `ur mux` or one of URnetwork's apps, gets the caller's own country first and the United States only when nobody is there.
- A proxy's exit address is indeterminate. It can change between two connections, and it can come back: in a small test, each of three proxies used two addresses over six websites. The API never says which. A proxy made with `proxy_config.unique_exit` (UR Pro) keeps one address, and `ur` doesn't use that.
- URnetwork's security policy treats a connection to a private or loopback address as an attack on the person who shares their connection, and can report the account for it. `internal/websites` refuses such addresses, and names such as `localhost` and `printer.local`, before anything is sent, so after a redirect too. For an IP address, it asks URnetwork's own rule (`connect.ProviderDialControl`), so a new version of the SDK brings a new list. That takes some microseconds, because it reads this computer's addresses each time. It reads names as URnetwork does before a lookup (`idna.MapForLookup`), because `printer。local` is `printer.local` there. `OneWordError` (a name without a dot) and `ReservedAddressError` are kinds of `LocalHostError` with their own advice. It doesn't notice a public name that points to a local address, because looking it up would tell the user's own network what they fetch. `internal/exit` asks it (`websites.CheckAddress`) for every TCP connection and every server for UDP. Don't test any of these on the live service.
- Port 25 is worse. The first attempt gets the account a warning, and another one in the next 30 days suspends it. `internal/websites` refuses it, so don't work around that. Nothing else would stop it: the SDK sends TCP to port 25 out by the computer's own connection (`sendSmtpLocal`). The people who share their connection also drop most ports below 1024 (not 53 over UDP, 80, 443, 465, 587, 853, 993 and 995) and BitTorrent's usual ones.
- The SOCKS proxy takes the token as the user name, over a connection that isn't encrypted, and only for plans that include it. `ur` only prints its URL.
- An account can make 5 proxies a minute, or 20 with Pro. After that, the refusal has `retry_after_seconds`.
- `net/http` needs a website's name as computers write it. With `MÜNCHEN.de`, it doesn't recognise its own connection over HTTP/2 and opens new ones without an end, so `internal/fetch` changes the name first (`withASCIIHost`).
- Websites see `fetch/1.0` as the `User-Agent` of `ur fetch`. Wikipedia refuses Go's default, and naming `ur` would mark every visitor as a URnetwork user.
- An older `ur fetch` and an older `ur mux` made hosted proxies with `ur fetch: <place>`, `ur fetch residential: <place>` or `ur mux: <place>` as the `principal`. Nothing looks for those any more, so URnetwork retires them after 30 days.
- `/network/auth-client` without a `proxy_config` adds a device instead of a proxy. With `source_client_id`, it adds a part of that device: the part connects by itself, but it isn't in the list of devices, and `/network/remove-client` for the device removes it too. URnetwork can refuse a new device when the account already has as many connected ones as its plan allows, which is 2 on the Free plan. That is in the server's source and in the specification, which also has a limit of 100 devices for each account, and nobody has seen either. A device that was disconnected for it has `client_limit` as its reason.
- `plan_label` is the plan's name for people: `Free`, `Pro` or `Pro (Founder)`. The `plan` fields say `supporter` for both kinds of Pro. The account's proxy limit isn't in the answer.
- URnetwork retires a proxy that nobody uses for 30 days, although the specification says that a URL works until the proxy is removed.
- Providers earn SN25α, not dollars. URnetwork stopped paying USDC in November 2026, so every `payout` field in dollars and `unpaid_bytes_provided` are always 0, and `/account/payout-wallet` refuses. No route has a price for SN25α. Amounts are in rao, a billionth of one, as strings of digits.
- An epoch lasts about 7 days and ends on a Friday evening (UTC). Data is counted in blocks from Sunday 00:00 UTC, and a block belongs to the epoch in which it ends. So from Sunday to Friday, `/account/epochs` has two weeks that aren't settled: `current_epoch`, which hardly grows any more, and `current_block`, which belongs to the next epoch. From Friday to Sunday, `current_block` is part of `current_epoch`. An epoch that has ended but isn't settled is in neither list, and `internal/earnings` adds it. The first epochs have no `amount_rao`.
- What can be claimed is `cumulative` less `claimed` in `/sn/ledger/account`, which is about a wallet, not an account. `/sn/wallet` lists the wallets that are connected now, often the same one several times, and only those with a `consent_scope` are paid, until their `through_epoch`. One that has run out stays in the list. An epoch's `amount_rao` is what the account earned with any wallet, so the epochs can add up to more than the wallets have received. Wallet addresses are private, so `ur` never prints them.
- An agent key is an API key with limits. It may add and remove devices and proxies, and gets a 403 from nearly every other route, `/subscription/balance` and `/network/clients` included. So `ur` can't see its plan, and allows several places.
- `/stats/providers` takes several seconds and can be up to 6 hours old when URnetwork is busy (`created_time`). Its data is in GiB, for whole hours up to one or two hours ago. `/network/provider-status` looks at 32 devices at most. Its `reason_code` `withheld` covers three checks, and nothing says which one failed. According to the server's source (December 2026), a risky address (a VPN, or one registered in another country) and a quarantined certificate stop a device from being offered at all. An address that isn't recognised as a home connection only keeps it out of the quality list and out of residential-only proxies. That one is very common, so don't call the device blocked.
- A device that shares keeps one connection for IPv4 and one for IPv6, if it has both. Its `uptime_last_24h` is the sum over its connections, so it can be 48 hours, and `api.SharingDays` stops at 24. One connection from an address that fails a check is enough for `withheld`.
- `/network/clients` has the devices that are signed in, without the hosted proxies. Its `connections` are only those that are open now, and `auth_time` is when a device last connected or signed in, to the hour. So nothing says when a device went offline. `provide_mode` is 3 for a device that shares with everyone, and missing for any other. `device_spec` is what the app says, and URnetwork's own program for sharing says nothing.
- URnetwork's server drops a device that hasn't connected for 30 days from the list, and its app has to sign in again. That is in its source (`TopLevelClientIdleExpiration`), not in the specification, and it has changed before, so `ur` says "about 30 days".
- A reliability is added up over the connections too, so it can be 2, and `ur devices` stops at 100%. `connected_events_last_24h` leaves out connections that have closed, so it isn't a history.
- `/network/provider-status` without `format=compact` has the English texts. It takes some minutes to notice a device that was just switched on, so `ur` says `switched on` until then. `has_value` false means that a score isn't measured, although its `value` is 0. A device that is `withheld` has no weights and tiers. A tier above its maximum, or a weight that doesn't pass, means that people get the device only when the others run out. `?client_id=` asks for one device that the 32 leave out. It refuses with `Provider client not found in this network.` for one that doesn't share at all. A device that shares only with the account's own devices has a status, `network_only`, although `/network/clients` gives it no `provide_mode`, so without a status `ur` says "not with everyone" and not "no".
- `search_interest_last_24h` in `/stats/providers` and `appearances` in `/network/provider-status` count the same thing: how often URnetwork offered the device to somebody.
- Nothing links a sign-in in `/network/sessions` to a device. `/network/peers` knows only the last 5 minutes. `/stats/provider-last-n` has the IDs of other people's devices, so `ur` doesn't use it.
- There is no live stream of statistics, and byte counts in real time exist only inside the program that shares the connection. For the last 24 hours, `/stats/providers-overview-last-n` gives new figures about once a minute. For 3, 7 and 30 days it answered with a 503 or not at all on 2026-12-27, and so did `/stats/providers-overview-last-90`. That is why `ur earnings` has no chart and no live view.
- Sign-in tokens last 30 days and can be renewed. API keys start with `urn_`, don't expire and can't be renewed.

`UR_API_URL` points `ur` at another server. It must use HTTPS unless it is on this machine. `ur mux`, `ur fetch` and `ur check` also need a name whose first part is `api` or ends in `-api`, such as `api.example.com`, because the server for devices has `connect` there.

## About URnetwork's SDK, `ur mux`, `ur fetch` and `ur check`

`internal/api` doesn't use the SDK's client for the API (`sdk.Api`), although it has most of the same routes. That was compared route by route in December 2026:

- Most of its calls take a callback, and end with the client instead of with the caller's context.
- It returns a refusal as data that every caller has to look at, and doesn't notice that an answer lacks something.
- It only says that a change may have been made for the calls that have an idempotency key, which `/network/remove-client` doesn't.
- It ignores `HTTPS_PROXY`, and refuses an answer over 2 MiB, which an account with many proxies could get.
- It has no call for `/stats/providers`, `/network/proxies` or one device in `/network/provider-status`.
- One thing is better there: on a network that blocks URnetwork, it can find another way to the API. `ur` can't, so there even `ur mux` fails at its first request.

A running `ur mux`, `ur fetch` or `ur check` has one device on the account, called `ur mux`, `ur mux 2` and so on, with a part for each place (`internal/cli/device_link.go`). Each part is an SDK device (`sdk.DeviceLocal`) in the same process, and `ur check --ping` adds another part for each place, which only carries pings (`internal/exit/sdk_ping.go`). `ur fetch` and `ur check` add a device every time and remove it again. The server's source has no limit on how often that can happen: the one for proxies doesn't cover devices, and the one for removals only covers removing many at once. These points come from tests on a real account in December 2026 and from the SDK's source:

- Never use the SDK's `DialContext`, because it can go out by the computer's own connection. `DialTunnelOnlyContext` can't, and it looks up names at the other end.
- The SDK waits without a limit for its connections to end. `ur` gives it 5 seconds (`longestGoodbye`).
- The SDK logs to stderr, partly through flags of `glog`. `silenceLogs` stops all of it, because it would end up in the middle of the display.
- A place is ready after 5 to 8 seconds, and has new addresses 3 to 10 seconds after `n`. A page takes one or two seconds after that, so a whole `ur fetch` took 7 to 9 in the tests.
- An open connection still worked after 100 seconds of silence. In the source, the program of the person who shares ends one after 5 minutes (`TcpBufferSettings.IdleTimeout`).
- `RemoveConnectedProvider` drops a person and never uses them again, until `Reconnect` forgets that. Without the second one, a place with few people would run out of them. It works for people who have left already, too. They can come back, so `Exit` remembers everybody since the last renewal. An address can come back all the same: that happened in 1 of 12 renewals, in Iceland. Several people behind one address would explain it, and the SDK doesn't tell addresses.
- Nothing says that a device was removed from the account. Its connections only time out. So `ur mux` asks for the account's devices when there are failures, at most every 30 seconds.
- A closed port looks like a website that doesn't answer: both are a timeout after 30 seconds.
- The list of places and the websites can disagree about where an address is. Cloudflare took most of Iceland's for German ones, and 2 of 4 from France.
- With `ResidentialOnly` in its performance profile, a part only uses home and mobile connections, and never falls back. It needs Pro. `GetExitFilterStatus` says why nobody comes. It can say that a place has no such connection while the SDK still tries the people whom it knows, so `Exit` waits for 10 seconds before it believes that.
- One place on the Free plan is `ur`'s own rule. The plan is for 2 devices at a time, and URnetwork doesn't count the parts, because they don't share a connection.
- Open the parts of one `Network` one after the other. Two at once can end in "device auth startup was superseded".
- How long an answer takes stays within about 10% for as long as one person carries the connections, and the next person can take 2 to 5 times as long (192 requests from 8 countries). The first request to a website takes 0.5 to 4 seconds more, for the lookup. Through `ur mux`, about 6 of 250 connections broke during the TLS handshake, over SOCKS and HTTP alike, and none of 6,000 did with the stand-in for the network. In all the tests of `ur check`, 3 of about 240 tries failed for no reason, which is why `ur check` tries 4 times, leaves the first one out of the times, and forgives a lost one.
- URnetwork carries ICMP echo requests, and nothing else of ICMP. The SDK leaves that off (`MultiClientSettings.EnableIcmp`) until more of the programs that share a connection know it, and `sdk.DeviceLocal` can't turn it on. So `sdk_ping.go` uses `connect.RemoteUserNatMultiClient`, with `NeverRouteLocally`, because it could send packets out by the computer's own connection otherwise. Somebody either carries every ping or none. In the tests of December 2026, 5 of 8 countries always had such people, France and Germany sometimes, and Iceland never. A Linux system that doesn't allow ping sockets (`ping_group_range`) is one reason.
- The first packet to an address goes to everybody who is there, and the first who answers keeps the rest. So if 1.1.1.1 and 8.8.8.8 don't answer either, nobody who is there carries pings, and `Pinger` looks for others.
- `RemoveProvider` in the lower layer wants `ProviderClientId`, and does nothing with `ClientId`.
- Two files in the settings folder belong to a running `ur mux`. The lock `mux-<number>.lock` says that the number is taken, and `mux-<number>.device` has a line for its device, and for any that couldn't be removed yet: the ID of the device, and the ID of the account after a space, unless `ur` used an API key. Those of `ur fetch` and `ur check` start with `fetch` and `check`. The next one with that name removes the devices that a crash left behind, whatever number they had. Only ever remove a device whose ID is in there, because names say nothing about who made a device.

## Dependencies

Don't add `replace` lines to `go.mod`, although the SDK has some for `sctp`, `yamux` and `gvisor`. `go install …@latest` refuses a module that has any, and `ur` works without them.

Keep `github.com/charmbracelet/ultraviolet` at the version that `charm.land/bubbletea/v2` asks for. A newer one has left stale lines on the screen before.

huh v2.0.3 has two quirks that `prompt.go` works around: a multi-select without a height hides choices, and its validation message shows before the user has done anything. "Type to search." above a long list comes from `ChooseOne`, so a caller doesn't have to say it.
