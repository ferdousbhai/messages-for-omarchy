module github.com/ferdousbhai/messages-for-omarchy/sigcli

go 1.27.0

// The shared packages (internal/skill, watch, delegate, …) come from the
// repository this directory sits in, never from a published version.
replace github.com/ferdousbhai/messages-for-omarchy => ../

require (
	github.com/ferdousbhai/messages-for-omarchy v0.0.0-00010101000000-000000000000
	github.com/google/uuid v1.6.0
	github.com/mattn/go-sqlite3 v1.14.55
	github.com/rs/zerolog v1.35.1
	go.mau.fi/mautrix-signal v0.2612.1-0.20261221160508-1787a9fd7377
	go.mau.fi/util v0.12.0
	golang.org/x/sys v0.51.0
	google.golang.org/protobuf v1.36.12
)

require (
	github.com/coder/websocket v1.8.16 // indirect
	github.com/mattn/go-colorable v0.1.16 // indirect
	github.com/mattn/go-isatty v0.0.24 // indirect
	github.com/mattn/go-pointer v0.0.1 // indirect
	github.com/petermattis/goid v0.0.0-20261216001037-62aa10022a66 // indirect
	github.com/tidwall/gjson v1.21.3 // indirect
	github.com/tidwall/match v1.2.0 // indirect
	github.com/tidwall/pretty v1.3.1 // indirect
	golang.org/x/crypto v0.62.0 // indirect
	golang.org/x/exp v0.0.0-20261214193729-c46b427933ef // indirect
	golang.org/x/net v0.65.0 // indirect
	golang.org/x/sync v0.25.0 // indirect
	golang.org/x/term v0.49.0 // indirect
	golang.org/x/text v0.45.0 // indirect
	google.golang.org/genproto/googleapis/rpc v0.0.0-20260921155816-b14227669459 // indirect
	google.golang.org/grpc v1.86.0 // indirect
)
