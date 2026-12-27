# `ur`

Make and manage your [URnetwork](https://ur.io) proxies from the command line.

`ur` creates hosted proxies: URnetwork runs them, and you paste a URL into your browser, script or app to come out in another country. There is nothing to configure and nothing to keep running.

```console
$ ur proxy create germany
Created "germany". Location: Germany.
HTTP   https://<token>.<host>:<port>
SOCKS  socks5h://<token>:x@<host>:<port>
```

It can also fetch a page for you, without any other program:

```console
$ ur fetch example.com --location germany
Fetching example.com. Location: Germany.
<!doctype html>…
```

And it can run a proxy on your own computer that takes turns between several places:

```console
$ ur mux --locations germany,japan
SOCKS proxy listening on port 6800 of this computer.
Point your programs at socks5h://127.0.0.1:6800.
…
```

## Install

You need [Go](https://go.dev/dl/) 1.27.5 or later.

```bash
go install github.com/synmux/ur/cmd/ur@latest
```

## Sign in

Get an auth code from [your URnetwork account settings](https://ur.io/app/account/settings), then run this and paste it in:

```bash
ur login
```

A code works once and lasts 5 minutes. After that, `ur` renews your sign-in by itself as long as you use it at least once every two weeks. `ur logout` forgets it.

## Use

| Command                   | What it does                                                                                                                                    |
| ------------------------- | ----------------------------------------------------------------------------------------------------------------------------------------------- |
| `ur account`              | Shows your plan, [data used and data left](#plan-and-data)                                                                                      |
| `ur fetch <address>`      | [Fetches a web page](#fetch-a-page) from the best available place, or from `--location`. `--out` saves it to a file                             |
| `ur locations [search]`   | Lists countries, or searches for a country, region or city                                                                                      |
| `ur mux`                  | [Runs a proxy on this computer](#take-turns-between-places) that sends each connection through another of its `--locations`                     |
| `ur proxy create [place]` | Makes a proxy and prints its URLs. `--name` chooses its name, and `--residential` limits it to [home and mobile connections](#residential-only) |
| `ur proxy list`           | Lists your proxies                                                                                                                              |
| `ur proxy url [name]`     | Prints a proxy's URLs, or only one with `--http` or `--socks`                                                                                   |
| `ur proxy remove [name]…` | Removes proxies for good, after asking. `--yes` doesn't ask                                                                                     |

Leave out a place or a name and `ur` lets you pick from a list.

A proxy keeps working until you remove it, but URnetwork retires one that nobody uses for 30 days.

### Places

A place can be a country, a country code, a region or a city: `germany`, `de`, `bavaria`, `berlin`. Use `best` to let URnetwork choose.

Add the surroundings when several places share a name, as in `"georgia, us"`. When a state and a city in it share a name, `ur` takes the state, so `new york` is the state and `"new york, new york"` is the city.

URnetwork doesn't report where a proxy is, so `ur` stores the place with each proxy that it makes. Proxies that you made elsewhere are listed with an unknown location, unless they have an exit of their own.

### Residential only

Some websites treat visitors from a data centre with suspicion. A residential-only proxy comes out only through connections that URnetwork classes as home broadband or mobile:

```bash
ur proxy create japan --residential
```

- You need a UR Pro plan.
- It is decided when you make the proxy. To change your mind, remove the proxy and make another.
- If the place has no such connection at the moment, no proxy is made. If it runs out of them later, the proxy stops working until there is one again, because it never falls back to another kind.
- The proxy spreads its traffic over several connections, so your IP address can still change.

`ur proxy list` marks these proxies as residential only. It can't tell for a proxy that you made elsewhere, unless that proxy has an exit of its own. With `--json`, a marked proxy has `"residential_only": true`, and the others don't have the field.

### Fetch a page

```bash
ur fetch example.com
ur fetch example.com --location "new york"
ur fetch example.com --location japan --residential
ur fetch https://example.com/photo.jpg --out photo.jpg
```

- `ur` uses `https://` unless the address says otherwise, and follows redirects.
- Without `--location`, the page comes from the best available place. For now, URnetwork always takes that from the United States.
- The first fetch from a place makes a proxy for it, such as `ur-fetch-germany`, and later fetches use that again. `--residential` has a proxy of its own for each place, and needs a UR Pro plan. You can remove these proxies whenever you like, because the next fetch makes a new one. On the Free plan, one of them takes up your only proxy.
- The IP address isn't always the same, and isn't always a new one either.
- With `--out`, a file that is already there is only replaced once the whole page has arrived.
- If the website answers with an error, such as 404, `ur` exits with 1. It still prints the page that came with the error, but `--out` doesn't save it.
- A terminal only shows text. In a pipe or a file, you get exactly what the website sent.
- An `http://` page isn't encrypted, so URnetwork and the person whose connection you come out of can read and change it. With `https://`, they only see which website you visit.
- Addresses on your computer or your own network don't work, because a proxy can't reach them.

To send headers, cookies or a form, use [curl with a proxy's URL](#urls).

### Take turns between places

```bash
ur mux
ur mux --locations germany,japan,iceland
ur mux --locations 'berlin,"atlanta, georgia"' --http
ur mux --port 1080 --fresh
```

`ur mux` runs a proxy on your computer until you press `q` or Ctrl-C. Point a program at the URL that it shows, and each new connection comes out of another place. The order is random, but every place gets its turn before one gets another.

- Without `--locations`, everything comes out of the best available place. If a name has a comma in it, put double quotes around the name and single quotes around the whole list, as in `--locations 'berlin,"atlanta, georgia"'`.
- Press `n` to remove its proxies and make new ones. That interrupts every connection until the new proxies are ready, which takes a few seconds. If URnetwork can't be reached, the old ones stay in use.
- It listens on port 6800, or on 6880 with `--http`. If that port is taken, it uses the next free one, and says so.
- It makes a proxy for each place, such as `ur-mux-germany`, and uses it again the next time. `--fresh` removes all of those at the start and makes new ones. On the Free plan, you can only have one proxy, so you can only use one place, and need `--fresh` to change it.
- You can run several at once. Each has proxies of its own, such as `ur-mux-2-germany`. Two computers that share an account also share these proxies, so `n` on one interrupts the other.
- Only programs on your computer can use it, but all of them can, because it asks for no password.
- When there is no terminal to draw on, it prints its URL to standard output, and errors as lines to standard error. That is how to run it in the background: `ur mux </dev/null &`.

There are two kinds:

|                                     | SOCKS                                           | `--http`                                      |
| ----------------------------------- | ----------------------------------------------- | --------------------------------------------- |
| The URL for your programs           | `socks5h://127.0.0.1:6800`                      | `http://127.0.0.1:6880`                       |
| The connection to URnetwork         | **Not encrypted**                               | Encrypted                                     |
| What your own network can see       | Which websites you visit, and the proxy's token | That you use URnetwork, and the proxy's token |
| UDP, which some apps and games need | Yes                                             | No                                            |
| Plan                                | UR Pro                                          | Any                                           |

The connection between your computer and an `https://` website is encrypted in both cases. With `--http`, the token shows because it is part of the proxy's address, such as `<token>.<host>`, and looking up an address isn't encrypted.

Some things don't work through URnetwork, whichever kind you use:

- A website that remembers your IP address, such as while you are signed in, can object to a visitor who moves around. Use a single place for those, though its IP address can change too.
- URnetwork ends a connection that has been silent for 30 seconds.
- Sending mail over port 25 is refused by `ur` itself, because URnetwork suspends accounts for it. People who share their connection also block the usual ports for BitTorrent and most ports below 1024. Those for websites, encrypted mail and looking up names work.
- Addresses on your computer or your own network don't work, because a proxy can't reach them.

### URLs

**Treat a proxy's URL like a password.** Anyone who has it can use the proxy. Your own network can see the token in it whenever you use the proxy, so remove proxies that you used on a network that you don't trust.

- **HTTP** starts with `https://` because the connection to the proxy is encrypted. Use it wherever it works.
- **SOCKS** is for programs that don't accept an `https://` proxy. The part after the token (`x`) is a filler, because many programs refuse an empty password. The connection to the proxy itself isn't encrypted.

To check that a proxy works, ask URnetwork where you appear to be:

```bash
curl --proxy "$(ur proxy url germany --http)" https://api.bringyour.com/my-ip-info
```

### Plan and data

```console
$ ur account
Plan       Pro
Data used  1.25 TiB of 30.00 TiB
Data left  28.50 TiB
Reserved   256.00 GiB for open connections
```

- This counts the data that you have now: your plan's data, your free data and any that you bought. When URnetwork renews some of it, that part starts again from nothing used, so this isn't a record of everything you have ever used.
- URnetwork reserves some data for each open connection. What a connection doesn't use comes back when it closes. The line is left out when nothing is reserved.
- With `--json`, the amounts are in bytes.

### Scripts

- `--json` works on `account`, `locations`, `proxy create`, `proxy list` and `proxy url`.
- Results go to standard output. Everything else goes to standard error.
- Send an auth code or API key to `ur login` on standard input, or set `UR_TOKEN` to an API key to skip signing in.
- The exit code is 0 for success, 1 for a failure and 130 if you cancel.

## Where your sign-in is kept

In `credentials.json`, readable only by you, in `$XDG_CONFIG_HOME/ur` or `~/.config/ur` (`%AppData%\ur` on Windows).

## Develop

```bash
go build ./cmd/ur
go test ./...
trunk check
```

[AGENTS.md](AGENTS.md) describes how the code is laid out and what to know about URnetwork's API.

## Licence

[MIT](LICENSE)
