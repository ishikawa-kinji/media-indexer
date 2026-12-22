# Media Indexer

Ein plattformunabhängiger **Multi-Library Media Hub** in reinem Go (ohne CGo) mit eingebetteter Weboberfläche und SQLite-Datenbank (`modernc.org/sqlite`). Das Tool indexiert lokale bzw. auf einem NAS liegende Medienbibliotheken, lädt Metadaten und Cover aus Online- oder lokalen Quellen und stellt ein modernes Dashboard samt Custom-URL-Integration (`trp://...`) bereit.

---

## Unterstützte Medientypen & Provider

| Medientyp | Provider | Funktionen |
| :--- | :--- | :--- |
| **Anime** (`anime`) | `anilist` | GraphQL-Suche auf `anilist.co`, interaktive Auswahl bei Mehrdeutigkeit, manuelle Nachbearbeitung per ID/URL, Genres & Spoiler-Tags (`hidden`), Episoden-Scan & `.m3u`-Playlists |
| **Filme & Serien** (`movie`, `series`) | `tmdb`, `local_video` | TMDB-Metadaten auf Deutsch (`de-DE`) mit `en-US`-Fallback (v3-API-Key & v4-Bearer-Token über `config.json`), Unterstützung loser Einzel-Filmdateien im Bibliotheks-Root, `S01E001`-/`1x02`-Sortierung, lokale `*-thumb.*`-Thumbnails sowie **„Lokal übernehmen“**-Fallback |
| **Videos** (`video`) | `local_video` | Rein lokale Videoordner (z. B. Let's Plays, YouTube-Archive) mit lokalen Covern, optionaler `meta.json` und umschaltbarer Liste-/Raster-Ansicht |
| **Bildergalerien** (`gallery`) | `local_gallery` | Optionale `meta.json` (`id`, `title`, `num_pages`, `tags`), natürliche numerische Sortierung, Thumbnail-Grid und Tastatur-Lightbox (`←`, `→`, `Leertaste`, `Esc`) |
| **Spiele** (`game`) | `local_game` *(+ symbolisches `GameStoreProvider`-Interface)* | Klassifizierung von `EXE`, `Installer` und `Archiv`, optionale `meta.json` (siehe [`docs/examples/game-meta.json`](docs/examples/game-meta.json)), geräteabhängiger Installations-/Startstatus (**„Spiel installieren“** ↔ **„Spiel starten“**) & JSON-Callback-API (`POST /api/client/game-state`) |

---

## Weitere Kernfunktionen

- **Wiederholbarer Scan & Vergleich (`/manage`)**: Zeigt live `Synchron`, `Neu lokal`, `Pfad geändert` und `Lokal fehlend` an. Scans bearbeiten nur neue oder geänderte Einträge; Datenbankeinträge werden niemals automatisch gelöscht.
- **Medienbibliothek-Dashboard (`/`)**: Suche, Sortierung (Titel, Jahr, Score, Zuletzt aktualisiert), Bibliotheks-Tabs, Favoriten, medientypspezifische Status-Filter sowie kombinierbare **UND-Tag-Filter** (Spoiler-Tags bleiben im Dashboard verborgen).
- **Multi-User vorbereitet**: Standardmäßig läuft das Tool direkt mit dem aktuellen OS-Benutzer; mit `-multi-user` wird ein Profil-Wechsler (`/profiles`) für getrennte Status, Fortschritte und Favoriten aktiviert.
- **Optionale `ffmpeg`-Cover- & Thumbnail-Generierung**: Wird `ffmpeg` erkannt (`ffmpeg_path` in `config.json`, lokales `ffmpeg.exe`/`ffmpeg` im Arbeits-/Programmverzeichnis oder `PATH`), erzeugt das Tool fehlende Video-Cover in SQLite (`cover_blob`) und fehlende Episoden-Thumbnails lazy in `thumb_cache/` — komplett ohne Schreibzugriff auf das NAS.
- **Custom-URL-Aktionen (`trp://...`), Pfad-Mapping & Laufzeit-Playlists**: Konfigurierbare Aktionen auf Eintrags-, Datei-, `game_install`- und `game_launch`-Ebene inkl. Container-/NAS-Pfad-Mapping und Callback-API. Details siehe [`docs/custom-urls.md`](docs/custom-urls.md).

---

## Einrichtung, Build & Tests

Als Voraussetzung genügt ein installierter Go-Compiler. Alle Build-, Test- und Aufräumschritte laufen über [`build.go`](build.go):

```powershell
# Executable bauen (media-indexer.exe / media-indexer)
go run build.go build

# Statische Prüfung (go vet) & alle Tests ausführen
go run build.go test

# Gebaute Artefakte / lokale DB bereinigen
go run build.go clean
```

### Konfiguration & Start

Kopiere bei Bedarf [`config.example.json`](config.example.json) nach `config.json` (z. B. für TMDB-API-Keys, `ffmpeg_path` oder `libraries.<Name>`-Overrides) oder richte Datenbankpfad und Bibliotheken direkt beim ersten Start in der Weboberfläche unter `/config` und `/libraries` ein.

```powershell
# Standardstart (liest config.json im Arbeitsverzeichnis und öffnet den Browser)
.\media-indexer.exe

# Optionale CLI-Flags
.\media-indexer.exe -config pfad\zur\config.json -no-browser -multi-user
```

---

## Projektstruktur

```text
media-indexer/
├── main.go                 # CLI-Flags, Provider-Registrierung & Serverstart
├── build.go                # Go-basiertes Build-, Test- und Clean-Skript
├── config.example.json     # Vorlage für lokale config.json (API-Keys & Overrides)
├── docs/
│   ├── custom-urls.md      # Custom-URL-Referenz, Pfad-Mapping, Playlists & Callback-API
│   └── examples/
│       └── game-meta.json  # Beispiel-Manifest für lokale Spiele
└── internal/
    ├── anilist/            # AniList GraphQL-Client & Parser
    ├── config/             # Laden/Speichern von config.json & Library-Overrides
    ├── db/                 # SQLite-Schema, Migrationen & Repositories
    ├── model/              # Domain-Modelle (Library, MediaItem, MediaFile, User, GameState)
    ├── provider/           # MetadataProvider-, GameStoreProvider-Interface & Implementierungen
    ├── scanner/            # Ordnervergleich, Dateierkennung, S01E001-/Game-Scan & Service
    ├── thumbgen/           # Optionale ffmpeg-Cover- & Lazy-Thumbnail-Generierung
    ├── tmdb/               # TMDB REST-Client (de-DE + en-US Fallback)
    └── web/                # HTTP-Server, Handler, Custom-URLs, eingebettete Templates & CSS
```
