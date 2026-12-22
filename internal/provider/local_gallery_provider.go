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
	"unicode"

	"anime-indexer/internal/model"
)

const maxLocalCoverBytes = 25 << 20 // 25 MiB cap for local cover blobs

var galleryImageExtensions = map[string]struct{}{
	".jpg":  {},
	".jpeg": {},
	".png":  {},
	".webp": {},
	".gif":  {},
	".avif": {},
	".bmp":  {},
}

var preferredCoverBasenames = map[string]int{
	"cover":  0,
	"folder": 1,
	"thumb":  2,
}

// LocalGalleryProvider inspects local image gallery folders and optional meta.json files.
type LocalGalleryProvider struct{}

// NewLocalGalleryProvider constructs a new LocalGalleryProvider.
func NewLocalGalleryProvider() *LocalGalleryProvider {
	return &LocalGalleryProvider{}
}

func (p *LocalGalleryProvider) ID() string {
	return "local_gallery"
}

func (p *LocalGalleryProvider) DisplayName() string {
	return "Lokale Bildergalerie (meta.json)"
}

func (p *LocalGalleryProvider) SupportedTypes() []model.MediaType {
	return []model.MediaType{model.MediaTypeGallery}
}

func (p *LocalGalleryProvider) SupportsOnlineSearch() bool {
	return false
}

func (p *LocalGalleryProvider) RequiresAPIKey() bool {
	return false
}

func (p *LocalGalleryProvider) CleanSearchTerm(folderName string) string {
	return strings.TrimSpace(folderName)
}

func (p *LocalGalleryProvider) SearchWebURL(string) string {
	return ""
}

func (p *LocalGalleryProvider) Search(context.Context, model.MediaType, string, string) ([]model.MetadataCandidate, error) {
	return nil, nil
}

func (p *LocalGalleryProvider) FetchByExternalID(context.Context, model.MediaType, string, string) (*model.MediaMetadata, error) {
	return nil, errors.New("Lokaler Galerie-Provider unterstützt keine Online-ID-Suche")
}

func (p *LocalGalleryProvider) DownloadCover(context.Context, string) ([]byte, error) {
	return nil, errors.New("Lokaler Galerie-Provider unterstützt keinen Cover-Download")
}

type galleryMetaFile struct {
	ID       json.RawMessage `json:"id"`
	Title    json.RawMessage `json:"title"`
	NumPages int             `json:"num_pages"`
	Tags     []galleryTag    `json:"tags"`
}

type galleryTag struct {
	Type   string `json:"type"`
	Name   string `json:"name"`
	Hidden bool   `json:"hidden"`
}

type galleryTitleObj struct {
	English  string `json:"english"`
	Japanese string `json:"japanese"`
	Romaji   string `json:"romaji"`
	Pretty   string `json:"pretty"`
}

type discoveredImage struct {
	relPath  string
	fullPath string
	baseName string
	size     int64
}

// InspectLocalFolder reads an optional meta.json file and local images from a gallery directory.
func (p *LocalGalleryProvider) InspectLocalFolder(ctx context.Context, mediaType model.MediaType, folderPath string) (*model.MediaMetadata, error) {
	if mediaType != model.MediaTypeGallery {
		return nil, fmt.Errorf("nicht unterstützter Medientyp für local_gallery: %s", mediaType)
	}

	folderName := filepath.Base(folderPath)
	images, err := collectGalleryImages(ctx, folderPath)
	if err != nil {
		return nil, err
	}

	meta := &model.MediaMetadata{
		ExternalSource: p.ID(),
		Title:          folderName,
		UnitCount:      len(images),
		Status:         "LOCAL",
	}

	metaPath := filepath.Join(folderPath, "meta.json")
	if raw, err := os.ReadFile(metaPath); err == nil {
		if err := applyGalleryMetaJSON(raw, folderName, meta); err != nil {
			return nil, fmt.Errorf("meta.json in %q ungültig: %w", folderName, err)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("meta.json in %q konnte nicht gelesen werden: %w", folderName, err)
	}

	if meta.UnitCount <= 0 {
		meta.UnitCount = len(images)
	}

	if coverPath := pickGalleryCoverPath(images); coverPath != "" {
		if coverBytes, err := os.ReadFile(coverPath); err == nil && len(coverBytes) > 0 && len(coverBytes) <= maxLocalCoverBytes {
			meta.CoverBytes = coverBytes
		}
	}

	return meta, nil
}

func collectGalleryImages(ctx context.Context, folderPath string) ([]discoveredImage, error) {
	var images []discoveredImage
	err := filepath.WalkDir(folderPath, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if ctx != nil && ctx.Err() != nil {
			return ctx.Err()
		}
		if d.IsDir() {
			return nil
		}
		ext := strings.ToLower(filepath.Ext(d.Name()))
		if _, ok := galleryImageExtensions[ext]; !ok {
			return nil
		}
		rel, err := filepath.Rel(folderPath, p)
		if err != nil {
			rel = d.Name()
		}
		info, infoErr := d.Info()
		var size int64
		if infoErr == nil {
			size = info.Size()
		}
		images = append(images, discoveredImage{
			relPath:  filepath.ToSlash(rel),
			fullPath: p,
			baseName: strings.TrimSuffix(strings.ToLower(d.Name()), ext),
			size:     size,
		})
		return nil
	})
	if err != nil {
		return nil, err
	}

	sort.Slice(images, func(i, j int) bool {
		return CompareNatural(images[i].relPath, images[j].relPath)
	})
	return images, nil
}

func pickGalleryCoverPath(images []discoveredImage) string {
	if len(images) == 0 {
		return ""
	}
	bestRank := len(preferredCoverBasenames) + 1
	bestPath := ""
	for _, img := range images {
		if rank, ok := preferredCoverBasenames[img.baseName]; ok && rank < bestRank {
			bestRank = rank
			bestPath = img.fullPath
		}
	}
	if bestPath != "" {
		return bestPath
	}
	return images[0].fullPath
}

func applyGalleryMetaJSON(raw []byte, folderName string, meta *model.MediaMetadata) error {
	trimmed := bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF})
	trimmed = bytes.TrimSpace(trimmed)
	if len(trimmed) == 0 {
		return nil
	}

	var parsed galleryMetaFile
	if err := json.Unmarshal(trimmed, &parsed); err != nil {
		return err
	}

	if extID := parseFlexibleID(parsed.ID); extID != "" {
		meta.ExternalID = extID
	}

	eng, nat, primary := parseFlexibleTitle(parsed.Title, folderName)
	meta.TitleEnglish = eng
	meta.TitleNative = nat
	meta.Title = primary

	if parsed.NumPages > 0 {
		meta.UnitCount = parsed.NumPages
	}

	if len(parsed.Tags) > 0 {
		meta.MetaItems = normalizeGalleryTags(parsed.Tags)
	}
	return nil
}

func parseFlexibleID(raw json.RawMessage) string {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return ""
	}
	var asString string
	if err := json.Unmarshal(raw, &asString); err == nil {
		return strings.TrimSpace(asString)
	}
	var asNum json.Number
	if err := json.Unmarshal(raw, &asNum); err == nil {
		return strings.TrimSpace(asNum.String())
	}
	return ""
}

func parseFlexibleTitle(raw json.RawMessage, fallback string) (english, native, primary string) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed != "" && trimmed != "null" {
		var asString string
		if err := json.Unmarshal(raw, &asString); err == nil {
			asString = strings.TrimSpace(asString)
			if asString != "" {
				return asString, "", asString
			}
		}
		var obj galleryTitleObj
		if err := json.Unmarshal(raw, &obj); err == nil {
			eng := strings.TrimSpace(obj.English)
			if eng == "" {
				eng = strings.TrimSpace(obj.Pretty)
			}
			nat := strings.TrimSpace(obj.Japanese)
			rom := strings.TrimSpace(obj.Romaji)
			switch {
			case eng != "":
				primary = eng
			case rom != "":
				primary = rom
			case nat != "":
				primary = nat
			default:
				primary = fallback
			}
			if nat == "" {
				nat = rom
			}
			return eng, nat, primary
		}
	}
	return "", "", fallback
}

func normalizeGalleryTags(tags []galleryTag) []model.MetaItem {
	seen := make(map[string]struct{}, len(tags))
	out := make([]model.MetaItem, 0, len(tags))
	for _, t := range tags {
		name := strings.TrimSpace(t.Name)
		if name == "" {
			continue
		}
		typ := strings.ToLower(strings.TrimSpace(t.Type))
		if typ == "" {
			typ = model.MetaTypeTag
		}
		key := typ + "\x00" + strings.ToLower(name)
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, model.MetaItem{
			Type:   typ,
			Name:   name,
			Hidden: t.Hidden,
		})
	}
	return out
}

// CompareNatural compares two strings using natural numeric ordering (case-insensitive).
func CompareNatural(a, b string) bool {
	ia, ib := 0, 0
	for ia < len(a) && ib < len(b) {
		ca, cb := rune(a[ia]), rune(b[ib])
		if unicode.IsDigit(ca) && unicode.IsDigit(cb) {
			ja := ia
			for ja < len(a) && unicode.IsDigit(rune(a[ja])) {
				ja++
			}
			jb := ib
			for jb < len(b) && unicode.IsDigit(rune(b[jb])) {
				jb++
			}
			sa := strings.TrimLeft(a[ia:ja], "0")
			sb := strings.TrimLeft(b[ib:jb], "0")
			if len(sa) != len(sb) {
				return len(sa) < len(sb)
			}
			if sa != sb {
				return sa < sb
			}
			if ja-ia != jb-ib {
				return ja-ia < jb-ib
			}
			ia, ib = ja, jb
			continue
		}
		la := unicode.ToLower(ca)
		lb := unicode.ToLower(cb)
		if la != lb {
			return la < lb
		}
		ia++
		ib++
	}
	return len(a) < len(b)
}
