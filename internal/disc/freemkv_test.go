package disc

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestFreeMKVSourceArgumentAllowsOnlySupportedLocalFiles(t *testing.T) {
	for extension, scheme := range map[string]string{
		".m2ts": "m2ts",
		".mkv":  "mkv",
		".mp4":  "mp4",
		".mpg":  "mpg",
		".mpeg": "mpg",
	} {
		t.Run(extension, func(t *testing.T) {
			source := filepath.Join(t.TempDir(), "test file"+extension)
			if err := os.WriteFile(source, []byte("media"), 0o600); err != nil {
				t.Fatal(err)
			}
			got, err := freeMKVSourceArgument(source)
			if err != nil {
				t.Fatal(err)
			}
			want := scheme + "://" + filepath.Clean(source)
			if got != want {
				t.Fatalf("source argument = %q, want %q", got, want)
			}
		})
	}
}

func TestFreeMKVRejectsDiscImagesAndNonFiles(t *testing.T) {
	for _, extension := range []string{".iso", ".vob", ".img"} {
		source := filepath.Join(t.TempDir(), "source"+extension)
		if err := os.WriteFile(source, []byte("media"), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := freeMKVSourceArgument(source); err == nil {
			t.Errorf("FreeMKV accepted forbidden file type %q", extension)
		}
	}

	if _, err := freeMKVSourceArgument(t.TempDir()); err == nil {
		t.Fatal("FreeMKV accepted a directory source")
	}
	if _, err := freeMKVSourceArgument("relative.m2ts"); err == nil {
		t.Fatal("FreeMKV accepted a relative source path")
	}
}

func TestFreeMKVRequiresSourceInsideStagingDirectory(t *testing.T) {
	root := t.TempDir()
	source := filepath.Join(root, "title.m2ts")
	if err := os.WriteFile(source, []byte("media"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := freeMKVStagedSourceArgument(root, "E:", source); err != nil {
		t.Fatalf("staged source rejected: %v", err)
	}

	outside := filepath.Join(t.TempDir(), "title.m2ts")
	if err := os.WriteFile(outside, []byte("media"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := freeMKVStagedSourceArgument(root, "E:", outside); err == nil {
		t.Fatal("FreeMKV accepted a source outside the configured staging directory")
	}
	if _, err := freeMKVStagedSourceArgument(root, "", source); err == nil {
		t.Fatal("FreeMKV accepted a source without an excluded optical drive")
	}
}

func TestFreeMKVRejectsConfiguredOpticalDriveVolume(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("drive-volume exclusion is Windows-specific")
	}
	root := t.TempDir()
	source := filepath.Join(root, "title.m2ts")
	if err := os.WriteFile(source, []byte("media"), 0o600); err != nil {
		t.Fatal(err)
	}
	drive := filepath.VolumeName(source)
	if drive == "" {
		t.Fatal("temporary path has no volume")
	}
	if _, err := freeMKVStagedSourceArgument(root, drive, source); err == nil {
		t.Fatal("FreeMKV accepted a source on the configured optical-drive volume")
	}
}

func TestFreeMKVDestinationIsLocalAndDoesNotExist(t *testing.T) {
	source := filepath.Join(t.TempDir(), "source.m2ts")
	if err := os.WriteFile(source, []byte("media"), 0o600); err != nil {
		t.Fatal(err)
	}
	destination := filepath.Join(t.TempDir(), "output file.mkv.part")
	got, err := freeMKVDestinationArgument(source, destination)
	if err != nil {
		t.Fatal(err)
	}
	if want := "mkv://" + filepath.Clean(destination); got != want {
		t.Fatalf("destination argument = %q, want %q", got, want)
	}

	if _, err := freeMKVDestinationArgument(source, source); err == nil {
		t.Fatal("FreeMKV accepted the source as its destination")
	}
}

func TestCappedOutputKeepsDiagnosticsBounded(t *testing.T) {
	output := &cappedOutput{limit: 5}
	if n, err := output.Write([]byte("123456789")); err != nil || n != 9 {
		t.Fatalf("Write() = (%d, %v), want (9, nil)", n, err)
	}
	if got := output.String(); got != "12345" {
		t.Fatalf("output = %q, want bounded prefix %q", got, "12345")
	}

	if !strings.HasPrefix(output.String(), "123") {
		t.Fatal("bounded diagnostics did not retain the beginning of the tool output")
	}
}

func TestFreeMKVFileProcessorRemuxesSyntheticStagedFile(t *testing.T) {
	freemkv := os.Getenv("FREEMKV_TEST_EXECUTABLE")
	ffmpeg := os.Getenv("FFMPEG_TEST_EXECUTABLE")
	ffprobe := os.Getenv("FFPROBE_TEST_EXECUTABLE")
	if freemkv == "" || ffmpeg == "" || ffprobe == "" {
		t.Skip("set FreeMKV, FFmpeg, and FFprobe test executable paths to run the integration test")
	}

	stagingDir := filepath.Join(t.TempDir(), "staging")
	if err := os.MkdirAll(stagingDir, 0o700); err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(stagingDir, "synthetic.m2ts")
	generate := exec.Command(ffmpeg,
		"-hide_banner", "-loglevel", "error",
		"-f", "lavfi", "-i", "testsrc2=size=320x180:rate=24:duration=2",
		"-f", "lavfi", "-i", "sine=frequency=1000:duration=2",
		"-c:v", "mpeg2video", "-pix_fmt", "yuv420p",
		"-c:a", "mp2", "-f", "mpegts", source,
	)
	if output, err := generate.CombinedOutput(); err != nil {
		t.Fatalf("generate synthetic media: %v: %s", err, output)
	}

	destination := filepath.Join(stagingDir, "synthetic.mkv.part")
	readerDrive := "optical-drive"
	if runtime.GOOS == "windows" {
		readerDrive = "E:"
	}
	processor := FreeMKVFileProcessor{
		Executable:  freemkv,
		ReaderDrive: readerDrive,
		StagingDir:  stagingDir,
	}
	if err := processor.Process(context.Background(), source, destination); err != nil {
		t.Fatalf("FreeMKV file remux: %v", err)
	}
	if info, err := os.Stat(destination); err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
		t.Fatalf("FreeMKV output is missing or empty: info=%v err=%v", info, err)
	}
	probe := exec.Command(ffprobe,
		"-v", "error",
		"-show_entries", "format=format_name",
		"-of", "default=noprint_wrappers=1:nokey=1",
		destination,
	)
	if output, err := probe.CombinedOutput(); err != nil || !strings.Contains(string(output), "matroska") {
		t.Fatalf("FFprobe did not verify MKV output: %v: %s", err, output)
	}
}
