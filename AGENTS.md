# `ur` for AI Agents

`ur` is a URnetwork command line for everyday people. The other tools are too close to the wire, so plain language and safe defaults matter more here than exposing every option. `README.md` describes what it does.

## Scope

1. Hosted proxies: sign in, find a location, create, list, remove, and print HTTP and SOCKS URLs. **Done.**
2. Account stats: plan, data used and data left. **Done.**
3. `ur fetch`: get a page through a proxy that `ur` keeps for the purpose. **Done.**
4. `ur mux`: a SOCKS or HTTP proxy on localhost that takes turns between places, with a live display. **Done.** It also does what `ur socks` was planned for.
5. Provider earnings. Secondary.

WireGuard and OpenVPN are out of scope.

## Layout

| Path                         | What it holds                                                                                                    |
| ---------------------------- | ---------------------------------------------------------------------------------------------------------------- |
| `cmd/ur`                     | The entry point, and nothing else                                                                                |
| `internal/cli`               | Commands, prompts, output and error wording                                                                      |
| `internal/api`               | HTTP client for the few API routes that `ur` uses, with retries                                                  |
| `internal/api/apitest`       | A stand-in for the API, for tests only                                                                           |
| `internal/settings`          | The folder for `ur`'s files, and locks between several `ur`s                                                     |
| `internal/credentials`       | The saved sign-in, and reading a token's expiry                                                                  |
| `internal/atomicfile`        | Replaces a file in one step, or not at all                                                                       |
| `internal/location`          | Turns what a person types into one place                                                                         |
| `internal/proxy`             | Names, locations and usable URLs for proxies                                                                     |
| `internal/tunnel`            | Connections through a hosted proxy, over HTTPS or SOCKS, and UDP over SOCKS. Refuses local addresses and port 25 |
| `internal/tunnel/tunneltest` | A stand-in for both kinds of proxy and for websites, for tests only                                              |
| `internal/socks5`            | Reads and writes the messages of SOCKS 5                                                                         |
| `internal/fetch`             | Gets pages through a tunnel                                                                                      |
| `internal/mux`               | The proxy on localhost: whose turn it is, live connections and failures                                          |
| `internal/text`              | Comparing names, and cleaning untrusted text for the terminal                                                    |
| `internal/mum`               | Never you mind. It is hidden on purpose, so keep it out of the help, the completions and the README              |
| `_context`                   | Other people's code, as reference. Don't import from it or lint it                                               |

## Checks

```bash
go vet ./...
go test ./...
trunk check
```

`mise.toml` pins the Go version. Use `mise exec -- go` if `go` isn't that version.

## Conventions

- UK English in text, comments and names. No single-letter names.
- Results go to stdout. Prompts, progress and errors go to stderr. A secret is only printed by a command that was asked for it, so `proxy list` never shows a URL.
- Error text starts in lower case. `internal/cli/errors.go` turns it into a sentence and adds what to do next.
- Text that comes from the API goes through `text.Printable` before it reaches a terminal, because other apps can write it. A fetched page goes through `text.NewTerminalWriter`, but only when it goes to a terminal, including one that `--out` names, such as `/dev/tty`. A pipe or a file gets the exact bytes.
- A proxy's host name can hold its token, and Go puts host names in its errors. `internal/tunnel` takes them out, so don't show an error from a proxy connection in any other way.
- Prompts go through the `Prompter` interface. Tests answer them from a script. After changing `prompt.go`, `mux_screen.go` or `internal/mum`, try them in a real terminal, because the tests don't cover how huh and Bubble Tea draw.
- Every command that prompts must also work without a terminal, either from its arguments or by failing with what to add.

## About the API

The specification is at <https://ur.io/openapi.yml>. These points are easy to get wrong:

- A refusal is an HTTP 200 with an `error` object, which `api.Client` checks for on every call. Other failures are plain text, except those about an idempotency key, which are JSON with `error` and `code` strings.
- `/network/auth-client` creates a proxy. Send an `Idempotency-Key`, and the same one on every retry, or a lost answer leaves a second proxy behind. `/network/remove-client` takes no key, but removing a proxy again succeeds for about two days, so it is safe to retry.
- `/network/proxies` doesn't return a proxy's location or exit class, except in `exit` for a proxy that has an exit of its own. `ur` stores `ur: <place>` or `ur residential: <place>` as the proxy's `principal` when it creates one. URnetwork gives that no meaning, never changes it, and shows it only inside the account. It allows 256 bytes there. `description` holds 256 characters, and more than that is a 500.
- `device_spec` can't be empty, so `ur` always sends `ur`. Don't keep anything there, because URnetwork overwrites it with `resident proxy` when a proxy is first used.
- `https_proxy_url` usually has the token in its host name, so the DNS lookup and the start of the TLS connection show it to the user's own network. Every proxy also takes it as the user name, at the same address without the token. `ur` connects that way itself (`Proxy.PrivateHTTPURL`), but prints the usual URL, because many programs can't send a user name to an HTTPS proxy. `https_require_auth` only changes the URL that the API returns, so `ur` doesn't need it. `socks_proxy_url` never has it, and is empty when the plan leaves SOCKS out. `internal/proxy` adds what is missing.
- `net/http` resends a request that has an `Idempotency-Key` by itself when a reused connection breaks, and reports only the last answer. `api.Client` counts the sends, so that it can still say when a change may have been made.
- `proxy_config.exit_class` makes a proxy residential only, and `residential` is its only value. It needs UR Pro, can't be changed afterwards, and has no fallback: a location without a residential exit is a refusal, and a proxy that loses its last one stops working. The location lists don't say which places have one.
- Location search is fuzzy, unsorted, and returns the surroundings of each match. `match_distance` is missing for an exact match and for the places inside one. A leading "the" can stop it from finding anything.
- `/subscription/balance` covers only the data that the account holds now. Used is the start balance less the balance and the open transfers, and never below 0, as in URnetwork's own apps (`UsedBalanceByteCount` in its SDK). No route has a history of data used: `/account/usage` is only about agent keys, and `/transfer/stats` is data provided to others.
- Free data is renewed every day at 00:00 UTC, on Pro too, and a plan's data once per cycle. The old data stays usable for a while after that (an hour for free data, a day for a plan's). `active_transfer_balances` lists it, but the totals leave it out, so the list can add up to more. An entry has `pro` for a plan's data and `paid` for data that brought in money, but nothing tells the free kinds apart.
- Best available always means the United States for a hosted proxy. URnetwork's apps use the caller's country, but hosted proxies don't.
- A proxy's exit address is indeterminate. It can change between two connections, and it can come back: in a small test, each of three proxies used two addresses over six websites. The API never says which. A proxy made with `proxy_config.unique_exit` (UR Pro) keeps one address, and `ur` doesn't use that.
- The proxy answers `CONNECT` with a 502, 503 or 504 when it can't reach a website, and says why in the body, such as `no such host`. For a plain request for an `http://` page, that answer would look like the website's, so `internal/tunnel` uses `CONNECT` for those too.
- URnetwork's security policy treats a connection to a private or loopback address as an attack on the person who shares their connection, and can report the account for it. `internal/tunnel` refuses such addresses, and names such as `localhost` and `printer.local`, before it uses the proxy, so after a redirect too. It reads names as URnetwork does before a lookup (`idna.MapForLookup`), because `printer。local` is `printer.local` there. It doesn't notice a public name that points to a local address, because looking it up would tell the user's own network what they fetch. Don't test any of these on the live service.
- Port 25 is worse. The first attempt gets the account a warning, and another one in the next 30 days suspends it. `internal/tunnel` refuses it, so don't work around that. The people who share their connection also drop most ports below 1024 (not 53 over UDP, 80, 443, 465, 587, 853, 993 and 995) and BitTorrent's usual ones.
- The SOCKS proxy takes the token as the user name, over a connection that isn't encrypted, and only for plans that include it. It carries UDP: a datagram must come from the address that has the TCP connection, and one with more than 4,096 bytes, not counting the SOCKS header, is dropped. Its answers say little: 5 for a refused connection, 3 for a place without an exit, and 4 for nearly everything else. A website that doesn't answer gets none: the proxy hangs up after 30 seconds.
- A proxy that was removed can't be told from a website that doesn't exist over SOCKS, because both are a 4. Over HTTPS, it is a 504 with `Signed token is no longer active` after 30 seconds at first, and a 502 with `Proxy device does not exist` later. So `ur mux` asks for the account's proxies when a place has failures, at most every 30 seconds.
- URnetwork ends a tunnel that has been silent for 30 seconds.
- An account can make 5 proxies a minute, or 20 with Pro. After that, the refusal has `retry_after_seconds`.
- Websites see `fetch/1.0` as the `User-Agent` of `ur fetch`. Wikipedia refuses Go's default, and naming `ur` would mark every visitor as a URnetwork user.
- `ur fetch` finds its proxies by `ur fetch: <place>` or `ur fetch residential: <place>` as the `principal`. `ur mux` uses `ur mux: <place>`, and `ur mux 2: <place>` when another one is already running on the same computer. A lock in the settings folder, `mux-<number>.lock`, says which numbers are taken.
- `plan_label` is the plan's name for people: `Free`, `Pro` or `Pro (Founder)`. The `plan` fields say `supporter` for both kinds of Pro. The account's proxy limit isn't in the answer.
- URnetwork retires a proxy that nobody uses for 30 days, although the specification says that a URL works until the proxy is removed.
- Sign-in tokens last 30 days and can be renewed. API keys start with `urn_`, don't expire and can't be renewed.

`UR_API_URL` points `ur` at another server. It must use HTTPS unless it is on this machine.

## Dependencies

Keep `github.com/charmbracelet/ultraviolet` at the version that `charm.land/bubbletea/v2` asks for. A newer one has left stale lines on the screen before.

huh v2.0.3 has two quirks that `prompt.go` works around: a multi-select without a height hides choices, and its validation message shows before the user has done anything.
