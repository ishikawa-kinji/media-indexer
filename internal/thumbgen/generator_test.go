package thumbgen

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync/atomic"
	"testing"
)

var fakeJPEG = []byte{0xFF, 0xD8, 0xFF, 0xE0, 0x00, 0x10, 'J', 'F', 'I', 'F', 0xFF, 0xD9}

// TestHelperProcess acts as a fake ffmpeg subprocess when GO_WANT_HELPER_FFMPEG=1.
func TestHelperProcess(t *testing.T) {
	if os.Getenv("GO_WANT_HELPER_FFMPEG") != "1" {
		return
	}
	mode := os.Getenv("FAKE_FFMPEG_MODE")
	args := os.Args
	seekVal := ""
	for i := 0; i+1 < len(args); i++ {
		if args[i] == "-ss" {
			seekVal = args[i+1]
			break
		}
	}
	if mode == "short_clip" && seekVal == "10" {
		// Simulate short clip where seeking to 10s outputs 0 frames.
		os.Exit(0)
	}
	_, _ = os.Stdout.Write(fakeJPEG)
	os.Exit(0)
}

func testCmdFactory(mode string, calls *atomic.Int32) CmdFactory {
	return func(ctx context.Context, _ string, args ...string) *exec.Cmd {
		if calls != nil {
			calls.Add(1)
		}
		cs := append([]string{"-test.run=TestHelperProcess", "--"}, args...)
		cmd := exec.CommandContext(ctx, os.Args[0], cs...)
		cmd.Env = append(os.Environ(), "GO_WANT_HELPER_FFMPEG=1", "FAKE_FFMPEG_MODE="+mode)
		return cmd
	}
}

func TestResolveFFmpegPath(t *testing.T) {
	tmp := t.TempDir()
	binName := "ffmpeg"
	if runtime.GOOS == "windows" {
		binName = "ffmpeg.exe"
	}
	fakeBin := filepath.Join(tmp, binName)
	if err := os.WriteFile(fakeBin, []byte("bin"), 0o755); err != nil {
		t.Fatal(err)
	}

	if got := ResolveFFmpegPath(fakeBin); got != fakeBin {
		t.Fatalf("ResolveFFmpegPath explicit = %q, want %q", got, fakeBin)
	}
	if got := ResolveFFmpegPath(filepath.Join(tmp, "missing-ffmpeg")); got != "" {
		t.Fatalf("expected empty string for missing explicit path, got %q", got)
	}

	oldWD, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(tmp); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(oldWD) })

	if got := ResolveFFmpegPath(""); got != fakeBin {
		t.Fatalf("ResolveFFmpegPath working dir = %q, want %q", got, fakeBin)
	}
}

func TestExtractJPEGPrimaryFallbackAndCacheHit(t *testing.T) {
	tmp := t.TempDir()
	videoPath := filepath.Join(tmp, "clip.mp4")
	if err := os.WriteFile(videoPath, []byte("dummy-video"), 0o644); err != nil {
		t.Fatal(err)
	}
	cacheDir := filepath.Join(tmp, "thumb_cache")

	// Primary -ss 10 succeeds on first call; cache hit avoids second subprocess call.
	var calls atomic.Int32
	gen := NewGeneratorWithFactory(testCmdFactory("normal", &calls))
	p1, err := gen.EnsureCachedThumbnail(context.Background(), "ffmpeg", cacheDir, videoPath)
	if err != nil {
		t.Fatalf("EnsureCachedThumbnail failed: %v", err)
	}
	if calls.Load() != 1 {
		t.Fatalf("expected 1 ffmpeg call, got %d", calls.Load())
	}
	p2, err := gen.EnsureCachedThumbnail(context.Background(), "ffmpeg", cacheDir, videoPath)
	if err != nil || p2 != p1 || calls.Load() != 1 {
		t.Fatalf("expected cache hit with 1 total call: p2=%q calls=%d err=%v", p2, calls.Load(), err)
	}

	// Short clip fallback: -ss 10 returns empty -> automatically retries with -ss 0
	var fbCalls atomic.Int32
	genFB := NewGeneratorWithFactory(testCmdFactory("short_clip", &fbCalls))
	gotBytes, err := genFB.ExtractJPEG(context.Background(), "ffmpeg", videoPath)
	if err != nil || len(gotBytes) != len(fakeJPEG) || fbCalls.Load() != 2 {
		t.Fatalf("expected 2 calls and fallback JPEG: len=%d calls=%d err=%v", len(gotBytes), fbCalls.Load(), err)
	}
}
