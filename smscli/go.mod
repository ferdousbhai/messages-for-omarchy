module github.com/ferdousbhai/messages-for-omarchy/smscli

go 1.27.0

toolchain go1.27.5

replace github.com/ferdousbhai/messages-for-omarchy => ../

require (
	github.com/coder/websocket v1.8.17
	github.com/ferdousbhai/messages-for-omarchy v0.0.0-00010101000000-000000000000
	github.com/godbus/dbus/v5 v5.2.4
	github.com/rs/zerolog v1.35.1
	go.mau.fi/mautrix-gmessages v0.2612.1-0.20261222153721-9c9295b99c3d
	go.mau.fi/util v0.12.1-0.20261216160501-f1666fa6a536
	google.golang.org/protobuf v1.36.12
)

require (
	github.com/google/uuid v1.6.0 // indirect
	github.com/mattn/go-colorable v0.1.16 // indirect
	github.com/mattn/go-isatty v0.0.24 // indirect
	golang.org/x/crypto v0.62.0 // indirect
	golang.org/x/exp v0.0.0-20261221221335-b60be12c2001 // indirect
	golang.org/x/net v0.65.0 // indirect
	golang.org/x/sys v0.51.0 // indirect
	golang.org/x/term v0.49.0 // indirect
	golang.org/x/text v0.45.0 // indirect
)
