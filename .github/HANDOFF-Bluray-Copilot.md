# Plex Media Manager – Disc-Digitalisierung: Copilot-Implementierungs-Handoff

Stand: 2026-12-02 23:39:28 CET (UTC+01:00)
Ziel-Branch: `Bluray`  
Repository: `C:\PlexMediaManager\tools\m3u-downloader`  
Ausgangsdokument: `HANDOFF-Bluray.md`

> Dieses Dokument ist ein Arbeitsauftrag für GitHub Copilot Agent in VS Code. Es ergänzt das bestehende Handoff und ersetzt es nicht. Vor Änderungen den tatsächlichen Repository-, Branch-, Prozess-, Laufwerks- und Speicherzustand prüfen. Keine Geheimnisse, Lizenzschlüssel oder Tokens in Dateien, Logs oder Git eintragen. **Der aktuelle Implementierungs- und Betriebsstand steht im Kapitel 2026-12-02 am Dokumentende von `HANDOFF-Bluray.md`; die MakeMKV-Leitentscheidung vom 2026-11-29 bleibt verbindlich. Ältere FreeMKV-Angaben und Betriebsstände sind historisch.**

---

## 1. Ziel und Leitentscheidung

Die vorhandene Disc-Pipeline soll fertiggestellt werden, wobei die Medienverarbeitung in zwei klar getrennte Schichten aufgeteilt bleibt:

1. **Open-Source-Verarbeitungsschicht:** Metadatenanalyse, Remuxing, Transcoding, Integritätsprüfung, Queue, Staging, NAS-Transfer und Plex-Benennung.
2. **Disc-Reader-Schicht:** austauschbarer Adapter zu einer externen Runtime, die für die konkrete Nutzung, Plattform und Medienart geeignet ist.

Die Anwendung implementiert selbst keine Entschlüsselung, keine Umgehung technischer Schutzmaßnahmen und keine Lizenzprüfung. Sie darf nur die dokumentierte, vom Anbieter vorgesehene API/CLI einer freigegebenen Runtime aufrufen.

**Wichtig:** Das Vorhaben betrifft den Einsatz in Deutschland. Besitz eines Datenträgers ist nicht automatisch eine Erlaubnis zur Umgehung technischer Schutzmaßnahmen. § 95a UrhG ist zu beachten. Die Implementierung darf deshalb keine Umgehungswerkzeuge, Schlüssel, Workarounds, gepatchten Bibliotheken oder Anleitungen zur Umgehung von CSS, AACS, BD+ oder vergleichbaren Schutzsystemen enthalten. Ein normaler Player oder eine allgemeine Wiedergabelizenz ist nicht automatisch eine Lizenz zum Extrahieren/Erstellen von Backups.

## 2. Ausgangslage laut bisherigem Handoff

Bereits vorhanden (vor Änderungen im aktuellen Code verifizieren):

- Branch `Bluray`, Windows-Laufwerkserkennung; angeschlossenes Laufwerk war `E:` / `ASUS BW-16D1H`.
- Disc-Konfiguration (`enabled`, `drive`, `staging_dir`), standardmäßig deaktiviert.
- Persistente Disc-Modus-Präferenz (`batch` / `quick`) und SQLite-Disc-Jobs.
- `disc.Reader`-Schnittstelle sowie `UnavailableReader`.
- `Ingestor.Ingest` mit Inspect-/Speicherplatzprüfung, Mindestreserve, temporärem Staging, Pfadvalidierung, atomarer Veröffentlichung und DB-Anlage.
- Disc-Worker für Stream-Copy nach MKV, lokale temporäre Ausgabe, atomaren NAS-Transfer, Retry/Abbruch/Wiederaufnahme.
- API `/api/discs`, Modus-, Mapping-, Cancel- und Retry-Routen.
- Web-Tab `Discs`, Statusanzeige, Speicherplatzanzeige und Browserbenachrichtigung.
- Film-/Episoden-/Extra-Mapping und Plex-Zielpfadberechnung.

Offen laut bisherigem Handoff:

- Ein produktiver Reader-Adapter.
- Persistente Queue/Orchestrierung für laufende Lesevorgänge.
- Verdrahtung des Ingestors mit API/Worker/UI.
- Einlege-/Entnahme-/Medienwechsel-Erkennung.
- Umsetzung der Batch-/Quick-Semantik mit echtem Reader.
- Ein getestetes speichereffizientes Encode-Profil.
- Qualitäts-/Plex-Tests auf repräsentativen Medien und Geräten.
- Windows-Hintergrundbenachrichtigung optional.

Bekannter Hardwarezustand aus dem vorherigen Test:

- `E:` enthielt ein Medium mit Volume-Label `CHICAGO_FIRE`; Dateisystem zeigte `VIDEO_TS` und `AUDIO_TS`.
- Ein 2-KiB-Leseversuch einer VOB-Datei wurde von Windows mit einem Fehler zu einem verschlüsselten Sektor abgewiesen. Es wurden keine Dateien kopiert oder entschlüsselt.
- FFmpeg/FFprobe waren bereits unter `C:\PlexMediaManager\tools\ffmpeg\bin` installiert.
- Das laufende Webserver-Binary war älter als die neue Disc-API (404 auf `/api/discs`). Es wurde nicht neu gestartet.

Diese Angaben sind historische Zustandsinformationen und müssen vor jeder Aktion neu geprüft werden.

## 3. Toolchain: installieren und nutzen

### 3.1 Vorgesehene Werkzeuge

| Tool | Zweck | Status/Regel |
|---|---|---|
| FFmpeg + FFprobe | Remux, Transcode, Stream-/Kapitelanalyse, Validierung | Im bisherigen Handoff bereits vorhanden; zuerst vorhandene Installation prüfen und weiterverwenden |
| HandBrake CLI + GUI | Optionales Transcoding-Backend und reproduzierbare Presets | Open Source; verarbeitet unterstützte Dateien/Disc-Backups, umgeht keinen Kopierschutz |
| MKVToolNix (`mkvmerge`, `mkvextract`, `mkvpropedit`) | MKV-Muxing, Track-/Kapitelverwaltung | Open Source; Blu-ray-Kapitel-Lesen nur von unverschlüsselten Blu-rays |
| MediaInfo CLI | Technische Vorher-/Nachher-Metadaten | Open Source; Qualitätskontrolle |
| MakeMKV | Disc-Sicherung in der vom Programm unterstützten Ausgabe | Vom Nutzer offiziell lizenziert; ausschließlich unverändert aus der lokalen Installation und über dokumentierte Schnittstellen einbinden. Keine Lizenzdaten auslesen oder protokollieren. |

Offizielle Projektquellen:

- HandBrake: https://handbrake.fr/ und https://handbrake.fr/docs/
- FFmpeg: https://ffmpeg.org/documentation.html
- MKVToolNix: https://mkvtoolnix.download/ und https://mkvtoolnix.download/doc/
- MediaInfo: https://github.com/MediaArea/MediaInfo
- MakeMKV: https://www.makemkv.com/

### 3.2 Windows-Installation über winget

Im Projekt-Windows-System zuerst prüfen:

```powershell
winget --version
winget source list
```

Vor der Installation Package-Metadaten und Publisher prüfen:

```powershell
winget show --id HandBrake.HandBrake --exact
winget show --id MoritzBunkus.MKVToolNix --exact
winget show --id MediaArea.MediaInfo --exact
```

Wenn Paket-ID, Publisher, Quelle und Architektur plausibel sind, die drei Werkzeuge installieren:

```powershell
winget install --id HandBrake.HandBrake --exact
winget install --id MoritzBunkus.MKVToolNix --exact
winget install --id MediaArea.MediaInfo --exact
```

Die Installation interaktiv durchführen; keine fremden Download-Mirrors verwenden. Falls eine ID nicht mehr existiert oder Publisher/Quelle abweichen, nicht improvisieren: offizielle Downloadseite öffnen und Installationsweg dokumentieren. Keine Installation mit `--force`, keine stillen Upgrades und keine Änderung bestehender FFmpeg-Binaries ohne vorherige Prüfung.

### 3.3 Installationsprüfung

Nach der Installation die tatsächlichen Pfade ermitteln und Versionen protokollieren:

```powershell
Get-Command ffmpeg, ffprobe, HandBrakeCLI, mkvmerge, mkvextract, mediainfo -ErrorAction SilentlyContinue |
  Select-Object Name, Source

ffmpeg -version
ffprobe -version
HandBrakeCLI --version
mkvmerge --version
mkvextract --version
mediainfo --Version
```

Nicht verfügbare Programme als optional/nicht installiert kennzeichnen. Die Anwendung darf nicht von einem zufälligen globalen `PATH` abhängen. Bevorzugt eine Disc-Tool-Konfiguration mit expliziten ausführbaren Pfaden ergänzen; relative Projektpfade oder vorhandene FFmpeg-Konfiguration berücksichtigen. Keine Tool-Binaries ungefragt ins Git-Repository kopieren.

### 3.4 Tool-Aufruf-Sicherheit

- Prozesse mit `exec.CommandContext` starten, niemals Shell-Strings zusammensetzen.
- Argumente einzeln übergeben; keine User-Eingabe als Shell-Code.
- Timeout, Context-Cancel, stdout/stderr-Begrenzung und Exit-Code auswerten.
- Keine Lizenzinformationen oder vertraulichen Pfade in Logs.
- Tool-Versionen und erkannte Features beim Start/Health-Status verfügbar machen.
- Fehlende Tools mit einem konkreten, nicht fatalen Status melden, sofern die jeweilige Funktion optional ist.

## 4. Reader-Integration: frühere Annahme (durch Aktualisierung abgelöst)

Der aktuelle Reader-Kandidat ist die vom Nutzer lizenzierte MakeMKV-Installation. Die folgenden allgemeinen Schutzvorgaben bleiben gültig; die damalige Annahme, dass noch kein konkreter Vendor vorliegt, ist abgelöst. Nur eine offiziell dokumentierte Schnittstelle der unveränderten Installation verwenden.

Bis die dokumentierte und lizenzierte MakeMKV-Automatisierung verifiziert ist, gilt:

- `UnavailableReader` bleibt der sichere Default.
- Unverschlüsselte/normal zugängliche Dateien und Disc-Backups können über die vorhandenen Verarbeitungskomponenten analysiert und verarbeitet werden.
- Ein geschütztes Medium darf nicht durch alternative Bibliotheken, Treiber, Schlüsseldateien, modifizierte Builds oder andere Programme „doch noch“ lesbar gemacht werden.
- Der UI-Status soll `Reader runtime not configured` bzw. `Protected/unsupported media – authorized reader required` unterscheiden, sofern der Reader eine solche Information legal und verlässlich liefert.
- Nicht aus einem allgemeinen Windows-I/O-Fehler eigenständig auf CSS/AACS/BD+ schließen. Fehlerursache nur so konkret darstellen, wie sie vom Betriebssystem bzw. freigegebenen Reader gemeldet wird.

### 4.1 MakeMKV-Adapter

Vor und während der Integration:

1. Vendor, Produkt, SDK-/CLI-Version, Windows-Version/Architektur und offizielle Integrationsdokumentation erfassen.
2. Explizite Lizenzbedingungen und erlaubte Nutzung für Disc-Backup/Extraktion, nicht nur Wiedergabe, verifizieren lassen.
3. Nur dokumentierte öffentliche Vendor-API/CLI verwenden.
4. Lizenzaktivierung bleibt im offiziellen lokalen Anbieterprozess. Niemals Schlüssel, Tokens, Lizenzdateien oder signierte Lizenzdaten anfordern, lesen, kopieren, loggen oder committen.
5. Adapter implementiert `disc.Reader` und mappt Vendor-Fehler in typisierte Anwendungsfehler.
6. Unterstützte Medien-/Ausgabefälle aus Vendor-Dokumentation übernehmen, nicht raten.
7. Keine Vendor-Runtime redistributen, sofern die Lizenz das nicht ausdrücklich erlaubt.

Fehlerkategorien mindestens:

- Runtime fehlt
- Lizenz nicht aktiviert / nicht für Funktion freigegeben
- Laufwerk nicht bereit
- Medium nicht unterstützt
- Lesefehler
- Abbruch
- Speicherplatzmangel
- Vendor-interner Fehler

### 4.2 Reader-Vertrag

Bestehende Schnittstelle zuerst prüfen und nur kompatibel erweitern. Erwartetes Verhalten:

- `ListDrives`: verfügbare optische Laufwerke.
- `Inspect`: nicht schreibende Vorschau; Medientyp, Titel-IDs, Laufzeiten, eindeutige Titelinfos und positive obere Größenabschätzung.
- `Read`: schreibt nur in das vom Aufrufer erzeugte temporäre Verzeichnis; gibt relative Pfade zurück; respektiert Context und Progress-Callback.
- Bei Fehler/Cancel dürfen Teilresultate niemals als vollständig gestagte Jobs erscheinen.
- Ingestor validiert alle Pfade, reguläre nichtleere Dateien, erwartete Mindest-/Maximalgrößen und Speicherreserve, veröffentlicht erst danach atomar.
- Keine langen synchronen HTTP-Requests für Disc-Reads.

## 5. Architekturaufgaben für Copilot

### Phase A – Repository- und Betriebsinventur (zuerst)

1. `git status --short`, `git branch --show-current`, letzte Commits und relevante Dateien prüfen.
2. Sicherstellen, dass Branch `Bluray` aktiv ist. Falls nicht, anhalten und Nutzer informieren; nicht automatisch Branch wechseln.
3. Handoff und `.github/HANDOFF.md` lesen.
4. Konfiguration, Toolpfade, Laufwerksinventar, Temp-Volume-Freiplatz und NAS-Erreichbarkeit nur lesend erfassen.
5. Laufende Prozesse/Ports prüfen. Keine Prozesse beenden, keine Dienste neu starten, kein Binary deployen.
6. Ist-Zustand gegen dieses Dokument abgleichen und zuerst einen kurzen Plan ausgeben.

### Phase B – Toolchain installieren/registrieren

1. FFmpeg/FFprobe am bisherigen Pfad prüfen.
2. HandBrake, MKVToolNix und MediaInfo gemäß Abschnitt 3 installieren, falls nicht vorhanden.
3. Versionen und tatsächliche Pfade prüfen.
4. Konfiguration um optionale Toolpfade ergänzen (mit sicheren Defaults und Beispielwerten).
5. Keine Runtime für Kopierschutz installieren oder konfigurieren.

### Phase C – Medienanalyse und Verarbeitung robust machen

1. Ein Tool-Discovery-/Capabilities-Modul ergänzen.
2. Für bereits verfügbare lokale Dateien einen `MediaAnalyzer` auf FFprobe/MediaInfo aufbauen:
   - Container, Video-/Audiocodecs, Auflösung, Bildrate, Pixelformat, Bit-Tiefe, Farbraum, Transfer, HDR-Informationen, Sprache, Kanalzahl, Untertitel, Kapitel und Dauer erfassen.
   - JSON-Ausgabe bevorzugen und robust parsen.
   - Fehlende Werte als unbekannt behandeln, nicht erraten.
3. Einen Qualitätsbericht vor/nach Remux/Encode speichern (ohne sensible Lizenzdaten).
4. Stream-Copy-Profil für verlustfreies Remuxing implementieren/prüfen:
   - alle relevanten Video-/Audiotracks standardmäßig erhalten;
   - Untertitel/Disposition/Sprachen und Kapitel erhalten, soweit Quellcontainer und Zielcontainer dies unterstützen;
   - keine stillen Track-Drops;
   - explizite Track-Auswahl nur durch Nutzer-/Mapping-Einstellung;
   - Exit-Code, Output-Datei, ffprobe-Analyse und Größenprüfung kontrollieren.
5. MKVToolNix dort verwenden, wo es gegenüber FFmpeg nachweisbar bessere MKV-/Kapitel-/Track-Kontrolle bietet. Nicht beide Tools redundant aufrufen.
6. HandBrake oder FFmpeg als konfigurierbares Transcoding-Backend vorbereiten, aber vorerst kein Standardprofil als „qualitätsgeprüft“ deklarieren.
7. Encode-Profile erst nach Tests festlegen. 4K, 10-bit, HDR10/Dolby Vision/HDR10+ und Audio-Passthrough nicht stillschweigend entfernen oder verändern. Wenn das gewählte Zielformat einen HDR-/DV-Pfad nicht zuverlässig erhält, Encode ablehnen oder als bewusst verlustbehaftete/kompatibilitätsreduzierte Variante markieren.
8. Original-Staging-Datei erst löschen, wenn Encode, Integritätsprüfung, Plex-Zieltransfer und DB-Abschluss erfolgreich sind.

### Phase D – Persistente Read-Queue und Orchestrator

1. Read-Jobs als eigenständige persistente Jobs ergänzen: `queued`, `inspecting`, `reading`, `staged`, `failed`, `cancelled`.
2. Speichern: Drive, Disc-ID/Label soweit verfügbar, Modus, Fortschritt, Zeitstempel, Fehlercode und sichere Fehlermeldung, temporärer Pfad, erwartete/gelieferte Größe.
3. Neustart-Recovery: `reading` beim Prozessstart nicht blind als erfolgreich übernehmen. Temporäre Teilordner validiert bereinigen oder in `failed/retryable` überführen.
4. Nur ein aktiver Read je physischem Laufwerk.
5. Kapazitätsprüfung vor Read und laufend während Read; Mindestreserve konfigurierbar machen. Standardwert konservativ wählen und im UI sichtbar machen.
6. `Ingestor` über einen Disc-Orchestrator aufrufen, nicht direkt im HTTP-Handler.
7. API für Inspect/Start/Cancel/Status ergänzen; Auth-/CSRF-/Validierungsregeln des bestehenden Servers übernehmen.
8. Queue und Status in UI anzeigen. Keine Pfade mit Geheimnissen oder unnötigen absoluten Systemdetails an den Browser senden.

### Phase E – Batch-/Quick-Semantik

**Batch:**
- erfolgreicher Read + atomarer Staging-/DB-Abschluss gibt das Laufwerk frei;
- Folgejobs dürfen später remuxen/encoden/transferieren;
- weitere Reads nur bei ausreichendem freiem Speicher;
- lokale Quellen bleiben bis zum erfolgreichen Abschluss der Nachbearbeitung erhalten.

**Quick:**
- Read, lokale Sicherung, Remux/Encode, Integritätsprüfung und NAS-Transfer vollständig abschließen;
- Laufwerk erst nach bestätigtem Abschluss wieder freigeben;
- bei NAS-Ausfall Ergebnis lokal erhalten und verständlichen Wartezustand anzeigen.

Die Moduswahl muss das tatsächliche Verhalten steuern und darf nicht nur gespeichert werden.

### Phase F – Medienzuordnung

- Bestehendes manuelles Mapping beibehalten.
- Titel-/Episoden-Erkennung darf Vorschläge liefern, aber keine unsicheren Serienzuordnungen automatisch finalisieren.
- Mehrere Episoden pro Disc, mehrere Fassungen, Extras und Bonusmaterial als getrennte, manuell bestätigbare Titel modellieren.
- Erkennungskonfidenz und Quelle der Metadaten anzeigen.
- Plex-Namenskonventionen aus bestehendem `internal/plex` verwenden.

### Phase G – Benachrichtigung und UI

- Laufwerkszustände klar modellieren: `empty`, `disc_detected`, `inspecting`, `reading`, `eject_ready`, `processing`, `error`.
- Doppelte Polling-/Hotplug-Events deduplizieren.
- Browser-Benachrichtigung nur bei echtem Übergang zum Zustand „nächste Disc kann eingelegt werden“ auslösen.
- Optional Windows-Hintergrundbenachrichtigung getrennt und ohne Beeinträchtigung des Webservers ergänzen.
- Geschützte/nicht unterstützte Medien mit konkretem, sachlichem Status anzeigen, ohne technische Umgehungsdetails.

## 6. Transcoding- und Plex-Zielprofil

Das vorhandene Stream-Copy-Remuxing ist schnell und verlustfrei, spart aber nicht zuverlässig Speicherplatz. Deshalb:

1. Erst repräsentative, bereits legal zugängliche Testdateien verwenden.
2. Baseline mit FFprobe/MediaInfo erfassen.
3. Presets für DVD-SD, Blu-ray 1080p und 4K-HDR getrennt untersuchen.
4. Originalauflösung erhalten. Keine unbemerkte Skalierung.
5. 10-bit/HDR-Metadaten und unterstützte HDR-Formate erhalten. Dolby Vision Profile/Metadata-Passthrough nicht behaupten, ohne es mit dem konkreten Encoder und den Plex-Clients zu belegen.
6. Audio standardmäßig durchreichen, sofern kompatibel; optional zusätzliche kompatible Tonspur nur nach ausdrücklicher Profilentscheidung erzeugen.
7. Untertitel und Kapitel erhalten.
8. Ergebnis auf tatsächlich verfügbaren Plex-Clients unter macOS und Windows testen; Direct Play/Direct Stream/Transcode unterscheiden.
9. Dateigröße, Encode-Dauer, CPU-/GPU-Auslastung und Qualitätsprüfung protokollieren.
10. Erst nach dokumentierten Ergebnissen ein Default-Profil aktivieren.

Keine pauschale Größenersparnis versprechen. Ein MKV-Containerwechsel allein komprimiert nicht.

## 7. Tests und Abnahmekriterien

### Hardwarefreie Pflichtprüfungen

- `go test ./...`
- `go vet ./...`
- Windows-Build in temporäre Datei, niemals über das aktive Binary schreiben.
- Fake-Reader: Inspect, Read, Fehler, Cancel, Speicherplatzmangel, ungültige Pfade, Teilread, Prozessneustart.
- Tool Discovery: Tool fehlt, falsche Version, Pfad mit Leerzeichen, Timeout, nicht-null Exit-Code, fehlerhaftes JSON.
- FFprobe-/MediaInfo-Parsing mit synthetischen Testdateien.
- Remux: alle ausgewählten Streams, Kapitel und Metadaten erhalten.
- Transcode: nur mit Testmaterial; Original bleibt bei Fehler erhalten.
- Transfer: NAS nicht erreichbar, Wiederaufnahme, atomare Finalisierung.
- Batch-/Quick-Mode mit Fake-Reader und Fake-Transfer.
- UI/API Tests für Status, Fortschritt, Abbruch, Retry und Fehler.

### Hardwaretests

Nur mit einer unverschlüsselten, selbst erstellten oder ausdrücklich zur Verarbeitung freigegebenen Testdisc bzw. einer vom Runtime-Anbieter ausdrücklich für den Integrationstest freigegebenen Quelle. Vor einem Hardwaretest konkrete Autorisierung und erlaubte Funktionen verifizieren. Das bekannte Chicago-Fire-Medium ist bis dahin kein Testmedium.

### Abnahme

- Keine Schutzumgehung, keine Lizenzgeheimnisse, keine ungeprüften Drittanbieter-Binaries.
- Fehlerhafte Reads können niemals als vollständig gelten.
- Laufwerk wird exakt gemäß Batch-/Quick-Regeln freigegeben.
- Staging bleibt bei Fehlern/NAS-Ausfall erhalten.
- Keine Datenverluste durch Retry/Restart.
- 4K/HDR-/Audio-/Subtitle-Erhalt wird nur dann als unterstützt ausgewiesen, wenn getestet.
- Bestehende IPTV-/Download-Funktionen und laufende Prozesse bleiben unangetastet.

## 8. Sicherheits- und Betriebsvorgaben

Copilot muss:

- Schutzmechanismen umgehen, entschlüsseln oder deaktivieren;
- CSS-/AACS-/BD+-Schlüssel oder Schlüsseldateien beschaffen, generieren oder einbauen;
- FreeMKV, AnyDVD, modifizierte libbluray-Builds oder ähnliche Komponenten als Ersatz installieren/integrieren; MakeMKV ausschließlich als unveränderte, offiziell lizenzierte und dokumentiert angebundene Runtime verwenden;
- Anleitungen oder Skripte für das Umgehen von Disc-Schutzmaßnahmen hinzufügen;
- Lizenzprüfungen nachbilden oder Vendor-Lizenzdateien auslesen;
- die Chicago-Fire-DVD erneut lesen;
- aktive Web-/Worker-/IPTV-Prozesse beenden oder neu starten;
- das aktive `m3u-dl.exe` überschreiben oder ungefragt deployen;
- Konfigurationen mit echten Geheimnissen committen;
- ungetestete Transcoding-Profile als verlustfrei oder HDR-sicher ausgeben.

## 9. Konkreter Copilot-Arbeitsauftrag für diese Sitzung (historisch, abgelöst)

Arbeite die Phasen in dieser Reihenfolge ab:

1. Repository-/Branch-/Prozess-/Speicherinventur nur lesend.
2. Bestehende FFmpeg-Installation prüfen.
3. HandBrake, MKVToolNix und MediaInfo über winget prüfen und – falls nicht vorhanden – nach Publisher-/Quellenprüfung installieren.
4. Toolpfade und Versionen in einer nicht geheimen lokalen Konfiguration bzw. Beispielkonfiguration dokumentieren.
5. Medienanalyse-/Capabilities-Schicht mit Tests implementieren.
6. Bestehende Disc-Pipeline auf sichere Nutzung der Analyse- und Remux-Werkzeuge vorbereiten.
7. Persistente Read-Queue und Orchestrator mit Fake-Reader implementieren.
8. Batch-/Quick-Semantik und UI/API-Status vollständig verdrahten.
9. Transcoding-Profile nur als konfigurierbare, noch nicht qualitätsfreigegebene Profile vorbereiten.
10. Tests, Vet, Windows-Build und Ergebnisbericht ausführen.
11. `.github/HANDOFF.md` und dieses Handoff mit tatsächlich erledigten Änderungen aktualisieren.

Nach jeder Phase kurze Zusammenfassung mit geänderten Dateien, Tests und offenen Punkten ausgeben. Keine Phase als abgeschlossen markieren, wenn nur Code geschrieben, aber nicht getestet wurde.

**Wichtigster erster Meilenstein:** Die gesamte Pipeline muss mit einem Fake-Reader und mit regulär zugänglichen Testdateien vollständig funktionieren. Die Vendor-Reader-Integration ist ein späterer, separater Schritt, sobald offizielle Dokumentation und eine nachweislich passende Autorisierung vorliegen.

---

## 10. Offizielle Referenzen

- Deutsches Urheberrechtsgesetz § 95a: https://www.gesetze-im-internet.de/urhg/__95a.html
- Deutsches Urheberrechtsgesetz § 53: https://www.gesetze-im-internet.de/urhg/__53.html
- HandBrake Dokumentation – Installation: https://handbrake.fr/docs/en/latest/get-handbrake/download-and-install.html
- HandBrake Dokumentation – Quellen und Kopierschutzgrenze: https://handbrake.fr/docs/en/latest/workflow/open-video-source.html
- FFmpeg Dokumentation: https://ffmpeg.org/documentation.html
- MKVToolNix Dokumentation: https://mkvtoolnix.download/doc/
- MKVToolNix Windows-Downloads: https://mkvtoolnix.download/downloads.html
- MediaInfo Projekt: https://github.com/MediaArea/MediaInfo

## 11. Nutzerinput für eine spätere Reader-Integration

Erst später erforderlich:

- offizieller Vendor-/Produktname;
- Link oder lokale Kopie der offiziellen SDK-/CLI-Dokumentation;
- Bestätigung, dass die Lizenz die konkrete Extraktions-/Backup-Funktion, Windows-Plattform und Medienarten ausdrücklich abdeckt;
- nicht geheime Installationspfade und Runtime-Abhängigkeiten;
- vom Anbieter freigegebene Testquelle und erwarteter Output.

Keine Lizenzschlüssel, Tokens oder Lizenzdateien übermitteln.

## Sitzungsstand 2026-11-27 – FreeMKV-Dateiprozessor

- `FreeMKVFileProcessor` ist als dateibasierter Prozessor im Disc-Worker
  integriert; er bleibt strikt getrennt von `disc.Reader`. Standardprovider
  ist unverändert FFmpeg. FreeMKV kann explizit per TOML ausgewählt werden.
- Schutzgrenzen sind im Adapter erzwungen: Nur M2TS/MKV/MP4/MPG als reguläre
  lokale Dateien unter dem Staging-Root, keine ISO/VOB-/Disc-Quellen, kein
  UNC-Pfad und kein Input vom konfigurierten optischen Laufwerksvolume.
  Start per `exec.CommandContext`, getrennte Argumente, kein Shell-Aufruf,
  begrenzte Ausgabe und Timeout.
- Das vorhandene FreeMKV `v1.8.11` wurde gegen den offiziellen Windows-x64-
  Release-Digest geprüft. Ein synthetischer M2TS→MKV-Durchlauf über den Adapter
  und FFprobe-Validierung waren erfolgreich.
- Vollständige Go-Tests, Vet und temporärer Windows-Build bestanden.
  Live-Web-/Worker-Prozesse und IPTV-/Download-Konfiguration blieben
  unangetastet.
- Weiterhin offen: Reader-/Read-Queue-Integration, Batch-/Quick-Steuerung,
  echte Disc-Hardwaretests und validierte Encode-/HDR-Profile. FreeMKV-
  Fortschritt wird aktuell nur als Jobphase, nicht prozentual, geliefert.
- Der aktuelle Betriebs- und Download-Pausenstatus steht im ergänzten
  Projekt-[`HANDOFF.md`](HANDOFF.md).

## Betriebsupdate 2026-11-27

- Die FreeMKV-Auswahl für Staging-Dateien ist in der Beispielkonfiguration
  aktiviert; bei bestehenden Konfigurationen ohne expliziten FreeMKV-Pfad
  bleibt FFmpeg der Default.
- Kein direkter optischer Laufwerkszugriff, keine Disc-/ISO-/Schlüsselquelle
  und keine erhöhten Leserechte wurden hinzugefügt. Das widerspräche den
  Einschränkungen in Abschnitt 3 und 10 des Interim-Plans.
- Der Live-Server liefert für `/api/discs` `404`, sodass Disc-Remux und
  NAS-Transfer nicht beobachtbar sind. Deshalb kein Binary-Update und kein
  Neustart; vor einem künftigen Deployment erst Remux und möglichst den
  Transfer abschließen lassen. Aktuelle Pausenregel und Betriebsdetails:
  Projekt-[`HANDOFF.md`](HANDOFF.md).

## Aktualisierung 2026-11-29 – neuer maßgeblicher Arbeitsauftrag

Der Nutzer hat eine offizielle MakeMKV-Lizenz beschafft. Der frühere
FreeMKV-Zwischenplan und dessen Freigaben sind abgelöst:

- FreeMKV weder verwenden noch installieren, starten oder als Fallback
  einrichten. Bestehende Dateien nicht verändern oder entfernen.
- MakeMKV-Programm, Bibliotheken und Lizenzumgebung nicht verändern. Nur die
  offizielle, dokumentierte CLI/API der lokal installierten und lizenzierten
  MakeMKV-Version als externen Prozess aufrufen. Keine GUI-Automation,
  Reverse-Engineering, Hooks oder Eingriffe in die Lizenzprüfung.
- Zuerst automatische Disc-Einlege-/Wechselerkennung, deduplizierte
  persistente Jobs, unveränderte MakeMKV-Sicherung ins lokale Staging und
  danach den direkten NAS-Transfer fertigstellen. Zwischen Sicherung und
  Transfer keine zusätzliche Remux-/Transcode-/Konvertierungsstufe ausführen.
- Die Ablage folgt den vorhandenen Plex-Konventionen:
  `Movies\<Titel> (<Jahr>)\<Titel> (<Jahr>).mkv` und
  `Series\<Serie>\Season <Staffel>\<Serie> - S<Staffel>E<Episode>.mkv`.
  Unklare Metadaten/Zuweisungen müssen vor der finalen Ablage manuell
  bearbeitbar sein; nichts erraten.
- NAS-Ausfall, Prozessabbruch oder Neustart dürfen die lokale Sicherung nicht
  verlieren. Transfer atomar und wiederaufnehmbar gestalten; Quelle erst nach
  erfolgreicher Prüfung und persistiertem Abschluss löschen. MakeMKV-Fehler
  oder fehlende Lizenz/runtime müssen explizit angezeigt werden.
- Die optionale speichereffiziente Konvertierung ist ein späteres, separates
  Vorhaben. Erst nach bestandener Ende-zu-Ende-Abnahme der unveränderten
  Sicherung und des NAS-Transfers planen und testen. Dann die optimierte Datei
  lokal validieren und in die Plex-konforme NAS-Struktur übertragen; bis zum
  erfolgreichen Abschluss bleibt das Staging-Original erhalten.
- Erst Repository, Branch, Konfiguration, laufende Prozesse, Laufwerk,
  Staging-Platz und NAS nur lesend prüfen. Kein aktives Binary deployen und
  keine Dienste neu starten. Automationsumfang und Lizenzbedingungen vor
  Hardwaretests anhand offizieller Dokumentation verifizieren.

Der FreeMKV-Interimsplan ist historisch und nicht mehr maßgeblich. Für aktuelle
Prioritäten und Abnahmekriterien gelten `HANDOFF-Bluray.md` und dessen neuester
Implementierungs- und Betriebsstand.

## Implementierungsstand 2026-11-29

- Die MakeMKV-only-Disc-Pipeline ist im Quellcode umgesetzt: automatische
  Laufwerkserkennung, persistente/deduplizierte Read-Jobs, lokales Staging,
  Plex-Zuordnung und direkter NAS-Transfer ohne zusätzliche Konvertierung.
  MakeMKV selbst bleibt unverändert; FreeMKV wird nicht mehr vom Anwendungscode
  verwendet.
- Die Ausgabe wird vollständig übernommen; Sprachestags filtern oder prüfen
  wir nicht mehr. Die dokumentierte MakeMKV-CLI hat keinen Schalter zur Auswahl
  einzelner Audio-/Untertitelspuren.
- Der Discs-Tab enthält Live-Status für Laufwerk, Sicherung/Transfer und
  Fortschritt sowie einen ein-/ausklappbaren Verlauf abgeschlossener
  Übertragungen. Der Clear-Endpunkt löscht nur abgeschlossene Jobdatensätze.
- `go test ./... -count=1`, `go vet ./...` und ein temporärer Windows-Build
  waren erfolgreich. Der Hardwaretest prüfte nur Disc-Metadaten. Es gab keinen
  vollständigen MakeMKV-Titel-Read und keinen NAS-Transfer.
- Die vorhandene Benutzerkonfiguration hat noch keinen `[disc]`-Abschnitt;
  Disc-Automation ist nicht aktiviert. Vorhandene Prozesse und Binary wurden
  nicht verändert. Produktiver Start und Ende-zu-Ende-Abnahme sind offen.
- Konvertierung ist nicht implementiert und darf erst nach erfolgreicher
  Abnahme und separater Freigabe des Nutzers begonnen werden.

## Aktueller Implementierungs- und Betriebsstand 2026-12-02 – 23:39:28 CET

- Für den vollständigen Status, die geprüften NAS-Zielpfade, Queue-Zahlen,
  offene Sprachfilter-Anforderung und Validierungsdetails siehe
  `HANDOFF-Bluray.md`, Kapitel „Implementierungs- und Betriebsstand
  2026-12-02 – 23:39:28 CET“.
- Zuletzt geprüft: Branch `Bluray`; `m3u-dl.exe` aktualisiert; Web- und
  Worker-Tasks laufen. Laufwerk `E:` meldet `TOP_GUN`, Reader `read_stopped`,
  keine aktiven Reads oder Transfers. Die sieben Top-Gun-Aufträge sind
  abgeschlossen; 30 ausstehende Inception-Aufträge bleiben unberührt.
- Disc-Auftragsgruppen sind einklappbar und abgeschlossene Einträge einzeln
  löschbar, ohne NAS-Dateien oder Manifest zu entfernen. TheDiscDB-M2TS-
  Matches prüfen die bekannte Quellgröße zusätzlich zu Quelle, Segment und
  eindeutiger Laufzeit.
- Keine Transcodierung vor NAS-Transfer. Der gewünschte Filter auf Deutsch und
  Englisch ist weiterhin offen; MakeMKV-Ausgaben werden derzeit vollständig
  übernommen.
