---
id: page_expiring_pages
title: Expiring pages
kind: decision
aliases:
  - page expiration
created: "2025-12-01"
updated: "2026-06-26"
status: active
sensitivity: normal
summary: "Volatile pages declare an expiry date and are pruned once nothing links to them."
---
Price lists, event watchlists, and temporary experiments declare the day after which they stop being useful.
Pruning is a dry run by default. A page is kept while a surviving page links to it or while its content is not committed.

We rejected automatic archiving because archived clutter still shows up in searches.

## Evidence

- [Capture](../sources/2026/06/src_01KD0000000000000Z00001TEK-journal.md)

Related: [sourdough](sourdough.md)
