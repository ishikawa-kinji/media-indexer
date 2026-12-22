package thumbgen

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

const defaultFFmpegTimeout = 20 * time.Second
const maxConcurrentFFmpeg = 2

// CmdFactory constructs an *exec.Cmd (overrideable in unit tests).
type CmdFactory func(ctx context.Context, bin string, args ...string) *exec.Cmd

// ResolveFFmpegPath locates an ffmpeg binary in priority order:
// explicit configuredPath -> local copy in working dir -> next to executable -> system PATH.
// If configuredPath is non-empty and cannot be resolved, "" is returned so misconfiguration is surfaced.
func ResolveFFmpegPath(configuredPath string) string {
	trimmed := strings.TrimSpace(configuredPath)
	if trimmed != "" {
		if info, err := os.Stat(trimmed); err == nil && !info.IsDir() {
			if abs, absErr := filepath.Abs(trimmed); absErr == nil {
				return abs
			}
			return trimmed
		}
		if resolved, err := exec.LookPath(trimmed); err == nil {
			return resolved
		}
		return ""
	}

	binName := "ffmpeg"
	if runtime.GOOS == "windows" {
		binName = "ffmpeg.exe"
	}

	if wd, err := os.Getwd(); err == nil {
		cand := filepath.Join(wd, binName)
		if info, statErr := os.Stat(cand); statErr == nil && !info.IsDir() {
			return cand
		}
	}

	if exe, err := os.Executable(); err == nil {
		cand := filepath.Join(filepath.Dir(exe), binName)
		if info, statErr := os.Stat(cand); statErr == nil && !info.IsDir() {
			return cand
		}
	}

	if resolved, err := exec.LookPath("ffmpeg"); err == nil {
		return resolved
	}
	return ""
}

type inflightCall struct {
	done chan struct{}
	path string
	err  error
}

// Generator runs bounded, deduplicated ffmpeg frame extractions into JPEG bytes or a local cache directory.
type Generator struct {
	sem        chan struct{}
	timeout    time.Duration
	cmdFactory CmdFactory

	mu       sync.Mutex
	inflight map[string]*inflightCall
}

// NewGenerator constructs a production Generator using exec.CommandContext.
func NewGenerator() *Generator {
	return NewGeneratorWithFactory(exec.CommandContext)
}

// NewGeneratorWithFactory constructs a Generator with a custom CmdFactory (e.g. for tests).
func NewGeneratorWithFactory(factory CmdFactory) *Generator {
	if factory == nil {
		factory = exec.CommandContext
	}
	return &Generator{
		sem:        make(chan struct{}, maxConcurrentFFmpeg),
		timeout:    defaultFFmpegTimeout,
		cmdFactory: factory,
		inflight:   make(map[string]*inflightCall),
	}
}

// CachePathForVideo computes the deterministic local JPEG cache file path for videoPath inside cacheDir.
func CachePathForVideo(cacheDir, videoPath string) string {
	norm := filepath.Clean(strings.TrimSpace(videoPath))
	if abs, err := filepath.Abs(norm); err == nil {
		norm = abs
	}
	if runtime.GOOS == "windows" {
		norm = strings.ToLower(norm)
	}
	sum := sha256.Sum256([]byte(norm))
	return filepath.Join(cacheDir, hex.EncodeToString(sum[:])+".jpg")
}

// LookupCached returns the existing non-empty cached JPEG path for videoPath, or "".
func LookupCached(cacheDir, videoPath string) string {
	if strings.TrimSpace(cacheDir) == "" || strings.TrimSpace(videoPath) == "" {
		return ""
	}
	p := CachePathForVideo(cacheDir, videoPath)
	if info, err := os.Stat(p); err == nil && !info.IsDir() && info.Size() > 0 {
		return p
	}
	return ""
}

// ExtractJPEG extracts a single scaled JPEG frame from videoPath using ffmpegBin.
// It tries fast input-seek at 10s with the thumbnail filter first, falling back to 0s for short clips.
func (g *Generator) ExtractJPEG(ctx context.Context, ffmpegBin, videoPath string) ([]byte, error) {
	if strings.TrimSpace(ffmpegBin) == "" {
		return nil, errors.New("kein ffmpeg-Pfad angegeben")
	}
	info, err := os.Stat(videoPath)
	if err != nil || info.IsDir() {
		return nil, fmt.Errorf("Videodatei '%s' nicht gefunden", videoPath)
	}

	if ctx == nil {
		ctx = context.Background()
	}
	select {
	case g.sem <- struct{}{}:
		defer func() { <-g.sem }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}

	out, errPrimary := g.runOnce(ctx, ffmpegBin, videoPath, "10", "thumbnail=24,scale='min(640,iw)':-2")
	if errPrimary == nil && isValidJPEG(out) {
		return out, nil
	}

	outFB, errFallback := g.runOnce(ctx, ffmpegBin, videoPath, "0", "scale='min(640,iw)':-2")
	if errFallback == nil && isValidJPEG(outFB) {
		return outFB, nil
	}

	if errFallback != nil {
		return nil, errFallback
	}
	if errPrimary != nil {
		return nil, errPrimary
	}
	return nil, errors.New("ffmpeg lieferte keine gültigen JPEG-Daten")
}

// EnsureCachedThumbnail returns a cached thumbnail path for videoPath, generating and writing it atomically if missing.
func (g *Generator) EnsureCachedThumbnail(ctx context.Context, ffmpegBin, cacheDir, videoPath string) (string, error) {
	if strings.TrimSpace(cacheDir) == "" {
		return "", errors.New("Cache-Verzeichnis darf nicht leer sein")
	}
	if cached := LookupCached(cacheDir, videoPath); cached != "" {
		return cached, nil
	}

	cachePath := CachePathForVideo(cacheDir, videoPath)

	g.mu.Lock()
	if call, exists := g.inflight[cachePath]; exists {
		g.mu.Unlock()
		select {
		case <-call.done:
			return call.path, call.err
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
	call := &inflightCall{done: make(chan struct{})}
	g.inflight[cachePath] = call
	g.mu.Unlock()

	path, err := g.buildAndWriteCache(ctx, ffmpegBin, cacheDir, cachePath, videoPath)

	g.mu.Lock()
	call.path = path
	call.err = err
	close(call.done)
	delete(g.inflight, cachePath)
	g.mu.Unlock()

	return path, err
}

func (g *Generator) buildAndWriteCache(ctx context.Context, ffmpegBin, cacheDir, cachePath, videoPath string) (string, error) {
	if cached := LookupCached(cacheDir, videoPath); cached != "" {
		return cached, nil
	}
	data, err := g.ExtractJPEG(ctx, ffmpegBin, videoPath)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(cacheDir, 0o755); err != nil {
		return "", fmt.Errorf("Cache-Verzeichnis konnte nicht erstellt werden: %w", err)
	}
	tmp, err := os.CreateTemp(cacheDir, ".thumb-*.tmp")
	if err != nil {
		return "", fmt.Errorf("temporäre Thumbnail-Datei fehlgeschlagen: %w", err)
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return "", err
	}
	if err := tmp.Close(); err != nil {
		return "", err
	}
	if err := os.Rename(tmpPath, cachePath); err != nil {
		if info, statErr := os.Stat(cachePath); statErr == nil && info.Size() > 0 {
			return cachePath, nil
		}
		return "", fmt.Errorf("Thumbnail konnte nicht gespeichert werden: %w", err)
	}
	cleanup = false
	return cachePath, nil
}

func (g *Generator) runOnce(ctx context.Context, ffmpegBin, videoPath, seekSec, vf string) ([]byte, error) {
	runCtx, cancel := context.WithTimeout(ctx, g.timeout)
	defer cancel()

	args := []string{
		"-hide_banner",
		"-loglevel", "error",
		"-nostdin",
		"-ss", seekSec,
		"-i", videoPath,
		"-vf", vf,
		"-frames:v", "1",
		"-q:v", "4",
		"-f", "image2pipe",
		"-vcodec", "mjpeg",
		"pipe:1",
	}

	cmd := g.cmdFactory(runCtx, ffmpegBin, args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg != "" {
			return nil, fmt.Errorf("ffmpeg fehlgeschlagen (%v): %s", err, msg)
		}
		return nil, fmt.Errorf("ffmpeg fehlgeschlagen: %w", err)
	}
	return stdout.Bytes(), nil
}

func isValidJPEG(data []byte) bool {
	return len(data) >= 3 && data[0] == 0xFF && data[1] == 0xD8
}
