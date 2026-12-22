package scanner

import (
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"

	"anime-indexer/internal/model"
)

func pathsEqual(a, b string) bool {
	ca := filepath.Clean(a)
	cb := filepath.Clean(b)
	if runtime.GOOS == "windows" {
		return strings.EqualFold(ca, cb)
	}
	return ca == cb
}

func statusPriority(status model.SyncStatus) int {
	switch status {
	case model.StatusNewLocal:
		return 0
	case model.StatusPathChanged:
		return 1
	case model.StatusMissingLocal:
		return 2
	case model.StatusSynced:
		return 3
	default:
		return 4
	}
}

// Compare compares local subdirectories in lib.RootPath against dbItems for that library.
// If lib.RootPath cannot be read, RootDirError is populated and DB items receive StatusUnknown.
func Compare(lib model.Library, dbItems []model.MediaItem, cleanTerm func(string) string, webSearch func(string) string) model.ComparisonReport {
	report := model.ComparisonReport{
		LibraryID:   lib.ID,
		LibraryName: lib.Name,
		RootDir:     lib.RootPath,
		TotalDB:     len(dbItems),
	}

	dbByFolder := make(map[string]model.MediaItem, len(dbItems))
	for _, item := range dbItems {
		dbByFolder[item.FolderName] = item
	}

	entries, err := os.ReadDir(lib.RootPath)
	if err != nil {
		report.RootDirError = err.Error()
		for i := range dbItems {
			itemCopy := dbItems[i]
			report.Items = append(report.Items, model.ComparisonItem{
				FolderName: itemCopy.FolderName,
				Status:     model.StatusUnknown,
				Item:       &itemCopy,
			})
		}
		sortComparisonItems(report.Items)
		return report
	}

	seenLocal := make(map[string]bool)
	for _, entry := range entries {
		name := entry.Name()
		if strings.HasPrefix(name, ".") {
			continue
		}
		if !entry.IsDir() {
			if lib.MediaType != model.MediaTypeMovie || !IsVideoFileName(name) {
				continue
			}
		}
		folderName := name
		seenLocal[folderName] = true

		localPath := filepath.Join(lib.RootPath, folderName)
		if absPath, absErr := filepath.Abs(localPath); absErr == nil {
			localPath = absPath
		}

		if dbEntry, ok := dbByFolder[folderName]; ok {
			itemCopy := dbEntry
			status := model.StatusSynced
			if !pathsEqual(dbEntry.FolderPath, localPath) {
				status = model.StatusPathChanged
				report.PathChangedCount++
			} else {
				report.SyncedCount++
			}
			report.Items = append(report.Items, model.ComparisonItem{
				FolderName: folderName,
				LocalPath:  localPath,
				Status:     status,
				Item:       &itemCopy,
			})
		} else {
			searchTerm := folderName
			if cleanTerm != nil {
				searchTerm = cleanTerm(folderName)
			}
			webURL := ""
			if webSearch != nil {
				webURL = webSearch(searchTerm)
			}
			report.NewLocalCount++
			report.Items = append(report.Items, model.ComparisonItem{
				FolderName:   folderName,
				LocalPath:    localPath,
				Status:       model.StatusNewLocal,
				SearchTerm:   searchTerm,
				WebSearchURL: webURL,
			})
		}
	}

	for i := range dbItems {
		if !seenLocal[dbItems[i].FolderName] {
			itemCopy := dbItems[i]
			report.MissingLocalCount++
			report.Items = append(report.Items, model.ComparisonItem{
				FolderName: itemCopy.FolderName,
				Status:     model.StatusMissingLocal,
				Item:       &itemCopy,
			})
		}
	}

	sortComparisonItems(report.Items)
	return report
}

func sortComparisonItems(items []model.ComparisonItem) {
	sort.Slice(items, func(i, j int) bool {
		pi, pj := statusPriority(items[i].Status), statusPriority(items[j].Status)
		if pi != pj {
			return pi < pj
		}
		return strings.ToLower(items[i].FolderName) < strings.ToLower(items[j].FolderName)
	})
}
