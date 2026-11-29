# Plex Media Manager – Zwischenplan FreeMKV → MakeMKV

Stand: 2026-11-27  
Ziel-Branch: `Bluray`  
Repository: `C:\PlexMediaManager\tools\m3u-downloader`

Dieses Dokument ergänzt die bestehenden Dateien `HANDOFF-Bluray.md`, `HANDOFF-Bluray-Copilot.md` und `HANDOFF-Bluray-Legal-Reader-Gate.md`. Es ersetzt deren Projektstand und Qualitätsanforderungen nicht. Es konkretisiert ausschließlich die vorläufige Toolstrategie und die spätere Ablösung durch MakeMKV.

## 1. Zielentscheidung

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

## Umsetzungsergebnis 2026-11-27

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

## Betriebsupdate 2026-11-27 – FreeMKV bis MakeMKV verfügbar ist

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
