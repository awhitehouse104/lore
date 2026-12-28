---
id: page_heron_61
title: Heron 6.1 evaluation
kind: evaluation
aliases:
  - Heron 6.1
created: "2025-12-01"
updated: "2026-07-04"
status: active
sensitivity: normal
summary: "Heron 6.1: strong summarizer, weak at tool calls, 2.40 per million tokens."
---
Heron 6.1 scored 71 on our extraction suite. It summarizes meeting notes well but drops arguments in nested tool calls.
Input costs 2.40 per million tokens. Median latency was 1.9 seconds.

Verdict: acceptable for summaries, not for unattended tool use.

## Evidence

- [Capture](../sources/2026/07/src_01KD0000000000000Z00002262-meeting_note.md)

Related: [query-tuning](query-tuning.md)
