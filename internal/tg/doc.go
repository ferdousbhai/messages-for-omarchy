// Package tg is the Telegram connection layer: the owner's own account as a
// user client (not a bot), linked as its own device, on top of gotd/td. It
// hides gotd behind a small Client and plain Go types, so the rest of the
// program does not depend on gotd.
//
// Rules this package enforces. They come from Telegram's API terms and from
// the owner, and none of them is optional:
//
//   - Each user brings their own api_id and api_hash from my.telegram.org.
//     The package ships none and has no default; New refuses to start without
//     them, and refuses the api_ids of Telegram's own apps (options.go).
//   - The device model, system version and app version sent to Telegram
//     describe this tool. They are passed in, and New rejects strings that
//     imitate an official client (options.go).
//   - Passive by default. Nothing here marks a message or chat as read, sends
//     typing, or sets the account online; a guard below every request refuses
//     those methods even if a later change tries to call one (passive.go).
//     The one exception is MarkRead, which the owner asks for by name
//     (`tgcli mark-read`): it alone gets a chat's read request past the guard.
//   - Self-destructing (view-once / timed) media is never fetched: conversion
//     keeps its timer and drops its file location, so there is nothing a
//     download could ask for (convert.go, media.go).
//   - Gentle. Every request passes a rate limiter and a flood-wait handler
//     that waits and retries up to a bound and returns *FloodWaitError beyond
//     it (gentle.go). Downloads are cancellable (media.go); how many run
//     at once is the caller's to bound.
//
// Files in Options.Dir, all private to the user: session.json (gotd's
// session), account.json (who is signed in), updates.json (update state:
// pts, qts, seq, date and each channel's pts) and peers.json (every peer
// seen, with the access hash Telegram requires to address it).
package tg
