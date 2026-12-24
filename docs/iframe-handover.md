# Prompt für den Rest — iframe-Freigabe für publish-Origins

Den Block unten als Copy-Paste-Prompt für einen Agenten oder Operator verwenden,
der Zugriff auf den Produktionshost `deploy.reisinger.pictures`
(`85.215.43.58`) und den Stack `/opt/stacks/all-the-rest_spaces` hat. Er deckt
Bestätigung, Patch, Header-/Browser-Verifikation und Rollback ab. Siehe
`docs/deployment.md` („iframe embedding allowlist“ und „Patching non-secret env
variables“) sowie `scripts/patch-env.sh` / `scripts/patch-env.test.sh`.

```text
Task: Optional iframe-Freigabe (frame_ancestors) für die publish-Hosts von
Spaces v0.1.2 auf dem Produktionshost deploy.reisinger.pictures (85.215.43.58)
vorbereiten und erst nach expliziter Nutzerfreigabe aktivieren.

Aktueller Stand / Entscheidung 2026-12-24:
  Keine Parent-Origins sind freigeschaltet und keine sollen ohne neue
  Nutzerentscheidung freigeschaltet werden. Standardmäßig (frame_ancestors []
  oder abwesend) verweigert Spaces iframe-Einbettung: X-Frame-Options: DENY
  und CSP frame-ancestors 'none'. Diese Anweisung liefert den unterstützten
  Mechanismus, keine Produktionsänderung.

Stack: /opt/stacks/all-the-rest_spaces (.env root:root 0600, regular file,
  .deploy-repository = all-the-rest/spaces, compose.yaml aus deploy/compose.yaml)
Workspaces: photography (publish.reisinger.pictures / share.reisinger.pictures)
  und all-the-rest (publish.all-the.rest / share.all-the.rest)
Management: spaces.all-the.rest

1. Freigabe bestätigen (Pflicht vor jeder Änderung)
   - Vom Nutzer explizit genehmigte, exakte HTTPS-Parent-Origins einholen
     (z. B. https://parent.example oder https://parent.example:8443).
   - Erlaubt sind nur exakte Origins ohne Wildcard, Pfad, Query, Fragment,
     Leerzeichen, CSP-Metazeichen (z. B. ; oder ,) oder abschließenden Doppelpunkt;
     http:// nur mit SPACES_DEV=true in lokaler Entwicklung.
   - Wenn keine Freigabe vorliegt: nicht patchen, nur Status berichten und stoppen.

2. SPACES_WORKSPACES patchen (nur nach Freigabe)
   - Empfohlen auf dem Host (als root, da .env root:root gehört), aus einem
     Checkout von all-the-rest/spaces:
       sudo bash scripts/patch-env.sh SPACES_WORKSPACES '<JSON>' \
         --stack-dir /opt/stacks/all-the-rest_spaces
     '<JSON>' ist die vollständige Array-Konfiguration BEIDER Workspaces
     (erforderlich: id, name, base_domain, publish_host, share_host; optional:
     classification_policy, security_profile, frame_ancestors). Nur beim
     gewünschten Workspace die genehmigten Origins in frame_ancestors eintragen,
     beim anderen "frame_ancestors":[] belassen. Beispiel mit Platzhalter
     https://parent.example (vor dem Ausführen durch die genehmigte Origin
     ersetzen):
     [{"id":"photography","name":"Workspace Photography","base_domain":"reisinger.pictures","publish_host":"publish.reisinger.pictures","share_host":"share.reisinger.pictures","classification_policy":"confirm","security_profile":"confidential","frame_ancestors":[]},{"id":"all-the-rest","name":"Workspace All the Rest","base_domain":"all-the.rest","publish_host":"publish.all-the.rest","share_host":"share.all-the.rest","classification_policy":"permissive","security_profile":"interactive","frame_ancestors":["https://parent.example"]}]
   - Alternative: Authentik-authentifiziertes PUT /v1/env/all-the-rest_spaces
     gegen https://deploy.reisinger.pictures. Ein GitHub-Actions-OIDC-Token
     (audience=deploy-vps) funktioniert NUR für /v1/deploy: /v1/env/<stack>
     liegt hinter Authentik Outpost und antwortete auf PATCH und PUT mit
     HTTP 302 auf /authorize. Kein Actions-Only-Workaround, keine Outpost-
     Änderung ohne separate Entscheidung.
   - Das Skript prüft Eigentümerschaft, Regular-File, 0600 und
     .deploy-repository, validiert fail-closed, legt vor dem atomaren Ersetzen
     .env.patch-backup.<UTC-Stamp> (0600) an, erhält alle anderen Zeilen
     byte-for-byte und startet danach neu:
       docker compose -p all-the-rest_spaces -f /opt/stacks/all-the-rest_spaces/compose.yaml up -d --wait
   - Ausgabe enthält nur Variablennamen, Backup-Pfad, Status und Rollback-Hinweis.
     Niemals Values oder Secrets ausgeben, keine .env-Inhalte in Logs/Antworten/
     Commits. Optional --no-restart für Patch ohne Neustart.

3. Verifikation
   - Health:
       curl -fsS -H 'Host: spaces.all-the.rest' http://127.0.0.1:8080/readyz
     (muss "ready" enthalten; äquivalent curl -fsS https://spaces.all-the.rest/readyz)
   - Publish-Header NUR auf den publish-Hosts des Workspaces mit genehmigten
     Origins (z. B. eine echte veröffentlichte Seite oder /robots.txt):
       curl -sSI https://publish.all-the.rest/<published-path>       # all-the-rest
       curl -sSI https://publish.reisinger.pictures/<published-path> # photography
     Erwartung für jeden gepatchten Workspace: Content-Security-Policy enthält
     frame-ancestors <dort genehmigte Origins>, und X-Frame-Options ist ABWESEND.
     Erwartung für jeden NICHT gepatchten Workspace (frame_ancestors: []):
     X-Frame-Options: DENY und CSP frame-ancestors 'none' — nicht „reparieren“,
     sondern nur den tatsächlich freigegebenen Workspace geprüft haben.
   - Admin/Share-Header bleiben hart:
       curl -sSI https://spaces.all-the.rest/readyz
       curl -sSI https://share.all-the.rest/<path>
       curl -sSI https://share.reisinger.pictures/<path>
     Erwartung: X-Frame-Options: DENY und CSP frame-ancestors 'none'.
   - Keine Caddy-Änderung nötig: der snippet (security_headers) setzt kein
     X-Frame-Options. Falls eine eigene Edge-Regel DENY setzt, für publish-Sites
     entfernen (z. B. header -X-Frame-Options), admin/share unverändert lassen.

4. Echter Browser-Test
   - Auf einer genehmigten Parent-Seite ein <iframe> auf eine veröffentlichte
     publish.*-Seite laden: muss sichtbar sein, keine CSP-/XFO-Blockade in der
     Browser-Konsole.
   - Auf einer nicht genehmigten Origin denselben iframe testen: muss blockiert
     werden.
   - Einbetten von spaces.all-the.rest, share.all-the.rest und
     share.reisinger.pictures muss weiterhin blockiert sein.

5. Rollback (bei unerwünschtem Verhalten oder fehlender Freigabe)
   - Backup-Pfad aus der Skriptausgabe verwenden:
       cp -- <backup> /opt/stacks/all-the-rest_spaces/.env
       docker compose -p all-the-rest_spaces -f /opt/stacks/all-the-rest_spaces/compose.yaml up -d --wait
       curl -fsS -H 'Host: spaces.all-the.rest' http://127.0.0.1:8080/readyz
   - Danach prüfen, dass publish.* wieder X-Frame-Options: DENY /
     CSP frame-ancestors 'none' liefert. Backup-Dateien nicht löschen, solange
     die Freigabe nicht abschließend bestätigt ist.

6. Sicherheitsregeln
   - Keine Secret-Werte, keine .env-Zeilen mit Secrets und keine OIDC-Tokens
     in stdout/stderr, Logs, Issues, PRs oder Commits ausgeben.
   - Nur Variablennamen, Backup-Pfad und Status berichten.
```
