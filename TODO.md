# TODO

## `ur mux`

Start a local SOCKS (default) or HTTP multiplexer.

`--locations [LOCATIONS]`: Specify a comma-separated list of locations to randomly iterate through for outbound connectivity. Default: `Best Available`.
`--http`: Create a local HTTP proxy instead of SOCKS, and reach the Internet through HTTP proxies in turn. Default: disabled.
`--port [PORT]`: Listen on PORT. If the port is taken, increment by 1 until a free port is found. Default: 6800 for SOCKS, 6880 for HTTP.
`--fresh`: Don't reuse existing proxies. Tear the old ones down and create new ones. Default: disabled.

- Start a proxy listening unencrypted on localhost. Reach the Internet through the proxies set by `--locations` or its default.
- Without `--http` the listening proxy is SOCKS. With `--http` it's HTTP.
- Reports the locations used, listening port, and proxy type.
- Displays information about live connections and any errors as a TUI while running. Use the `charm.land` libs for the TUI.
- Allows the user to hit `n` to tear the outbound proxies down and recreate them, similar to Tor's 'new circuit' command.
  - Tells the user that connectivity will be briefly interrupted, but doesn't require them to approve that.
- Runs until killed with `CTRL+C` or `q`.
