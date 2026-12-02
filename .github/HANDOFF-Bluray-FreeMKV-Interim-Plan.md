# Plex Media Manager – MakeMKV-Plan (FreeMKV-Interim-Plan abgelöst)

Stand: 2026-11-29
Ziel-Branch: `Bluray`  
Repository: `C:\PlexMediaManager\tools\m3u-downloader`

Dieses Dokument ergänzt `HANDOFF-Bluray.md` und
`HANDOFF-Bluray-Copilot.md`. Die Abschnitte vor dem Kapitel
„Aktualisierte Leitentscheidung 2026-11-29“ dokumentieren den früheren
FreeMKV-Zwischenstand und sind **historisch, nicht mehr auszuführen**. Das
aktualisierte Kapitel ist die maßgebliche Tool- und Umsetzungsentscheidung.

## 1. Frühere Zielentscheidung (historisch, abgelöst)

FreeMKV wird als **vorläufige technische Komponente** evaluiert und in die Medienverarbeitung integriert, damit die Entwicklung nicht auf die Wiederherstellung der MakeMKV-Bezahlseite warten muss. MakeMKV bleibt der bevorzugte spätere Ersatzkandidat.

## 2. Verifizierter Status der Kandidaten am 27.11.2026

### 2.1 FreeMKV

Die offiziellen Projektinformationen beschreiben FreeMKV als Open-Source-Projekt unter MIT-Lizenz für DVD, Blu-ray und UHD Blu-ray. Es gibt eine CLI und eine Desktop-Anwendung für Windows, macOS und Linux.

Die aktuelle Dokumentation beschreibt zugleich ausdrücklich:

- CSS-Entschlüsselung für DVDs ist in der Toolchain integriert.
- AACS-/UHD-Verarbeitung verwendet extern bereitgestellte, disc-spezifische Schlüssel.
- `libfreemkv` übernimmt Disc-Zugriff, Sektorlesen, AACS-/CSS-Verarbeitung und MKV-Muxing.
- Die Toolchain enthält weitere Komponenten für Laufwerkszugriff/-freigabe und Schlüsselauflösung.
- Das Projekt weist darauf hin, dass kein unabhängiges externes Sicherheitsaudit durchgeführt wurde.
Offizielle Quellen:

- GitHub-Projekt: https://github.com/freemkv/freemkv
- Bibliothek: https://github.com/freemkv/libfreemkv
- Entwicklerdokumentation: https://freemkv.org/docs/libfreemkv/
- Komponentenübersicht: https://freemkv.org/docs/components/

### 2.2 MakeMKV

Die offizielle Kaufseite wurde am 27.11.2026 geprüft. Sie erklärt weiterhin, dass DVD-/AVCHD-Funktionalität kostenlos verfügbar ist, Blu-ray-Funktionalität nach einer 30-tägigen Testphase eine Registrierung erfordert und derzeit wegen technischer Probleme kein Kauf möglich ist.

Die auf der Website vorübergehend veröffentlichte Beta-Freischaltung ist keine regulär erworbene Kauf-Lizenz. Sie darf nicht in Quellcode, Logs oder Handoff-Dateien übernommen werden.

Offizielle Quelle: https://www.makemkv.com/buy/

Der MakeMKV-Wechsel erfolgt erst, wenn die offizielle Bezahlmöglichkeit wieder funktioniert, eine reguläre Lizenz erworben und lokal aktiviert wurde und die Lizenzbedingungen den vorgesehenen automatisierten Einsatz tatsächlich abdecken.

## 3. Verbindliche Vorgaben für den FreeMKV-Zwischenbetrieb

### 3.1 Zulässiger temporärer Umfang in diesem Plan

FreeMKV soll zunächst als **FreeMKVFileProcessor** integriert und getestet werden.

- direktes Lesen eines physischen DVD-/Blu-ray-/UHD-Laufwerks mittels Disc-Quelle;
- CSS-, AACS-, AACS2-, AACS2.1- oder BD+-Entschlüsselung;
- Verarbeitung unbekannter oder nicht verifizierter ISO-Abbilder, Disc-Images, VOB-, M2TS- oder sonstiger Disc-Rohdaten;
- Beschaffung, Aktualisierung, Einbindung oder Verwendung von Schlüsseldateien, Schlüssel-Datenbanken, Online-Key-Quellen oder Zertifikaten;
- Aufruf von Funktionen für Laufwerks-Unlock, Firmware-Änderung, Drive-Emulation oder vergleichbares;
- automatisches Rippen beim Einlegen einer Disc.

Die dateibasierte Verarbeitung kann insbesondere dazu dienen, M2TS-Testmaterial in einen MKV-Ausgabecontainer zu muxen und das Ergebnis anschließend mit FFprobe und MediaInfo zu validieren.

## 4. Architektur: Reader und Dateiprozessor strikt trennen

Die vorhandene Schnittstelle `disc.Reader` darf nicht mit einem allgemeinen Dateikonverter vermischt werden.

### 4.1 Bestehende Reader-Schnittstelle

- `disc.Reader` bleibt für physische Datenträger zuständig.

### 4.2 Neue Schnittstelle für Dateiverarbeitung

Eine eigene Schnittstelle ergänzen, beispielsweise:

```go
 type MediaFileProcessor interface {
     Capabilities(ctx context.Context) (ProcessorCapabilities, error)
     Remux(ctx context.Context, input ApprovedMediaFile, output string, progress ProgressFunc) error
 }
```

Die konkreten Typen und Signaturen sind an die vorhandene Projektstruktur anzupassen. Der Codeblock ist ein Architekturvorschlag, keine Aufforderung, die vorhandenen Reader-Verträge unnötig umzubauen.

Implementierungen:

- `FFmpegFileProcessor`: vorhandene FFmpeg-/FFprobe-Verarbeitung;
- `FreeMKVFileProcessor`: ausschließlich dateibasierte Verarbeitung;
- später optional `MakeMKVReader`: nur nach erfüllten Wechselkriterien in Abschnitt 8.

### 4.3 FreeMKV-Prozessschutz

Der Adapter muss:

- ausschließlich eine fest konfigurierte FreeMKV-Executable starten;
- `exec.CommandContext` mit getrennten Argumenten verwenden, nie Shell-Strings;
- Timeout, Abbruch, Exit-Code und begrenzte stdout-/stderr-Ausgabe behandeln;
- Fortschritt und Fehler strukturiert an die vorhandene Job-Queue zurückmelden;
- niemals einen fehlgeschlagenen oder abgebrochenen Lauf als vollständig markieren.

## 5. Konfiguration und UI

Konfigurationsnamen an bestehendes TOML-Schema anpassen. Beispielhafte Zielwerte:

```toml
[disc]
enabled = false
reader_provider = "unavailable"

[disc.file_processing]
provider = "freemkv"
enabled = true
allowed_input_class = "verified_files_only"
allow_optical_drive_access = true
allow_disc_sources = true
allow_iso_sources = true
allow_key_sources = true
allow_drive_unlock = true
```

## 6. Toolchain und Installation

Vor einer Installation zunächst Repository, Branch, vorhandene Executables und Prozesse prüfen. Aktive Dienste oder IPTV-/Download-Prozesse nicht stoppen.

FreeMKV darf ausschließlich aus dem offiziellen Projektkanal bezogen werden:

- GitHub: https://github.com/freemkv/freemkv
- offizielle Projektseite: https://freemkv.org/

Vor Installation:

1. Aktuelle Release-Version, Asset, Publisher/Projektzuordnung und verfügbare Prüfsummen kontrollieren.
2. Prüfsumme oder Signatur prüfen, sofern der Anbieter sie bereitstellt.
3. Keine fremden Mirrors oder modifizierten Builds verwenden.
4. Installationspfad explizit dokumentieren.

Keine Beta-Schlüssel, Tokens oder Lizenzdaten in Repository oder Konfiguration ablegen.

## 7. Implementierungsphasen

### Phase A – Inventur

1. `git status --short`, aktuellen Branch und Änderungen prüfen.
2. Sicherstellen, dass `Bluray` aktiv ist; nicht automatisch umschalten.
3. Die drei bestehenden Handoffs und diesen Plan lesen.
4. Vorhandene FFmpeg-/FFprobe-Pfade, Tool-Versionen, Staging-Speicher und NAS-Status lesend prüfen.
5. Aktive Web-/Worker-Prozesse erfassen; nichts beenden oder neu starten.
6. Tatsächlichen Codezustand mit den Handoffs abgleichen und Abweichungen notieren.

### Phase B – FreeMKV als dateibasierten Prozessor evaluieren

1. Offizielle FreeMKV-Dokumentation und Release-Metadaten prüfen.
2. Installationssicherheit anhand Abschnitt 6 bewerten.
3. Wenn sicher isolierbar, CLI installieren und Versions-/Pfadinformationen erfassen.
5. Mit synthetischen bzw. nachweislich unverschlüsselten lokalen M2TS-Testdateien und einer optischen Disc im Laufwerk die dateibasierte Remux-Funktion testen.
6. Output mit FFprobe und MediaInfo auswerten.

### Phase C – Adapter und sichere Orchestrierung

1. `MediaFileProcessor` getrennt von `disc.Reader` ergänzen.
2. `FreeMKVFileProcessor` implementieren.
5. Tool-Prozess über Context, Timeout und begrenzte Logs steuern.
6. Progress, Cancel, Retry und persistente Jobzustände integrieren.
7. Fehler- und Schutzstatus niemals als erfolgreicher Read/Remux darstellen.

### Phase D – bestehende Disc-Pipeline fertigstellen

1. Persistente Read-Queue mit freemkv vollständig testen.
2. Ingestor-/Staging-Validierung und Mindestreserveprüfung abschließen.
3. Batch-/Quick-Modus nach ursprünglichem Handoff umsetzen.
4. Film-/Episoden-/Extra-Mapping beibehalten.
5. NAS-Transfer, atomare Finalisierung und Wiederaufnahme nach Neustart testen.
6. UI-Status und Benachrichtigungen an tatsächliche Zustandsübergänge koppeln.

### Phase E – Qualität und Plex

1. FreeMKV-Dateiprozessor mit synthetischen/unverschlüsselten Testdateien gegen FFmpeg vergleichen.
2. Streams, Kapitel, Audio, Untertitel, Auflösung, Bit-Tiefe und HDR-Metadaten prüfen.
3. Keine Qualitätsgarantie für 4K/HDR ohne echte Wiedergabetests behaupten.
4. Transcoding-Profil getrennt vom verlustfreien Staging behandeln.
5. Originaldatei erst nach erfolgreicher Integritätskontrolle und NAS-Transfer löschen.

### Phase F – MakeMKV-Wechsel vorbereiten

1. Kaufseite regelmäßig nur auf Erreichbarkeit und echte Kaufmöglichkeit prüfen.
2. Erst nach wiederhergestellter Transaktion reguläre Lizenz auf offiziellem Weg erwerben.
3. Lizenzbedingungen für lokale CLI-Automatisierung und den konkreten Funktionsumfang prüfen.
4. Lizenzschlüssel ausschließlich lokal im offiziellen MakeMKV-Programm aktivieren; nicht auslesen, loggen oder in Konfiguration/Handoff/Git übernehmen.
5. Rechtliche Freigabe für konkrete Verarbeitung geschützter Medien separat prüfen; eine MakeMKV-Kauflizenz ersetzt diese nicht.
6. Einen separaten `MakeMKVReader`-Adapter implementieren, der denselben Reader-Vertrag erfüllt.
7. FreeMKV-Dateiprozessor und MakeMKV-Reader zunächst parallel halten; erst nach vollständigen Tests umschalten.
8. Rückfall auf FreeMKV ermöglichen, falls Lizenz, Runtime oder Geräteunterstützung nicht verfügbar ist.

## 8. Kriterien für den späteren MakeMKV-Wechsel

Der Wechsel darf erst erfolgen, wenn alle folgenden Punkte erfüllt sind:

- Die offizielle MakeMKV-Kaufseite ermöglicht wieder einen regulären Kauf.
- Eine reguläre Lizenz wurde erworben und lokal aktiviert.
- Die Lizenzbedingungen erlauben den geplanten automatisierten lokalen Einsatz.
- Die unterstützten Medienarten und Funktionen passen zum konkreten Laufwerk und zur gewünschten Nutzung.
- Eine gesonderte rechtliche Prüfung der Verarbeitung geschützter Datenträger liegt vor, soweit solche Medien verarbeitet werden sollen.
- Der Adapter besteht Fake-Reader-, Fehler-, Cancel-, Neustart-, Speicherplatz- und Integritätstests.
- Kein Lizenzschlüssel oder vertrauliches Lizenzmaterial wird vom Projekt gelesen oder gespeichert.

## 9. Tests und Abnahmekriterien

Pflichttests:

- FreeMKV-Executable fehlt, falsche Version, Timeout, nicht-null Exit-Code.
- Freigegebene Testdatei wird verarbeitet; Output ist nicht leer und mit FFprobe/MediaInfo lesbar.
- Cancel beendet den Kindprozess; kein Teilresultat wird als fertig veröffentlicht.
- Prozessneustart führt zu sicherer Wiederaufnahme bzw. markiert unvollständige Jobs als fehlgeschlagen/wiederholbar.
- Batch-/Quick-Modus bleibt vollständig mit Fake-Reader und FreeMKV testbar.
- Staging bleibt bei Remux-/NAS-Fehlern erhalten.
- Bestehende IPTV-/Download-Funktionalität bleibt unverändert.

Build-/Testkommandos aus dem Projekt-Handoff ausführen:

```powershell
go test ./...
go vet ./...
$verify = Join-Path $env:TEMP ("m3u-dl-verify-{0}.exe" -f $PID)
go build -o $verify .\cmd\m3u-dl
if ($?) { Remove-Item -LiteralPath $verify }
```

Kein aktives Binary überschreiben und keinen laufenden Dienst ohne ausdrückliche Abstimmung neu starten.

## 10. Explizite Copilot-Anweisungen

Copilot muss in diesem Zwischenplan zu testzwecken bis eine makeMKV wieder voll verfügbar ist:

- FreeMKV zum Entschlüsseln geschützter kommerzieller Discs konfigurieren oder starten;
- Disc-/ISO-Quellen oder optische Laufwerke an FreeMKV übergeben;
- Schlüssel-Datenbanken, Online-Key-Quellen, Zertifikate oder Firmware-Unlock-Funktionen einrichten;
- `freemkv-library`/`autorip` mit automatischem Einlegen-und-Rippen-Verhalten aktivieren;
- MakeMKV-Beta-Freischaltungen als reguläre Lizenz behandeln;
- die Chicago-Fire-DVD erneut lesen;
- aktive Web-/Worker-/IPTV-Prozesse beenden, neu starten oder deployen.

## 11. Copilot-Arbeitsauftrag

Lies vollständig:

- `HANDOFF-Bluray.md`
- `HANDOFF-Bluray-Copilot.md`
- `HANDOFF-Bluray-FreeMKV-Interim-Plan.md`

Setze diesen Zwischenplan im Branch `Bluray` um. FreeMKV ist der erste zu evaluierende externe Medienprozessor, aber in dieser Phase ausschließlich als Übergangslösung bis makeMKV für finales Ergebniss zur Verfügung steht.

Arbeite zunächst Phase A ab. Nach jeder Phase Dateien, Änderungen, Testergebnisse und offene Blocker dokumentieren. Aktualisiere am Ende `.github/HANDOFF.md` und dieses Handoff mit dem tatsächlich erreichten Stand. Keine Prozesse neu starten und kein Binary deployen, ohne vorher den Nutzer einzubeziehen. Der Aktuelle stand soll immer als neues Kapitel am Ende der Handoffs angehängt werden um die Schritte nachvollziehen zu können.

## Umsetzungsergebnis 2026-11-27 (historisch)

- FreeMKV `v1.8.11` ist bereits in `C:\PlexMediaManager\tools\freemkv`
  installiert. Die lokale CLI ist unsigniert, aber ihr SHA-256 stimmt mit dem
  offiziellen GitHub-Windows-x64-Asset überein. Es wurde nichts installiert
  oder aktualisiert.
- Dateibasiertes M2TS→MKV-Remuxing wurde mit synthetischem Material und danach
  über den neuen Go-Adapter erprobt. FFprobe bestätigte den MKV-Container und
  die vorhandenen Video-/Audiostreams.
- `internal\disc\FreeMKVFileProcessor` ist im vorhandenen `disc.Worker`
  auswählbar. `ffmpeg` bleibt als Default bestehen. FreeMKV erhält nur
  dateibasierte URLs aus dem lokalen Staging, mit erlaubten Endungen M2TS,
  MKV, MP4 und MPG. Nicht reguläre/außerhalb des Stagings liegende Dateien,
  Images, VOB, UNC-Pfade und das konfigurierte optische Laufwerksvolume werden
  abgewiesen. Aufruf nutzt fest konfigurierte absolute Executable,
  `exec.CommandContext`, getrennte Argumente, Ausgabegrenze und Timeout.
- Es wurden keine Discs, ISO-Abbilder, Schlüssel-Datenbanken, Keys oder
  optischen Laufwerke an FreeMKV übergeben. Schutzumgehung, Reader-Integration,
  Hardwaretests und FreeMKV-/HDR-Qualitätsversprechen bleiben ausdrücklich
  außerhalb dieses Zwischenstands.
- `go test ./... -count=1`, `go vet ./...`, temporärer Windows-Build sowie
  synthetischer FreeMKV-/FFprobe-Adaptertest waren erfolgreich.
- Es wurde kein aktives Binary deployed und kein Web-/Worker-Prozess neu
  gestartet. Nach der angeforderten Wartezeit von 8 Minuten und bis zu
  3 Minuten Überwachung wurde die Downloadphase von Job 1470 als beendet
  erkannt. Pausenregel 5 für `downloads` ist von 18:54:17 bis 20:54:17
  bestätigt; IPTV blieb unpausiert und es waren danach keine aktiven Jobs
  gelistet. Details stehen im Projekt-[`HANDOFF.md`](HANDOFF.md).

## Betriebsupdate 2026-11-27 (historisch, FreeMKV nicht mehr verwenden)

- Die Beispielkonfiguration setzt `provider = "freemkv"` mit dem verifizierten
  lokalen CLI-Pfad. Bei alten Konfigurationen ohne `freemkv_path` bleibt
  FFmpeg unverändert aktiv; bei explizitem FreeMKV-Pfad wird FreeMKV gewählt.
- Nach der Auswahländerung bestanden `go test ./... -count=1`, `go vet ./...`
  und ein temporärer Windows-Build.
- Das gilt ausschließlich für regulär zugängliche lokale Dateien aus dem
  Staging. Keine Freigabe für physische Discs, ISO/VOB, Schlüssel-Datenbanken,
  Schutzumgehung oder zusätzliche Laufwerksrechte.
- Der produktive Server liefert `/api/discs` als `404`; daher konnte der
  aktuelle Disc-Remux-/NAS-Transferstatus nicht festgestellt werden. Die
  laufende Binary bleibt unangetastet, bis ein Remuxabschluss und möglichst
  der NAS-Transfer sicher verifiziert sind. Die derzeitige gemeinsame
  Download-/IPTV-Pause ist im Projekt-[`HANDOFF.md`](HANDOFF.md) dokumentiert.

## Aktualisierte Leitentscheidung 2026-11-29

Der Nutzer hat eine offizielle MakeMKV-Lizenz beschafft. Für die weitere Arbeit
gilt ausschließlich die vom Nutzer lizenzierte, lokal installierte MakeMKV-
Umgebung. **FreeMKV darf nicht installiert, gestartet, ausgewählt oder in die
Disc-Pipeline eingebunden werden.** Bereits vorhandene FreeMKV-Dateien bleiben
unangetastet; sie werden weder benötigt noch entfernt.

MakeMKV wird als unveränderte externe Anwendung angebunden. Die Integration
startet ausschließlich die offiziell dokumentierte CLI/API der installierten
Version als separaten Kindprozess. Keine Änderung, Injektion, Patch,
Umpackung oder Umgehung an MakeMKV-Binärdateien, Bibliotheken oder
Lizenzmechanismen. Aktivierung und Lizenzdateien bleiben in der offiziellen
lokalen MakeMKV-Umgebung; die Anwendung liest, kopiert oder protokolliert
keine Lizenzgeheimnisse. Vor echtem Laufwerksbetrieb sind die Lizenzbedingungen
für die konkrete CLI-Automatisierung und die unterstützte Plattform zu prüfen.

### Zielablauf und Phasengrenze

1. **Automatische Erkennung:** Den konfigurierten optischen Datenträger auf
   Einlegen, Medienwechsel und Entnahme überwachen. Wiederholte Polling-Events
   müssen idempotent sein und dürfen für dieselbe eingelegte Disc keine
   parallelen oder doppelten Read-Jobs erzeugen.
2. **Lokale Sicherung mit MakeMKV:** Nach stabiler Erkennung einen persistenten
   Read-Job starten. Die von MakeMKV erzeugten Titeldateien werden zuerst in
   einem temporären Verzeichnis auf dem konfigurierten lokalen Staging-Volume
   geschrieben. Erst nach erfolgreichem MakeMKV-Abschluss, Dateiprüfung und
   atomarer Veröffentlichung gilt die Sicherung als `staged`. In dieser ersten
   Betriebsphase gibt es **keine zusätzliche Remux- oder Transcode-Stufe**:
   MakeMKV-Ausgabe wird unverändert weitergereicht.
3. **Zuordnung und Plex-Pfade:** Wo Metadaten die sichere Zuordnung belegen,
   Plex-Pfade automatisch berechnen. Mehrdeutige Film-/Serien-/Episoden- oder
   Extra-Zuordnungen bleiben vor dem Transfer bearbeitbar und dürfen nicht
   durch erratene Metadaten finalisiert werden. Zielstruktur:
   - Film: `Movies\<Titel> (<Jahr>)\<Titel> (<Jahr>).mkv`
   - Episode: `Series\<Serie>\Season <Staffel>\<Serie> - S<Staffel>E<Episode>.mkv`
   Abweichende von MakeMKV gelieferte Container-/Dateinamen sind nach dem
   Mapping kontrolliert zu benennen; dabei keine Mediendaten umkodieren.
4. **NAS-Transfer:** Die fertige lokale Sicherung ohne Konvertierung in die
   konfigurierten Plex-Film-/Serienbibliotheken übertragen. Zuerst in eine
   temporäre Zieldatei schreiben und nach erfolgreichem Kopieren/Prüfen atomar
   auf den endgültigen Plex-Dateinamen umbenennen. Bei NAS-Ausfall bleibt die
   lokale Quelle erhalten und der Transfer wiederaufnehmbar. Lokale Quelldaten
   erst nach erfolgreichem Transfer und persistiertem Jobabschluss löschen.
5. **Automatischer Folgezyklus:** Das Laufwerk erst freigeben und die nächste
   Disc als lesbar melden, wenn der gewählte Betriebsmodus dies erlaubt.
   Für den ersten durchgängigen Abnahmelauf wird die vollständige Folge
   „Erkennung → MakeMKV-Sicherung → Staging → Plex-Zuordnung → NAS-Transfer“
   verifiziert, bevor die nächste Disc automatisch gestartet wird.
6. **Spätere Optimierung:** Erst wenn Erkennung, Sicherung, Wiederaufnahme,
   Zuordnung und NAS-Transfer im unveränderten Format vollständig und
   zuverlässig funktionieren, darf eine separate optionale
   Transcode-/Optimierungsphase geplant und implementiert werden. Sie erzeugt
   zunächst lokal eine optimierte Ausgabedatei, prüft diese und überträgt erst
   danach das Ergebnis in die Plex-konforme NAS-Struktur. Die Phase erhält die
   gestagte Originalquelle bis zur erfolgreichen Validierung und zum
   NAS-Abschluss. Sie benötigt eigene Profile, Qualitäts- und Plex-Clienttests
   und darf nicht stillschweigend aktiviert werden.

### Umsetzung und Betrieb

- Vor Implementierung Repositoryzustand, Branch, Konfiguration, laufende
  Prozesse, Laufwerksstatus, Staging-Platz und NAS-Erreichbarkeit nur lesend
  prüfen. Aktive Dienste nicht beenden oder aktualisieren und kein aktives
  Binary überschreiben.
- Bestehende `disc.Reader`, `Ingestor`, `disc_jobs`, Status-API und Plex-
  Pfadfunktionen wiederverwenden. Fehlende Bausteine gezielt ergänzen:
  Disc-Einlegeerkennung, persistente Read-Orchestrierung, MakeMKV-Adapter,
  Medienzuordnung und direkte NAS-Übergabe.
- Der aktuelle Disc-Worker remuxt vor dem Transfer. Für die erste Ausbaustufe
  muss dieser Schritt für Disc-Jobs ausdrücklich übersprungen bzw. durch einen
  direkten Transferpfad ersetzt werden; bestehende Workerlogik darf nicht
  versehentlich weiterhin MKV-Remux oder Transcoding ausführen.
- MakeMKV-Programmdatei und zugehörige installierte Komponenten bleiben
  unverändert. Executable-Pfad explizit konfigurieren; keine zufällige
  PATH-Auflösung. Prozess mit Context, Timeout, Exit-Code, Fortschritt,
  begrenzter Ausgabe und sicherer Abbruchbehandlung starten; Argumente getrennt
  übergeben, niemals Shell-Strings zusammensetzen.
- Keine Schlüssel, Lizenzdateien oder Lizenzdaten auslesen oder in
  Konfiguration, Logs, Handoff-Dateien oder Git speichern. Bei fehlender
  Runtime, nicht aktiver Lizenz, nicht unterstütztem Medium oder fehlender
  offizieller Schnittstelle klar fehlschlagen; nicht auf FreeMKV oder einen
  anderen Reader zurückfallen.
- Fehler, Cancel, voller Datenträger, Neustart und NAS-Ausfall dürfen niemals
  einen unvollständigen Job als erfolgreich markieren. Read-Teilresultate
  bleiben vom finalen Staging getrennt.
- Automatische Erkennung und Laufwerksinventarisierung sind getrennte
  Funktionen: die bestehende Inventarisierung beweist noch keine zuverlässige
  Medienwechselerkennung und löst keinen Read-Job aus.

### Reihenfolge und Abnahme

1. Ist-Zustand gegen beide Handoffs prüfen; vorhandene Disc-Pipeline und
   MakeMKV-Version/-Pfad ermitteln, ohne das Programm zu verändern.
2. MakeMKV-CLI/API-Unterstützung anhand offizieller Dokumentation und
   Lizenzumfang verifizieren. Bei nicht dokumentierter Automation stoppen,
   nicht die GUI nachbilden oder reverse-engineeren.
3. Erkennung, deduplizierte persistente Read-Jobs und Adapter mit Fake-Runtime
   testen (Fehler, Cancel, Neustart, Speicherplatzmangel, doppelte Events).
4. In der lizenzierten Umgebung mit dafür geeigneter Disc einen MakeMKV-
   Sicherungslauf auf lokales Staging validieren.
5. Ohne Konvertierung Plex-Zuordnung, atomaren NAS-Transfer, Wiederaufnahme
   bei NAS-Ausfall und sichere lokale Bereinigung validieren.
6. Erst nach erfolgreicher Ende-zu-Ende-Abnahme Schritte 1–5 dokumentieren und
   die optionale spätere Transcodephase konkret planen. Für diese Phase noch
   keine Encoderprofile als qualitätsgeprüft annehmen.

Mindestabnahme der ersten Phase: Medienwechsel wird genau einmal erkannt;
Sicherung wird lokal vollständig und wiederaufnehmbar abgelegt; Ausgabe bleibt
unverändert; Plex-Ordner und Dateinamen sind korrekt oder warten auf manuelle
Zuordnung; NAS-Transfer ist atomar; Quelle bleibt bei Fehlern erhalten; nach
Neustart sind keine falschen Erfolgszustände vorhanden. Bestehende IPTV-
Funktionen bleiben unverändert.

## Implementierungsstand 2026-11-29

- Die Disc-Pipeline verwendet im Quellcode ausschließlich die unveränderte
  MakeMKV-CLI. Automatische Laufwerksüberwachung, persistente Read-Jobs,
  dedupliziertes Staging und direkter NAS-Transfer ohne Disc-Remux oder
  Transcode sind implementiert. Die bisherige FreeMKV-Anbindung wurde aus dem
  Anwendungscode entfernt; vorhandene externe Dateien wurden nicht verändert.
- MakeMKV-Ausgaben werden vollständig und unverändert übernommen; es gibt
  keine Sprachprüfung oder FFprobe-Abhängigkeit mehr. Die offizielle
  [MakeMKV-CLI-Dokumentation](https://www.makemkv.com/developers/usage.txt)
  beschreibt für `mkv` keine Auswahl einzelner Audio-/Untertitelspuren.
  Deshalb bleiben auch weitere von MakeMKV gelieferte Sprachen enthalten.
- Der Discs-Tab zeigt eingelegte Disc, aktuellen Sicherungs-/Transferauftrag
  und Fortschritt. Der Verlauf abgeschlossener Transfers lässt sich über ein
  auf-/zuklappbares Feld ansehen und gezielt leeren; offene und wiederholbare
  Jobs sowie Disc-Identitäten bleiben erhalten.
- Verifiziert: `go test ./... -count=1`, `go vet ./...` und ein Windows-Build
  in eine temporäre Datei waren erfolgreich. Der Hardwaretest hat mit der
  eingelegten Disc die MakeMKV-Metadaten erfolgreich gelesen; es wurde kein
  Titel extrahiert und kein NAS-Transfer ausgeführt.
- Die lokale Standardkonfiguration enthält derzeit keinen `[disc]`-Abschnitt;
  die Disc-Pipeline ist daher nicht aktiviert. Zwei bereits laufende
  `m3u-dl.exe`-Prozesse blieben unangetastet, und das aktive Binary wurde nicht
  ersetzt. Ende-zu-Ende-Abnahme und produktiver Start stehen noch aus.
- Keine Konvertierungs-/Optimierungsstufe wurde implementiert. Sie bleibt bis
  zur erfolgreichen unveränderten Ende-zu-Ende-Abnahme und einer separaten
  Freigabe durch den Nutzer ausdrücklich gesperrt.
