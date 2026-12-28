---
id: page_service_language
title: Service language choice
kind: decision
aliases:
  - Go
created: "2025-12-01"
updated: "2026-06-01"
status: active
sensitivity: normal
summary: "New services are written in one compiled language with a small standard toolkit."
---
New backend services use a single compiled language: static binaries, quick builds, and a standard library that covers HTTP and JSON.
Scripting stays in Python for data work. We rejected a second systems language because nobody had time to review it well.

Goroutine leaks are the most frequent review finding, so every spawned task needs an owner and a way to stop.

## Evidence

- [Capture](../sources/2026/06/src_01KD0000000000000Z000074JX-meeting_note.md)

Related: [seed-grants](seed-grants.md)
