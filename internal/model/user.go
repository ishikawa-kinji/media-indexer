package model

import "strings"

// WatchStatus describes a user's personal progress status for a media item.
type WatchStatus string

const (
	WatchUnwatched   WatchStatus = "unwatched"
	WatchWatching    WatchStatus = "watching"
	WatchCompleted   WatchStatus = "completed"
	WatchPlanToWatch WatchStatus = "plan_to_watch"
	WatchDropped     WatchStatus = "dropped"
)

// ValidWatchStatus reports whether s is one of the supported WatchStatus values.
func ValidWatchStatus(s string) bool {
	switch WatchStatus(s) {
	case WatchUnwatched, WatchWatching, WatchCompleted, WatchPlanToWatch, WatchDropped:
		return true
	default:
		return false
	}
}

// User represents a local or home-network user profile.
type User struct {
	ID          int64
	Username    string
	DisplayName string
	CreatedAt   string
}

// Label returns DisplayName if non-empty, otherwise Username.
func (u User) Label() string {
	if d := strings.TrimSpace(u.DisplayName); d != "" {
		return d
	}
	return u.Username
}

// UserMediaState stores user-specific progress and preferences for a single MediaItem.
type UserMediaState struct {
	UserID        int64
	MediaItemID   int64
	WatchStatus   WatchStatus
	ProgressCount int
	IsFavorite    bool
	Notes         string
	UpdatedAt     string
}
