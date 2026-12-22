package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"anime-indexer/internal/model"
)

const maxLocalGameWalkDepth = 3

var preferredGameCoverNames = map[string]int{
	"cover":  0,
	"boxart": 1,
	"poster": 2,
	"folder": 3,
	"icon":   4,
	"thumb":  5,
}

var gameInstallerExtSet = map[string]bool{
	".msi": true,
	".iso": true,
	".bin": true,
	".cue": true,
}

var gameArchiveExtSet = map[string]bool{
	".zip": true,
	".7z":  true,
	".rar": true,
	".tar": true,
	".gz":  true,
	".xz":  true,
}

var gameExecutableExtSet = map[string]bool{
	".exe":      true,
	".bat":      true,
	".cmd":      true,
	".sh":       true,
	".appimage": true,
	".lnk":      true,
}

// LocalGameProvider inspects local NAS game directories (installers, archives, executables, covers, optional meta.json).
type LocalGameProvider struct{}

// NewLocalGameProvider constructs a LocalGameProvider.
func NewLocalGameProvider() *LocalGameProvider {
	return &LocalGameProvider{}
}

func (p *LocalGameProvider) ID() string {
	return "local_game"
}

func (p *LocalGameProvider) DisplayName() string {
	return "Lokale Spiele (Ordner, Installer & Archive)"
}

func (p *LocalGameProvider) SupportedTypes() []model.MediaType {
	return []model.MediaType{model.MediaTypeGame}
}

func (p *LocalGameProvider) SupportsOnlineSearch() bool {
	return false
}

func (p *LocalGameProvider) RequiresAPIKey() bool {
	return false
}

func (p *LocalGameProvider) CleanSearchTerm(folderName string) string {
	return strings.TrimSpace(folderName)
}

func (p *LocalGameProvider) SearchWebURL(string) string {
	return ""
}

func (p *LocalGameProvider) Search(context.Context, model.MediaType, string, string) ([]model.MetadataCandidate, error) {
	return nil, nil
}

func (p *LocalGameProvider) FetchByExternalID(context.Context, model.MediaType, string, string) (*model.MediaMetadata, error) {
	return nil, errors.New("Lokaler Spiele-Provider unterstützt keine Online-ID-Suche")
}

func (p *LocalGameProvider) DownloadCover(context.Context, string) ([]byte, error) {
	return nil, errors.New("Lokaler Spiele-Provider unterstützt keinen Cover-Download")
}

type gameMetaExtraJSON struct {
	Description string `json:"description"`
	Platform    string `json:"platform"`
	Version     string `json:"version"`
	Developer   string `json:"developer"`
}

type gameWalkSummary struct {
	fileCount         int
	firstExecutable   string
	firstInstaller    string
	firstArchive      string
	images            []discoveredImage
}

// InspectLocalFolder reads local game files, optional meta.json, and cover artwork from folderPath.
func (p *LocalGameProvider) InspectLocalFolder(ctx context.Context, mediaType model.MediaType, folderPath string) (*model.MediaMetadata, error) {
	if mediaType != model.MediaTypeGame {
		return nil, fmt.Errorf("nicht unterstützter Medientyp für local_game: %s", mediaType)
	}
	info, err := os.Stat(folderPath)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("Spiele-Ordner erwartet, Datei gefunden: %s", folderPath)
	}

	folderName := filepath.Base(folderPath)
	summary, err := collectGameFolderMedia(ctx, folderPath)
	if err != nil {
		return nil, err
	}

	extra := map[string]any{
		"game_origin": string(model.GameOriginLocal),
	}
	if summary.firstExecutable != "" {
		extra["detected_executable"] = summary.firstExecutable
	}
	if summary.firstInstaller != "" {
		extra["detected_installer"] = summary.firstInstaller
	}
	if summary.firstArchive != "" {
		extra["detected_archive"] = summary.firstArchive
	}

	meta := &model.MediaMetadata{
		ExternalSource: p.ID(),
		Title:          folderName,
		UnitCount:      summary.fileCount,
		Status:         "LOCAL",
		Extra:          extra,
	}

	metaPath := filepath.Join(folderPath, "meta.json")
	if raw, err := os.ReadFile(metaPath); err == nil {
		if err := applyGalleryMetaJSON(raw, folderName, meta); err != nil {
			return nil, fmt.Errorf("meta.json in %q ungültig: %w", folderName, err)
		}
		applyGameMetaExtras(raw, meta)
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("meta.json in %q konnte nicht gelesen werden: %w", folderName, err)
	}

	if summary.fileCount > 0 {
		meta.UnitCount = summary.fileCount
	}

	if coverPath := pickGameFolderCover(summary.images); coverPath != "" {
		meta.CoverBytes = readCoverFileCapped(coverPath)
	}

	return meta, nil
}

func applyGameMetaExtras(raw []byte, meta *model.MediaMetadata) {
	trimmed := bytes.TrimSpace(bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF}))
	if len(trimmed) == 0 {
		return
	}
	var extraJSON gameMetaExtraJSON
	if err := json.Unmarshal(trimmed, &extraJSON); err != nil {
		return
	}
	if desc := strings.TrimSpace(extraJSON.Description); desc != "" {
		meta.Description = desc
	}
	if meta.Extra == nil {
		meta.Extra = make(map[string]any)
	}
	if plat := strings.TrimSpace(extraJSON.Platform); plat != "" {
		meta.Extra["platform"] = plat
	}
	if ver := strings.TrimSpace(extraJSON.Version); ver != "" {
		meta.Extra["version"] = ver
	}
	if dev := strings.TrimSpace(extraJSON.Developer); dev != "" {
		meta.Extra["developer"] = dev
	}
}

func collectGameFolderMedia(ctx context.Context, folderPath string) (gameWalkSummary, error) {
	var summary gameWalkSummary
	err := filepath.WalkDir(folderPath, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if ctx != nil && ctx.Err() != nil {
			return ctx.Err()
		}
		name := d.Name()
		if p != folderPath && strings.HasPrefix(name, ".") {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		rel, err := filepath.Rel(folderPath, p)
		if err != nil {
			rel = name
		}
		slashRel := filepath.ToSlash(rel)
		if d.IsDir() {
			if p != folderPath && strings.Count(slashRel, "/") >= maxLocalGameWalkDepth {
				return filepath.SkipDir
			}
			return nil
		}

		ext := strings.ToLower(filepath.Ext(name))
		lowerName := strings.ToLower(name)
		base := strings.TrimSuffix(lowerName, ext)

		if kind, ok := ClassifyGameFile(name); ok {
			summary.fileCount++
			switch kind {
			case "installer":
				if summary.firstInstaller == "" {
					summary.firstInstaller = slashRel
				}
			case "archive":
				if summary.firstArchive == "" {
					summary.firstArchive = slashRel
				}
			case "executable":
				if summary.firstExecutable == "" && !IsNoisyGameHelperExe(lowerName) {
					summary.firstExecutable = slashRel
				}
			}
		} else if _, isImg := galleryImageExtensions[ext]; isImg {
			summary.images = append(summary.images, discoveredImage{
				relPath:  slashRel,
				fullPath: p,
				baseName: base,
			})
		}
		return nil
	})
	if err != nil {
		return summary, err
	}

	sort.Slice(summary.images, func(i, j int) bool {
		return CompareNatural(summary.images[i].relPath, summary.images[j].relPath)
	})
	return summary, nil
}

// ClassifyGameFile classifies a game-related filename as "executable", "installer", or "archive".
func ClassifyGameFile(fileName string) (string, bool) {
	ext := strings.ToLower(filepath.Ext(fileName))
	lowerName := strings.ToLower(fileName)
	switch {
	case gameInstallerExtSet[ext] || (ext == ".exe" && isLikelyInstallerName(lowerName)):
		return "installer", true
	case gameArchiveExtSet[ext]:
		return "archive", true
	case gameExecutableExtSet[ext]:
		return "executable", true
	default:
		return "", false
	}
}

func isLikelyInstallerName(lowerName string) bool {
	return strings.Contains(lowerName, "setup") ||
		strings.Contains(lowerName, "install") ||
		strings.HasPrefix(lowerName, "autorun")
}

// IsNoisyGameHelperExe reports whether an executable is typically an uninstaller or redistributable helper.
func IsNoisyGameHelperExe(lowerName string) bool {
	return strings.HasPrefix(lowerName, "unins") ||
		strings.HasPrefix(lowerName, "vcredist") ||
		strings.HasPrefix(lowerName, "dxsetup") ||
		strings.Contains(lowerName, "crashhandler")
}

func pickGameFolderCover(images []discoveredImage) string {
	if len(images) == 0 {
		return ""
	}
	bestScore := 1000
	bestPath := ""
	for _, img := range images {
		rank, ok := preferredGameCoverNames[img.baseName]
		if !ok {
			continue
		}
		score := rank
		if strings.Contains(img.relPath, "/") {
			score += 100
		}
		if score < bestScore {
			bestScore = score
			bestPath = img.fullPath
		}
	}
	if bestPath != "" {
		return bestPath
	}
	for _, img := range images {
		if !strings.Contains(img.relPath, "/") {
			return img.fullPath
		}
	}
	return images[0].fullPath
}
