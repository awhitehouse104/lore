---
id: page_backup_rotation
title: Backup rotation
kind: runbook
aliases:
  - offsite copies
created: "2025-12-01"
updated: "2026-01-01"
status: active
sensitivity: normal
summary: "Nightly encrypted snapshots with an offsite copy and a quarterly restore drill."
---
Encrypted snapshots run every night at 02:00 and keep fourteen daily, eight weekly, and twelve monthly generations.
The weekly generation is replicated to an independent provider in another region.

## Restoring

Every quarter one randomly chosen snapshot is restored onto a spare host and its checksums are compared. The last drill took 41 minutes, mostly waiting on the network.
Passphrases live in the sealed envelope, never next to the archives.

## Open concern

Replication lag is only noticed when somebody looks; an alarm for a missing weekly copy is still to be built.

## Evidence

- [Capture](../sources/2026/01/src_01KD0000000000000Z00000KS8-meeting_note.md)

Related: [heron-63](heron-63.md)
