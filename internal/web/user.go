package web

import (
	"context"
	"net/http"
	"os"
	"os/user"
	"regexp"
	"strconv"
	"strings"

	"anime-indexer/internal/db"
	"anime-indexer/internal/model"
)

const (
	activeUserCookie   = "ai_user_id"
	activeDeviceCookie = "ai_device_id"
)

var reValidDeviceID = regexp.MustCompile(`^[a-zA-Z0-9._ -]{1,40}$`)

type userContextKey struct{}

// UserResolver resolves the active user profile for an incoming HTTP request.
type UserResolver interface {
	Resolve(r *http.Request) (*model.User, error)
}

func withCurrentUser(ctx context.Context, u *model.User) context.Context {
	return context.WithValue(ctx, userContextKey{}, u)
}

func currentUserFromContext(ctx context.Context) *model.User {
	u, _ := ctx.Value(userContextKey{}).(*model.User)
	return u
}

// DetectOSUsername returns the current OS user's short username (without Windows DOMAIN\ prefix).
func DetectOSUsername() string {
	if u, err := user.Current(); err == nil {
		if name := stripDomainPrefix(u.Username); name != "" {
			return name
		}
	}
	for _, envKey := range []string{"USERNAME", "USER"} {
		if val := stripDomainPrefix(os.Getenv(envKey)); val != "" {
			return val
		}
	}
	return "default"
}

// DetectOSDisplayName returns a friendly display name for the current OS user.
func DetectOSDisplayName() string {
	if u, err := user.Current(); err == nil {
		if name := strings.TrimSpace(u.Name); name != "" {
			return name
		}
	}
	return DetectOSUsername()
}

func stripDomainPrefix(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	if idx := strings.LastIndexAny(trimmed, `\/`); idx >= 0 && idx+1 < len(trimmed) {
		return strings.TrimSpace(trimmed[idx+1:])
	}
	return trimmed
}

// OSUserResolver always resolves the request to the local OS user profile in SQLite.
type OSUserResolver struct {
	getUserRepo func() *db.UserRepository
	username    string
	displayName string
}

// NewOSUserResolver creates an OSUserResolver backed by getUserRepo.
func NewOSUserResolver(getUserRepo func() *db.UserRepository, username, displayName string) *OSUserResolver {
	uname := strings.TrimSpace(username)
	if uname == "" {
		uname = DetectOSUsername()
	}
	dname := strings.TrimSpace(displayName)
	if dname == "" {
		dname = uname
	}
	return &OSUserResolver{
		getUserRepo: getUserRepo,
		username:    uname,
		displayName: dname,
	}
}

// Resolve ensures the OS user exists in SQLite and returns it (or nil, nil if DB is not yet open).
func (r *OSUserResolver) Resolve(req *http.Request) (*model.User, error) {
	userRepo := r.getUserRepo()
	if userRepo == nil {
		return nil, nil
	}
	return userRepo.EnsureUser(req.Context(), r.username, r.displayName)
}

// MultiUserCookieResolver resolves the active user from the ai_user_id cookie, falling back to the OS user.
type MultiUserCookieResolver struct {
	getUserRepo func() *db.UserRepository
	fallback    *OSUserResolver
}

// NewMultiUserCookieResolver creates a cookie-backed resolver with OS-user fallback.
func NewMultiUserCookieResolver(getUserRepo func() *db.UserRepository, fallback *OSUserResolver) *MultiUserCookieResolver {
	return &MultiUserCookieResolver{
		getUserRepo: getUserRepo,
		fallback:    fallback,
	}
}

// Resolve inspects the ai_user_id cookie or falls back to the OS user.
func (r *MultiUserCookieResolver) Resolve(req *http.Request) (*model.User, error) {
	userRepo := r.getUserRepo()
	if userRepo == nil {
		return nil, nil
	}
	if c, err := req.Cookie(activeUserCookie); err == nil {
		if id, parseErr := strconv.ParseInt(strings.TrimSpace(c.Value), 10, 64); parseErr == nil && id > 0 {
			if u, getErr := userRepo.GetByID(req.Context(), id); getErr == nil && u != nil {
				return u, nil
			}
		}
	}
	return r.fallback.Resolve(req)
}

func setActiveUserCookie(w http.ResponseWriter, userID int64) {
	http.SetCookie(w, &http.Cookie{
		Name:     activeUserCookie,
		Value:    strconv.FormatInt(userID, 10),
		Path:     "/",
		MaxAge:   365 * 24 * 3600,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
	})
}

func normalizeDeviceID(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || strings.EqualFold(trimmed, model.DefaultClientDeviceID) || strings.EqualFold(trimmed, "Lokal") {
		return model.DefaultClientDeviceID
	}
	if !reValidDeviceID.MatchString(trimmed) {
		return model.DefaultClientDeviceID
	}
	return trimmed
}

func resolveClientDeviceID(r *http.Request) string {
	if r == nil {
		return model.DefaultClientDeviceID
	}
	c, err := r.Cookie(activeDeviceCookie)
	if err != nil {
		return model.DefaultClientDeviceID
	}
	return normalizeDeviceID(c.Value)
}

func formatDeviceLabel(deviceID string) string {
	norm := normalizeDeviceID(deviceID)
	if norm == model.DefaultClientDeviceID {
		return "Lokal"
	}
	return norm
}

func setClientDeviceCookie(w http.ResponseWriter, deviceID string) {
	norm := normalizeDeviceID(deviceID)
	http.SetCookie(w, &http.Cookie{
		Name:     activeDeviceCookie,
		Value:    norm,
		Path:     "/",
		MaxAge:   365 * 24 * 3600,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
	})
}

func (s *Server) withUserMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		if !strings.HasPrefix(p, "/static/") && !strings.HasPrefix(p, "/covers/") && !strings.Contains(p, "/files/") {
			if s.userResolver != nil {
				if u, err := s.userResolver.Resolve(r); err == nil && u != nil {
					r = r.WithContext(withCurrentUser(r.Context(), u))
				}
			}
		}
		next.ServeHTTP(w, r)
	})
}
