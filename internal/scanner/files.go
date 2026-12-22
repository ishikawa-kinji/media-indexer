package scanner

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"anime-indexer/internal/model"
	"anime-indexer/internal/provider"
)

const maxFileScanDepth = 3

var videoExtensions = map[string]bool{
	".mkv":  true,
	".mp4":  true,
	".avi":  true,
	".m4v":  true,
	".webm": true,
	".mov":  true,
	".ts":   true,
	".wmv":  true,
}

var imageExtensions = map[string]bool{
	".jpg":  true,
	".jpeg": true,
	".png":  true,
	".webp": true,
	".gif":  true,
	".avif": true,
	".bmp":  true,
}

var (
	reSeasonEpisode  = regexp.MustCompile(`(?i)s0*(\d{1,3})[\s._-]*e0*(\d{1,4})`)
	reXSeasonEpisode = regexp.MustCompile(`(?i)\b0*(\d{1,2})x0*(\d{1,4})\b`)
	reExplicitEp     = regexp.MustCompile(`(?i)\b(?:episode|ep|folge|e|page|p|ch)[\s._-]*0*(\d{1,4})\b`)
	reDashNumber     = regexp.MustCompile(`(?:^|[\s._])-\s*0*(\d{1,4})(?:[\s._\[\(]|$)`)
	reTrailingNum    = regexp.MustCompile(`(\d{1,4})$`)
)

// IsVideoFileName reports whether name has a supported video extension.
func IsVideoFileName(name string) bool {
	return videoExtensions[strings.ToLower(filepath.Ext(strings.TrimSpace(name)))]
}

// ParseSeasonEpisode extracts (season, episode/page) from fileName.
func ParseSeasonEpisode(fileName string, mediaType model.MediaType) (int, int) {
	ext := filepath.Ext(fileName)
	base := strings.TrimSuffix(fileName, ext)

	if mediaType != model.MediaTypeGallery {
		if m := reSeasonEpisode.FindStringSubmatch(base); len(m) >= 3 {
			s, errS := strconv.Atoi(m[1])
			e, errE := strconv.Atoi(m[2])
			if errS == nil && errE == nil && s >= 0 && e > 0 {
				return s, e
			}
		}
		if m := reXSeasonEpisode.FindStringSubmatch(base); len(m) >= 3 {
			s, errS := strconv.Atoi(m[1])
			e, errE := strconv.Atoi(m[2])
			if errS == nil && errE == nil && s >= 0 && e > 0 {
				return s, e
			}
		}
	}

	patterns := []*regexp.Regexp{reExplicitEp, reDashNumber}
	if mediaType == model.MediaTypeGallery {
		patterns = append(patterns, reTrailingNum)
	}
	for _, re := range patterns {
		if m := re.FindStringSubmatch(base); len(m) >= 2 {
			if n, err := strconv.Atoi(m[1]); err == nil && n > 0 {
				return 0, n
			}
		}
	}
	return 0, 0
}

// ParseSortIndex heuristically extracts a positive episode/page index from fileName, or returns 0.
func ParseSortIndex(fileName string, mediaType model.MediaType) int {
	_, ep := ParseSeasonEpisode(fileName, mediaType)
	return ep
}

func findVideoThumbnail(videoFullPath string, dirEntriesCache map[string]map[string]string) string {
	dir := filepath.Dir(videoFullPath)
	lowerFiles, ok := dirEntriesCache[dir]
	if !ok {
		lowerFiles = make(map[string]string)
		if entries, err := os.ReadDir(dir); err == nil {
			for _, entry := range entries {
				if entry.IsDir() {
					continue
				}
				lowerFiles[strings.ToLower(entry.Name())] = filepath.Join(dir, entry.Name())
			}
		}
		dirEntriesCache[dir] = lowerFiles
	}

	stem := strings.TrimSuffix(filepath.Base(videoFullPath), filepath.Ext(videoFullPath))
	lowerStem := strings.ToLower(stem)
	prefixes := []string{lowerStem + "-thumb", lowerStem}
	exts := []string{".jpg", ".jpeg", ".png", ".webp"}
	for _, pref := range prefixes {
		for _, ext := range exts {
			if full, exists := lowerFiles[pref+ext]; exists {
				return full
			}
		}
	}
	return ""
}

// ScanFolderMediaFiles discovers video or image files inside folderPath (or a single movie file) and sorts them deterministically.
func ScanFolderMediaFiles(mediaType model.MediaType, folderPath string) ([]model.MediaFile, error) {
	info, err := os.Stat(folderPath)
	if err != nil {
		return nil, err
	}

	absRoot, err := filepath.Abs(folderPath)
	if err != nil {
		absRoot = folderPath
	}

	thumbCache := make(map[string]map[string]string)
	if !info.IsDir() {
		if mediaType == model.MediaTypeMovie && IsVideoFileName(info.Name()) {
			return []model.MediaFile{{
				FileKind:      "video",
				FileName:      info.Name(),
				RelativePath:  "",
				FilePath:      absRoot,
				SeasonNumber:  0,
				SortIndex:     1,
				FileSize:      info.Size(),
				ThumbnailPath: findVideoThumbnail(absRoot, thumbCache),
			}}, nil
		}
		return nil, os.ErrInvalid
	}

	fileKind := "video"
	extMap := videoExtensions
	if mediaType == model.MediaTypeGallery {
		fileKind = "image"
		extMap = imageExtensions
	}

	var files []model.MediaFile
	walkErr := filepath.WalkDir(absRoot, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		name := d.Name()
		if path != absRoot && strings.HasPrefix(name, ".") {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}

		rel, relErr := filepath.Rel(absRoot, path)
		if relErr != nil {
			return nil
		}
		slashRel := filepath.ToSlash(rel)

		if d.IsDir() {
			if path != absRoot && strings.Count(slashRel, "/") >= maxFileScanDepth {
				return filepath.SkipDir
			}
			return nil
		}

		var (
			entryKind string
			seasonNum int
			sortIdx   int
			thumbPath string
		)
		if mediaType == model.MediaTypeGame {
			gk, ok := provider.ClassifyGameFile(name)
			if !ok {
				return nil
			}
			entryKind = gk
		} else {
			ext := strings.ToLower(filepath.Ext(name))
			if !extMap[ext] {
				return nil
			}
			entryKind = fileKind
			seasonNum, sortIdx = ParseSeasonEpisode(name, mediaType)
			if entryKind == "video" {
				thumbPath = findVideoThumbnail(path, thumbCache)
			}
		}

		var size int64
		if fi, statErr := d.Info(); statErr == nil {
			size = fi.Size()
		}

		files = append(files, model.MediaFile{
			FileKind:      entryKind,
			FileName:      name,
			RelativePath:  slashRel,
			FilePath:      path,
			SeasonNumber:  seasonNum,
			SortIndex:     sortIdx,
			FileSize:      size,
			ThumbnailPath: thumbPath,
		})
		return nil
	})
	if walkErr != nil {
		return nil, walkErr
	}

	if mediaType == model.MediaTypeGame {
		sort.Slice(files, func(i, j int) bool {
			pi, pj := gameFilePriority(files[i]), gameFilePriority(files[j])
			if pi != pj {
				return pi < pj
			}
			di := strings.Count(files[i].RelativePath, "/")
			dj := strings.Count(files[j].RelativePath, "/")
			if di != dj {
				return di < dj
			}
			return provider.CompareNatural(files[i].RelativePath, files[j].RelativePath)
		})
		return files, nil
	}

	sort.Slice(files, func(i, j int) bool {
		fi, fj := files[i], files[j]
		fiNumbered := fi.SeasonNumber > 0 || fi.SortIndex > 0
		fjNumbered := fj.SeasonNumber > 0 || fj.SortIndex > 0
		if fiNumbered != fjNumbered {
			return fiNumbered
		}
		if fi.SeasonNumber != fj.SeasonNumber {
			return fi.SeasonNumber < fj.SeasonNumber
		}
		if fi.SortIndex != fj.SortIndex {
			return fi.SortIndex < fj.SortIndex
		}
		return provider.CompareNatural(fi.RelativePath, fj.RelativePath)
	})

	return files, nil
}

func gameFilePriority(f model.MediaFile) int {
	switch f.FileKind {
	case "executable":
		if provider.IsNoisyGameHelperExe(strings.ToLower(f.FileName)) {
			return 3
		}
		return 0
	case "installer":
		return 1
	case "archive":
		return 2
	default:
		return 4
	}
}
