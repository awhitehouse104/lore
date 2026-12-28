---
id: page_heron_63
title: Heron 6.3 evaluation
kind: evaluation
aliases:
  - Heron 6.3
created: "2025-12-01"
updated: "2026-08-09"
status: active
sensitivity: normal
summary: "Heron 6.3: tool calls fixed, 88 on extraction, 3.10 per million tokens."
---
Heron 6.3 scored 88 on our extraction suite and kept every argument in nested tool calls.
Input costs 3.10 per million tokens. Median latency rose to 2.6 seconds.

Verdict: default for unattended tool use; keep a cheaper model for bulk summaries.

## Evidence

- [Capture](../sources/2026/08/src_01KD0000000000000Z000029XH-finding.md)

Related: [labeling-workflow](labeling-workflow.md)
