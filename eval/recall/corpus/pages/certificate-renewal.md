---
id: page_certificate_renewal
title: Certificate renewal
kind: runbook
aliases:
  - ACME
created: "2025-12-01"
updated: "2026-02-06"
status: active
sensitivity: normal
summary: "Automated TLS issuance; maximum lifetimes shrink to 47 days."
---
All public endpoints get TLS certificates from an automated issuer with DNS validation. Renewal is attempted at two thirds of the lifetime.
The browser forum schedule cuts maximum certificate lifetimes to 47 days, so any manual step will eventually cause an outage.

## Exceptions

The label printer only accepts uploaded certificates. It sits behind the reverse proxy, which terminates TLS on its behalf.

## Evidence

- [Capture](../sources/2026/02/src_01KD0000000000000Z00000VGQ-finding.md)

Related: [orbit-v24](orbit-v24.md)
