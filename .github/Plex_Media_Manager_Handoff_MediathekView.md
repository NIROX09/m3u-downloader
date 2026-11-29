# Handoff-Plan: MediathekView in den Plex Media Manager integrieren

**Projekt:** Plex Media Manager\
**Entwicklungsumgebung:** Windows 11, VS Code, GitHub Copilot\
**Bestehendes Backend:** Go\
**Datenbank:** SQLite mit WAL\
**Zielsystem:** Synology DS1525+ mit Plex Media Server

------------------------------------------------------------------------

## 1. Projektziel

Der Plex Media Manager soll um MediathekView als zusätzliche
Medienquelle erweitert werden.

Neben den bereits vorhandenen IPTV-Funktionen sollen frei verfügbare
Inhalte der öffentlich-rechtlichen Mediatheken gesucht, verwaltet und
heruntergeladen werden können. Unterstützt werden sowohl **Filme als
auch Serien und einzelne Serienepisoden**.

Die Mediathek-Funktion soll sich in die bestehende Anwendung einfügen:

-   Eigener Navigationsbereich „Mediatheken"
-   Getrennte Ansichten für Filme und Serien
-   Gemeinsame Download- und Warteschlangensteuerung
-   Paralleler Betrieb mit IPTV-Downloads
-   Download zunächst auf den lokalen PC
-   Anschließende Übertragung fertiger Dateien auf das NAS
-   Automatische Zuordnung zur vorhandenen Plex-Ordnerstruktur

**Wichtig:** Die bestehende IPTV-Funktionalität darf durch die
Erweiterung nicht beeinträchtigt werden.

## 2. Grundlegende Projektarchitektur

Der Plex Media Manager verwaltet langfristig drei Medienquellen:

1.  IPTV
2.  MediathekView
3.  Disc-Digitalisierung

Alle Quellen sollen dieselbe übergeordnete Verwaltungsoberfläche und
möglichst dieselbe Warteschlangen- und Jobsteuerung verwenden. Die
jeweiligen Downloadprozesse bleiben technisch voneinander getrennt.

### Bestehende Systemumgebung

-   Projektverzeichnis: `C:\PlexMediaManager\`
-   Go-Projekt: `C:\PlexMediaManager\tools\m3u-downloader\`
-   Windows-PC übernimmt Suche, Verarbeitung und Downloads.
-   Synology NAS übernimmt die endgültige Speicherung und den
    Plex-Betrieb.

### Speicherorte

**MediathekView -- temporäre Downloads auf dem PC:**

-   Filme: `C:\PlexMediaManager\temp\Mediathek\Movies`
-   Serien: `C:\PlexMediaManager\temp\Mediathek\Series`

**Endgültige Speicherung auf dem NAS:**

-   Filme: `\\NIROX\video\Movies`
-   Serien: `\\NIROX\video\Series`

Die bereits vorhandenen Konfigurationswerte `plex.MoviePath` und
`plex.EpisodePath` sollen für die NAS-Zielpfade wiederverwendet werden.
Die MediathekView-Temp-Verzeichnisse sollen entsprechend der bestehenden
IPTV-Struktur konfigurierbar sein.

## 3. MediathekView als unverändertes externes Programm

### 3.1 Grundsatz

MediathekView soll als eigenständiges, unverändertes Programm im
Unterordner `tools` abgelegt werden.

Vorgesehener Speicherort:

`C:\PlexMediaManager\tools\MediathekView\`

Die offizielle Programmstruktur soll erhalten bleiben.

**Zwingende Regeln:**

-   Keine Änderungen an offiziellen MediathekView-Dateien.
-   Keine eigenen Dateien innerhalb des
    MediathekView-Installationsverzeichnisses.
-   Keine Anpassungen am offiziellen Quellcode.
-   Keine Integration durch Kopieren einzelner
    MediathekView-Bibliotheken in das Go-Projekt.
-   Offizielle Updates müssen weiterhin unabhängig bezogen und
    installiert werden können.
-   Die eigene Integration wird ausschließlich im Plex Media Manager
    umgesetzt.

Die Installation soll möglichst portabel erfolgen. Der genaue
Installationsweg und die aktuelle offizielle Windows-Version sind vor
der Umsetzung anhand der offiziellen Projektinformationen zu prüfen.

### 3.2 Technische Anbindung

Die Integration soll primär über die Schnittstelle von MediathekViewWeb
erfolgen:

-   https://mediathekviewweb.de/
-   https://github.com/mediathekview/mediathekviewweb

Als zu prüfender API-Endpunkt ist bekannt:

`POST https://mediathekviewweb.de/api/query`

Die tatsächliche Anfrage- und Antwortstruktur muss vor der
Implementierung anhand des aktuellen Quellcodes beziehungsweise der
aktuellen API-Nutzung verifiziert werden.

Insbesondere sind zu prüfen:

-   HTTP-Methode
-   Request-Body
-   Content-Type
-   Suchparameter
-   Antwortstruktur
-   Sender- und Themeninformationen
-   Video-URLs und Qualitätsvarianten
-   Umgang mit abgelaufenen oder nicht mehr verfügbaren Links

Es darf nicht davon ausgegangen werden, dass MediathekView einen lokalen
REST-Server bereitstellt. Ebenso darf keine nicht mehr vorhandene oder
nicht dokumentierte CLI-Funktion vorausgesetzt werden.

### 3.3 Entkopplung der Schnittstelle

Die Anbindung soll in einem eigenen Go-Paket gekapselt werden:

``` text
internal/
└── mediathek/
    ├── client.go
    ├── models.go
    ├── search.go
    ├── mapping.go
    ├── subscriptions.go
    └── errors.go
```

Dadurch können Änderungen an der externen API später unabhängig von der
restlichen Anwendung vorgenommen werden. Die MediathekView-Integration
darf nicht direkt mit der IPTV-Implementierung vermischt werden.

### 3.4 Optionale Startfunktion

Optional kann im Mediathek-Bereich ein Button vorgesehen werden, mit dem
sich das lokal installierte MediathekView-Programm starten lässt. Diese
Funktion ist unabhängig von der API-Integration.

Suche und Downloadverwaltung im Plex Media Manager müssen auch
funktionieren, wenn das Desktopprogramm nicht geöffnet ist.

## 4. Benutzeroberfläche

Die vorhandene Navigation soll um einen eigenen Bereich erweitert
werden.

Vorgeschlagene Navigation:

-   Dashboard
-   Filme
-   Serien
-   Mediatheken
-   Warteschlange
-   Disc (zukünftiger Bereich)

### 4.1 Mediatheken-Übersicht

Der neue Bereich „Mediatheken" enthält zwei getrennte Bereiche:

1.  Filme
2.  Serien

Die Trennung stellt sicher, dass Filme nicht zwischen Serienepisoden
erscheinen und die unterschiedlichen Plex-Zielverzeichnisse korrekt
verwendet werden.

### 4.2 Mediathek-Filme

Die Filmübersicht soll frei verfügbare Filme aus den angebundenen
öffentlich-rechtlichen Mediatheken anzeigen.

Mögliche Filter:

-   Suchbegriff
-   Sender
-   Thema beziehungsweise Kategorie
-   Veröffentlichungs- oder Ausstrahlungsdatum
-   Mindest- und Höchstdauer
-   HD-Verfügbarkeit
-   Untertitel verfügbar

Anzuzeigende Informationen:

-   Filmtitel
-   Sender
-   Thema
-   Beschreibung
-   Datum
-   Laufzeit
-   verfügbare Qualität
-   Untertitelstatus
-   Downloadstatus

Jeder Film soll einzeln zur gemeinsamen Warteschlange hinzugefügt werden
können. Eine automatische Filmabonnementfunktion ist zunächst nicht
erforderlich.

### 4.3 Mediathek-Serien

Die Serienansicht soll eine Übersicht verfügbarer Serien beziehungsweise
Sendungsreihen ermöglichen.

Mögliche Funktionen:

-   Suche nach Serien und Sendungen
-   Filter nach Sender
-   Filter nach Thema
-   Sortierung nach Datum
-   Anzeige verfügbarer Episoden
-   Anzeige von HD- und Untertitelverfügbarkeit
-   Einzelner Download von Episoden
-   Abonnieren einer Serie

Bei Auswahl einer Serie werden die verfügbaren Episoden angezeigt. Jede
Episode kann einzeln heruntergeladen werden.

### 4.4 Zuordnung von Filmen und Serien

Die Zuordnung muss anhand der tatsächlich verfügbaren Metadaten
erfolgen.

Mögliche Informationen:

-   Titel
-   Thema
-   Beschreibung
-   Sender
-   Datum
-   Serieninformationen
-   Staffel- und Episodenangaben

Eine Klassifizierung darf nicht ausschließlich auf einem einzelnen
Textfeld oder einer einfachen Titelprüfung beruhen.

Es werden drei Inhaltstypen verwendet:

-   `movie`
-   `series_episode`
-   `unknown`

Wenn eine eindeutige Zuordnung nicht möglich ist, wird der Inhalt als
`unknown` markiert. Solche Einträge dürfen nicht ungeprüft automatisch
in einen Film- oder Serienordner einsortiert werden. Stattdessen soll
der Nutzer den Inhaltstyp vor dem Einreihen in die Warteschlange manuell
korrigieren können.

## 5. Datenbank

Die vorhandene SQLite-Datenbank soll erweitert werden. Bestehende
IPTV-Tabellen und deren Funktionsweise bleiben erhalten.

### 5.1 Mediathek-Inhalte

Vorgeschlagene Tabelle: `mediathek_items`

``` sql
CREATE TABLE IF NOT EXISTS mediathek_items (
    id INTEGER PRIMARY KEY,
    external_key TEXT NOT NULL UNIQUE,
    content_type TEXT NOT NULL DEFAULT 'unknown',
    channel TEXT,
    topic TEXT,
    title TEXT NOT NULL,
    description TEXT,
    aired_at INTEGER,
    duration INTEGER,
    season INTEGER,
    episode INTEGER,
    url_video_hd TEXT,
    url_video TEXT,
    url_video_low TEXT,
    website_url TEXT,
    subtitles_available INTEGER,
    raw_metadata TEXT,
    first_seen_at INTEGER,
    last_seen_at INTEGER
);
```

Das Schema ist vor der Umsetzung mit der tatsächlich gelieferten
API-Antwort abzugleichen. Nicht verfügbare Metadaten dürfen nicht
künstlich erzeugt werden. Insbesondere dürfen Staffel-, Episoden- oder
Veröffentlichungsjahre nicht erfunden werden.

### 5.2 Serienabonnements

Vorgeschlagene Tabelle: `mediathek_subscriptions`

Sie soll mindestens enthalten:

-   Interne ID
-   Externe Serien- oder Sendungskennung
-   Titel
-   Aktiv/Inaktiv
-   Letzte Synchronisierung
-   Erstellungsdatum

Die tatsächlichen Felder sind anhand der vorhandenen
Datenbankkonventionen festzulegen.

### 5.3 Gemeinsame Downloadjobs

Die gemeinsame Jobverwaltung soll weiterhin genutzt werden.

Jeder Job benötigt eine eindeutige Medienquelle:

-   `iptv`
-   `mediathek`
-   `disc`

Zusätzlich wird der Inhaltstyp berücksichtigt:

-   `movie`
-   `series_episode`

Der Inhaltstyp `unknown` muss vor dem Download einer eindeutigen
Zielzuordnung zugeführt werden.

Die bestehenden Jobstatus bleiben erhalten:

-   pending
-   active
-   completed
-   failed
-   cancelled

Die Mediathek-Jobs dürfen keine Abhängigkeit von einer IPTV-Serien-ID
besitzen. Datenbankoperationen zum Beanspruchen eines Jobs müssen atomar
erfolgen. Downloads selbst dürfen nicht innerhalb einer offenen
Datenbanktransaktion ausgeführt werden.

## 6. Gemeinsame Warteschlange

Die Warteschlange soll die Downloads sämtlicher Medienquellen verwalten.
Die bestehende Warteschlangenseite ist derzeit noch nicht vollständig
implementiert und soll in diesem Zuge umgesetzt werden.

### Funktionen

-   Job hinzufügen
-   Job abbrechen
-   Job löschen
-   Fehlgeschlagenen Job erneut starten
-   Downloadfortschritt anzeigen
-   Fehlerdetails anzeigen
-   Status anzeigen
-   Quelle anzeigen
-   Inhaltstyp anzeigen
-   Zielpfad anzeigen

In der Warteschlange muss erkennbar sein, ob ein Download aus IPTV oder
MediathekView stammt.

### Parallelbetrieb

Mediathek- und IPTV-Downloads sollen gleichzeitig laufen können. Die
Worker müssen dafür voneinander unabhängig sein.

Vorgeschlagene Worker:

-   `IPTVDownloader`
-   `MediathekDownloader`
-   `DiscDownloader` (zukünftig)

Die gemeinsame Jobverwaltung stellt Status- und
Fortschrittsinformationen bereit. Für den Anfang kann ein eigener
Mediathek-Worker mit konfigurierbarer Parallelität verwendet werden.

Die IPTV-Konfiguration und der bestehende IPTV-Worker dürfen dabei nicht
beeinträchtigt werden. Die Worker müssen Jobs anhand ihrer Quelle
beanspruchen, damit sie keine fremden Jobs verarbeiten.

## 7. Downloadverfahren und Qualität

Die Mediathek-Integration soll nach Möglichkeit die beste verfügbare
Qualität herunterladen.

Priorität:

1.  HD
2.  Beste verfügbare Alternative
3.  Niedrigere Qualität nur, wenn keine bessere Variante vorhanden ist

Die ursprüngliche Qualität soll möglichst erhalten bleiben. Eine
unnötige Neukodierung ist zu vermeiden.

### 7.1 Direkte Downloads

Wenn eine direkte HTTP-Video-URL vorhanden ist, soll ein Go-basierter
HTTP-Downloader verwendet werden.

### 7.2 HLS und M3U8

Wenn Inhalte über HLS beziehungsweise M3U8 bereitgestellt werden, soll
geprüft werden, ob ein externer Downloadprozess mit yt-dlp und
gegebenenfalls FFmpeg erforderlich ist.

Diese Tools sollen ebenfalls getrennt von MediathekView verwaltet
werden. Vor der Umsetzung ist zu prüfen, welche Downloadverfahren bei
den tatsächlich gelieferten Mediathek-URLs erforderlich sind.

### 7.3 Downloadprüfung

Ein Download gilt erst dann als abgeschlossen, wenn:

-   Der Downloadprozess erfolgreich beendet wurde.
-   Die Datei vorhanden ist.
-   Die Datei eine plausible Größe besitzt.
-   Die Datei nicht offensichtlich unvollständig ist.
-   Die Datei anschließend erfolgreich auf das NAS übertragen wurde.

Bei einem Fehler während der NAS-Übertragung muss die vollständige
lokale Temp-Datei erhalten bleiben. Ein erneuter Übertragungsversuch
soll möglich sein, ohne die Datei erneut herunterladen zu müssen.

## 8. Temporäre Speicherung und NAS-Übertragung

Alle Mediathek-Downloads müssen zunächst lokal auf dem PC gespeichert
werden.

  ----------------------------------------------------------------------------------------------
  Inhalt                  Temporärer Speicherort                        Endgültiger Speicherort
  ----------------------- --------------------------------------------- ------------------------
  Filme                   `C:\PlexMediaManager\temp\Mediathek\Movies`   `\\NIROX\video\Movies`

  Serienepisoden          `C:\PlexMediaManager\temp\Mediathek\Series`   `\\NIROX\video\Series`
  ----------------------------------------------------------------------------------------------

Die Übertragung auf das NAS erfolgt erst nach erfolgreichem Abschluss
und Prüfung des Downloads.

Die vorhandene IPTV-Übertragungslogik soll untersucht und möglichst
wiederverwendet werden, sofern sie dafür geeignet ist. Es soll keine
zweite, unnötig abweichende NAS-Transferimplementierung entstehen.

### 8.1 Dateinamen und Plex-Struktur

**Filme:**

Beispiel:

``` text
Movies/
└── Filmtitel (Jahr)/
    └── Filmtitel (Jahr).mp4
```

Das Veröffentlichungsjahr darf nur verwendet werden, wenn es zuverlässig
als solches bekannt ist. Ein bloßes Ausstrahlungsdatum darf nicht
fälschlich als Veröffentlichungsjahr interpretiert werden.

Wenn kein zuverlässiges Jahr vorhanden ist, soll ein konsistentes
alternatives Benennungsschema verwendet werden.

**Serien:**

Beispiel:

``` text
Series/
└── Serienname/
    └── Season 01/
        └── Serienname - S01E01.mp4
```

Staffel- und Episodennummern dürfen nur verwendet werden, wenn sie
zuverlässig vorliegen. Falls keine entsprechenden Angaben vorhanden
sind, muss eine alternative, nachvollziehbare Benennung verwendet
werden, beispielsweise mit dem Ausstrahlungsdatum.

### 8.2 Dateisicherheit

-   Windows- und Plex-ungeeignete Zeichen müssen bereinigt werden.
-   Bestehende Dateien dürfen nicht ungefragt überschrieben werden.
-   Bei Namenskonflikten muss eine nachvollziehbare Konfliktbehandlung
    erfolgen.
-   Temporäre Dateien dürfen erst nach erfolgreicher NAS-Übertragung und
    einer entsprechenden Sicherheitsprüfung entfernt werden.

## 9. Serienabonnements und automatische Aktualisierung

Für Serien soll eine optionale Abonnementfunktion integriert werden.

Ein Nutzer kann eine Sendung abonnieren. Der Plex Media Manager prüft
anschließend regelmäßig, ob neue Episoden verfügbar sind.

Vorgeschlagener Standard:

-   Synchronisierung alle sechs Stunden
-   Intervall konfigurierbar
-   Neue Episoden automatisch in die gemeinsame Warteschlange aufnehmen
-   Bereits bekannte Episoden nicht erneut einreihen

Die Duplikatprüfung muss über eine stabile externe Kennung erfolgen,
sofern die API eine solche bereitstellt. Wenn keine stabile Kennung
vorhanden ist, muss ein geeigneter Ersatzschlüssel entwickelt und auf
mögliche Kollisionen geprüft werden.

Automatische Filmabonnements sind zunächst nicht vorgesehen.

## 10. Backend-API

Die neuen Funktionen sollen über eigene API-Endpunkte erreichbar sein.

Vorgeschlagene Endpunkte:

``` text
GET  /api/mediathek/search
GET  /api/mediathek/movies
GET  /api/mediathek/series
GET  /api/mediathek/series/{id}/episodes
GET  /api/mediathek/channels

POST /api/mediathek/sync

GET    /api/mediathek/subscriptions
POST   /api/mediathek/subscriptions
DELETE /api/mediathek/subscriptions/{id}

POST /api/mediathek/queue
```

Die tatsächliche API-Struktur ist an die bestehenden Routing- und
Handler-Konventionen anzupassen. Es sollen keine doppelten Endpunkte für
dieselbe Funktion entstehen.

Wenn eine allgemeine Suche mit einem `content_type`-Filter sinnvoller
ist, kann diese verwendet werden. Die Warteschlangenfunktionen sollen
möglichst über die bereits vorhandenen allgemeinen Job-Endpunkte laufen.

## 11. Konfiguration

Die Mediathek-Funktion soll separat konfigurierbar sein.

Möglicher Konfigurationsabschnitt:

``` toml
[mediathek]
enabled = true
api_url = "https://mediathekviewweb.de/api/query"
sync_interval_hours = 6
worker_concurrency = 1

temp_movie_path = "C:/PlexMediaManager/temp/Mediathek/Movies"
temp_series_path = "C:/PlexMediaManager/temp/Mediathek/Series"
```

Die Konfiguration ist an das bestehende Config-System anzupassen.

Die NAS-Zielpfade sollen weiterhin aus den vorhandenen
Plex-Konfigurationswerten bezogen werden:

-   `plex.MoviePath`
-   `plex.EpisodePath`

Es dürfen keine parallelen, widersprüchlichen Zielpfadkonfigurationen
eingeführt werden.

## 12. Fehlerbehandlung und Zuverlässigkeit

Folgende Situationen müssen berücksichtigt werden:

-   MediathekViewWeb nicht erreichbar
-   API-Antwort fehlerhaft
-   Keine Suchergebnisse
-   Video-URL abgelaufen
-   Download abgebrochen
-   Download unvollständig
-   NAS nicht erreichbar
-   Nicht genügend lokaler Speicherplatz
-   Datei bereits vorhanden
-   Unbekannter Inhaltstyp
-   Fehlende Metadaten
-   Worker-Absturz

Fehlgeschlagene Jobs sollen mit dem bestehenden Retry- und
Backoff-System erneut gestartet werden können.

Ein Downloadfehler darf nicht dazu führen, dass ein Job
fälschlicherweise als abgeschlossen markiert wird. Fehlerdetails sollen
in der Benutzeroberfläche nachvollziehbar sein.

## 13. IPTV-NSFW-Filter beibehalten

Bei Änderungen an der gemeinsamen Benutzeroberfläche muss die bereits
festgelegte IPTV-Filterfunktion erhalten bleiben:

-   NSFW-Filter standardmäßig aktiviert.
-   Kategorien, deren Name mit `FOR ADULTS` beginnt, aus der
    Kategorieauswahl ausblenden.
-   Diese Kategorien auch aus den Ergebnissen der Ansicht „Alle
    Kategorien" entfernen.
-   Kleiner NSFW-Filterbutton beziehungsweise ein entsprechendes Menü
    neben der Kategorieauswahl.
-   Nutzer kann den Filter bei Bedarf deaktivieren.

Die MediathekView-Funktion darf diese bestehende IPTV-Funktion nicht
verändern oder umgehen.

## 14. Umsetzung in Phasen

Copilot soll die Umsetzung schrittweise durchführen.

### Phase 1 -- Bestandsaufnahme

Vor jeder Änderung das bestehende Projekt untersuchen.

Insbesondere:

-   Go-Paketstruktur
-   Datenbankschema
-   Datenbankzugriffe
-   Jobverwaltung
-   Worker
-   Konfiguration
-   API-Routing
-   Frontend-Struktur
-   Bestehende Temp- und NAS-Transferlogik

Die tatsächliche Implementierung hat Vorrang vor den Annahmen dieses
Plans.

Zunächst einen kurzen Bericht über die vorhandene Architektur und
notwendige Änderungen erstellen. Noch keine umfangreichen Codeänderungen
vornehmen.

### Phase 2 -- MediathekView bereitstellen

-   Aktuelle offizielle Windows-Version prüfen.
-   MediathekView unverändert unter `tools\MediathekView` bereitstellen.
-   Offizielle Verzeichnisstruktur erhalten.
-   Prüfen, ob das Programm unabhängig vom Plex Media Manager gestartet
    werden kann.
-   Keine Änderungen an den offiziellen Dateien.

### Phase 3 -- API-Adapter

-   Aktuelle MediathekViewWeb-API untersuchen.
-   Request- und Response-Format verifizieren.
-   Eigenen Go-Client implementieren.
-   Suchanfragen durchführen.
-   Suchergebnisse in interne Modelle umwandeln.
-   API-Fehler sauber behandeln.

### Phase 4 -- Datenbank und Katalog

-   `mediathek_items` ergänzen.
-   Inhaltstypen implementieren.
-   Duplikatprüfung implementieren.
-   Serienabonnements vorbereiten.
-   Bestehende IPTV-Datenbankfunktionen unverändert erhalten.

### Phase 5 -- Benutzeroberfläche

-   Navigationspunkt „Mediatheken" ergänzen.
-   Getrennte Film- und Serienansicht erstellen.
-   Suche und Filter implementieren.
-   Serienepisoden anzeigen.
-   Unbekannte Inhaltstypen kennzeichnen.
-   Manuelle Korrektur des Inhaltstyps ermöglichen.
-   Downloadaktionen bereitstellen.

### Phase 6 -- Gemeinsame Warteschlange

-   Mediathek-Jobs in die gemeinsame Jobverwaltung integrieren.
-   Quellenkennzeichnung implementieren.
-   Warteschlangenseite vollständig umsetzen.
-   Abbrechen, Löschen, Wiederholen und Fortschrittsanzeige
    implementieren.
-   IPTV- und Mediathek-Worker voneinander trennen.

### Phase 7 -- Download und NAS-Übertragung

-   Direkte HTTP-Downloads implementieren.
-   HLS-Verfahren prüfen und bei Bedarf integrieren.
-   Temp-Verzeichnisse nutzen.
-   Downloadprüfung implementieren.
-   NAS-Übertragung implementieren beziehungsweise vorhandene Logik
    wiederverwenden.
-   Film- und Serienpfade korrekt auflösen.
-   Plex-konforme Dateinamen erzeugen.

### Phase 8 -- Serienabonnements

-   Serien abonnieren und abbestellen.
-   Regelmäßige Synchronisierung.
-   Neue Episoden erkennen.
-   Duplikate verhindern.
-   Neue Episoden automatisch einreihen.

### Phase 9 -- Tests und Stabilisierung

-   API-Tests
-   Datenbanktests
-   Klassifizierungstests
-   Downloadtests
-   Fehler- und Retrytests
-   NAS-Transfer testen
-   Parallelbetrieb mit IPTV testen
-   Bestehende IPTV-Funktionen vollständig regressionsprüfen

Nach jeder Phase Build und Tests ausführen und die Ergebnisse
dokumentieren.

## 15. Definition of Done

Die MediathekView-Integration gilt erst dann als abgeschlossen, wenn:

-   MediathekView unverändert im Tools-Unterordner liegt.
-   Offizielle Updates weiterhin möglich sind.
-   Die MediathekViewWeb-API erfolgreich angebunden ist.
-   Filme separat angezeigt und heruntergeladen werden können.
-   Serien separat angezeigt werden.
-   Einzelne Episoden heruntergeladen werden können.
-   Unklare Inhaltstypen nicht automatisch falsch einsortiert werden.
-   Filme zunächst in den Mediathek-Movies-Temp-Ordner geladen werden.
-   Episoden zunächst in den Mediathek-Series-Temp-Ordner geladen
    werden.
-   Fertige Dateien auf das korrekte NAS-Ziel übertragen werden.
-   Plex-kompatible Ordner- und Dateinamen erzeugt werden.
-   Die gemeinsame Warteschlange verwendet wird.
-   IPTV- und Mediathek-Downloads parallel laufen können.
-   Retry, Abbruch und Fehlerbehandlung funktionieren.
-   Serienabonnements neue Episoden erkennen und Duplikate verhindern.
-   Die bestehende IPTV-Funktionalität weiterhin vollständig
    funktioniert.
-   Der IPTV-NSFW-Filter erhalten bleibt.

## 16. Verbindliche Arbeitsregeln für GitHub Copilot

1.  Vor Änderungen immer die tatsächlich vorhandene Projektstruktur
    untersuchen.
2.  Keine Dateien oder Funktionen als vorhanden voraussetzen, ohne sie
    geprüft zu haben.
3.  Bestehende IPTV-Funktionen nicht unnötig umbauen.
4.  Keine komplette Neuentwicklung oder Umstrukturierung des Projekts.
5.  MediathekView selbst nicht verändern.
6.  Eigene Mediathek-Logik ausschließlich im Plex Media Manager
    implementieren.
7.  Keine API-Endpunkte oder CLI-Funktionen erfinden.
8.  Externe API-Strukturen vor der Implementierung überprüfen.
9.  Bestehende Datenbank- und Jobkonventionen wiederverwenden, sofern
    sinnvoll.
10. Änderungen in kleinen, nachvollziehbaren Schritten durchführen.
11. Nach jeder Phase Build und Tests ausführen.
12. Fehler vor dem Übergang zur nächsten Phase beheben.
13. Bei grundlegenden Architekturproblemen zunächst einen Vorschlag
    machen und nicht eigenständig die bestehende Architektur ersetzen.
14. Konfigurationsänderungen dokumentieren.
15. Am Ende jeder Phase die geänderten Dateien und deren Zweck
    auflisten.

**Priorität:** Eine saubere, wartbare Erweiterung der bestehenden
Anwendung ist wichtiger als eine möglichst schnelle Implementierung.

------------------------------------------------------------------------

## 17. Copilot-Prompt für den Projektstart

Der folgende Prompt ist für GitHub Copilot Chat im bestehenden
VS-Code-Projekt vorgesehen.

``` text
Du arbeitest am bestehenden Projekt „Plex Media Manager“.

Lies zuerst vollständig den Handoff-Plan zur MediathekView-Integration.

Deine Aufgabe ist es, die MediathekView-Integration entsprechend diesem Plan in das bestehende Projekt einzubauen.

WICHTIG: Beginne NICHT sofort mit der Implementierung.

SCHRITT 1 – BESTANDSAUFNAHME

Untersuche zunächst die vollständige vorhandene Projektstruktur.

Prüfe insbesondere:
- Go-Pakete und deren Verantwortlichkeiten
- SQLite-Datenbankschema und Migrationen
- vorhandene IPTV-Katalogverwaltung
- Job- und Warteschlangenverwaltung
- Worker und Downloadlogik
- Konfigurationssystem
- vorhandene API-Endpunkte
- Frontend-Struktur und Navigation
- Temp-Verzeichnisse und NAS-Übertragung

Identifiziere, welche Teile wiederverwendet werden können und welche Erweiterungen notwendig sind.

SCHRITT 2 – ABGLEICH MIT DEM HANDOFF

Erstelle einen Bericht mit:
1. Aktueller Architektur
2. Bereits vorhandenen Funktionen
3. Noch fehlenden Funktionen
4. Betroffenen Dateien
5. Vorgeschlagenen Änderungen
6. Möglichen technischen Risiken
7. Notwendigen Datenbankänderungen

Unterscheide ausdrücklich zwischen tatsächlich vorhandenen Funktionen und geplanten Funktionen.

SCHRITT 3 – API-PRÜFUNG

Untersuche die aktuelle MediathekViewWeb-API anhand der offiziellen Projektquellen.

Verifiziere insbesondere den Endpunkt, Request-Body, Content-Type, Response-Struktur und die verfügbaren Video-URLs.

Erfinde keine API-Felder und setze keine nicht dokumentierten CLI- oder lokalen REST-Funktionen voraus.

Kapsle die Integration in einem eigenen Go-Paket.

SCHRITT 4 – UMSETZUNGSPLAN

Lege auf Grundlage der Bestandsaufnahme einen konkreten Umsetzungsplan fest.

Halte dich an die Phasen des Handoff-Dokuments.

Beginne zunächst ausschließlich mit Phase 1 und der technischen Vorbereitung.

Nimm noch keine umfangreichen Änderungen an der bestehenden Anwendung vor.

SCHRITT 5 – ZUSAMMENARBEIT

Arbeite schrittweise und nachvollziehbar.

Vor jeder größeren Änderung:
- Erkläre kurz das Ziel.
- Nenne die betroffenen Dateien.
- Erkläre, warum die Änderung notwendig ist.

Nach jeder abgeschlossenen Phase:
- Führe den Build aus.
- Führe geeignete Tests aus.
- Behebe auftretende Fehler.
- Dokumentiere die Änderungen.
- Nenne offene Punkte.

VERBINDLICHE ARCHITEKTURVORGABEN

- MediathekView bleibt ein unverändertes externes Programm unter tools\MediathekView.
- Die Integration erfolgt über die verifizierte MediathekViewWeb-Schnittstelle.
- IPTV und MediathekView verwenden dieselbe übergeordnete Job- und Warteschlangenverwaltung.
- Die Download-Worker bleiben quellenbezogen getrennt.
- IPTV und Mediathek dürfen parallel herunterladen.
- Mediathek-Filme und Serienepisoden werden getrennt verwaltet.
- Mediathek-Filme landen unter temp\Mediathek\Movies und anschließend unter plex.MoviePath.
- Mediathek-Episoden landen unter temp\Mediathek\Series und anschließend unter plex.EpisodePath.
- Fertige Dateien werden erst nach erfolgreicher Prüfung auf das NAS übertragen.
- Bestehende Dateien dürfen nicht ungefragt überschrieben werden.
- Unklare Inhaltstypen müssen als unknown gekennzeichnet werden.
- Die bestehende IPTV-Funktionalität und der standardmäßig aktivierte NSFW-Filter müssen erhalten bleiben.
- Die zukünftige Disc-Integration darf durch die Architektur nicht verhindert werden.

Beginne jetzt mit der Bestandsaufnahme und gib zunächst ausschließlich deinen Analysebericht und den konkreten Umsetzungsplan aus.

Warte anschließend auf meine Freigabe, bevor du mit den eigentlichen Codeänderungen beginnst.
```

------------------------------------------------------------------------

## 18. Empfohlene Verwendung in VS Code

1.  Öffne das bestehende Projekt
    `C:\PlexMediaManager\tools\m3u-downloader` in VS Code.
2.  Öffne GitHub Copilot Chat im Agent-Modus.
3.  Stelle sicher, dass Copilot Zugriff auf den gesamten relevanten
    Projektordner hat.
4.  Übergib diese Handoff-Datei als Kontext und anschließend den Prompt
    aus Abschnitt 17.
5.  Lass Copilot zunächst nur die Bestandsaufnahme durchführen. Prüfe
    den Bericht, bevor du die Implementierung freigibst.

**Erwartetes Ergebnis des ersten Copilot-Durchlaufs:** Eine
Bestandsaufnahme des vorhandenen Plex Media Managers und ein darauf
abgestimmter Implementierungsplan -- noch keine ungeprüften
Codeänderungen.

------------------------------------------------------------------------

## Laufendes Update – Themenbasierte Serienansicht

### Umgesetzt

- Mediathek-Suchergebnisse werden als Liste dargestellt und nach **Thema
  und Sender** zu einem Serienobjekt gruppiert. Filme bleiben einzelne
  Einträge; Einträge ohne Thema bleiben sichtbar und klassifizierbar.
- Der Klick auf ein Thema öffnet eine Mediathek-Seriendetailansicht mit
  Staffeln, Episoden, Beschreibung und Thumbnail der offiziellen
  Themenübersicht. ZDF-Video-Seiten werden gegenüber unpassenden
  Trailer-Seiten als Metadatenquelle bevorzugt.
- Serien-, Staffel- und Episoden-Downloads verwenden die gemeinsame
  Queue. Aufgeteilte Teile derselben Staffel-/Folgenkennung werden zu
  einer Folge zusammengefasst und erhalten Plex-kompatible Part-Ziele.
- Folgen mit „(Audiodeskription)“ werden weiterhin aus Suche, Details,
  Queue und Abos ausgeschlossen.
- Große Suchanfragen werden serverseitig in MVW-Seiten mit höchstens
  200 Treffern nachgeladen (Frontend-Aufruf bis zu 1000 Treffer), damit
  `totalResults` nicht zu Einträgen führt, die in der UI-Paginierung
  verloren gehen.
- Episoden-IDs für Bulk-Queue-Aktionen werden vor dem ersten
  Queue-Schreibvorgang auf Duplikate und Zugehörigkeit zur angeforderten
  Serie geprüft. Fehlende Seriennamen und aus Titeln erkannte
  Staffel-/Folgenwerte werden vor dem Enqueue persistent gespeichert.

### Geänderte Dateien

- `internal/web/frontend/index.html`
- `internal/web/server.go`
- `internal/web/mediathek_series.go`
- `internal/web/mediathek_series_test.go`
- `internal/mediathek/episode.go` und `episode_test.go` (aus dem
  vorangegangenen Arbeitsschritt)
- `internal/mediathek/overview.go` (aus dem vorangegangenen
  Arbeitsschritt)

### Verifikation und offener Stand

- Die gezielten Web-, Mediathek-, Plex- und Store-Tests bestanden vor
  den letzten Such-Paginierungs- und ZDF-Quellwahlkorrekturen.
- Go-Build, `go vet ./...` und JavaScript-Syntaxprüfung waren zuvor
  erfolgreich. Ein neuer kompletter Go-Testlauf nach den letzten
  Korrekturen läuft noch.
- Der Live-Browser zeigte Themen gruppiert, die themenbezogene
  Detailansicht mit Staffeln/Folgen sowie zwei zusammengefasste Teile
  derselben Folge; Audiodeskription-Einträge waren nicht sichtbar.
- Die Live-Prüfung deckte zwei Fehler auf und der Quellcode wurde
  korrigiert: MediathekViewWeb begrenzt die tatsächliche Seitengröße
  trotz größerem `size`-Wert, und bei ZDF darf ein vorangestellter
  Trailer-Link nicht die Themenübersichtsermittlung blockieren.
- Das aktuell laufende Binary enthält diese letzten Korrekturen noch
  nicht. Nach erfolgreicher finaler Prüfung muss das Binary neu gebaut
  und der Web-/Worker-Task erneut kontrolliert gestartet werden.

------------------------------------------------------------------------

## Laufendes Update – finale Prüfung und Inbetriebnahme

- Der vollständige Testlauf `go test ./...`, `go build ./...`,
  `go vet ./...`, die JavaScript-Syntaxprüfung und `git diff --check`
  waren erfolgreich.
- Die MVW-Suche wurde anhand einer Live-Anfrage geprüft. Der Upstream
  liefert höchstens 200 Treffer je API-Seite; die neue serverseitige
  Nachladung deckt den vollständigen angeforderten Bereich ab. Die
  Beispielsuche lieferte 391 Upstream-Treffer, von denen 198 nach dem
  Ausschluss der Audiodeskription in der Liste sichtbar waren.
- Die Live-Seriendetailansicht für „Die Bergretter“ lieferte 19
  Staffeln und 115 gruppierte Episoden. Das Thumbnail wurde erfolgreich
  geladen; „Dieses eine Leben“ wurde einmal mit den beiden Teilen 1 und
  2 dargestellt; Audiodeskription war nicht enthalten.
- Ein ungültiges Episoden-ID-Bündel wurde mit HTTP 400 abgewiesen, bevor
  ein Queue-Auftrag angelegt werden konnte. Zum Neustartzeitpunkt waren
  keine aktiven oder ausstehenden Downloads vorhanden.
- Das finale Binary wurde gebaut, installiert und verifiziert:
  SHA-256 `24FBA01231A99BF3C2866C67F1C2B688D735DCFB19668A41F50EFF4CD7589DD9`.
  Die geplanten Tasks `PlexMediaManager-Web` und
  `PlexMediaManager-Worker` laufen wieder. Das vorherige Binary liegt
  als `m3u-dl.exe.pre-final-20261129-124103` für Rollback bereit.

------------------------------------------------------------------------

## Laufendes Update – Test-Code-Problems

- In `internal/mediathek/sync_test.go` und
  `internal/web/server_test.go` wurde die redundante Kombination
  `[]byte(fmt.Sprintf(...))` durch `fmt.Appendf(nil, ...)` ersetzt.
- Die Problems-Prüfung meldet in beiden Dateien keine Fehler mehr;
  `go test ./internal/web ./internal/mediathek` besteht.

------------------------------------------------------------------------

## Laufendes Update – Sonderfolgen und bestätigter erneuter Download

- Die Qualitätsauswahl wurde zuerst geprüft: Der Mediathek-Worker wählt
  bei jedem Versuch weiterhin die höchst verfügbare gültige URL in der
  Reihenfolge HD, Standard, Low; Wiederholungen stufen nicht mehr
  unbeabsichtigt herunter. Gezielte Tests decken Priorität und Fallbacks ab.
- Episodentitel mit dem abschließenden Zusatz „Special“ werden nun
  Plex-Staffel 00 zugeordnet. Bestehende falsche Zuordnungen wie
  S01/E01 werden beim Laden der Seriendetails sowie beim Abonnement-Sync
  korrigiert und gespeichert. Eine Regression sichert ab, dass eine
  reguläre Folge mit „Special“ im Titel nicht als Special fehlklassifiziert
  wird.
- Abgeschlossene Folgen, Staffeln und Serien werden in der Mediathek-Ansicht
  grün mit „Bereits heruntergeladen“ angezeigt; der Button bleibt bewusst
  aktiv. Der erste Klick legt einen noch nicht ausführbaren Auftrag mit
  `awaiting_confirmation` an. Erst „Erneut herunterladen“ in der
  Warteschlange setzt die persistierte Überschreibungsfreigabe.
- Worker können Aufträge ohne diese Freigabe nicht claimen und behalten
  für reguläre Downloads den Schutz vor Überschreiben. Nur bestätigte
  Mediathek-Aufträge dürfen die geprüfte finale Datei ersetzen.
- Das Jobs-Schema ergänzt `overwrite_allowed` mit Standardwert 0 und
  Migration bestehender Datenbanken. Tests prüfen Bestätigungs-Sperre,
  Worker-Freigabe, Datei-Ersetzung und die Korrektur eines bereits
  gespeicherten Special-Mappings.
- Verifikation: `go test ./...`, `go build ./...`, `go vet ./...` und
  `git diff --check` erfolgreich. Die lokale Browserprüfung bestätigte die
  grüne, klickbare Anzeige und den Warteschlangen-Button „Erneut
  herunterladen“.
- Das installierte Binary und die laufenden Web-/Worker-Tasks wurden in
  diesem Update nicht ersetzt oder neu gestartet. Vor einem produktiven
  Neustart sind wie üblich Warteschlange und aktive Downloads zu prüfen.

------------------------------------------------------------------------

## Laufendes Update – Binary-Neubau und Neustart

- Vor dem Neustart wurde die Warteschlange geprüft: keine aktiven oder
  ausstehenden Downloads.
- `m3u-dl.exe` wurde neu aus dem aktuellen Quellstand gebaut, per
  `--help` geprüft und installiert. SHA-256:
  `DCC64B76A4EBDBC56F3D8DB15104FEB63EFADEEDACDD17315903AE8541A796DF`.
- Das vorherige Binary wurde für Rollback gesichert unter
  `m3u-dl.exe.pre-reload-20261129-133700`.
- `PlexMediaManager-Web` und `PlexMediaManager-Worker` wurden neu gestartet
  und laufen. `/api/health` meldet `ok`; nach dem Neustart sind weiterhin
  keine aktiven oder ausstehenden Aufträge vorhanden.
- Die laufende Oberfläche unter `http://127.0.0.1:8765/` wurde neu geladen
  und bestätigt die erfolgreiche Verbindung zum Webserver und zur Datenbank.

------------------------------------------------------------------------

## Laufendes Update – Plex-Teilekennung und erzwungene Mediathek-Ersetzung

- Episodenteile werden nun Plex-kompatibel als `pt1`, `pt2` usw. benannt,
  nicht mehr als `part1`/`part2`. Vorhandene Mediathek-Jobziele in der
  Datenbank werden beim Öffnen auf die neue Endung aktualisiert.
- Bei bestätigtem Ersatz wird die neue Datei atomar vorbereitet und die
  vorhandene Datei bei Bedarf vor dem finalen Rename entfernt. Alte
  `partN`-Dateien werden erst nach erfolgreicher Ablage der neuen `ptN`-
  Datei entfernt.
- Der Queue-Endpunkt erkennt bereits existierende neue oder alte
  Multipart-Zieldateien und verlangt eine Bestätigung, statt einen
  sofort fehlschlagenden normalen Job anzulegen. Für fehlgeschlagene
  Mediathek-Jobs mit bereits erfolgreichem Download gibt es wieder den
  zweistufigen „Erneut herunterladen“-Weg. Ein expliziter Retry bei
  „destination already exists“ erhält ebenfalls die Überschreibungsfreigabe;
  IPTV-Jobs bleiben davon unberührt.
- Verifikation: `go test ./...`, `go build ./...`, `go vet ./...` und
  `git diff --check` erfolgreich. Gezielte Tests decken `ptN`, Migration
  alter Jobpfade, alte Multipart-Dateien, HTTP-Bestätigung und den
  ausschließlichen Mediathek-Overwrite ab.
- Neues Binary installiert, SHA-256:
  `1507F59EBD457BC4F580804D0EDCB1FE04FC44E26F35E1FDC4E8BD171D7DE659`.
  Vorherige Version gesichert als
  `m3u-dl.exe.pre-pt-redownload-20261129-144554`.
- `PlexMediaManager-Web` und `PlexMediaManager-Worker` laufen nach dem
  Neustart; `/api/health` meldet `ok`. Dabei waren 0 Aufträge aktiv und
  162 ausstehende Aufträge vorhanden; diese blieben in der Datenbank
  erhalten.

------------------------------------------------------------------------

## Laufendes Update – Queue-Bereinigung

- Die Mediathek-Warteschlange bietet jetzt Aktionen zum Entfernen einer
  ganzen Serie oder Staffel. Sie entfernen nicht abgeschlossene Jobs, lassen
  erfolgreich abgeschlossene Einträge aber bestehen.
- Ein zusätzlicher Toolbar-Button entfernt alle abgeschlossenen Einträge
  aus der gemeinsamen IPTV-/Mediathek-Jobwarteschlange. Die Aktion verlangt
  eine Bestätigung und löscht keine Mediendateien.
- Neue API-Endpunkte und Store-Methoden decken Serien-, Staffel- und
  Sammelentfernung ab. Tests prüfen Serien-/Staffelfilter, den Erhalt
  abgeschlossener Einträge sowie die gemeinsame Entfernung abgeschlossener
  Jobs.
- Verifikation: `go test ./...`, `go build ./...`, `go vet ./...` und
  `git diff --check` erfolgreich. Im Browser wurde der neue Toolbar-Button
  angezeigt; der lokale `file:`-Aufruf kann Queue-API-Aufrufe erwartungsgemäß
  nicht laden (HTTP 403).
- Das installierte Binary und die laufenden Web-/Worker-Tasks wurden für
  dieses Update nicht ersetzt oder neu gestartet.

------------------------------------------------------------------------

## Laufendes Update – Warteschlange auf Hochkant-Displays

- Für schmale Hochkantansichten erhalten Titel und Metadaten der einzelnen
  Queue-Kacheln die volle verfügbare Breite und umbrechen lange Texte.
- Fortschrittsbalken nutzen ebenfalls die volle Kachelbreite. Aktionsbuttons
  erscheinen unter Text und Fortschritt; Serien-/Staffelaktionen stehen
  unterhalb des Fortschrittsbereichs.
- Browserprüfung bei 390 × 844 Pixeln bestätigte gleich breite Titel-,
  Metadaten- und Fortschrittsbereiche sowie Buttons unterhalb des Textes.
  Go-Tests waren für die reine CSS-Änderung nicht erforderlich.
- Binary und Web-/Worker-Tasks wurden nicht neu gebaut oder gestartet.

------------------------------------------------------------------------

## Laufendes Update – Build und Neustart nach Mobile-Layout

- Das aktualisierte Windows-Binary wurde gebaut, mit `--help` geprüft und
  unter `tools/m3u-downloader/m3u-dl.exe` installiert.
- Vor dem Neustart waren 0 aktive und 0 ausstehende Aufträge vorhanden.
  Das vorherige Binary wurde gesichert als
  `m3u-dl.exe.pre-mobile-layout-20261129-2302`.
- `PlexMediaManager-Worker` und `PlexMediaManager-Web` laufen wieder.
  `/api/health` meldet `ok` und `database: connected`; der Webserver liefert
  die neue Hochkant-CSS-Regel aus. Nach dem Neustart blieben 0 Aufträge aktiv
  und 0 ausstehend; die Oberfläche listet 193 abgeschlossene Aufträge.
- SHA-256 des installierten Binaries:
  `E0C0FAE74552D28BBF1F7A0D943712DF86571F5902C48E91D061E65FD732F599`.
