---
id: page_query_tuning
title: Database query tuning
kind: domain
aliases:
  - slow queries
created: "2025-12-01"
updated: "2026-03-12"
status: active
sensitivity: normal
summary: "Partial and covering indexes fixed the slow order report."
---
The order report scanned the whole table because the planner had stale statistics. Refreshing statistics and adding a partial index on open orders cut it from 14 seconds to 200 milliseconds.

## Rules

- Read the execution plan before adding an index.
- Every index slows writes; drop the ones with no scans after a month.
- The DB server has 16 GB of memory, so keep hot indexes below that.

## Evidence

- [Capture](../sources/2026/03/src_01KD0000000000000Z00003RAB-finding.md)

Related: [contractor-onboarding](contractor-onboarding.md)
