# `ur`

Use [URnetwork](https://ur.io) from the command line.

`ur` creates hosted proxies: URnetwork runs them, and you paste a URL into your browser, script or app to come out in another country. There is nothing to configure and nothing to keep running. You need a UR Pro plan.

```console
$ ur proxy create germany
Created "germany". Location: Germany.
HTTP   https://<token>.<host>:<port>
SOCKS  socks5h://<token>:x@<host>:<port>
```

It can also fetch a page from another place, without a proxy and without any other program. This works with every plan:

```console
$ ur fetch example.com --location germany
Connecting to URnetwork. Location: Germany.
Fetching example.com.
<!doctype html>…
```

It can check whether a website works from other places, and how long it takes. With UR Pro, it checks from several places at once, and otherwise from one after the other:

```console
$ ur check example.com --locations germany,japan
Checking https://example.com, which usually takes 10 to 30 seconds. Locations: Germany; Japan.
LOCATION  CONNECT  ANSWER  RESULT
Germany   212 ms   655 ms  200 OK
Japan     268 ms   822 ms  200 OK
```

And it can run a proxy on your own computer that takes turns between several places. This works with every plan too, though more than one place needs UR Pro:

```console
$ ur mux --locations germany,japan
SOCKS proxy listening on port 6800 of this computer.
Point your programs at socks5h://127.0.0.1:6800.
…
```

## Install

Get the file for your computer from [the latest release](https://github.com/synmux/ur/releases/latest):

| Computer                             | File                    |
| ------------------------------------ | ----------------------- |
| Windows                              | `ur_windows_amd64.zip`  |
| Windows on ARM                       | `ur_windows_arm64.zip`  |
| Mac with Apple silicon               | `ur_macos_arm64.tar.gz` |
| Mac with an Intel processor          | `ur_macos_amd64.tar.gz` |
| Linux                                | `ur_linux_amd64.tar.gz` |
| Linux on ARM, such as a Raspberry Pi | `ur_linux_arm64.tar.gz` |

Unpack it, and put `ur` (`ur.exe` on Windows) in a folder that is on your `PATH`.

On a Mac or on Linux, you can do all of that in a terminal. Put the name of your file in the first two lines:

```bash
curl -fLO https://github.com/synmux/ur/releases/latest/download/ur_macos_arm64.tar.gz
tar -xzf ur_macos_arm64.tar.gz ur
sudo mkdir -p /usr/local/bin
sudo mv ur /usr/local/bin/
```

That is the easier way on a Mac. Apple hasn't checked `ur`, so macOS refuses to open it after a download with a browser. `xattr -d com.apple.quarantine ur` in a terminal allows it.

With the [GitHub CLI](https://cli.github.com), you can check that a file comes from this repository: `gh attestation verify ur_macos_arm64.tar.gz --repo synmux/ur`. The answer names the build: `release.yml@refs/tags/v1.0.0` is version 1.0.0, and one without `refs/tags` is only a test build. After 1.0.0, you can check `ur` itself in the same way once it's unpacked.

If you have [Go](https://go.dev/dl/) 1.27.5 or later, you can build `ur` yourself instead:

```bash
go install github.com/synmux/ur/cmd/ur@latest
```

That downloads the libraries that `ur` is built from. In case one of them ever disappears, every release after 1.0.0 also has `ur_source_with_dependencies.tar.gz`, which holds their source and that of `ur`. It needs the same version of Go, but no network:

```bash
tar -xzf ur_source_with_dependencies.tar.gz
cd ur-1.2.3
go build ./cmd/ur
```

The "Source code" files that GitHub adds to each release don't have the libraries.

### If you also use URnetwork's own `ur`

This isn't the official `ur`. URnetwork has announced [a command line tool of its own](https://ur.io/cli) with the same name. If you want to use both, rename the file of this one, for example to `myur`, and type that instead. It still runs fine, and keeps its files [in the same folder](#where-your-sign-in-is-kept). Its help, its messages and the names of its devices on your account still say `ur`, and the scripts from `ur completion` complete commands for `ur` and not for the new name.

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
| `ur check <address>`      | [Checks whether a website works](#check-from-other-places) from each of its `--locations`. `--tcp` checks a port, and `--ping` sends pings      |
| `ur devices [name]…`      | Shows [everything about the devices on your account](#devices), or only about those that you name. `--short` prints one line for each           |
| `ur earnings`             | Shows what you [earned by sharing your connection](#earnings), week by week, and how your devices are doing                                     |
| `ur fetch <address>`      | [Fetches a web page](#fetch-a-page) from the best available place, or from `--location`. `--out` saves it to a file                             |
| `ur locations [search]`   | Lists the countries that you can use, or searches for a country, region or city                                                                 |
| `ur mux`                  | [Runs a proxy on this computer](#take-turns-between-places) that sends each connection through another of its `--locations`                     |
| `ur proxy create [place]` | Makes a proxy and prints its URLs. `--name` chooses its name, and `--residential` limits it to [home and mobile connections](#residential-only) |
| `ur proxy list`           | Lists your proxies                                                                                                                              |
| `ur proxy url [name]`     | Prints a proxy's URLs, or only one with `--http` or `--socks`                                                                                   |
| `ur proxy remove [name]…` | Removes proxies for good, after asking. `--yes` doesn't ask                                                                                     |
| `ur version`              | Shows which version of `ur` you have                                                                                                            |

Leave out the place for `ur proxy create`, or the name for `ur proxy url` and `ur proxy remove`, and `ur` lets you pick from a list. Esc or Ctrl-C cancels it. For `ur fetch`, `ur check` and `ur mux`, `--location` and `--locations` are the same option, and `-l` is short for it.

`ur proxy create` needs a UR Pro plan, because [hosted proxies](https://ur.io/docs/hosted-proxies#limits) are part of it. Older Free accounts keep one until 25 January 2027. Everything else works with every plan, apart from `--residential` and more than one place for `ur mux`. `ur check` takes several places on every plan, but on the Free plan it checks one after the other.

A proxy keeps working until you remove it, but URnetwork retires one that nobody uses for 30 days.

### Places

A place can be a country, a country code, a region or a city: `germany`, `de`, `bavaria`, `berlin`. Use `best` to let URnetwork choose.

Add the surroundings when several places share a name, as in `"georgia, us"`. The codes of American states work after a city, as in `"atlanta, ga"`. When a state and a city in it share a name, `ur` takes the state, so `new york` is the state and `"new york, new york"` is the city.

URnetwork doesn't report where a proxy is, so `ur` stores the place with each proxy that it makes. Proxies that you made elsewhere are listed with an unknown location, unless they have an exit of their own.

### Residential only

Some websites treat visitors from a data centre with suspicion. A residential-only proxy comes out only through connections that URnetwork classes as home broadband or mobile:

```bash
ur proxy create japan --residential
```

- It is decided when you make the proxy. To change your mind, remove the proxy and make another.
- If the place has no such connection at the moment, no proxy is made. If it runs out of them later, the proxy stops working until there is one again, because it never falls back to another kind.
- The proxy spreads its traffic over several connections, so your IP address can still change.

`ur proxy list` marks these proxies as residential only. It can't tell for a proxy that you made elsewhere, unless that proxy has an exit of its own. With `--json`, `residential_only` is `true` or `false`, and it is missing when `ur` can't tell.

### Fetch a page

```bash
ur fetch example.com
ur fetch example.com --location "new york"
ur fetch example.com --location japan --residential
ur fetch https://example.com/photo.jpg --out photo.jpg
```

- `ur` uses `https://` unless the address says otherwise, and follows redirects.
- It doesn't use a hosted proxy. It connects to URnetwork itself, as `ur mux` does. It does that for each page, so a small one takes about 7 to 9 seconds. For many pages, use curl with [`ur mux`](#take-turns-between-places), which stays connected.
- Without `--location`, the page comes from the best available place. That is usually your own country, and `ur` shows which one it is.
- `--residential` only uses connections that URnetwork classes as home broadband or mobile. It needs a UR Pro plan. If the place has no such connection at the moment, the fetch fails, because it never falls back to another kind.
- Until it is done, it is one of the [devices](#devices) on your account, called `ur fetch`. If it can't take itself off the list, such as in a power cut, the next `ur fetch` on that computer does it.
- The IP address isn't always the same, and isn't always a new one either. The website can think that it is in another country than the one you chose, because lists of who has which address don't always agree.
- With `--out`, a file that is already there is only replaced once the whole page has arrived.
- If the website answers with an error, such as 404, `ur` exits with 1. It still prints the page that came with the error, but `--out` doesn't save it.
- A terminal only shows text. In a pipe or a file, you get exactly what the website sent.
- An `http://` page isn't encrypted, so URnetwork and the person whose connection you come out of can read and change it. With `https://`, they only see which website you visit. If a website sends `ur` on from `https://` to `http://`, `ur` warns you.
- Cookies that a website sets last until the end of the fetch, because some redirects need them.
- Addresses on your computer or your own network don't work, because URnetwork can't reach them.

To send headers, cookies of your own or a form, use curl with [a proxy's URL](#urls) or [`ur mux`](#take-turns-between-places).

### Check from other places

```bash
ur check example.com
ur check example.com --locations germany,japan,brazil
ur check --tcp example.com:5432 --locations 'berlin,"atlanta, georgia"'
ur check --ping example.com --locations "united kingdom, japan"
```

`ur` tries the target 4 times from each place. With a website or a port, it stops after two tries without an answer. It connects to URnetwork itself, as `ur fetch` does, so there is no hosted proxy in the way. A check usually takes 10 to 30 seconds. One that gets no answer, or that has to look for somebody who carries pings, can take a minute or more.

| What you check | What `ur` does                       | When it works                                       |
| -------------- | ------------------------------------ | --------------------------------------------------- |
| A website      | Asks for the page, with any redirect | The website answers with a status from 200 to 299   |
| `--tcp`        | Connects to the port, and hangs up   | Something accepts the connection                    |
| `--ping`       | Sends a ping each second             | The computer at that address answers. Many never do |

- CONNECT is how long it usually took to connect to the target, and ANSWER how long from the start until the answer began. The time that `ur` needs to connect to URnetwork is left out. So is the first try of a website or a port, because looking up the name makes that one slower.
- Both times include the way through URnetwork. While the same person carries your connection, they stay within about 10% of each other. The next check can go through somebody else and take several times as long. So only compare big differences, or check several times.
- If a target doesn't work from every place, `ur` exits with 1. One lost try is shown but doesn't count as a failure, because it can be the fault of the person who carried it. Two lost tries count, and so does a single wrong status.
- A closed port usually looks like one that doesn't answer, because URnetwork doesn't say which one it was.
- Only some of the people who share their connection can pass on pings, and in some countries nobody does. `ur` looks for one for 40 seconds. If there is none, it says that it didn't check, and not that the target is down. Pings work for names and IPv4 addresses.
- Without `--locations`, the check comes from the best available place. That is usually your own country, and `ur` shows which one it is.
- If something stops the check, such as Ctrl-C, `ur` still shows the places that it got to.
- `--json` has each try too, with times in milliseconds. The `result` for a place is `ok`, `unsteady` (it lost two tries or more, but not all of them), `http_error`, `no_answer` or `not_checked`.
- While it runs, it is one of the [devices](#devices) on your account, called `ur check`. It takes itself off the list when it is done.
- Port 25 is refused, for the same reason as with [`ur mux`](#take-turns-between-places), and so are addresses on your computer or your own network.

### Take turns between places

```bash
ur mux
ur mux --locations germany,japan,iceland
ur mux --locations 'berlin,"atlanta, georgia"' --http
ur mux --port 1080
```

`ur mux` runs a proxy on your computer until you press `q` or Ctrl-C. Point a program at the URL that it shows, and each new connection comes out of another place. The order is random, but every place gets its turn before one gets another, and no place gets two turns in a row while another one works.

It doesn't use hosted proxies. It connects to URnetwork itself, as URnetwork's own apps do, but only for the programs that you point at it. It never shares your own connection.

- Without `--locations`, everything comes out of the best available place. That is usually your own country, and `ur` shows which one it is. If a name has a comma in it, put double quotes around the name and single quotes around the whole list, as in `--locations 'berlin,"atlanta, georgia"'`.
- More than one location needs a UR Pro plan. `ur` connects once for each location, and the Free plan is for 2 devices at a time.
- Press `n` for new addresses in the same places. That interrupts every connection until there are other people to come out of, which takes a few seconds. If a place has nobody else, `ur` says so. An old address can still come back now and then, because several people can share one.
- It is a SOCKS proxy at `socks5h://127.0.0.1:6800`, which also carries UDP for the apps and games that need it. With `--http`, it is an HTTP proxy at `http://127.0.0.1:6880`. If the port is taken, it uses the next free one, and says so.
- While it runs, it is one of the [devices](#devices) on your account, called `ur mux`. It takes itself off the list when it stops. If it can't, such as in a power cut, the next `ur mux` on that computer does it.
- You can run several at once. The second one is called `ur mux 2`.
- Only programs on your computer can use it, but all of them can, because it asks for no password.
- When there is no terminal to draw on, it prints its URL to standard output, and what happens as lines to standard error. That is how to run it in the background: `ur mux </dev/null &`. It stops when you close the terminal, unless you start it with `nohup`.

The connection to URnetwork is encrypted. Your own network can see that you use URnetwork, but not which websites you visit. The person whose connection you come out of can see that, and can read and change whatever isn't encrypted, such as an `http://` page.

Some things don't work as they do at home:

- Your IP address changes, even with a single place. A website that remembers it, such as while you are signed in, can object to that.
- A website can think that you are in another country than the one you chose, because lists of who has which address don't always agree. That is most likely in small countries, such as Iceland, but it happens with France too.
- Now and then a connection breaks for no reason. In our tests, that was about 1 in 50. Most programs try again by themselves.
- URnetwork ends a connection that has been silent for about 5 minutes.
- Sending mail over port 25 is refused by `ur` itself, because URnetwork suspends accounts for it. People who share their connection also block the usual ports for BitTorrent and most ports below 1024. Those for websites, encrypted mail and looking up names work.
- Addresses on your computer or your own network don't work, because the people whose connections you use can't reach them.

### URLs

**Treat a proxy's URL like a password.** Anyone who has it can use the proxy. Your own network can see the token in it whenever one of your programs uses that URL, even an `https://` one, so remove proxies that you used on a network that you don't trust.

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

### Earnings

If you share your connection with URnetwork, this shows what that has earned:

```console
$ ur earnings
Ready to claim  3.0000 SN25α
Confirming      1.2345 SN25α
Claimed before  2.0000 SN25α

SETTLEMENT   DATA SHARED  EARNED
8 Jan 2027   3.00 GiB     still counting, up to 19:00:00
1 Jan 2027   80.00 GiB    not settled yet
25 Dec 2026  75.00 GiB    1.2345 SN25α

DEVICE  SHARING               SHARED (24 H)  CONNECTED (24 H)  OFFERED (1 H)
Attic   yes                   2.50 GiB       24.0 h            42 times
Shed    limited by URnetwork  256.00 MiB     12.5 h            1 time
```

- URnetwork pays in SN25α, a token on Bittensor. `ur` can't say what it is worth, because URnetwork doesn't.
- Earnings are settled once a week, on a Friday, for the data of the week that ended on the Sunday before. Nobody can say earlier what the data of this week will earn, because it depends on what everybody else shared.
- You collect what is ready to claim in URnetwork's own app. What is confirming can be claimed later. These amounts are those of the wallets that are connected now. They include what other accounts earned with the same wallet, and leave out a wallet that you used before, so they don't have to match the weeks.
- The data of this week is about three hours behind, and that of each device one or two hours.
- Devices with the same name have the start of their ID after it.
- Offered is how often URnetwork suggested the device to somebody who was looking for a connection. Not everybody who gets the suggestion uses it.
- A device that has both IPv4 and IPv6 has two connections to URnetwork, which counts the time of both. So for such a device, the connected time is the most that it can have been, up to 24 hours.
- A device that is limited by URnetwork didn't pass one of its checks. It never says which one. If the device is still offered to people, the usual reason is that URnetwork doesn't recognise its internet address, or one of them, as a home connection. It can still share and earn, but URnetwork prefers other devices for people who ask for the best connections.
- `--weeks` shows more than the last 8 settled weeks, up to 104. The list has your 20 busiest devices, and `--json` has them all. In the JSON, amounts of data are in bytes, and earnings are SN25α as text, so that no program rounds them. The devices look as they do in `ur devices --json`, but with less about each.

### Devices

This shows what URnetwork knows about the devices that are signed in to your account, whether or not they share their connection:

```console
$ ur devices
Attic
  Status        online since 26 Dec 18:00:00
  System        linux arm64
  Added         3 Oct 2026
  Sharing       yes
  Country       Germany
  Offered to    people who ask for quality (tier 0). Those who ask for speed
                (tier 3) get it only when URnetwork runs out of other devices
  Offered       42 times in the last hour, 900 times in 24 hours
  Shared        2.50 GiB in 24 hours, with 17 other devices under 130 contracts
  Connected     24.0 h in 24 hours
  Paid for      75.00 GiB in the last settled week
  Reliability   100% over 5 minutes, 100% over an hour, 98.4% over 12 hours
  Speed         2.45 MB/s
  Delay         35 ms more than expected
  Websites      19 of 20 test pages loaded, last tried at 21:40:00
  Connected to  alpha (connect g1)
  ID            0a1b2c3d-0000-4000-8000-000000000001

My phone
  Status        offline, last connected 20 Dec, about 09:00
  System        16.1 Pixel 8
  Added         3 Oct 2026
  Sharing       no
  ID            0c1b2c3d-0000-4000-8000-000000000003
```

- `ur devices attic` shows only that device. The start of an ID works too, and so do several names. `--short` prints one line for each device, and `--json` has a few more figures. There, `state` says in one word how sharing is going, such as `sharing`, `off`, `not_connected`, `slow` or `limited`. The words in `reason`, `websites` and `payout` are URnetwork's own, so they can change.
- These are the devices on your URnetwork account, wherever they are, and not the other things on your Wi-Fi. `ur` can't tell which one of them is this computer. A running `ur mux`, `ur fetch` or `ur check` is one of them too, and your proxies are in `ur proxy list`.
- URnetwork doesn't keep when a device went offline, only when it last connected. It forgets a device that hasn't connected for about 30 days, until you sign in on it again.
- The system is what the app on the device says. Some apps, such as URnetwork's own program for sharing a connection, don't say.
- When something is in the way of sharing, there is a line that says why. Most of those are in URnetwork's own words, in which a client is somebody who uses a connection. [Earnings](#earnings) has more about a device that is limited by URnetwork.
- URnetwork offers people the devices in the lowest tier first, and 0 is the best. A score that is too low has what it should be after it.
- A contract is an agreement about a small amount of data. A busy device has many of them.
- A device that has both IPv4 and IPv6 usually has two connections.
- If you share from more than 32 devices, URnetwork describes only 32 at once. Name another one to see how its sharing is going.

### Scripts

- `--json` works on `account`, `check`, `devices`, `earnings`, `locations`, `proxy create`, `proxy list`, `proxy url` and `version`.
- Results go to standard output. Everything else goes to standard error.
- Send an auth code or API key to `ur login` on standard input, or set `UR_TOKEN` to an API key to skip signing in.
- Times in the JSON are in UTC. Lists are inside an object, as in `{"proxies": [...]}`.
- An API key with limits, which URnetwork calls an agent key, only works for `fetch`, `check` and `mux`.
- The exit code is 0 for success, 1 for a failure and 130 if you cancel. It is 141 when the program that reads the output stops before the end, as `head` does.

## Where your sign-in is kept

In `credentials.json`, readable only by you, in `$XDG_CONFIG_HOME/ur` or `~/.config/ur` (`%AppData%\ur` on Windows).

## Develop

```bash
go build ./cmd/ur
go test ./...
trunk check
```

[AGENTS.md](AGENTS.md) describes how the code is laid out and what to know about URnetwork's API.

Every pull request is tested on Linux, macOS and Windows.

`ur version` shows where a build comes from:

| Build                                              | Version, for example                                               |
| -------------------------------------------------- | ------------------------------------------------------------------ |
| A release, or `go install` of one                  | `1.2.3`, from the tag `v1.2.3`                                     |
| `go build` in the source archive of a release      | `1.2.3` too                                                        |
| A file that CI only builds to try it out           | `0.0.0-ci-11fcaf7ddbd5`, with the commit                           |
| `go build` in a clone, or `go install` of a commit | `1.2.4-0.20261228221927-11fcaf7ddbd5`, for a commit after `v1.2.3` |
| `go run ./cmd/ur`, or GitHub's "Source code" files | `unknown (built from source)`                                      |

With `--json`, `version` is missing when it is unknown.

### Release

Push a tag with the version:

```bash
git tag v1.2.3
git push origin v1.2.3
```

[The release workflow](.github/workflows/release.yml) then runs the tests, builds the files, tries each of them on the kind of computer that it is for, builds `ur` from the source archive without a network, signs where they come from, and publishes them. The notes list the pull requests since the last release, and you can edit them afterwards. A version with a suffix, such as `v1.2.3-rc.1`, becomes a pre-release, which `releases/latest` ignores.

To see whether a release would work, run that workflow by hand from the Actions page. It builds the files and tries them in the same way, but it leaves the tests to CI and publishes nothing. A pull request that changes how releases are built, the modules in `go.mod` or anything in `cmd/ur` does that too.

The files of such a run stay on its page for 7 days, under `release`. They are signed like those of a release, except in a pull request from a fork or from Dependabot, or if you run the workflow for a tag.

## Licence

[MIT](LICENSE)
