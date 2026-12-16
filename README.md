# GitHub Actions Exporter

Ein Go-Dienst liest Workflow-Läufe und Jobs über die GitHub REST API und stellt
Prometheus-Metriken bereit. Grafana visualisiert die von Prometheus gespeicherten
Zeitreihen. Der Exporter benötigt keine eingehenden Verbindungen von GitHub,
keine Webhooks und keine eigene Datenbank.

## GitHub App einrichten

1. Eine GitHub App erstellen und den Webhook deaktivieren.
2. Repository-Berechtigung **Actions: Read-only** vergeben; **Metadata: Read-only**
   ist für die Repository-Auswahl erforderlich.
3. Die App auf dem Benutzer- oder Organisationskonto für die gewünschten
   Repositories installieren. Neue für die Installation freigegebene Repositories
   werden automatisch entdeckt.
4. App-ID und Installation-ID notieren und einen privaten Schlüssel für die App
   erstellen. Die Installation-ID steht in der URL der Installationseinstellungen.

Der private Schlüssel wird als vollständiger, mehrzeiliger PEM-Inhalt in der
Umgebungsvariable `GITHUB_APP_PRIVATE_KEY` übergeben. Er gehört nicht ins Repository,
in Logs oder in ein Container-Image. Umgebungsvariablen können von entsprechend
berechtigten Prozessen und über die Container-Verwaltung eingesehen werden.

## Lokaler Compose-Stack

Voraussetzungen: Docker mit Compose-Plugin und eine installierte GitHub App.
In einer Shell die Zugangsdaten setzen und den Stack starten:

```sh
export GITHUB_APP_ID=12345
export GITHUB_APP_INSTALLATION_ID=67890
export GITHUB_APP_PRIVATE_KEY="$(cat /sicherer/pfad/github-app.pem)"
export GRAFANA_ADMIN_PASSWORD='ein-lokales-passwort'
docker compose -f deploy/compose/compose.yml up --build
```

Die Datei wird hier nur als Quelle für die Umgebungsvariable gelesen; der
Exporter benötigt keinen Datei-Mount. Keine echten Schlüssel in `.env`, Befehle,
Issues oder Logs einchecken. Insbesondere können `docker inspect` und
`docker compose config` den Schlüssel offenlegen.

- Grafana: <http://localhost:3000>, Benutzer `admin`, Passwort wie oben gesetzt.
  Die Dashboards **GitHub Actions**, **GitHub Actions – Smoke E2E** und
  **GitHub Actions – E2E Jobs** sowie die Prometheus-Datenquelle sind provisioniert.
- Prometheus: <http://localhost:9090>
- Exporter: <http://localhost:9101/metrics>; `/healthz` prüft den Prozess,
  `/readyz` wird nach dem ersten vollständig erfolgreichen Abruf bereit.

Alle Ports sind für den lokalen Test an `127.0.0.1` gebunden. Ohne gesetztes
`GRAFANA_ADMIN_PASSWORD` ist das lokale Passwort `admin`; diesen Stack daher
nicht unverändert öffentlich bereitstellen. Prometheus- und Grafana-Daten liegen
in Docker-Volumes. `docker compose -f deploy/compose/compose.yml down` beendet
den Stack, ohne die Volumes zu löschen.

## Konfiguration

| Variable | Standard | Bedeutung |
|---|---|---|
| `GITHUB_APP_ID` | erforderlich | Numerische GitHub-App-ID |
| `GITHUB_APP_INSTALLATION_ID` | erforderlich | Numerische Installations-ID |
| `GITHUB_APP_PRIVATE_KEY` | erforderlich | Vollständiger PEM-Inhalt |
| `POLL_INTERVAL` | `5m` | Pause zwischen vollständigen Abrufen |
| `LOOKBACK` | `24h` | Erfassungsfenster ab Erstellungszeit des Workflow-Laufs |
| `BRANCHES` | `default,main` | Default-Branch je Repository und `main`; `*` für alle oder kommagetrennte Namen, optional mit `default` |
| `LISTEN_ADDR` | `:9101` | HTTP-Bind-Adresse |
| `LOG_LEVEL` | `info` | `debug`, `info`, `warn` oder `error` |
| `GITHUB_API_URL` | `https://api.github.com` | HTTPS-API-Basis; GitHub Enterprise Server ist nicht Teil des MVP |

Im Compose-Stack werden die Pflichtvariablen sowie `GITHUB_API_URL`, `POLL_INTERVAL`,
`LOOKBACK`, `BRANCHES` und `LOG_LEVEL` weitergegeben. Der Exporter verarbeitet bis zu vier
Repositories parallel, fragt alle Seiten ab und versucht temporäre API-Fehler
und erkennbare Rate-Limits erneut. Fehler werden protokolliert; bei einem
unvollständigen Abruf bleiben die letzten vollständigen Daten sichtbar.

## Metriken und Grenzen

Der Exporter meldet das letzte abgeschlossene Ergebnis und dessen Laufzeit auf
Workflow- und Job-Ebene sowie beobachtete Abschlüsse nach Ergebnis. Für laufende
Workflow-Versuche werden Job-Status bei jedem Poll geladen; abgeschlossene
Job-Ergebnisse erscheinen nach Abschluss des zugehörigen Workflow-Versuchs.
Dadurch entstehen zusätzliche GitHub-API-Aufrufe. IDs einzelner
Läufe und Jobs werden nicht als Labels verwendet; viele Branches oder dynamische
Jobnamen können trotzdem viele Zeitreihen erzeugen.

Die Workflow-Laufzeit ist eine **Näherung**: GitHub liefert dafür
`updated_at - run_started_at`; spätere Aktualisierungen können sie beeinflussen.
Die Job-Laufzeit verwendet `completed_at - started_at`. Fehlen Zeitstempel,
wird die jeweilige Laufzeit nicht ausgegeben. Letzte Ergebnisse beziehen sich
auf abgeschlossene Versuche innerhalb des Lookback-Fensters.

Der Zustand und die Zähler liegen nur im Speicher. Beim ersten erfolgreichen
Abruf nach jedem Start werden vorhandene Abschlüsse als bekannt markiert, aber
nicht gezählt. Prometheus kann deshalb Zählungen und Erfolgsquoten nicht
lückenlos garantieren: etwa bei Ausfällen, Neustarts, vor dem ersten Scrape
neuer Zeitreihen oder wenn Läufe das Lookback-Fenster verlassen. Wiederholungen
von Läufen, deren ursprüngliche Erstellung außerhalb des Fensters liegt, und
lang laufende Workflows außerhalb des Fensters werden nicht erfasst. Für
vollständige Historie wäre persistenter Zustand und ein anderer Abgleich nötig.
Abgebrochene und übersprungene Ausführungen werden getrennt gezählt und nicht
in die Erfolgsquote aus `success / (success + failure)` einbezogen.

`github_exporter_last_successful_poll_timestamp_seconds` und
`github_exporter_poll_errors_total` helfen dabei, veraltete Daten zu erkennen.
`/readyz` meldet nur, ob seit dem Start mindestens ein vollständiger Abruf
gelungen ist; spätere Fehler machen den Endpunkt nicht wieder unbereit.

### Smoke-Dashboard

Das separate Dashboard zeigt Workflows, deren Name unabhängig von Groß- und
Kleinschreibung `smoke` enthält. Repository und Workflow sind auswählbar. Es
zeigt das letzte beobachtete abgeschlossene Ergebnis, nicht abgeschlossene
Ausführungen und eine Status-Timeline. Standardmäßig werden der Default-Branch
jedes Repositorys und `main` erfasst. Für ausschließlich Default-Branches
`BRANCHES=default` setzen; das Dashboard selbst kann den Default-Branch nicht
aus den vorhandenen Metriken ableiten. Branches werden separat angezeigt.

Die Timeline zeigt von Prometheus beobachtete Zustandsintervalle, keine vollständige
Liste einzelner Läufe. Zwischen Polls oder Scrapes können Läufe fehlen. Aktuelle
Werte enthalten nur Läufe im `LOOKBACK`-Fenster, historische Werte nur den von
Prometheus aufbewahrten Zeitraum. Keine Daten bedeuten unbekannt, nicht Erfolg.
Der Exporter zählt wartende und laufende Versuche gemeinsam als nicht abgeschlossen.
Die Frischeanzeige warnt vor fehlgeschlagenen oder veralteten Abrufen; ihre Grenze
ist im Dashboard einstellbar und standardmäßig 900 Sekunden. Bei verändertem
`POLL_INTERVAL` sollte sie entsprechend angepasst werden.

### E2E-Job-Dashboard

**GitHub Actions – E2E Jobs** zeigt Jobs, deren Name unabhängig von Groß- und
Kleinschreibung `e2e` oder `playwright` enthält. Repository, Workflow und Job sind auswählbar.
Angezeigt werden das letzte abgeschlossene Ergebnis, die Anzahl nicht
abgeschlossener Jobs, die letzte Job-Laufzeit, eine Status-Timeline und die
Frische des Exporters. Ein Job-Ergebnis erscheint erst nach Abschluss seines
zugehörigen Workflow-Versuchs. Nicht abgeschlossene Jobs umfassen laufende und
wartende Jobs; fehlende Daten bedeuten nicht null oder Erfolg.

Wie beim Smoke-Dashboard werden standardmäßig Default-Branches und `main`
erfasst; `BRANCHES=default` beschränkt die Auswahl auf Default-Branches.
Eine bereits gesetzte `BRANCHES`-Variable überschreibt den Standard; für
zusätzliche Branches beispielsweise `BRANCHES=default,main,release` setzen.
Die Timeline zeigt beobachtete
Zustandsintervalle statt einer vollständigen Liste einzelner Läufe. Polling- und
Scrape-Abstände, `LOOKBACK` und die Prometheus-Aufbewahrung begrenzen die Daten.
Die Abfragen erwarten die mitgelieferte Prometheus-Scrape-Konfiguration: Das
Exporter-Label `job` wird wegen des gleichnamigen Scrape-Labels als
`exported_job` gespeichert. Nach einem Update muss der Exporter neu gebaut
werden, damit die Metrik für nicht abgeschlossene Jobs verfügbar ist.

## Entwicklung

```sh
make build
make test
make vet
```

Die Tests verwenden eine nachgebildete GitHub API und benötigen keine Zugangsdaten.
`make lint` benötigt ein separat installiertes `golangci-lint`.
