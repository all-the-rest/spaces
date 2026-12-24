# Skills-Marker

agents-skills-consumed: 31b1fff
geprüft am: 2026-12-24

## Skill-Stand

| Skill | angewendet? | wo im Projekt | offene Position |
|---|---|---|---|
| `project-setup` | ja | `AGENTS.md`, `AGENTS.skills.md`, `ratchet.config.jsonc`, `.githooks/pre-commit` | |
| `project-gates` | ja | `ratchet.config.jsonc`, `ratchet.baseline.json`, `.githooks/pre-commit`, `.github/workflows/ci.yml` | |
| `skills-marker` | ja | `AGENTS.skills.md` (dieser Cursor) | |
| `github-ci-filters` | ja | `.github/workflows/ci.yml` (`paths-ignore`) | |
| `github-deploy` | ja | `.github/workflows/{ci,release,deploy}.yml`, `deploy/compose.yaml`, `docs/{deployment,acceptance-report}.md` | Produktiv-Rollout via GitHub-Pipeline vorbereitet; Host-Voraussetzungen offen (`#24`/`#26`/`#29`) |
| `ghcr-visibility` | ja | `.github/workflows/release.yml` (public GHCR package) | |
| `generated-docs` | ja | `docs/openapi.yaml`, `scripts/check-docs-drift.sh` | |
| `agent-config` | nein | | betrifft globale Maschinenkonfiguration, nicht dieses Repo |
| `build-verify` | ja | `AGENTS.md` § Commit- und Review-Flow | |

## Offen aus dem Bereich `<alter-sha>..<neuer-sha>`

_Kein Vor-Stand: bei einem neu angelegten Projekt gibt es keine Range, weil noch nichts
geprüft werden musste. Dieser Abschnitt wird beim ersten Pull im Skills-Repo angelegt._

## Fortschreiben

1. `agents-skills-consumed` ablesen → `<alt>`.
2. Im Skills-Repo die Range bilden:
   `git -C <skills-repo> log --oneline <alt>..HEAD`
   `git -C <skills-repo> log --name-only --format= <alt>..HEAD -- .agents/skills | sort -u`
3. Jeden betroffenen Skill gegen **dieses** Projekt prüfen (Pflicht, Schwelle, Ausnahme,
   Konvention oder Kommando, das hier gilt). `angewendet` heißt: am Code geprüft.
4. Form und Bezugsrahmen-Regel: Skill `skills-marker`, `SKILL.md` →
   „Bezugsrahmen-Regel" (ID + Datei + Anker, ohne Zeilennummer) und
   `references/notes.md` § „Der Bezugsrahmen".
5. Erst wenn für jeden Skill aus der Range eine Zeile steht: Cursor auf
   `git -C <skills-repo> rev-parse --short HEAD` und Datum setzen, Abschnitte ersetzen.
6. Bei Regeldrift: eingebettete Regeln in `~/.config/opencode/AGENTS.md` gegen
   `.agents/rules/*` prüfen und `touch ~/.config/opencode/opencode.jsonc`.
