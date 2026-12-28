---
id: page_labeling_workflow
title: ML labeling workflow
kind: process
aliases:
  - annotation
created: "2025-12-01"
updated: "2026-04-17"
status: active
sensitivity: normal
summary: "Two annotators per item, adjudicate disagreement, freeze the test split."
---
Every item gets two independent annotators; a third adjudicates disagreements. Agreement below 0.7 means the guideline is ambiguous and must be rewritten before labeling continues.
Freeze the test split before any training run. ML experiments may only touch the development split.

## Evidence

- [Capture](../sources/2026/04/src_01KD0000000000000Z0000401T-journal.md)

Related: [postmortems](postmortems.md)
