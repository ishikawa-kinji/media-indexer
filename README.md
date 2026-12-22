# Anime Indexer

## Ziel:
Das Tool soll ein, vom User angegebenes, Verzeichnis einlesen. Jeder Unterordner stell einen Anime dar.
Nach diesen Animes soll auf `anilist.co` gesucht und die Metadaten geladen werden, die dann in eine SQLite-Datenbank abgelegt werden.
Bei unklarem Suchergebnis soll dem user eine Auswahlmöglichkeit geboten werden.
Sollten am Ende noch Einträge vorhanden sein die nicht gefunden oder gelöst werden konnten, soll der user die Möglichkeit haben manuell danach zu suchen und die entsprechenden IDs oder Links selbst einzutragen. Diese Einträge müssen dann zum Abschluss noch einmal bearbeitet und vom Tool eingetragen werden.

Dieser Vorgang soll sich beliebig oft wiederholen lassen, wobei nur Änderungen oder neue Einträge eingetragen werden.


## Oberfläche:
Dem User soll zu Beginn eine Weboberfläche angeboten werden, die alle, sofern vorhanden, Einträge auflistet (samt Vergleich der lokalen Ordner).
Die Konfiguration soll, sofern keine vorhanden ist, ebenfalls über die Oberfläche eintragbar sein (AnimesRootPath, DBPath).

Die Oberfläche muss dem user immer zur Verfügung stehen, jede Aktion muss durch den user gestartet werden können. Ein automatischer Scan ist nicht erforderlich.


## Code Struktur:
Der Code (in Go geschrieben) soll gut lesbar und geglidert sein, URL-handler in einem eigenen Modul innerhalb des Projekts, Datenbank Funktionen sauber getrennt.
