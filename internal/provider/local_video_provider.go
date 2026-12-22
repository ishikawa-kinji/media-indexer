package provider

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"anime-indexer/internal/model"
)

const maxLocalVideoWalkDepth = 3

var localVideoExtensions = map[string]struct{}{
	".mkv":  {},
	".mp4":  {},
	".avi":  {},
	".m4v":  {},
	".webm": {},
	".mov":  {},
	".ts":   {},
	".wmv":  {},
}

var preferredVideoCoverNames = map[string]int{
	"cover":  0,
	"poster": 1,
	"folder": 2,
	"fanart": 3,
	"thumb":  4,
}

// LocalVideoProvider inspects local video folders (or single movie files) and optional covers / meta.json files.
type LocalVideoProvider struct{}

// NewLocalVideoProvider constructs a LocalVideoProvider.
func NewLocalVideoProvider() *LocalVideoProvider {
	return &LocalVideoProvider{}
}

func (p *LocalVideoProvider) ID() string {
	return "local_video"
}

func (p *LocalVideoProvider) DisplayName() string {
	return "Lokale Videos (Ordner & lokale Cover)"
}

func (p *LocalVideoProvider) SupportedTypes() []model.MediaType {
	return []model.MediaType{model.MediaTypeVideo, model.MediaTypeSeries, model.MediaTypeMovie}
}

func (p *LocalVideoProvider) SupportsOnlineSearch() bool {
	return false
}

func (p *LocalVideoProvider) RequiresAPIKey() bool {
	return false
}

func (p *LocalVideoProvider) CleanSearchTerm(folderName string) string {
	trimmed := strings.TrimSpace(folderName)
	ext := strings.ToLower(filepath.Ext(trimmed))
	if _, isVideo := localVideoExtensions[ext]; isVideo {
		return strings.TrimSpace(strings.TrimSuffix(trimmed, filepath.Ext(trimmed)))
	}
	return trimmed
}

func (p *LocalVideoProvider) SearchWebURL(string) string {
	return ""
}

func (p *LocalVideoProvider) Search(context.Context, model.MediaType, string, string) ([]model.MetadataCandidate, error) {
	return nil, nil
}

func (p *LocalVideoProvider) FetchByExternalID(context.Context, model.MediaType, string, string) (*model.MediaMetadata, error) {
	return nil, errors.New("Lokaler Video-Provider unterstützt keine Online-ID-Suche")
}

func (p *LocalVideoProvider) DownloadCover(context.Context, string) ([]byte, error) {
	return nil, errors.New("Lokaler Video-Provider unterstützt keinen Cover-Download")
}

// InspectLocalFolder reads local metadata and cover images from a video folder or single movie file.
func (p *LocalVideoProvider) InspectLocalFolder(ctx context.Context, mediaType model.MediaType, targetPath string) (*model.MediaMetadata, error) {
	switch mediaType {
	case model.MediaTypeVideo, model.MediaTypeSeries, model.MediaTypeMovie:
	default:
		return nil, fmt.Errorf("nicht unterstützter Medientyp für local_video: %s", mediaType)
	}

	info, err := os.Stat(targetPath)
	if err != nil {
		return nil, err
	}

	if !info.IsDir() {
		return p.inspectSingleVideoFile(targetPath, info.Name())
	}

	folderName := filepath.Base(targetPath)
	videoStems, videoCount, images, err := collectVideoFolderMedia(ctx, targetPath)
	if err != nil {
		return nil, err
	}

	meta := &model.MediaMetadata{
		ExternalSource: p.ID(),
		Title:          folderName,
		UnitCount:      videoCount,
		Status:         "LOCAL",
	}

	metaPath := filepath.Join(targetPath, "meta.json")
	if raw, err := os.ReadFile(metaPath); err == nil {
		if err := applyGalleryMetaJSON(raw, folderName, meta); err != nil {
			return nil, fmt.Errorf("meta.json in %q ungültig: %w", folderName, err)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("meta.json in %q konnte nicht gelesen werden: %w", folderName, err)
	}

	if meta.UnitCount <= 0 {
		meta.UnitCount = videoCount
	}

	if coverPath := pickVideoFolderCover(images, videoStems); coverPath != "" {
		meta.CoverBytes = readCoverFileCapped(coverPath)
	}

	return meta, nil
}

func (p *LocalVideoProvider) inspectSingleVideoFile(filePath, fileName string) (*model.MediaMetadata, error) {
	ext := strings.ToLower(filepath.Ext(fileName))
	if _, ok := localVideoExtensions[ext]; !ok {
		return nil, fmt.Errorf("keine unterstützte Videodatei: %s", fileName)
	}
	stem := strings.TrimSpace(strings.TrimSuffix(fileName, filepath.Ext(fileName)))
	if stem == "" {
		stem = fileName
	}

	meta := &model.MediaMetadata{
		ExternalSource: p.ID(),
		Title:          stem,
		UnitCount:      1,
		Status:         "LOCAL",
	}

	if coverPath := findSingleFileCover(filepath.Dir(filePath), stem); coverPath != "" {
		meta.CoverBytes = readCoverFileCapped(coverPath)
	}
	return meta, nil
}

func findSingleFileCover(dirPath, videoStem string) string {
	entries, err := os.ReadDir(dirPath)
	if err != nil {
		return ""
	}
	lowerFiles := make(map[string]string, len(entries))
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		lowerFiles[strings.ToLower(entry.Name())] = filepath.Join(dirPath, entry.Name())
	}

	lowerStem := strings.ToLower(videoStem)
	prefixes := []string{lowerStem + "-poster", lowerStem + "-cover", lowerStem + "-thumb", lowerStem}
	exts := []string{".jpg", ".jpeg", ".png", ".webp"}
	for _, pref := range prefixes {
		for _, ext := range exts {
			if full, ok := lowerFiles[pref+ext]; ok {
				return full
			}
		}
	}
	return ""
}

func collectVideoFolderMedia(ctx context.Context, folderPath string) (map[string]bool, int, []discoveredImage, error) {
	videoStems := make(map[string]bool)
	videoCount := 0
	var images []discoveredImage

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
			if p != folderPath && strings.Count(slashRel, "/") >= maxLocalVideoWalkDepth {
				return filepath.SkipDir
			}
			return nil
		}

		ext := strings.ToLower(filepath.Ext(name))
		base := strings.TrimSuffix(strings.ToLower(name), ext)
		if _, ok := localVideoExtensions[ext]; ok {
			videoCount++
			videoStems[base] = true
			return nil
		}
		if _, ok := galleryImageExtensions[ext]; ok {
			var size int64
			if info, infoErr := d.Info(); infoErr == nil {
				size = info.Size()
			}
			images = append(images, discoveredImage{
				relPath:  slashRel,
				fullPath: p,
				baseName: base,
				size:     size,
			})
		}
		return nil
	})
	if err != nil {
		return nil, 0, nil, err
	}

	sort.Slice(images, func(i, j int) bool {
		return CompareNatural(images[i].relPath, images[j].relPath)
	})
	return videoStems, videoCount, images, nil
}

func pickVideoFolderCover(images []discoveredImage, videoStems map[string]bool) string {
	if len(images) == 0 {
		return ""
	}

	// Priority 1: Explicit cover/poster/folder/fanart/thumb name (top-level preferred over nested).
	bestScore := 1000
	bestPath := ""
	for _, img := range images {
		rank, ok := preferredVideoCoverNames[img.baseName]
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

	// Priority 2: Top-level image that does NOT match a video file thumbnail (*-thumb or exact video stem).
	for _, img := range images {
		if strings.Contains(img.relPath, "/") {
			continue
		}
		if strings.HasSuffix(img.baseName, "-thumb") || videoStems[img.baseName] {
			continue
		}
		return img.fullPath
	}

	// Priority 3: Fallback to first naturally sorted image (e.g. first episode thumb).
	return images[0].fullPath
}

func readCoverFileCapped(path string) []byte {
	data, err := os.ReadFile(path)
	if err != nil || len(data) == 0 || len(data) > maxLocalCoverBytes {
		return nil
	}
	return data
}
