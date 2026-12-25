# Spaces

Ressourcenschonende, selbst gehostete, mehrmandantenfähige Plattform zur Erstellung,
Speicherung, Versionierung, Veröffentlichung und kontrollierten Freigabe statischer
Webseiten. Die primäre fachliche Schnittstelle ist ein **Remote-MCP-Server** für
KI-Agenten; eine schlanke Verwaltungsoberfläche und eine REST API ergänzen ihn.

Spaces macht keine fachlichen Vorgaben für Inhalte oder Gestaltung: Der Agent gestaltet,
Spaces stellt die Infrastruktur bereit.

## Architektur auf einen Blick

- **Ein Prozess / ein Container / ein Datenverzeichnis / eine SQLite-Datenbank (WAL)**
- Go ≥ 1.27 (Standardbibliothek bevorzugt), `modernc.org/sqlite` (CGO-frei),
  offizielles Go MCP SDK (Streamable HTTP), Svelte 5 Runes + TypeScript (`go:embed`)
- Kein Node.js, Redis, externe DB, Object-Storage oder SaaS-Zwang in Produktion
- Inhaltsadressierter SHA-256-Blob-Store mit physischer Deduplizierung
- Manifest-basierter Arbeitsstand, atomare PATCH/SYNC-Operationen, Unified Diff/Patch
- Manuelle und automatische Snapshots (5 min Inaktivität, konfigurierbar)
- Mehrmandantenfähigkeit über Workspaces und konfigurierbare Hostnamen:
  `publish.<domain>/<slug>/`, `share.<domain>/<token>/`, `spaces.all-the.rest`
- Getrennte Origin-/Sicherheitsprofile für Management, API, MCP und ausgelieferte Inhalte
- OIDC (Authentik), widerrufbare MCP-Zugangsschlüssel (Bearer oder zufällige
  `/mcp/<secret>`-URL), OAuth 2.1, granulare Scopes

Details: [`docs/architecture.md`](docs/architecture.md), [`docs/adr/`](docs/adr/),
[`docs/privacy-security.md`](docs/privacy-security.md),
[`docs/resource-benchmarks.md`](docs/resource-benchmarks.md).

## Schnellstart (lokal)

```sh
export PATH=/path/to/go/bin:$PATH
go test ./...
SPACES_DEV=true go run ./cmd/spaces
# Admin: http://127.0.0.1:8080  |  MCP: /mcp  |  API: /api/v1
```

Docker (lokal):

```sh
docker compose -f compose.dev.yaml up -d --build --wait
```

Konfiguration über Umgebungsvariablen, siehe [`.env.example`](.env.example) und
[`docs/deployment.md`](docs/deployment.md).

## Entwicklung & Gates

Siehe [`AGENTS.md`](AGENTS.md). Offene Arbeit liegt in
[GitHub Issues und Meilensteinen](https://github.com/all-the-rest/spaces/milestones).

| Gate | Kommando |
|---|---|
| Go | `gofmt -l .`, `go vet ./...`, `go test -race ./...` |
| Frontend | `pnpm --dir frontend check`, `pnpm --dir frontend test` |
| Agent-Rules | `ratchet check --tier fast -q` |
| E2E | `pnpm --dir frontend e2e` |

## Release & Betrieb

- Release-Meilenstein: `v0.1.0`
- Deployment: GitHub Actions baut ein öffentliches GHCR-Image; der Host-Deploy-Agent
  rollt es per OIDC aus (Details `docs/deployment.md`).
- Backup/Restore: `scripts/backup.sh`, `scripts/restore.sh`, `docs/backup.md`.

## Rechtlicher Hinweis

Spaces ist Privacy by Design / Privacy by Default (Self-Hosting, keine Telemetrie,
keine externen Fonts/CDNs). Technische Maßnahmen allein begründen **keine** vollständige
DSGVO-Konformität; Betreiberentscheidungen und verbleibende Verantwortlichkeiten sind in
[`docs/privacy-security.md`](docs/privacy-security.md) dokumentiert.
