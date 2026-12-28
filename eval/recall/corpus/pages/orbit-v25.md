---
id: page_orbit_v25
title: Orbit v2.5 upgrade
kind: runbook
aliases:
  - Orbit v2.5
created: "2025-12-01"
updated: "2026-10-19"
status: active
sensitivity: normal
summary: "Orbit v2.5 supports rolling upgrades but drops the legacy webhook signature."
---
Orbit v2.5 can be upgraded one worker at a time without draining.
It removes the legacy webhook signature, so receivers must verify the new header first. Check the receivers page of the dashboard for clients still using the old one.

## Evidence

- [Capture](../sources/2026/10/src_01KD0000000000000Z00002SCF-meeting_note.md)

Related: [invoicing](invoicing.md)
