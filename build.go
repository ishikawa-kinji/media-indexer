//go:build ignore

package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

const (
	defaultConfigPath = "config.json"
	defaultDBPath     = "media_library.db"
)

func defaultBinaryName() string {
	if runtime.GOOS == "windows" {
		return "anime-indexer.exe"
	}
	return "anime-indexer"
}

func main() {
	if len(os.Args) < 2 {
		printUsage()
		os.Exit(1)
	}

	cmd := strings.ToLower(strings.TrimSpace(os.Args[1]))
	args := os.Args[2:]

	var err error
	switch cmd {
	case "build":
		err = runBuild(args)
	case "test":
		err = runTest(args)
	case "clean":
		err = runClean(args)
	case "help", "-h", "--help":
		printUsage()
		return
	default:
		fmt.Fprintf(os.Stderr, "Unbekannter Befehl: %s\n\n", cmd)
		printUsage()
		os.Exit(1)
	}

	if err != nil {
		fmt.Fprintf(os.Stderr, "Fehler: %v\n", err)
		os.Exit(1)
	}
}

func printUsage() {
	bin := defaultBinaryName()
	fmt.Printf(`Anime Indexer Build-Skript (Go)

Verwendung:
  go run build.go <befehl> [optionen]

Befehle:
  build     Prüft den Code (go vet) und baut die Executable (%s)
              -release        Kleinere Binary ohne Debug-Symbole (-ldflags "-s -w")
              -out <pfad>     Abweichender Ausgabepfad

  test      Führt go vet und alle Tests aus
              -v              Ausführliche Testausgabe (Standard: true)
              -race           Race-Detector aktivieren (benötigt CGO)

  clean     Entfernt Build-Artefakte und den Go-Test-Cache
              -db             Löscht zusätzlich die SQLite-DB inkl. -wal/-shm
              -remove-config  Löscht zusätzlich die Konfigurationsdatei
              -config <pfad>  Konfigurationsdatei für db_path (Standard: %s)
              -force          Löschen ohne Rückfrage bestätigen

  help      Zeigt diese Hilfe an

Beispiele:
  go run build.go build -release
  go run build.go test
  go run build.go clean
  go run build.go clean -db
`, bin, defaultConfigPath)
}

func runCmd(name string, args ...string) error {
	fmt.Printf("> %s %s\n", name, strings.Join(args, " "))
	cmd := exec.Command(name, args...)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}

func runBuild(args []string) error {
	fs := flag.NewFlagSet("build", flag.ContinueOnError)
	release := fs.Bool("release", false, "Build ohne Debug-Symbole (-ldflags \"-s -w\")")
	out := fs.String("out", defaultBinaryName(), "Zielpfad der Executable")
	if err := fs.Parse(args); err != nil {
		return err
	}

	if err := runCmd("go", "vet", "./..."); err != nil {
		return err
	}

	buildArgs := []string{"build"}
	if *release {
		buildArgs = append(buildArgs, "-ldflags", "-s -w")
	}
	buildArgs = append(buildArgs, "-o", *out, ".")

	if err := runCmd("go", buildArgs...); err != nil {
		return err
	}
	absOut, err := filepath.Abs(*out)
	if err != nil {
		absOut = *out
	}
	fmt.Printf("Build erfolgreich: %s\n", absOut)
	return nil
}

func runTest(args []string) error {
	fs := flag.NewFlagSet("test", flag.ContinueOnError)
	verbose := fs.Bool("v", true, "Ausführliche Testausgabe")
	race := fs.Bool("race", false, "Race-Detector aktivieren")
	if err := fs.Parse(args); err != nil {
		return err
	}

	if err := runCmd("go", "vet", "./..."); err != nil {
		return err
	}

	testArgs := []string{"test", "-count=1"}
	if *verbose {
		testArgs = append(testArgs, "-v")
	}
	if *race {
		testArgs = append(testArgs, "-race")
	}
	testArgs = append(testArgs, "./...")

	return runCmd("go", testArgs...)
}

func runClean(args []string) error {
	fs := flag.NewFlagSet("clean", flag.ContinueOnError)
	includeDB := fs.Bool("db", false, "SQLite-Datenbank inkl. -wal/-shm löschen")
	removeConfig := fs.Bool("remove-config", false, "Konfigurationsdatei löschen")
	configPath := fs.String("config", defaultConfigPath, "Pfad zur Konfigurationsdatei")
	force := fs.Bool("force", false, "Ohne Sicherheitsabfrage löschen")
	if err := fs.Parse(args); err != nil {
		return err
	}

	// Build-Artefakte entfernen
	for _, bin := range []string{"anime-indexer.exe", "anime-indexer"} {
		if removeIfExists(bin) {
			fmt.Printf("Entfernt: %s\n", bin)
		}
	}

	if err := runCmd("go", "clean", "-testcache"); err != nil {
		return err
	}

	var destructiveTargets []string
	if *includeDB {
		dbPath := resolveDBPath(*configPath)
		for _, candidate := range []string{dbPath, dbPath + "-wal", dbPath + "-shm"} {
			if fileExists(candidate) {
				destructiveTargets = append(destructiveTargets, candidate)
			}
		}
	}
	if *removeConfig && fileExists(*configPath) {
		destructiveTargets = append(destructiveTargets, *configPath)
	}

	if len(destructiveTargets) == 0 {
		if *includeDB || *removeConfig {
			fmt.Println("Keine zu löschenden Datenbank- oder Konfigurationsdateien gefunden.")
		}
		fmt.Println("Clean abgeschlossen.")
		return nil
	}

	if !*force {
		fmt.Println("Folgende Dateien werden unwiderruflich gelöscht:")
		for _, target := range destructiveTargets {
			fmt.Printf("  - %s\n", target)
		}
		if !confirm("Wirklich löschen? [j/N]: ") {
			fmt.Println("Abgebrochen. Datenbank/Konfiguration wurden nicht gelöscht.")
			return nil
		}
	}

	for _, target := range destructiveTargets {
		if err := os.Remove(target); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("konnte '%s' nicht löschen: %w", target, err)
		}
		fmt.Printf("Entfernt: %s\n", target)
	}

	fmt.Println("Clean abgeschlossen.")
	return nil
}

func resolveDBPath(configPath string) string {
	data, err := os.ReadFile(configPath)
	if err != nil {
		return defaultDBPath
	}
	data = bytes.TrimPrefix(data, []byte{0xEF, 0xBB, 0xBF})

	var cfg struct {
		DBPath string `json:"db_path"`
	}
	if err := json.Unmarshal(data, &cfg); err != nil {
		return defaultDBPath
	}
	trimmed := strings.TrimSpace(cfg.DBPath)
	if trimmed == "" {
		return defaultDBPath
	}
	return trimmed
}

func fileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

func removeIfExists(path string) bool {
	if !fileExists(path) {
		return false
	}
	return os.Remove(path) == nil
}

func confirm(prompt string) bool {
	fmt.Print(prompt)
	reader := bufio.NewReader(os.Stdin)
	line, err := reader.ReadString('\n')
	if err != nil && len(line) == 0 {
		return false
	}
	answer := strings.ToLower(strings.TrimSpace(line))
	return answer == "j" || answer == "ja" || answer == "y" || answer == "yes"
}
