# Handoff: Erweiterung der Disc-Digitalisierung um intelligente Film- und Episodenerkennung

## 1. Projektziel

Erweitere den bestehenden Plex Media Manager um eine zuverlässige automatische Erkennung und Benennung von Filmen, Serien, Staffeln und Episoden nach dem bereits implementierten MakeMKV-Ripping.

Die vorhandene Laufwerkserkennung und Autorip-Funktion sind bereits implementiert und dürfen nicht unnötig neu entwickelt oder ersetzt werden.

Der Schwerpunkt dieser Erweiterung liegt ausschließlich auf der intelligenten Identifikation der erzeugten MKV-Dateien und deren korrekter Zuordnung zur Plex-Mediathek.

Als wichtigste technische Grundlage soll EpisodeMatch untersucht und möglichst wiederverwendet werden. DiscSteward soll als zusätzliche Quelle für Disc-Strukturinformationen und alternative Erkennungsverfahren geprüft werden.

## 2. Verbindliche Architekturentscheidungen

### Bestehende Komponenten erhalten

Folgende Funktionen gelten als vorhanden und sollen weiterverwendet werden:

- Erkennung eingelegter DVDs und Blu-rays.
- Automatischer Start des Ripping-Prozesses.
- MakeMKV-Anbindung.
- Verarbeitung der MakeMKV-Ausgabe.
- Bestehende Auftragsverwaltung und Warteschlange.
- Bestehende Datenbank.
- Lokale Verarbeitung auf dem Windows-PC.
- Finale Medienablage auf dem Synology NAS.

Vor Änderungen zunächst den tatsächlichen Implementierungsstand analysieren.

### Neue Komponente: Media Identification Engine

Entwickle eine eigenständige Erkennungskomponente, die nach erfolgreichem Rip automatisch gestartet wird.

Sie erhält:
- Informationen zur eingelegten Disc.
- MakeMKV-Titelinformationen.
- Die erzeugten MKV-Dateien.
- Laufzeiten, Dateigrößen und Kapitelinformationen.
- Verfügbare Video-, Audio- und Untertitelinformationen.

Sie liefert:
- Medienart (Film, Serie, Bonusmaterial).
- Film- beziehungsweise Serienname.
- Erscheinungsjahr.
- Staffelnummer.
- Episodennummer.
- Episodentitel.
- Zuordnung des jeweiligen MKV-Titels.
- Erkennungssicherheit.
- Nachvollziehbare Erkennungsbelege.

## 3. Integration von EpisodeMatch

Repository:
https://github.com/episodematch/episodematch

EpisodeMatch soll die primäre technische Grundlage für die Episodenerkennung sein.

Vor der Integration den Quellcode, die Modulstruktur, Schnittstellen und Abhängigkeiten untersuchen.

Folgende Funktionen sollen möglichst wiederverwendet werden:

### A. TheDiscDB-Fingerprinting

- Ermittlung der MakeMKV-Titelindizes.
- Auslesen von MPLS-Informationen.
- Vergleich der exakten Laufzeiten.
- Vergleich der Dateigrößen.
- Berücksichtigung der Segmentstruktur.
- Zuordnung anhand bekannter Disc-Informationen.

### B. Untertitel-Fingerprinting

- Extraktion geeigneter Untertitelspuren aus den erzeugten MKV-Dateien.
- Vergleich mit externen Referenzuntertiteln.
- Berücksichtigung von PAL-/Film-Geschwindigkeitsunterschieden.
- Zuordnung anhand der zeitlichen Struktur.
- Vermeidung falscher Treffer bei ähnlichen Episoden.
- Berücksichtigung bevorzugter Sprachen, insbesondere Deutsch und Englisch.

### C. OCR-Titelerkennung

- Analyse geeigneter Videobilder.
- Erkennung eingeblendeter Episodentitel.
- Abgleich erkannter Titel mit TMDB.
- Berücksichtigung unterschiedlicher Schreibweisen.
- Behandlung von Serien, die keine Episodentitel einblenden.

OCR darf nur als zusätzliches Erkennungsverfahren verwendet werden. Fehlende oder unleserliche Titelkarten dürfen nicht zu falschen automatischen Zuordnungen führen.

### D. TMDB-Integration

- Suche nach Filmen und Serien.
- Abfrage offizieller Episodentitel.
- Ermittlung von Erscheinungsjahren.
- Zuordnung von Staffel- und Episodeninformationen.
- Berücksichtigung von Remakes und unterschiedlichen Veröffentlichungsfassungen.

Die vorhandenen TMDB-Funktionen des Projekts sollen geprüft und möglichst wiederverwendet werden.

API-Schlüssel müssen sicher und konfigurierbar verwaltet werden.

Vor der Übernahme die TMDB-Nutzungsbedingungen und Lizenzanforderungen prüfen.

## 4. Ergänzende Integration von DiscSteward

Repository:
https://github.com/UpsideDownDisk/DiscSteward

DiscSteward soll nicht als zweite vollständige Anwendung integriert werden.

Untersuche gezielt die Wiederverwendbarkeit folgender Komponenten:

- Blu-ray-MPLS-Parser.
- DVD-IFO-Parser.
- Zuordnung von Disc-Programmen zu MKV-Dateien.
- TheDiscDB-Abgleich.
- Zusätzliche Validierung anhand von Untertiteln.
- Erkennung nicht unterstützter oder mehrdeutiger DVD-Strukturen.

Besonders wichtig ist die DVD-Unterstützung.

Nicht unterstützte DVD-Strukturen müssen ausdrücklich als unsicher gekennzeichnet werden. Es darf keine vermeintlich sichere Episodenzuordnung anhand der Titelnummer oder Laufzeit allein erfolgen.

## 5. Erkennungsstrategie

Die Erkennung soll mehrere voneinander unabhängige Verfahren kombinieren.

Priorität:

1. Exakter Disc-Abgleich über TheDiscDB.
2. MPLS-/IFO- und Segmentstrukturabgleich.
3. Untertitel-Fingerprinting.
4. OCR-Erkennung von Episodentiteln.
5. Laufzeit- und Kapitelvergleich.
6. Metadatenabgleich mit TMDB.
7. Manuelle Korrektur bei nicht ausreichender Sicherheit.

Die Verfahren sollen einzeln dokumentieren, welche Belege zu einer Zuordnung geführt haben.

Keine Zuordnung darf ausschließlich auf der Reihenfolge der MakeMKV-Titel beruhen.

### Konfliktbehandlung

Wenn mehrere Verfahren unterschiedliche Ergebnisse liefern:

- Konflikt dokumentieren.
- Erkennungssicherheit reduzieren.
- Keine automatische endgültige Benennung.
- Manuelle Auswahl anbieten.

Die Erkennung muss auch dann funktionieren, wenn einzelne Verfahren nicht verfügbar sind.

## 6. Filmerkennung

Für Filme soll eine eigene Erkennungslogik implementiert werden.

Berücksichtige:

- Disc-Label.
- Titelinformationen von MakeMKV.
- Laufzeit.
- Kapitelanzahl.
- Dateigröße.
- Videometadaten.
- Externe Filmdatenbanken.

Bei mehreren möglichen Filmen sollen Titel und Erscheinungsjahr zur Unterscheidung verwendet werden.

Der Hauptfilm muss von Bonusmaterial und alternativen Schnittfassungen unterschieden werden.

Mehrere Fassungen desselben Films dürfen nicht versehentlich als unterschiedliche Filme angelegt werden.

## 7. Serien- und Episodenerkennung

Dieser Bereich besitzt die höchste Entwicklungspriorität.

Folgende Fälle müssen unterstützt werden:

- Mehrere Episoden auf einer Disc.
- Unterschiedliche Reihenfolge der Titel gegenüber der Ausstrahlungsreihenfolge.
- Doppelfolgen.
- Episoden mit identischer Laufzeit.
- Bonusmaterial zwischen regulären Episoden.
- Play-All-Titel.
- Alternative Episodenfassungen.
- Mehrere Discs innerhalb einer Staffel.
- Unvollständige Disc-Datenbanken.
- Unterschiedliche DVD- und Blu-ray-Strukturen.

Die Erkennung soll nicht voraussetzen, dass eine Disc immer mit Episode 1 beginnt.

Bei mehreren Discs einer Staffel müssen die Episoden korrekt zusammengeführt werden.

## 8. Vertrauensbewertung

Implementiere ein nachvollziehbares Bewertungssystem.

Jede Zuordnung erhält:

- Erkennungsergebnis.
- Erkennungssicherheit.
- Verwendete Erkennungsverfahren.
- Unterstützende Belege.
- Eventuelle widersprüchliche Ergebnisse.

Die Sicherheitsstufen:

- Hoch: automatische Übernahme zulässig.
- Mittel: manuelle Bestätigung erforderlich.
- Niedrig: keine automatische Benennung.

Die Schwellenwerte müssen konfigurierbar und anhand realer Testdiscs validiert werden.

Ein bloßer Treffer bei der Laufzeit oder Titelnummer darf niemals als ausreichend für eine sichere Zuordnung gelten.

## 9. Benutzeroberfläche

Erweitere den bestehenden Disc-Bereich um eine Erkennungsübersicht.

Anzuzeigen sind:

- Erkannter Film beziehungsweise erkannte Serie.
- Staffel.
- Episodennummer.
- Episodentitel.
- Zugeordnete MKV-Datei.
- Laufzeit.
- Erkennungssicherheit.
- Verwendete Erkennungsverfahren.
- Erkennungsbelege.
- Konflikte und Warnungen.

Bei unsicheren Ergebnissen soll der Benutzer die Zuordnung manuell ändern können.

Die Oberfläche soll eine Vorschau der endgültigen Dateinamen bieten.

Manuelle Korrekturen müssen gespeichert und nachvollziehbar sein.

## 10. Benennung und Medienablage

Nach erfolgreicher Identifikation werden die MKV-Dateien nach den bestehenden Plex-Konventionen benannt.

Filme:
- Filmname.
- Erscheinungsjahr.
- Optionale alternative Fassungen.
- Separates Bonusmaterial.

Serien:
- Serienname.
- Staffel.
- Episodennummer.
- Episodentitel.

Die Originaldateien dürfen erst nach erfolgreicher Übertragung und Qualitätskontrolle entfernt werden.

Keine automatische Neukodierung. Originalqualität und vorhandene Ton- und Untertitelspuren erhalten.

## 11. Datenbank und Warteschlange

Die vorhandene gemeinsame Datenbank weiterverwenden.

Ergänze nur die erforderlichen Informationen zur Erkennung:

- Disc-Zuordnung.
- MKV-Titelzuordnung.
- Erkennungsergebnisse.
- Vertrauensbewertung.
- Erkennungsbelege.
- Manuelle Korrekturen.
- Verarbeitungsstatus.

Die bestehende IPTV-Verwaltung darf nicht beeinträchtigt werden.

Die Erkennung muss bei einem Programmabbruch wiederaufgenommen werden können, ohne einen bereits erfolgreich abgeschlossenen Rip erneut auszuführen.

## 12. Lizenzierung und Abhängigkeiten

Vor jeder Übernahme von Code:

- MIT-Lizenzen der beiden Projekte prüfen.
- Lizenztexte und erforderliche Copyright-Hinweise erhalten.
- Drittanbieterabhängigkeiten und deren Lizenzen prüfen.
- TMDB-Nutzungsbedingungen berücksichtigen.
- MakeMKV weiterhin als extern lizenzierte Anwendung verwenden.
- Keine proprietären Komponenten ohne entsprechende Berechtigung übernehmen.

Die Anwendung soll unabhängig von den grafischen Oberflächen von EpisodeMatch und DiscSteward funktionieren.

## 13. Entwicklungsreihenfolge

Phase 1 – Bestandsaufnahme:
- Bestehende Autorip-Implementierung untersuchen.
- EpisodeMatch-Code analysieren.
- DiscSteward-Code analysieren.
- Wiederverwendbarkeit und Abhängigkeiten bewerten.
- Konkreten technischen Integrationsplan erstellen.

Phase 2 – Erkennungsgrundlage:
- TheDiscDB-Abgleich.
- MakeMKV-Titelzuordnung.
- Blu-ray-Playlist-Analyse.
- DVD-IFO-Analyse.

Phase 3 – Episodenerkennung:
- Untertitel-Fingerprinting.
- OCR-Erkennung.
- TMDB-Abgleich.
- Konflikt- und Vertrauensbewertung.

Phase 4 – Film- und Medienerkennung:
- Hauptfilmerkennung.
- Bonusmaterialerkennung.
- Alternative Fassungen.
- Plex-kompatible Benennung.

Phase 5 – Frontend:
- Erkennungsübersicht.
- Manuelle Zuordnung.
- Vorschau.
- Fehler- und Konfliktanzeige.

Phase 6 – Integration:
- Anbindung an die vorhandene Autorip-Warteschlange.
- Automatische Erkennung nach erfolgreichem Rip.
- Übernahme in die vorhandene Medienablage.
- Qualitätskontrolle.

Phase 7 – Tests:
- DVD-Film.
- Blu-ray-Film.
- DVD-Serie.
- Blu-ray-Serie.
- Mehrere Episoden mit identischer Laufzeit.
- Abweichende Disc-Reihenfolge.
- Mehrere Discs einer Staffel.
- Bonusmaterial.
- Nicht erkannte Disc.
- Widersprüchliche Erkennungsverfahren.

## 14. Abnahmekriterien

Die Erweiterung gilt als erfolgreich, wenn:

1. Bereits gerippte MKV-Dateien nachträglich erkannt werden können.
2. Filme automatisch mit korrektem Titel und Erscheinungsjahr benannt werden.
3. Serienepisoden korrekt Staffel und Episode zugeordnet werden.
4. Unterschiedliche Disc-Reihenfolgen berücksichtigt werden.
5. Bonusmaterial nicht als reguläre Episode einsortiert wird.
6. Unsichere Zuordnungen nicht automatisch übernommen werden.
7. Manuelle Korrekturen möglich sind.
8. Die vorhandene Autorip-Funktion unverändert weiterarbeitet.
9. Die bestehende IPTV-Verwaltung weiterhin funktioniert.
10. Die finale Ablage Plex-kompatibel ist.

Wichtig: Beginne mit einer technischen Bestandsaufnahme und einem konkreten Integrationsplan. Übernimm nicht blind vollständige Drittanbieteranwendungen. Wiederverwende bevorzugt klar abgegrenzte, getestete Erkennungsfunktionen.

Die korrekte Identifikation und Benennung der Medien hat Vorrang vor maximaler Automatisierung.

## 15. Umsetzungsstand

### Umgesetzt

- Das EpisodeMatch-Projekt `escaton80/EpisodeMatch` wurde geprüft und als separates Windows-CLI v0.12.2 installiert. Der MIT-lizenzierte Drittanbieter-Quellcode wurde nicht in diese Anwendung kopiert; die mitgelieferten Lizenz- und Third-Party-Hinweise bleiben im separaten Installationsordner erhalten.
- TheDiscDB wird zuerst mit Disc-Fingerprints abgefragt. Fehlt ein Identifier oder Treffer, werden Disc-Volume-Name und MakeMKV-Titel als Suchhinweise genutzt und auf das erkannte Disc-Format gefiltert. Blu-ray-Zuordnungen benötigen weiterhin übereinstimmende MPLS-Quelle und Segmentfolge sowie eine eindeutige MakeMKV-Laufzeit; Staffel- und Folgenwerte werden sowohl als Zahlen als auch als Strings eingelesen.
- TheDiscDB-Titelarten wie `MainMovie` und `Featurette` werden in Film beziehungsweise Extra normalisiert. Erkennungsvorschläge älterer Versionen können einmalig aktualisiert werden, ohne gespeicherte manuelle Zuordnungen zu verändern; MakeMKV-Dateinamen mit Disc-Präfix werden dabei korrekt zugeordnet.
- Eine automatische Zuordnung wird nur bei eindeutigem Disc-Treffer und eindeutiger Laufzeit übernommen. Mehrdeutige oder nicht belegte Titel bleiben zur manuellen Prüfung offen; MakeMKV-Titelindizes werden nicht als Folgenummer interpretiert.
- Die Disc-Weboberfläche kann EpisodeMatch gezielt für eine ausgewählte Serie und Staffel starten. Es werden nur die MKVs dieses gestagten Disc-Auftrags analysiert; Audio-Whisper und LLM sind deaktiviert. EpisodeMatch erhält keine `--rename`- oder `--tag`-Option.
- Eindeutige Einzel-Episoden mit mindestens 93 % EpisodeMatch-Konfidenz werden im Zuordnungsformular vorausgefüllt. Niedrigere Treffer, Staffelkonflikte, Doppelfolgen und nicht zugeordnete Dateien bleiben zur manuellen Prüfung; die Analyse speichert keine Zuordnung und startet keinen Transfer.
- Erkannte Titelart, Serie, Staffel, Folge, Sicherheit, Verfahren, Belege und Warnungen werden je Disc-Datei gespeichert und in der Disc-Übersicht angezeigt.
- Bereits gestagte Dateien ohne Erkennungsergebnis können erneut geprüft werden, wenn die zugehörige Disc noch eingelegt ist. Dabei werden nur Erkennungsbelege ergänzt; manuelle Zuordnungsfelder bleiben unverändert.
- Beim Rippen wird `disc-manifest.json` mit Disc-/MakeMKV-Metadaten, Original- und Staging-Dateinamen, Erkennung, Transferstatus und aktuellem Speicherort angelegt. Der Worker aktualisiert den NAS-Pfad vor dem Entfernen der Staging-Datei; die Temp-Bereinigung bewahrt das Manifest, solange die zugehörige Verlaufshistorie existiert.
- Abgeschlossene Transfers lassen sich im gruppierten Verlauf erneut aus dem Manifest einlesen und Film-/Serienzuordnungen ändern. Die API prüft Manifest, Datei und Bibliothekspfad; geänderte Ziele werden über denselben Worker neu einsortiert, und die bisherige Datei wird erst nach erfolgreichem Transfer entfernt. Bereits übertragene Dateien können nicht über „Nicht übertragen“ ausgeschlossen werden.
- Das MakeMKV-Programm bleibt unverändert. Die Anwendung filtert keine Sprachspuren und konvertiert keine Disc-Dateien.
- Der Einlesefortschritt berücksichtigt nun zusätzlich die tatsächlich geschriebenen MKV-Dateigrößen, falls MakeMKV keine verwertbaren Fortschrittsmeldungen liefert.
- Für Disc-Erkennung, Migration, Zuordnung und Oberfläche existieren gezielte Tests.

### Noch offen

- DVD-IFO-Programm-/PGC-Zuordnung; bei DVDs fehlt weiterhin ein struktureller Playlist-Abgleich wie bei Blu-rays.
- Die EpisodeMatch-Titelkarten-OCR analysiert Videobilder, nicht die DVD-Menünavigation. Eine Menü-/IFO-Auswertung bleibt eine mögliche zusätzliche, separat zu validierende Quelle.
- EpisodeMatch wurde in dieser Validierung nicht erneut live ausgeführt. Die vom Nutzer konfigurierten Schlüssel und die erneute Anmeldung sind davon unabhängig noch kein Nachweis einer erfolgreichen Episodenerkennung; ein eigener Ende-zu-Ende-Test bleibt offen.
- Sichere automatische Hauptfilm-/Bonusmaterial-Auswahl und Erkennung alternativer Fassungen.
- Ältere abgeschlossene Disc-Jobs ohne Manifest können nicht erneut zugeordnet werden; ein erneuter physischer Disc-Read ist für Manifest-basierte Neuzuordnungen nicht erforderlich.
- Eine positive automatische Episodenzuordnung wurde mit der realen DVD nicht bestätigt: Für die fünf Chicago-Fire-Titel lieferte TheDiscDB keinen eindeutigen Match; sie blieben daher korrekt auf niedriger Sicherheit und ohne automatische Episodennummer. Die zuvor gespeicherten Zuordnungen stammen aus manueller Zuordnung.

### Validierung und nächster Schritt

- EpisodeMatch v0.12.2 wurde anhand des veröffentlichten SHA-256 geprüft. Das CLI, WinRT-OCR, MKVToolNix 104.0 und SeConv 5.4.0 sind vorhanden; die GPL-Werkzeuge wurden vom CLI aus den jeweiligen Originalquellen geladen und nicht in den Go-Build eingebettet.
- Neue Go-Tests prüfen CLI-Argumente, JSON-Auswertung, 93-%-Schwelle, doppelte Folgen, Doppelfolgen, Staging-Pfadbegrenzung und dass Analyse weder Jobs mappt noch Transfers auslöst. Die vollständigen Go-Tests, `go vet ./...` und `go build ./...` bestanden.
- Manifest-Erstellung, Transferaktualisierung, Manifest-Aufbewahrung und erneute Zuordnung abgeschlossener Dateien werden mit fokussierten Tests geprüft.
- Live-Test der eingelegten Blu-ray `TOP_GUN_MAVERICK`: MakeMKV meldete sieben Titel. TheDiscDB fand für den Hauptfilm eine hochkonfidente Zuordnung zu „Top Gun: Maverick“ (2022), abgesichert durch die lokale `00001.mpls`-Playlist, Segment `00351` und die eindeutige Laufzeit von 7814 Sekunden. Die Empfehlung wurde für die gestagte Hauptfilmdatei gespeichert; nicht eindeutig belegte weitere Titel blieben unverändert zur manuellen Prüfung.
- Nächster Schritt: Die Empfehlung in der Disc-Zuordnung prüfen und manuell bestätigen; dadurch wird kein Transfer automatisch gestartet. Eine echte EpisodeMatch-Episodenerkennung bleibt ein separater Folgetest.