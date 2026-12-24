# ADR-003: Public GitHub repository

**Status:** Accepted (2026-12-24)

## Context
The attached Spaces specification asks for a private repository in `all-the-rest`.
The user explicitly decided on 2026-12-24 to create `all-the-rest/spaces` as a **public**
repository (and noted `all-sty-rest`, which does not exist; the existing org is
`all-the-rest`).

## Decision
`https://github.com/all-the-rest/spaces` is public. No secrets, tokens, production `.env`
values, private photographs or customer data are committed. Security-sensitive
configuration lives only in host `.env` and operator-managed infrastructure.

## Consequences
Open-source friendly, matches other repos in `all-the-rest`. Operators must ensure that
issue reports and test fixtures never contain real confidential material; use synthetic
data only.
