package main

type proxyItem struct {
	Listen string `yaml:"listen"`
	Remote string `yaml:"remote"`
	// Token, when set, requires websocket clients to pass the same value in
	// the "token" query parameter (e.g. ws://host:port/path?token=secret).
	Token string `yaml:"token"`
}

type conf struct {
	ProxyConfig []proxyItem `yaml:"proxy_config"`
	// AllowedOrigins is an optional list of browser origins that may open a
	// websocket connection. Requests without an Origin header (non-browser
	// clients) are always allowed; same-origin browser requests are allowed.
	AllowedOrigins []string `yaml:"allowed_origins"`
	// MaxConnections limits the number of concurrent proxied connections.
	// 0 means the default (1024).
	MaxConnections int `yaml:"max_connections"`
	// TrustedProxies lists IPs/CIDRs whose X-Real-IP header is honoured for
	// logging. Empty means the header is always ignored.
	TrustedProxies []string `yaml:"trusted_proxies"`
}
