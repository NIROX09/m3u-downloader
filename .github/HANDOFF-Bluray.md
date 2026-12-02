# Plex Media Manager – Disc-Digitalisierung Handoff

Stand: 2026-12-02 23:39:28 CET (UTC+01:00)

Dieses Dokument hält Anforderungen, implementierten Grundstand und den weiteren
Entwicklungsablauf für den Branch `Bluray` fest. Vor Änderungen den aktuellen
Quellcode, Branch, Laufwerkszustand und verfügbare Temp-/NAS-Kapazität erneut
prüfen. Geheimnisse und Kennwörter gehören weder hierher noch in Logs.

**Aktueller Stand (2026-12-02):** Maßgeblich sind die weiterhin geltenden
Toolvorgaben im Kapitel „Aktualisierung 2026-11-29 – lizenzierte
MakeMKV-Umgebung“ und der neueste Implementierungs- und Betriebsstand am
Dokumentende. Ältere FreeMKV-Abschnitte und Betriebsstände sind historische
Aufzeichnungen, keine Anweisungen zur weiteren Nutzung.

## Ziel

DVDs und Blu-rays sollen über ein angeschlossenes Laufwerk eingelesen und in die
bestehende Plex-Bibliotheksstruktur übernommen werden. Das Web-Dashboard erhält
dafür einen Tab **Discs**. Das System erkennt eingelegte und entnommene Medien,
verwaltet Lese- und Nachbearbeitungsaufträge und benachrichtigt, sobald das
Laufwerk für die nächste Disc bereit ist.

Die Disc-Daten sollen zunächst möglichst schnell und ohne Qualitätsverlust auf
der internen Festplatte im konfigurierten Temp-Bereich gesichert werden.
Vor dem Übertragen zum NAS sollen sie in ein für Plex-Streaming und
Speichereffizienz optimiertes Format konvertiert bzw. geremuxt werden.
Speicherplatz ist wichtig, aber die Verarbeitung soll die Originalauflösung,
Farbtiefe, HDR-Eigenschaften sowie relevante Tonspuren und Untertitel möglichst
gut erhalten. Eine 4K-HDR-Blu-ray muss nach der Verarbeitung weiterhin als
4K-HDR-Inhalt auf unterstützten Plex-Clients unter macOS und Windows abspielbar
sein. Das Ergebnisprofil ist anhand echter Wiedergabetests festzulegen; ein
Containerwechsel allein garantiert weder kleinere Dateien noch Kompatibilität.
Für die spätere Bibliotheksablage gelten die vorhandenen Namenskonventionen:

- Film: `Movies\<Titel> (<Jahr>)\<Titel> (<Jahr>).mkv`
- Folge: `Series\<Serie>\Season <Staffel>\<Serie> - S<Staffel>E<Episode>.mkv`
- Bei Serien müssen Staffel und Episodennummer vor der finalen Ablage zugeordnet
  sein. Eine automatische Erkennung darf nicht unbemerkt eine falsche Zuordnung
  festschreiben; unklare Fälle benötigen eine Bestätigung/Bearbeitung im UI.
- Haupttitel und vorhandene Extras sollen getrennt extrahiert werden; Disc-Menüs
  und Navigation sind nicht erforderlich. Extras brauchen vor der Ablage eine
  eigene Zuordnung und Plex-konforme Benennung.

## Modi und erwartetes Verhalten

### Batch – Discs zuerst einlesen

- Nach erfolgreichem Lesen wird die Disc-Sicherung lokal in die persistente
  Nachbearbeitungsqueue übernommen; das Laufwerk wird freigegeben.
- Die nächste Disc kann eingelesen werden, während Remux/Konvertierung und
  NAS-Transfer früherer Discs später bzw. bei verfügbarer Kapazität laufen.
- Die Queue muss Reihenfolge, Phasen, Fortschritt, Fehler und Wiederaufnahme nach
  einem Prozessneustart überstehen.
- Lokaler Speicher ist begrenzt: vor dem Einlesen Platzbedarf prüfen, belegten
  Speicher sichtbar machen und weitere Reads bei zu wenig Platz sicher
  verhindern. Keine unvollständige Sicherung als erfolgreich markieren.

### Schnell verfügbar – Disc vollständig abschließen

- Eine Disc wird gelesen, anschließend in das festgelegte Plex-/Speicherprofil
  remuxt oder konvertiert und zum NAS übertragen.
- Erst wenn der finale Schritt erfolgreich abgeschlossen ist, wird das Laufwerk
  als bereit für die nächste Disc gemeldet.
- Bei NAS-Ausfall bleibt das Ergebnis sicher lokal erhalten; Fehler und
  Wartezustand werden angezeigt. Das System darf keinen erfolgreichen
  Abschluss vortäuschen.

## Qualitäts- und Ausgabeanforderungen

- Das schnelle lokale Staging soll die Disc-Inhalte ohne verlustbehaftete
  Neukodierung sichern. Die platzsparende Verarbeitung erfolgt danach und vor
  der NAS-Übertragung.
- Die Zielprofile müssen Originalauflösung (einschließlich 4K), 10-Bit-
  Farbtiefe, HDR-Format/Metadaten und ausgewählte Audio-/Untertitelspuren
  möglichst erhalten. Kein stilles Herunterrechnen oder Entfernen von Spuren.
- Speicherersparnis und Qualität sind gegeneinander abzuwägen. Qualitätsstufe
  und resultierende Dateigröße sollen anhand repräsentativer DVDs, Blu-rays und
  4K-HDR-Blu-rays gemessen werden; kein nicht belegtes Größenversprechen.
- Ausgabecontainer und Video-/Audiocodecs so wählen und testen, dass Plex unter
  macOS und Windows möglichst direkt abspielen kann. Bei 4K-HDR zusätzlich
  HDR-Erhalt und Wiedergabe auf tatsächlich HDR-fähigen Geräten prüfen;
  Client-/Hardwareunterstützung bleibt Voraussetzung.
- Das lokal gestagte Original erst löschen, wenn Konvertierung, Integritäts-
  prüfung und NAS-Transfer erfolgreich abgeschlossen sind. Bei Abbruch oder
  unzureichender Qualität muss eine erneute Verarbeitung möglich bleiben.

## Implementiert – hardwarefreies Grundgerüst

- Branch `Bluray`; Repository-Root: `C:\PlexMediaManager\tools\m3u-downloader`.
- Disc-Konfigurationsfelder `enabled`, `drive` und `staging_dir` sind in
  `config.example.toml` dokumentiert. Disc-Verarbeitung bleibt standardmäßig
  deaktiviert.
- Persistente Disc-Modus-Präferenz (`batch`/`quick`) und ein separates
  `disc_jobs`-SQLite-Schema sind angelegt. Disc-Jobs können nach erfolgreichem
  Staging gespeichert und gelistet werden. Migrationen ergänzen
  `parent_title`, `extra_scope` und `extra_category` in bereits vorhandenen
  Datenbanken, damit Extra-Zuordnungen nach Neustarts bearbeitbar bleiben.
- `internal\disc\reader.go` definiert die testbare Reader-Schnittstelle und
  einen expliziten `UnavailableReader`. Die Windows-Laufwerksinventarisierung
  und Medienstatusabfrage sind vorhanden; ein Adapter zum Auslesen von
  Disc-Titeln und ein automatischer Einlege-/Entnahme-Detektor fehlen.
- `internal\disc\ingest.go` legt die vom Reader gelieferten Titel zunächst in
  einem temporären Verzeichnis ab, prüft relative Pfade und nichtleere reguläre
  Dateien, veröffentlicht den Ordner atomar und speichert die Titeljobs
  transaktional. Fehlerhafte Reads hinterlassen keine Disc-Jobs oder
  temporären Staging-Ordner.
- `GET /api/discs` meldet Konfiguration, Reader-/Laufwerksstatus, Modus und
  sichere Job-Metadaten. `POST /api/discs/mode` speichert den Modus. Der
  Staging-Speicherplatz wird plattformabhängig ermittelt und als
  `staging_space` (verfügbar/gesamt) geliefert; ein nicht existierender
  Staging-Ordner wird dafür nicht angelegt. Fehler werden serverseitig geloggt
  und über eine pfadfreie Meldung kenntlich gemacht.
- `PATCH /api/discs/jobs/{id}/mapping` erlaubt die manuelle Klassifizierung
  als Film, Episode oder Extra. Zielpfade folgen den vorhandenen Plex-Pfaden;
  Film-, Serien-, Staffeln- und Episoden-Extras werden unterstützt. Eingaben,
  Kategorien und konfigurierte Bibliothekspfade werden serverseitig geprüft.
- `POST /api/discs/jobs/{id}/cancel` und `/retry` unterstützen Abbruch und
  erneutes Einreihen geeigneter Jobs. Laufende Jobkarten werden im Web-Tab
  gegen Überschreiben durch die Statusaktualisierung geschützt.
- `internal\disc\worker.go` verarbeitet zugeordnete, lokal gestagte Jobs im
  Hintergrund: FFmpeg remuxt per Stream-Copy in MKV, schreibt zuerst eine
  lokale temporäre Ausgabe, überträgt atomar zum konfigurierten Movies-/Series-
  Ziel und löscht die lokale Quelle erst nach erfolgreichem DB-Abschluss.
  NAS-Zielprüfung, Fortschritt, Abbruch, Retry und Wiederaufnahme nach
  Neustart sind enthalten. Der Worker wird mit dem bestehenden `worker`-
  Prozess gestartet.
- Der Web-Tab `Discs` zeigt Reader-Status, Modus, Jobs und Formulare zur
  Zuordnung sowie Abbruch-/Retry-Aktionen. Der Modus wird gespeichert, steuert
  aber noch keine Reader-gesteuerte Ablaufsteuerung. Zugeordnete Jobs werden
  verarbeitet; Reader-Auslesen und das Einhalten der Modus-Semantik bei
  mehreren Discs fehlen noch.
- Der Discs-Tab zeigt jetzt freien und gesamten Platz des konfigurierten
  Staging-Volumes.
- `Ingestor.Ingest` fragt vor einem Read `Reader.Inspect` ab und verlangt eine
  positive Größenobergrenze pro Titel. Vor dem Lesen wird gegen die erwartete
  Gesamtgröße plus 10 GiB Mindestreserve geprüft; der interne Wert kann über
  `Ingestor.MinFreeBytes` überschrieben werden, ist aber noch nicht an TOML/UI
  angebunden. Während des Reads kann das `ProgressFunc`-Callback den Vorgang
  abbrechen; es prüft den Restplatz und verhindert Veröffentlichung bei
  unterschrittener Reserve. Bei Fehler werden temporäre Dateien entfernt und
  keine Jobs erstellt. Diese Logik ist durch Fake-Reader-Tests abgedeckt, aber
  mangels Reader noch nicht in einen Produktions-Leseablauf verdrahtet.
- Browser-Benachrichtigungen können im Tab aktiviert werden. Sie melden den
  Übergang zu „nächste Disc kann eingelegt werden“; dafür muss das Dashboard
  geöffnet sein. Hintergrund-/Windows-Benachrichtigungen fehlen.
- Es gibt noch kein platzsparendes Re-Encoding-Profil. Der aktuelle Stream-
  Copy-Remux bewahrt vorhandene Streams, spart aber nicht zuverlässig
  Speicherplatz. HDR-/4K-Qualitätsgarantien sind damit nicht getestet.
- Automatisches DVD-/Blu-ray-Auslesen fehlt. Die
  Mapping-/Cancel-/Retry-Aktionen starten bzw. beeinflussen den Worker, sofern
  er läuft; ohne Worker werden Jobs nur in SQLite geändert.

## Aktuelle Konfiguration und Grenzen

- Die Beispielkonfiguration enthält `[disc] enabled = false`,
  `drive = "E:"` und einen internen Staging-Pfad. `E:` wurde als
  `ASUS BW-16D1H-U USB Device` mit geladenem Medium und Volume-Label
  `CHICAGO_FIRE` erkannt. Die neue Windows-Laufwerkserkennung wurde direkt
  ausgeführt und meldet das Medium als vorhanden; dabei wurden keine Titel
  oder Disc-Inhalte gelesen.
- Der Nutzer identifiziert das eingelegte Medium als *Chicago Fire*, Staffel
  12, Disc 1 (DVD). Die Windows-Volume-Erkennung bestätigt nur das Label
  `CHICAGO_FIRE`, nicht Disc-Typ oder Episodeninhalte.
- Ein nicht-destruktiver Dateisystemtest auf `E:\` zeigte `AUDIO_TS` und
  `VIDEO_TS`. In `VIDEO_TS` liegen mehrere VTS-Dateisätze; `VTS_06_1.VOB` bis
  `VTS_06_8.VOB` sind große Segmente (jeweils ungefähr 1 GiB, das letzte
  kleiner). Es wurden ausschließlich Verzeichnisnamen und Dateigrößen
  abgefragt; keine Mediendatei wurde geöffnet, kopiert oder dekodiert. Daraus
  lässt sich weder der Episodeninhalt noch ein Reader-/Schutzstatus ableiten.
- Ein einzelner Dateizugriff auf 2 KiB von `VTS_06_1.VOB` wurde von Windows mit
  „Kopierschutzfehler – Lesen ist fehlgeschlagen, weil der Sektor verschlüsselt
  ist“ abgewiesen. `ffprobe` konnte daher ebenfalls keine Stream-Metadaten
  liefern. Es wurden keine Dateien geschrieben oder weiter gelesen. Die frühere
  Notiz, FreeMKV als Zwischenlösung zu verwenden, ist durch die aktualisierte
  MakeMKV-Entscheidung am Dokumentende abgelöst.
- `ffmpeg` und `ffprobe` sind unter `C:\PlexMediaManager\tools\ffmpeg\bin`
  installiert. Auf `C:` sind rund 403 GB frei; das ist nur ein aktueller
  Systemwert, keine zugesicherte Staging-Reserve.
- Die echte Laufzeitkonfiguration wurde nicht verändert. Das laufende Binary
  auf Port 8765 liefert für `GET /api/discs` weiterhin 404 und ist älter als
  die Disc-API. Es wurde nicht neu gestartet; aktive Downloads/IPTV blieben
  unangetastet. Vor Live-API-Tests muss ein kontrollierter Neustart abgestimmt
  und geplant werden.
- Der Nutzer meldet, dass alle Downloads dauerhaft pausiert sind. Worker
  (`m3u-dl.exe worker`) und Webprozess laufen weiterhin; sie wurden nicht
  beendet oder umkonfiguriert.
- Moduswahl wird in SQLite gespeichert und über Neustarts beibehalten.
- In dieser Fortsetzung wurde kein laufender Web-/Worker-Prozess neu gestartet
  und kein neues Binary deployed; Live-API-/Worker-Verhalten daher vor einem
  späteren kontrollierten Neustart erneut prüfen.
- Film-/Episoden-/Extra-Zuordnung und Zielpfadberechnung sind implementiert und
  durch HTTP-/Store-/Plex-Tests abgedeckt. Die Zuordnung führt noch keinen
  Transcode aus; Remux und Transfer laufen im Disc-Worker.
- Ziel ist möglichst breite DVD-/Blu-ray-Kompatibilität. Nicht unterstützte
  Medien müssen später mit einem konkreten Grund ausgewiesen werden. Reader-
  Nutzung muss rechtlich zulässig und autorisiert sein; keine Umgehung von
  Schutzmechanismen implementieren oder dokumentieren. Besitz allein belegt
  keine rechtliche Freigabe zur Umgehung.
- Entwicklung und Standardtests benötigen kein Laufwerk und keine Disc. Die
  Laufwerksinventarisierung wurde mit dem angeschlossenen `E:` geprüft. Ein
  echter Lese-/Staging-Test bleibt ausstehend, da noch kein Disc-Reader
  integriert ist; die eingelegte Disc wurde nicht automatisch ausgelesen.

## Übergabepunkte für einen offiziell lizenzierten Reader

Die Anwendung enthält absichtlich keine Entschlüsselungs- oder
Schutzumgehungslogik. Eine spätere Integration muss über einen vom Nutzer
offiziell lizenzierten und für die konkrete Nutzung freigegebenen Reader
erfolgen. Die Lizenz muss in der externen Laufzeitumgebung des Nutzers
aktiviert werden; Lizenzschlüssel, Tokens und signierte Lizenzdateien dürfen
nicht in dieses Repository, Handoff-Dateien, Beispielkonfigurationen oder
Logs gelangen.

### Bestehende technische Anschlussstellen

- `internal\disc\reader.go`: Vertrag `disc.Reader` mit
  `ListDrives(context.Context)`, `Inspect(context.Context, Drive)` und
  `Read(context.Context, Drive, outputDir, ProgressFunc)`.
- `internal\disc\system_reader_windows.go`: Windows-Laufwerksinventar.
  `Inspect` und `Read` geben aktuell ausdrücklich `ErrReadUnavailable` zurück.
  `internal\disc\system_reader_other.go` verwendet außerhalb von Windows den
  `UnavailableReader`.
- `internal\disc\ingest.go`: `Ingestor.Ingest` ruft `Reader.Read` auf,
  prüft vorher `Inspect` und die Größenobergrenze gegen den freien Platz samt
  Mindestreserve, kontrolliert danach die zurückgegebenen relativen Dateipfade
  und regulären, nichtleeren Dateien, veröffentlicht das Staging-Verzeichnis
  atomar und legt danach die Titeljobs in SQLite an. `ProgressFunc` gibt jetzt
  einen Fehler zurück, damit Reserveverletzung/Abbruch den Reader stoppen kann.
  `Ingestor` ist derzeit eine synchrone interne Funktion und wird weder von
  `internal\web` noch von `cmd\m3u-dl` aufgerufen.
- `cmd\m3u-dl\main.go`: `runWeb` setzt `disc.NewSystemReader()` nur für die
  Statusabfrage. `runWorker` startet nur den Nachbearbeitungsworker für bereits
  gestagte Jobs.
- `internal\web\server.go`: `GET /api/discs` ruft `ListDrives` auf; es gibt
  noch keinen Read-/Inspect-Endpunkt oder eine persistente Queue für laufende
  Disc-Lesevorgänge.

### Schritte nach Bereitstellung der offiziellen Runtime

1. Vor dem Codeanschluss Vendor/Produkt, offizielle SDK-/CLI-Dokumentation,
   unterstützte Windows-Version/Architektur, Installations- und
   Lizenzaktivierungsschritte, Redistribution-Bedingungen sowie ausdrücklich
   unterstützte Medienfälle festhalten. Nur nicht geheime Installationshinweise
   gehören ins Handoff. Keine Lizenzdatei oder Schlüssel anfordern oder
   einchecken.
2. Einen Adapter im Paket `internal\disc` implementieren, der `disc.Reader`
   erfüllt und ausschließlich die dokumentierte, lizenzierte Vendor-API
   aufruft. Die Anwendung selbst soll weder Lizenzprüfung nachbilden noch
   Schutzmechanismen entschlüsseln oder deaktivieren.
3. Adapterfehler typisieren und klar unterscheiden: Runtime/SDK fehlt,
   Lizenz nicht aktiv, Laufwerk nicht bereit, Medium nicht unterstützt,
   Lesefehler, Abbruch und Speicherplatzmangel. Fehler dürfen nicht als
   erfolgreicher Read oder vollständiger Titel erscheinen.
4. `Inspect` muss eine nicht schreibende Vorschau mit Reader-Titel-IDs,
   Laufzeit und einer positiven oberen Größenabschätzung pro Titel liefern.
   Die Abschätzung wird gegen den verfügbaren Platz plus Mindestreserve geprüft.
   Medientyp und eindeutige Zuordnungsmöglichkeiten sollen ebenfalls enthalten
   sein. Mehrdeutige Titel müssen im UI manuell zuordenbar bleiben.
5. `Read` muss ausschließlich in das vom Aufrufer angelegte temporäre
   Ausgabeverzeichnis schreiben, relative Dateipfade zurückgeben,
   `context`-Abbruch respektieren, Fortschritt liefern und einen Fehler aus
   `ProgressFunc` sofort als Abbruch behandeln. Erst nach erfolgreichem
   Abschluss und Validierung darf `Ingestor` den atomaren Staging-/SQLite-
   Schritt ausführen. Teilresultate dürfen nicht als abgeschlossene Disc
   erscheinen.
6. Vor dem Anschluss an die Weboberfläche eine persistente Read-Jobphase
   ergänzen (Status/Fortschritt/Fehler/Abbruch/Wiederaufnahme) und anschließend
   `Ingestor` in einen eigenen Disc-Orchestrator einhängen. Keine lange,
   blockierende HTTP-Anfrage für den vollständigen Read verwenden. Danach
   Read-Aktionen und Zustände in `internal\web\server.go` und
   `internal\web\frontend\index.html` ergänzen.
7. Mit Fake-Readern Fehler, Cancel, Neustart, Pfadvalidierung,
   Speicherplatzmangel und Teilreads testen. Hardwaretests erst in der
   aktivierten, lizenzierten Runtime und mit dafür freigegebenem Testmedium
   durchführen. Vor dem Test den genauen erwarteten Ausgabeumfang und die
   erlaubten Funktionen der Runtime prüfen; keine Umgehung implementieren.

### Für den späteren Lizenz-/Runtime-Test benötigte Nutzereingaben

- Offizieller Vendor/Produktname und Link bzw. lokale Kopie der offiziellen
  Integrationsdokumentation.
- Bestätigung, dass die Lizenz für genau diese Runtime, Plattform und den
  beabsichtigten Verarbeitungsweg ausgestellt ist; keine Lizenzgeheimnisse
  übermitteln.
- Installationspfad und nicht geheime Runtime-Abhängigkeiten; Lizenzaktivierung
  selbst bleibt lokal im offiziellen Anbieterprozess.
- Welche Medien-/Titeltypen die lizenzierte Runtime offiziell unterstützt und
  welches Testmedium für einen autorisierten Integrationstest vorgesehen ist.

## Geplante Architektur

1. **Laufwerk und Medienerkennung**
   - Laufwerke auf Windows inventarisieren und konfigurierbar auswählen.
   - Einlegen, Medienwechsel, Auswurf, Lesefehler und nicht unterstützte Medien
     robust erkennen; Polling/Benachrichtigungen gegen doppelte Events absichern.
   - Laufwerksstatus als klaren Zustand modellieren (leer, erkannt, liest,
     bereit zur Entnahme, Fehler).
   - Kein Laufwerkszugriff außerhalb des Disc-Workers; parallele Reads desselben
     Laufwerks ausschließen.

2. **Disc-Reader und lokale Sicherung**
   - Vorhanden: `disc.Reader` und `disc.Ingestor` als testbare Grenzen. Offen:
     Adapter für eine offiziell lizenzierte Runtime, persistente Read-Queue
     sowie deren Verdrahtung mit Web/API und Worker.
   - DVD und Blu-ray explizit unterscheiden und unterstützte Eingaben sowie
     Ausgabeformate dokumentieren. Keine verlustbehaftete Neukodierung im
     schnellen Sicherungsschritt; das lokale Staging bleibt die sichere Quelle
     für die spätere platzsparende Verarbeitung.
   - Ausgabedateien zuerst temporär schreiben, Integrität/Abschluss prüfen und
     danach atomar als lokale Quelle für die Nachbearbeitung übernehmen.
   - Prozessabbruch, Lesefehler, volle Festplatte und Neustart dürfen keine
     gültigen Dateien überschreiben oder halbfertige Ergebnisse als fertig
     kennzeichnen.

3. **Metadaten und Zuordnung**
   - Film vs. Serie sowie Titel, Jahr, Staffel und Episode ermitteln.
   - Erkennungsquelle und Konfidenz anzeigen; bei Mehrdeutigkeit manuelle
     Auswahl/Anpassung ermöglichen, bevor die finale Plex-Datei benannt wird.
   - Laufzeit, Kapitel/Tracks, mehrere Episoden pro Disc und Discs mit mehreren
     Filmfassungen als offene Modellierungsfälle untersuchen.

4. **Persistente Disc-Pipeline**
   - Eigenständige Disc-Aufträge mit Phasen wie `queued`, `reading`,
     `staged`, `remux`, `transfer`, `completed` und `failed` modellieren.
   - Retry, Abbruch, Worker-Neustart und atomare lokale/NAS-Dateioperationen
     sind für den Nachbearbeitungsworker umgesetzt. Noch offen sind
     Reader-Koordination, beide Modus-Policies, Mindestreserve und
     Kapazitätsprüfung vor/nach dem Read,
     parallele CPU-/I/O-Last und automatische Wiederholung bei NAS-Ausfall.
   - Vor dem Transfer zum NAS ein getestetes Plex-Streaming- und
     Speicherprofil ergänzen. Derzeit erfolgt nur Stream-Copy-Remux nach MKV;
     Codec-/Qualitätsprofil, Speicherersparnis und Wiedergabe unter macOS und
     Windows müssen noch anhand echter Testmedien geprüft werden.
   - Fertige Dateien nur über den bestehenden sicheren Transferpfad in die
     Movies-/Series-Ziele übernehmen.

5. **Web-Tab und Benachrichtigungen**
   - Neuen Tab `Discs` in `internal\web\frontend\index.html` ergänzen.
   - Moduswahl, Laufwerkstatus, erkannte Disc, Zuordnung, Queue, Fortschritt,
     Fehler, Staging-Volume-Freiplatz und Aktionen (starten, abbrechen,
     wiederholen, Zuordnung ändern) darstellen.
   - Status-, Modus-, Mapping-, Abbruch- und Retry-Endpunkte sind vorhanden
     und haben gezielte HTTP-Tests. Fortschritt wird über die Statusroute
     geliefert. Browser-Benachrichtigungen sind umgesetzt; systemweite
     Benachrichtigungen für nicht geöffnete Tabs fehlen noch.

## Entwicklungsablauf

### Phase 0 – Anforderungen und Machbarkeit

- Projekt-/Branch-Root, aktuelle Config, Worker-Start und Web-Dashboard prüfen.
- Angeschlossenes Laufwerk, Windows-Version, Medienarten und vorhandene
  Software-/Codec-Verfügbarkeit feststellen.
- Reader-Kandidaten nach DVD-/Blu-ray-Unterstützung, Windows-Betrieb,
  Automatisierbarkeit, Fehlercodes und zulässiger Nutzung bewerten.
- Laut Nutzer sind alle Discs vollständig in seinem Besitz; Zweck ist die
  dauerhafte Verfügbarkeit der eigenen Medien. Besitz allein wird hier nicht
  als rechtliche Freigabe zur Umgehung technischer Schutzmaßnahmen ausgelegt.
  Keine Umgehung implementieren oder dokumentieren; Reader-Auswahl und Nutzung
  müssen im jeweils geltenden rechtlichen Rahmen bleiben.
- Ausgabecontainer, Codec-/Qualitätsprofil, Remux oder Neukodierung,
  automatische Episodenerkennung und Benachrichtigung dokumentieren. Das
  Medienprofil muss insbesondere 4K-HDR-Wiedergabe auf unterstützten Plex-
  Clients für macOS und Windows nachweisen.

### Phase 1 – Modell, Konfiguration und Laufwerkserkennung

- Umgesetzt: Laufwerk/Staging-Konfiguration, Windows-Laufwerksinventarisierung
  sowie Reader-Status-API.
- Offen: ausgewähltes Laufwerk, Medienwechsel-/Hotplug-Erkennung,
  Speicherschwelle und echte Ready-/Eject-Ereignisse.

### Phase 2 – Sicheres Einlesen und Staging

- Umgesetzt: testbarer Reader-Vertrag, Fake-Reader-Tests und atomare
  Staging-Veröffentlichung.
- Offen: Adapter zu einer offiziell lizenzierten Reader-Runtime, persistente
  Read-Jobsteuerung und API/UI-Verdrahtung. Die aktuelle DVD meldet beim
  Betriebssystem-Lesezugriff einen verschlüsselten Sektor; keine weiteren
  Medienzugriffe oder Schutzumgehung. Staging-Quelle bei Fehler/Abbruch
  schützen und später freigegebene Testmedien verwenden.

### Phase 3 – Zuordnung und persistente Queue

- Umgesetzt: SQLite-Jobs samt Migrationen, manuelle Film-/Episoden-/Extra-
  Zuordnung, Retry/Abbruch sowie Hintergrund-Stream-Copy-Remux und atomarer
  NAS-Transfer.
- Offen: Batch-/Schnell-verfügbar-Policies an einen echten Reader koppeln.
  Stream-Copy spart nicht zuverlässig Speicher; Transcode-Profil an Material
  auf Auflösung, Farbtiefe, HDR, Audio/Untertitel und macOS-/Windows-
  Wiedergabe prüfen. Lokale Quelle bleibt bis zum bestätigten Transfer erhalten.

### Phase 4 – Discs-Tab und Benachrichtigungen

- Umgesetzt: Discs-Tab, Status-/Mapping-/Aktions-API und Browser-
  Benachrichtigung mit expliziter Permission; Ready-Bedingung und API-Aktionen
  haben gezielte Tests.
- Offen: Browserbenachrichtigung an echte Reader-Ereignisse koppeln und optional
  Windows-/Hintergrundbenachrichtigung ergänzen.

### Phase 5 – Integration und Betrieb

- `go test ./...`, `go vet ./...` und Windows-Build ausführen.
- Mit rechtmäßig verarbeitbaren Testmedien zuerst DVD, danach Blu-ray testen;
  zusätzlich repräsentatives 4K-HDR-Material für Qualität, Dateigröße und
  macOS-/Windows-Plex-Wiedergabe verwenden. Danach Batchmodus,
  Schnell-verfügbar-Modus, Neustart, NAS-Ausfall und Platzmangel prüfen.
- CPU-/I/O-Verhalten und Staging-Platzbedarf messen; Limits anhand realer
  Ergebnisse abstimmen.
- Erst nach kontrolliertem Test Deployment/Task-Neustart planen. Vorher
  Laufwerkszustand, Queue, Temp-Dateien und aktive IPTV-Jobs prüfen.

## Vor Reader-/Transcode-Integration offen

1. Welches konkrete Laufwerk bzw. wie viele Laufwerke sollen unterstützt
   werden? Ist Hotplug erforderlich? Die Windows-Inventarisierung ist
   vorhanden; echtes Auslesen und Hotplug-Erkennung fehlen.
2. Welche lokal installierten Reader-/Codec-Werkzeuge sind verfügbar und
   rechtlich für den vorgesehenen Einsatz nutzbar?
3. Wie sollen mehrere Episoden pro Disc erkannt werden? Einzelne gestagte
   Titel können bereits manuell zu Episoden oder Extras zugeordnet werden.
4. Die hochwertige, platzsparende Neukodierung nach unverändertem lokalem
   Staging ist gewünscht. Noch festzulegen und zu messen sind Codec,
   Qualitätsstufe und konkrete Plex-Client-Kompatibilität. Das vorhandene
   Download-Remux nach MKV ohne Re-Encoding ist nicht automatisch das passende
   Disc-Zielprofil.
5. Wo genau liegt der Disc-Staging-Ordner, welche Mindestreserve soll auf der
   internen Festplatte frei bleiben und wann dürfen Batch-Dateien gelöscht
   werden?
6. Wie sollen Filme/Serien identifiziert werden und welcher Metadatenanbieter
   bzw. manuelle Workflow ist gewünscht?
7. Soll zusätzlich zur Browserbenachrichtigung eine Windows-/Hintergrund-
   Benachrichtigung erscheinen?
8. Welche konkreten macOS- und Windows-Plex-Clients sowie HDR-fähigen
   Wiedergabegeräte dienen als Kompatibilitätsziele?

## Relevante bestehende Projektbereiche

- `cmd\m3u-dl\main.go` – Prozessstart und Verdrahtung
- `internal\config\config.go`, `config.example.toml` – Konfiguration
- `internal\worker\worker.go` – Download-/Remux-/Transferpipeline
- `internal\disc\reader.go`, `internal\disc\ingest.go`,
  `internal\disc\worker.go`, `internal\disc\space*.go` – Reader-Vertrag,
  hardwarefreies Staging, Speicherplatzabfrage sowie Stream-Copy-Remux und
  atomarer Transfer
- `internal\store\discs.go` – Disc-Modus und persistente Staging-Job-Metadaten
- `internal\store\schema.sql`, `internal\store\store.go`,
  `internal\store\jobs.go`, `internal\store\discs.go` – SQLite-Schema,
  Migrationen und Download-/Disc-Jobs
- `internal\plex\plex.go` – vorhandene Movies-/Series-Pfade und Dateinamen
- `internal\nas\watchdog.go` – SMB-Verfügbarkeit und Reconnect
- `internal\web\server.go` – HTTP-Routen und Handler
- `internal\web\frontend\index.html` – eingebettetes Dashboard
- `.github\HANDOFF.md` – bestehender Betriebs- und Entwicklungsstand

## Prüfen und bauen

Im Projektordner `C:\PlexMediaManager\tools\m3u-downloader`:

```powershell
go test ./...
go vet ./...
$verify = Join-Path $env:TEMP ("m3u-dl-verify-{0}.exe" -f $PID)
go build -o $verify .\cmd\m3u-dl
if ($?) { Remove-Item -LiteralPath $verify }
```

Nach den jüngsten Änderungen bestanden `go test ./...`, `go vet ./...` und
Builds für Windows, macOS/arm64 und Linux/amd64. Die Disc-Tests decken
Größenabschätzung, Reserveprüfung vor dem Read, Abbruch bei unterschrittener
Reserve, Staging-Bereinigung, Reader-Fehler und atomare Veröffentlichung mit
Fake-Readern ab. Das aktuelle UI-Update wurde nicht im Browser gegen die neue
API geprüft: Node.js ist nicht verfügbar, und der Live-Webserver ist ein altes
Binary. Das bestehende Binary wurde weder überschrieben noch neu gestartet.
Windows und der neue Reader-Inventarisierungscode erkennen das ASUS-Laufwerk
auf `E:` sowie ein geladenes Medium mit Label `CHICAGO_FIRE`. Der
Inventarisierungs- und Dateisystemtest waren erfolgreich. Ein 2-KiB-Leseversuch
auf `VTS_06_1.VOB` wurde vom Betriebssystem wegen eines verschlüsselten Sektors
abgewiesen; `ffprobe` konnte keine Streams erkennen. Es wurden keine Dateien
kopiert und kein Schutzmechanismus umgangen. Es wurden auch keine einzelnen
Videosegmente getestet, da auch dies Medieninhalte der geschützten Disc lesen
würden. Echte Inhaltstests mit dieser Disc bleiben bis zu einer offiziell
lizenzierten, freigegebenen Runtime ausgesetzt. Hardwarefreie Tests und Tests
mit regulär lesbaren/synthetischen Medien können fortgesetzt werden. Das
laufende Webserver-Binary ist veraltet und wurde nicht neu gestartet.

## Ergänzung 2026-11-27 – FreeMKV als dateibasierter Prozessor

- FreeMKV `v1.8.11` wurde anhand der offiziellen GitHub-Release-Metadaten
  geprüft; SHA-256 der lokalen Windows-x64-CLI stimmt mit dem offiziellen
  Release-Asset überein. Die Datei ist nicht Authenticode-signiert.
- Ein synthetisches, lokal erzeugtes M2TS wurde mit FreeMKV nach MKV remuxt und
  per FFprobe als lesbares MKV mit Video-/Audiostream geprüft. Es gab keinen
  Zugriff auf das optische Laufwerk, Disc-/ISO-Quellen oder Schlüsseldateien.
- Der neue `FreeMKVFileProcessor` ist getrennt von `disc.Reader` und kann
  optional im bestehenden Disc-Worker ausgewählt werden. FFmpeg bleibt der
  Standard. FreeMKV nimmt nur reguläre Dateien im konfigurierten lokalen
  Staging entgegen; Disc-Images, VOB, UNC-Pfade und das konfigurierte
  optische Laufwerksvolume sind gesperrt. Die CLI wird ohne Shell und ohne
  Disc-/Key-/Drive-Optionen mit Context und Zeitlimit ausgeführt.
- Geänderte Konfiguration: `[disc.file_processing]` mit `provider`,
  `freemkv_path` und `timeout_seconds`; FreeMKV verlangt absolute lokale
  Executable-/Staging-Pfade und ein separates Stagingvolume.
- `go test ./... -count=1`, `go vet ./...`, temporärer Windows-Build und
  FreeMKV-/FFprobe-Synthetiktest bestanden. Keine Prozesse neu gestartet,
  keine Konfiguration deployed.
- Es bleibt beim bisherigen Hardware-Gate: keine Reader-Runtime, kein
  Auslesen der bekannten Disc, keine Schutzumgehung und keine geprüfte
  4K-/HDR-Qualitätsgarantie. Details und Betriebslage stehen im
  `HANDOFF.md`-Sitzungskapitel.

## Betriebsupdate 2026-11-27

- Die Beispielkonfiguration selektiert FreeMKV für lokale Staging-Dateien,
  wenn ein absoluter FreeMKV-Pfad angegeben ist. Bestehende TOML-Konfigurationen
  ohne FreeMKV-Pfad behalten den FFmpeg-Default.
- Die laufende API meldet `/api/discs` als `404`, daher kann der Remux- und
  NAS-Transferzustand für Disc-Jobs nicht live verifiziert werden. Es wurde
  kein Binary aktualisiert und kein Prozess neu gestartet. Vor einem späteren
  Update sind Remuxabschluss und, wenn möglich, NAS-Transfer zu bestätigen.
- Zum aktuellen Betriebspausenstatus siehe den jüngsten Abschnitt im
  Projekt-[`HANDOFF.md`](HANDOFF.md); eine dort bereits aktive gemeinsame
  Download-/IPTV-Pause wurde nicht geändert.

## Aktualisierung 2026-11-29 – lizenzierte MakeMKV-Umgebung

- Der Nutzer hat eine offizielle MakeMKV-Lizenz beschafft. Für weitere Disc-
  Arbeiten MakeMKV ausschließlich aus der installierten, lizenzierten
  Umgebung verwenden. FreeMKV wird nicht installiert, gestartet oder in die
  Anwendung eingebunden; vorhandene Dateien werden nicht verändert.
- MakeMKV bleibt unverändert. Die Anwendung darf nur eine offiziell
  dokumentierte CLI/API als externen Prozess aufrufen. Lizenzaktivierung bleibt
  im offiziellen MakeMKV-Programm; Lizenzmaterial wird von der Integration
  weder gelesen noch kopiert oder protokolliert. Vor Hardwarebetrieb die
  Lizenzbedingungen für den konkreten Automatisierungsweg prüfen.
- Priorität ist automatische Medienerkennung, ein persistenter und sicherer
  MakeMKV-Sicherungslauf ins lokale Staging und danach ein direkter,
  wiederaufnehmbarer NAS-Transfer ohne zusätzliche Konvertierung. Die
  vorhandene Plex-Struktur `Movies\<Titel> (<Jahr>)\...` und
  `Series\<Serie>\Season <Staffel>\...` bleibt verbindlich. Mehrdeutige
  Zuordnungen warten auf manuelle Bestätigung.
- Keine Transcode-/Optimierungsstufe zwischen Sicherung und NAS-Transfer in
  der ersten Ausbaustufe. Erst nach bestandener Ende-zu-Ende-Abnahme darf
  eine separate optionale Konvertierungsphase geplant werden. Sie soll eine
  lokal geprüfte optimierte Ausgabe erzeugen und diese danach in die
  Plex-konforme NAS-Struktur übertragen; das lokale Original bleibt bis dahin
  erhalten.
- Ältere FreeMKV-Implementierungs- und Testnotizen in diesem Dokument
  beschreiben ausschließlich den damaligen Stand und sind nicht als
  Freigabe zur weiteren Verwendung zu verstehen.

## Implementierungsstand 2026-11-29

- MakeMKV-only-Automation, persistente Disc-Read-Jobs, lokales Staging und der
  direkte Transfer zur Plex-Ablage sind im Quellcode umgesetzt. Zwischen
  Sicherung und NAS-Transfer findet bei Disc-Jobs keine zusätzliche
  Konvertierung statt.
- Die MakeMKV-Ausgabe wird vollständig und unverändert übernommen. Die
  dokumentierte CLI bietet keine Auswahl einzelner Sprachspuren; daher werden
  auch weitere von MakeMKV gelieferte Audio-/Untertitelsprachen übertragen.
- Das Webinterface zeigt die eingelegte Disc und den aktiven Sicherungs- oder
  Transferfortschritt. Abgeschlossene Übertragungen sind ein-/ausklappbar und
  können aus dem Verlauf entfernt werden; offene Jobs und Disc-Deduplizierung
  bleiben dabei erhalten.
- Vollständige Go-Tests, `go vet` und Windows-Build waren erfolgreich. Der
  Test mit der eingelegten Disc prüfte nur Metadaten; vollständiges Auslesen
  und NAS-Transfer wurden nicht getestet.
- Die Benutzerkonfiguration enthält noch keinen `[disc]`-Abschnitt. Die
  Automation läuft daher noch nicht; aktive Prozesse und Binary blieben
  unangetastet. Ende-zu-Ende-Abnahme und produktiver Start sind offen.
- Eine spätere Konvertierung ist nicht implementiert und bleibt bis zur
  erfolgreichen unveränderten Abnahme sowie einer separaten Nutzerfreigabe
  ausgeschlossen.

## Implementierungs- und Betriebsstand 2026-12-02 – 23:39:28 CET

### Aktueller Funktionsstand

- Disc-Auftragsgruppen sind in der aktiven Liste einklappbar; Gruppen und der
  gesamte abgeschlossene Verlauf starten eingeklappt bzw. behalten ihren
  Gruppenstatus über die fünfsekündige UI-Aktualisierung hinweg.
- Einzelnes Löschen ist nur für abgeschlossene Aufträge möglich. UI-Bestätigung
  ist erforderlich; NAS-Dateien und Manifestdateien werden nicht gelöscht.
  Aktive und ausstehende Aufträge bleiben geschützt.
- TheDiscDB-GraphQL-Abfragen laden die Quellgröße. Direkte M2TS-Treffer
  benötigen Quelldateiname/Segment und eindeutige Laufzeit; wenn eine
  DiscDB-Quellgröße vorhanden ist, muss sie exakt der STREAM-Dateigröße
  entsprechen. MakeMKV-Ausgabegrößen werden ausdrücklich nicht mit der
  DiscDB-Quellgröße verglichen. Identitätsgleichheit berücksichtigt außerdem
  Quelldateiname und Extra-Kategorie.
- DVDCompare wurde als manuelle Gegenprobe für deutsche Extras und Laufzeiten
  bewertet. Die Quelle liefert keine verlässlichen Disc-Dateinummern und
  Quellgrößen für automatisches Matching; eine automatische Abfrage ist wegen
  der Nutzungs-/Robots-Einschränkungen nicht integriert.

### Abnahme und Laufzeit

- `go test -count=1 ./...`, `go vet ./...` und Windows-Build waren erfolgreich.
  Die UI wurde im Browser geprüft: Gruppen lassen sich einklappen, der Zustand
  bleibt bei Polling erhalten, und abgeschlossene Einträge zeigen eine
  Einzel-Löschaktion.
- Das Binary `m3u-dl.exe` wurde am 2026-12-02 um 23:25 aktualisiert. Web- und
  Worker-Tasks `PlexMediaManager-Web` und `PlexMediaManager-Worker` laufen;
  `/api/discs` antwortet. Das vorherige Binary liegt als
  `m3u-dl.exe.pre-disc-management-20261202-232523` bereit.
- Momentaufnahme vom 23:38 CET: Laufwerk `E:` meldet `TOP_GUN`; der Reader steht
  auf `read_stopped`. Es laufen weder Disc-Reads noch Transfers. Die Queue
  enthält 30 ausstehende Inception-Aufträge und sieben abgeschlossene Top-Gun-
  Aufträge (IDs 50–56, `MANUAL-REREAD:9`).
- Das Manifest
  `C:\PlexMediaManager\temp\Discs\Top Gun Maverick-staged-2391725954\disc-manifest.json`
  enthält die DiscDB-Quellen `00001.mpls` und `00635.m2ts` bis `00640.m2ts`.
  Alle sieben manifestierten Zielpfade unter
  `Z:\Top Gun Maverick (2022)` wurden geprüft und sind vorhanden. Die
  Inception-Aufträge blieben unverändert.

### Offene Anforderungen und Betriebsgrenzen

- Es findet weiterhin keine Konvertierung zwischen MakeMKV-Sicherung und
  NAS-Transfer statt. Eine Konvertierungsentwicklung bleibt bis zur separaten
  Freigabe des Nutzers gesperrt.
- Der Nutzerwunsch, nur deutsche und englische Sprachen zu übertragen, ist
  noch nicht erfüllt: MakeMKV-Ausgaben werden vollständig übernommen, ohne
  Sprachfilter. Die dokumentierte CLI bietet derzeit keine Auswahl einzelner
  Audio-/Untertitelspuren; vor Änderungen muss eine unterstützte, lizenzierte
  Schnittstelle verifiziert werden.
- Vor dem nächsten Hardware-Read den Laufwerkszustand erneut prüfen. Trotz
  sichtbarer `TOP_GUN`-Disc keinen neuen Lesevorgang ohne entsprechenden
  Auftrag starten; keine ausstehenden Inception-Aufträge nebenbei verändern.
