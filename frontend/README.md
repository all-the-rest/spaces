# Spaces Admin UI

Minimalistische, deutsche Verwaltungsoberfläche für Spaces (Svelte 5 Runes + TypeScript, Vite).
Keine externen Fonts, CDNs oder Laufzeit-Abhängigkeiten; der statische Build wird in
`internal/ui/dist` eingebettet und vom Go-Binary ausgeliefert.

## Entwicklung

```sh
pnpm install
pnpm --dir frontend dev        # Vite Dev-Server (API über Proxy oder同源 Go-Server)
pnpm --dir frontend check      # svelte-check (strict TypeScript)
pnpm --dir frontend test       # Vitest (API-Client, Dateibaum, Diff/Formatierung)
pnpm --dir frontend build      # statischer Build nach frontend/dist
pnpm --dir frontend e2e        # Playwright E2E (SPACES_E2E_BASE_URL konfigurierbar)
```

Nach `build` den Inhalt von `frontend/dist` nach `internal/ui/dist` kopieren (index.html + assets/).

## Authentifizierung

Die UI nutzt das Session-Cookie `spaces_session` und den CSRF-Token aus `GET /auth/me`
(`X-CSRF-Token` bei allen schreibenden Anfragen). Bei OIDC-Anmeldung führt `/auth/oidc/redirect`
zum Identitätsanbieter; alternativ funktioniert ein Bearer-API-Schlüssel.

## E2E

`SPACES_E2E_BASE_URL` auf die Basis-URL einer laufenden Instanz setzen (Standard:
`http://127.0.0.1:8080`). Die Tests mit `@smoke` und `@regression` mocken die REST-Antworten
und prüfen die kritischen Oberflächenabläufe.
