# Spaces — Projektregeln

Regeln dieser Ebene. Was nur ein Verzeichnis betrifft, gehört in die
`AGENTS.md` **dieses** Verzeichnisses — sie wird geladen, wenn eine Datei
daraus gelesen wird.

Ein Plan in `docs/plans/` beginnt mit `**Status:** Plan | In Arbeit | Done |
Empfehlung, nicht implementiert`.

## Sprache & Zweck

- Code, Kommentare und Doku: EN (deutsche Fachbegriffe in Doku erlaubt); Admin-UI: DE.
- Spaces ist eine ressourcenschonende, selbst gehostete, mehrmandantenfähige
  Plattform für statische Webseiten mit Remote-MCP als primärer Schnittstelle.
- Keine fachlichen Vorgaben für Inhalte oder Gestaltung der Webseiten.

## Offene Arbeit & Dokumentation

- **GitHub Issues sind der Tracker**: offene Arbeit, Review-Notizen und Session-Tracking
  liegen in Issues und Meilensteinen, nie in einer lokalen Todo-Datei.
- Commits referenzieren Issues (`Closes #N` / `Refs #N`) und tragen einen `Verify:` Footer.
- `docs/` = permanenter SOLL-Zustand (Architektur, ADRs, Datenmodell, API-Verträge,
  Datenschutz, Deployment, Benchmarks). `docs/plans/` = zeitgebundene Pläne mit Statuszeile.
- Fakten aus Code/Daten werden generiert und per Drift-Gate geprüft; Begründungen sind
  handgeschrieben (Hidden Skill `generated-docs`).

## DoD — Tests je Stack

- Backend (Go): `go test ./...` — Unit- und Integrationstests für jede Kernfunktion.
- Frontend (Svelte 5/TS): `svelte-check`, `vitest run`.
- UI/End-to-End: Playwright mit `{ tag: [...] }` (`@smoke` kritischer Pfad,
  `@regression` vor Deploy, `@feature:<name>` für Features).
- Bugfixes benötigen einen Regressionstest; Refactorings ohne neue Tests begründen.
- Patch-/Diff-, Blob-, Snapshot-, Freigabe- und Dedup-Logik benötigen explizite
  Konflikt-, Negativ- und Persistenztests.

## Quality Gates

| Gate | Kommando |
|---|---|
| Format Go | `gofmt -l .` (Ausgabe leer) |
| Vet / Build | `go vet ./...`, `go build ./...` |
| Backend-Tests | `go test -race ./...` |
| Frontend | `pnpm --dir frontend check && pnpm --dir frontend test` |
| Gates | `ratchet check --tier fast -q` |
| Image | `docker build -t spaces:test .` |
| E2E | `pnpm --dir frontend e2e` |

Canonical Agent-Rule Gates: `ratchet.config.jsonc` (`{ "preset": "agent-rules" }`),
`ratchet.baseline.json`, `.githooks/pre-commit`, CI-Job `ratchet`.
Keine `any`, `@ts-ignore`, `eslint-disable`; sicheres Patchen (jede
Search/Replace-Operation validieren); keine vorbestehenden Fehler; max. 3
Fix-Versuche, dann an den Nutzer zurückgeben.

## Ressourcen- und Sicherheitsregeln

- Ziel: <32 MiB RSS Leerlauf, <64 MiB bei gewöhnlicher Nutzung, nahezu 0 % CPU
  im Leerlauf, kleiner Produktions-Image, Startzeit minimal.
- Große Dateien immer streaming; nie vollständig in den RAM laden.
- Keine permanenten Polling-Schleifen, Daemons pro Projekt oder unnötige
  Hintergrundprozesse; zentraler bedarfsgesteuerter Scheduler.
- Ein Server-Binary, ein Anwendungscontainer, ein persistentes Datenverzeichnis,
  eine SQLite-Datenbank (WAL), kein Node/Redis/Objekt-Speicher in Produktion.
- Hochgeladenes HTML/JS ist nicht vertrauenswürdig; Management/API/MCP von
  `publish.*`/`share.*` trennen; geschützte Inhalte nie öffentlich cachen.
- Keine Telemetrie, keine externen Fonts/CDNs, keine Zugangsdaten/Tokens in Logs.
- Privatsphäre: Self-Hosting, datensparsame Logs, konfigurierbare Aufbewahrung,
  Export/Löschung, dokumentierte Dedup-/GC-Semantik.

## Commit- und Review-Flow

Build-Verify-Flow (Hidden Skill `build-verify`): Pull → Implementierung → ein
Commit → Review der ungepushten Range durch einen anderen Agenten → ggf. Amend →
Push + CI. `Verify:` Footer mit konkreten Gate-Ergebnissen; keine
Gate-Änderung gemeinsam mit Produktcode in einem Commit.
