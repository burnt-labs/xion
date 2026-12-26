---
title: SDK shutdown requires idempotent service closure
type: dependency
scope: ["app/**", "indexer/**"]
confidence: 0.96
sources: [904]
updated: 2026-12-26
---
Shutdown may invoke application closure twice under SDK v0.55; owned resources must tolerate repeated `Close` calls without closing their backing handles again.
`indexer/streaming.go:123-129` guards Pebble closure with `sync.Once` and caches the first error; its comment identifies Pebble's second-close panic.
`app/trace_store.go:129-138` uses the same pattern for the trace file, with repeated-close coverage in `TestStoreTracerCloseIsIdempotent`.
The checked-out `WasmApp.Close` still calls `BaseApp.Close` on every invocation (`app/app.go:1237-1255`); child guards do not protect that call. PR #904 adds an application-level guard.
Review lifecycle changes at the application boundary as well as each owned service, preserving the first close result on subsequent calls.
