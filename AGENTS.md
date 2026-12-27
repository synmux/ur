# `ur` for AI Agents

`ur` is a URnetwork command line for everyday people. The other tools are too close to the wire, so plain language and safe defaults matter more here than exposing every option. `README.md` describes what it does.

## Scope

1. Hosted proxies: sign in, find a location, create, list, remove, and print HTTP and SOCKS URLs. **Done.**
2. Account stats: plan, data used and data left. **Done.**
3. `ur socks`: a SOCKS proxy on localhost that lasts until Ctrl-C.
4. Provider earnings. Secondary.

WireGuard and OpenVPN are out of scope.

## Layout

| Path                   | What it holds                                                      |
| ---------------------- | ------------------------------------------------------------------ |
| `cmd/ur`               | The entry point, and nothing else                                  |
| `internal/cli`         | Commands, prompts, output and error wording                        |
| `internal/api`         | HTTP client for the few API routes that `ur` uses, with retries    |
| `internal/api/apitest` | A stand-in for the API, for tests only                             |
| `internal/credentials` | The saved sign-in, its lock, and reading a token's expiry          |
| `internal/location`    | Turns what a person types into one place                           |
| `internal/proxy`       | Names, locations and usable URLs for proxies                       |
| `internal/text`        | Comparing names, and cleaning untrusted text for the terminal      |
| `_context`             | Other people's code, as reference. Don't import from it or lint it |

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
- Text that comes from the API goes through `text.Printable` before it reaches a terminal, because other apps can write it.
- Prompts go through the `Prompter` interface. Tests answer them from a script. After changing `prompt.go`, try the prompts in a real terminal, because the tests don't cover huh itself.
- Every command that prompts must also work without a terminal, either from its arguments or by failing with what to add.

## About the API

The specification is at <https://ur.io/openapi.yml>. These points are easy to get wrong:

- A refusal is an HTTP 200 with an `error` object, which `api.Client` checks for on every call. Other failures are plain text, except those about an idempotency key, which are JSON with `error` and `code` strings.
- `/network/auth-client` creates a proxy. Send an `Idempotency-Key`, and the same one on every retry, or a lost answer leaves a second proxy behind. `/network/remove-client` takes no key, but removing a proxy again succeeds for about two days, so it is safe to retry.
- `/network/proxies` doesn't return a proxy's location or exit class, except in `exit` for a proxy that has an exit of its own. `ur` stores `ur: <place>` or `ur residential: <place>` in `device_spec` when it creates one. The database allows 64 characters there and 256 in `description`, and more than that is a 500.
- `https_proxy_url` usually has the token in its host name. `socks_proxy_url` never has it, and is empty when the plan leaves SOCKS out. `internal/proxy` adds what is missing.
- `net/http` resends a request that has an `Idempotency-Key` by itself when a reused connection breaks, and reports only the last answer. `api.Client` counts the sends, so that it can still say when a change may have been made.
- `proxy_config.exit_class` makes a proxy residential only, and `residential` is its only value. It needs UR Pro, can't be changed afterwards, and has no fallback: a location without a residential exit is a refusal, and a proxy that loses its last one stops working. The location lists don't say which places have one.
- Location search is fuzzy, unsorted, and returns the surroundings of each match. `match_distance` is missing for an exact match and for the places inside one. A leading "the" can stop it from finding anything.
- `/subscription/balance` covers only the data that the account holds now. Used is the start balance less the balance and the open transfers, and never below 0, as in URnetwork's own apps (`UsedBalanceByteCount` in its SDK). No route has a history of data used: `/account/usage` is only about agent keys, and `/transfer/stats` is data provided to others.
- Free data is renewed every day at 00:00 UTC, on Pro too, and a plan's data once per cycle. The old data stays usable for a while after that (an hour for free data, a day for a plan's). `active_transfer_balances` lists it, but the totals leave it out, so the list can add up to more. An entry has `pro` for a plan's data and `paid` for data that brought in money, but nothing tells the free kinds apart.
- `plan_label` is the plan's name for people: `Free`, `Pro` or `Pro (Founder)`. The `plan` fields say `supporter` for both kinds of Pro. The account's proxy limit isn't in the answer.
- URnetwork retires a proxy that nobody uses for 30 days, although the specification says that a URL works until the proxy is removed.
- Sign-in tokens last 30 days and can be renewed. API keys start with `urn_`, don't expire and can't be renewed.

`UR_API_URL` points `ur` at another server. It must use HTTPS unless it is on this machine.

## Dependencies

Keep `github.com/charmbracelet/ultraviolet` at the version that `charm.land/bubbletea/v2` asks for. A newer one has left stale lines on the screen before.

huh v2.0.3 has two quirks that `prompt.go` works around: a multi-select without a height hides choices, and its validation message shows before the user has done anything.
