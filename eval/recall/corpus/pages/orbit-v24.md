---
id: page_orbit_v24
title: Orbit v2.4 upgrade
kind: runbook
aliases:
  - Orbit v2.4
created: "2025-12-01"
updated: "2026-09-14"
status: active
sensitivity: normal
summary: "Orbit v2.4 changes the queue format; drain workers before upgrading."
---
Orbit v2.4 introduces a new queue encoding. Old workers cannot read it, so drain the queue and stop every worker before the upgrade.
The schema change takes about four minutes on our data. Downgrading requires restoring the snapshot taken beforehand.

## Evidence

- [Capture](../sources/2026/09/src_01KD0000000000000Z00002HN0-journal.md)

Related: [review-etiquette](review-etiquette.md)
