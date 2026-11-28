wstunnel
=======

two features:

1. receive data through tcp and forward it through websocket connection

2. receive data through websocket and forward it to upstream tcp port


usage example
=====

### proxy ssh connection ###

on server side, listen for websocket connection and forward it to ssh port, example config

    proxy_config:
        - listen: ws://127.0.0.1:2222/p1
          remote: tcp://127.0.0.1:22

start server side proxy by `wstunnel -c server.yaml`

on client side, forward the connection through websocket, example config

    proxy_config:
        -  listen: tcp://127.0.0.1:9001
           remote: ws://127.0.0.1:2222/p1

start client side proxy by `wstunnel -c client.yaml`

now, you can connect to ssh server by `ssh -p 9001 127.0.0.1`, your ssh connection hide in websocket

the websocket can be proxied by nginx also


security
=====

The listening side has no built-in encryption: only `ws` and `tcp` listen
addresses are supported (no `wss`). When exposing it to an untrusted network,
put it behind a TLS reverse proxy (e.g. nginx) or bind it to `127.0.0.1`.

Optional safeguards:

    allowed_origins:
        - https://app.example.com
    max_connections: 1024
    trusted_proxies:
        - 127.0.0.1

    proxy_config:
        - listen: ws://127.0.0.1:2222/p1
          remote: tcp://127.0.0.1:22
          token: my-secret

- `allowed_origins`: browser origins allowed to open a websocket. Requests
  without an `Origin` header (normal non-browser clients) and same-origin
  browser requests are always allowed; other cross-origin requests are
  rejected.
- `token`: when set, clients must pass `?token=<value>` in the websocket URL,
  e.g. `ws://127.0.0.1:2222/p1?token=my-secret` (the token travels in the query
  string, so use TLS).
- `max_connections`: limits concurrent proxied connections (default 1024).
  Idle but connected clients also count toward this limit, so combine it with
  `token` or a firewall rule when the port is reachable by untrusted hosts;
  dead peers are eventually reaped by TCP keepalive.
- `trusted_proxies`: IPs/CIDRs allowed to supply the `X-Real-IP` header for
  logging. Empty means the header is ignored and the socket address is logged.



