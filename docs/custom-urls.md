# Custom-URL-Aktionen (`trp://`), Pfad-Mapping, Laufzeit-Playlists & Game-Callbacks

Mit **Custom-URL-Aktionen** lassen sich beliebige URL-Handler (z. B. `trp://plugin_name?param=value&another_param`) für alle Bibliothekstypen (`anime`, `series`, `movie`, `video`, `gallery`, `game`) direkt aus der Detailansicht eines Eintrags oder für einzelne Dateien auslösen.

---

## 1. Pfad-Mapping & `config.json`-Overrides pro Bibliothek

Bibliotheken selbst werden in der SQLite-Datenbank (`/libraries`) verwaltet. Für NAS-/Container-Setups lassen sich Client-Pfade und Aktionen pro Bibliothek direkt in `/libraries` **oder** per Bibliotheksname in `config.json` überschreiben (z. B. auch für `api_key` bei TMDB oder `ffmpeg_path` für automatische Video-Thumbnails):

```json
{
  "db_path": "media_library.db",
  "public_base_url": "http://nas01:8765",
  "ffmpeg_path": "C:\\Tools\\ffmpeg.exe",
  "libraries": {
    "Animes": {
      "client_root_path": "\\\\nas01\\Archiv\\Animes",
      "client_path_separator": "\\",
      "custom_actions": [
        {
          "label": "Ordner öffnen",
          "scope": "item",
          "template": "trp://open_folder?path={{folder_path_url}}"
        },
        {
          "label": "Playlist starten",
          "scope": "item",
          "template": "trp://play_playlist?url={{playlist_url_url}}&title={{title_url}}"
        },
        {
          "label": "Abspielen",
          "scope": "file",
          "template": "trp://play_file?path={{file_path_url}}&ep={{sort_index}}"
        }
      ]
    },
    "Filme": {
      "api_key": "<DEIN_TMDB_API_KEY_ODER_BEARER_TOKEN>",
      "client_root_path": "\\\\nas01\\Archiv\\Filme",
      "client_path_separator": "\\",
      "custom_actions": [
        {
          "label": "Film abspielen",
          "scope": "file",
          "template": "trp://play_file?path={{file_path_url}}"
        }
      ]
    },
    "Videos": {
      "client_root_path": "\\\\nas01\\Archiv\\Videos",
      "client_path_separator": "\\",
      "custom_actions": [
        {
          "label": "Ordner öffnen",
          "scope": "item",
          "template": "trp://open_folder?path={{folder_path_url}}"
        },
        {
          "label": "Episode starten",
          "scope": "file",
          "template": "trp://play_file?path={{file_path_url}}"
        }
      ]
    },
    "Spiele": {
      "client_root_path": "\\\\nas01\\Archiv\\Spiele",
      "client_path_separator": "\\",
      "custom_actions": [
        {
          "label": "NAS-Ordner öffnen",
          "scope": "item",
          "template": "trp://open_folder?path={{folder_path_url}}"
        },
        {
          "label": "Spiel installieren",
          "scope": "game_install",
          "template": "trp://install_game?src={{folder_path_url}}&id={{item_id}}&user={{user_id}}&device={{device_id_url}}&cb={{callback_url_url}}"
        },
        {
          "label": "Spiel starten",
          "scope": "game_launch",
          "template": "trp://launch_game?exe={{launch_path_url}}&dir={{install_path_url}}&title={{title_url}}"
        },
        {
          "label": "Datei übergeben",
          "scope": "file",
          "template": "trp://open_game_file?path={{file_path_url}}&kind={{file_kind}}"
        }
      ]
    }
  }
}
```

---

## 2. Laufzeit-Playlist (`playlist.m3u`)

Für Videobibliotheken (`anime`, `series`, `movie`, `video`) liefert der Server für jeden Eintrag mit mindestens einer erfassten Videodatei eine M3U-Playlist:

```text
GET /media/{id}/playlist.m3u
```

- Die Playlist enthält `#EXTM3U`, je einen `#EXTINF:-1,<Titel> - <Dateiname>`-Eintrag sowie den **client-gemappten** vollständigen Dateipfad jeder Videodatei (inklusive loser Einzel-Filmdateien in `movie`-Bibliotheken).
- Bei Bildergalerien (`gallery`) und Spielen (`game`) wird kein `.m3u`-Playlist-Button angezeigt.

---

## 3. Custom-URL-Aktionen & Scopes konfigurieren

Jede Aktion besitzt drei Felder:
- **`label`**: Beschriftung des Buttons in der Weboberfläche
- **`scope`**:
  - `"item"`: allgemeine Aktion auf Eintrag-Ebene in der Detailansicht *(Legacy-Alias: `"anime"`)*
  - `"file"`: Aktion je einzelner Datei / Episode / Galerie-Seite / Spiele-Datei *(Legacy-Alias: `"episode"`)*
  - `"game_install"`: prominenter **„Spiel installieren“**-Button im Spiel-Panel, solange der Status auf dem aktiven Gerät `not_installed` ist
  - `"game_launch"`: prominenter **„Spiel starten“**-Button im Spiel-Panel, sobald das Spiel auf dem aktiven Gerät `installed` ist
- **`template`**: Beliebige URL mit `schema://...` (blockiert werden `javascript:`, `data:`, `vbscript:`)

> **Hinweise zur Sichtbarkeit:**
> - Hat ein Eintrag noch keine Videodateien, werden `item`-Aktionen mit `{{playlist_url...}}` automatisch ausgeblendet.
> - `game_launch`-Aktionen mit `{{launch_path...}}` bzw. `{{install_path...}}` werden automatisch nur angezeigt, wenn der jeweilige lokale Pfad für das aktive Gerät hinterlegt ist.

---

## 4. Platzhalter-Referenz

### Eintrags- & Spiel-Aktionen (`item`, `file`, `game_install`, `game_launch`)

| Platzhalter | Inhalt |
| :--- | :--- |
| `{{item_id}}` *(Alias: `{{anime_id}}`)* | Interne Datenbank-ID des Eintrags |
| `{{library_id}}` | ID der Bibliothek |
| `{{library_name}}` / `{{library_name_url}}` | Name der Bibliothek (roh / URL-encoded) |
| `{{media_type}}` | Medientyp (`anime`, `series`, `movie`, `video`, `gallery`, `game`) |
| `{{external_source}}` | Provider-Quelle (z. B. `anilist`, `tmdb`, `local_video`, `local_gallery`, `local_game`) |
| `{{external_id}}` *(Alias: `{{anilist_id}}`)* | Externe ID beim Provider (oder aus `meta.json`) |
| `{{mal_id}}` | MyAnimeList-ID (falls vorhanden) |
| `{{title}}` / `{{title_url}}` | Anzeigetitel (roh / URL-encoded) |
| `{{folder_name}}` / `{{folder_name_url}}` | Ordnername bzw. Dateiname bei losen Filmen (roh / URL-encoded) |
| `{{folder_path}}` / `{{folder_path_url}}` / `{{folder_path_b64}}` | Gemappter Ordnerpfad (roh / URL-encoded / Base64 URL-safe) |
| `{{playlist_url}}` / `{{playlist_url_url}}` / `{{playlist_url_b64}}` | Vollständige URL zu `/media/{id}/playlist.m3u` |
| `{{user_id}}` | Interne ID des aktiven Benutzers |
| `{{device_id}}` / `{{device_id_url}}` | Aktives Client-Gerät (`default` für „Lokal“ oder z. B. `Gaming-PC`) |
| `{{game_origin}}` | Herkunft bei Spielen (`local` oder `store`) |
| `{{install_state}}` | Installationsstatus auf dem aktiven Gerät (`not_installed` / `installed`) |
| `{{install_path}}` / `{{install_path_url}}` / `{{install_path_b64}}` | Lokaler Installationsordner auf dem Client |
| `{{launch_path}}` / `{{launch_path_url}}` / `{{launch_path_b64}}` | Lokale Start-Executable / URI auf dem Client |
| `{{callback_url}}` / `{{callback_url_url}}` | Vollständige URL zu `POST /api/client/game-state` |

### Nur Datei-Aktionen (`scope: "file"`)

| Platzhalter | Inhalt |
| :--- | :--- |
| `{{file_id}}` *(Alias: `{{episode_id}}`)* | Interne Datei-ID |
| `{{sort_index}}` *(Alias: `{{episode_number}}`)* | Erkannte Episoden- oder Seitennummer (`0` bei Spielen/Specials/Unbekannt) |
| `{{file_kind}}` | Dateikategorie (`video`, `image`, `executable`, `installer`, `archive`) |
| `{{file_name}}` / `{{file_name_url}}` | Dateiname (roh / URL-encoded) |
| `{{relative_path}}` / `{{relative_path_url}}` | Relativer Pfad innerhalb des Ordners (leer bei losen Filmdateien) |
| `{{file_path}}` / `{{file_path_url}}` / `{{file_path_b64}}` | Gemappter voller Dateipfad (roh / URL-encoded / Base64 URL-safe) |

---

## 5. Callback-API für Spiel-Installationen (`POST /api/client/game-state`)

Ein `trp://`-Plugin kann nach Installation, Entpacken oder Deinstallation den Status für das jeweilige Gerät automatisch an den Server zurückmelden:

```http
POST /api/client/game-state
Content-Type: application/json

{
  "media_item_id": 42,
  "user_id": 1,
  "device_id": "Gaming-PC",
  "install_state": "installed",
  "install_path": "D:\\Games\\Hades",
  "launch_path": "D:\\Games\\Hades\\Hades.exe"
}
```

Antwort (`200 OK`):

```json
{
  "ok": true,
  "state": {
    "user_id": 1,
    "device_id": "Gaming-PC",
    "media_item_id": 42,
    "install_state": "installed",
    "install_path": "D:\\Games\\Hades",
    "launch_path": "D:\\Games\\Hades\\Hades.exe",
    "updated_at": "2026-12-15 21:00:00"
  }
}
```

- Wird `user_id` weggelassen (`0`), nutzt der Server den aktiven Benutzer der Anfrage.
- Wird `device_id` weggelassen, wird `"default"` („Lokal“) verwendet.
- Für lokale Spiele kann zusätzlich eine optionale `meta.json` im Spiel-Ordner abgelegt werden — siehe Beispiel-Manifest unter [`docs/examples/game-meta.json`](examples/game-meta.json).
