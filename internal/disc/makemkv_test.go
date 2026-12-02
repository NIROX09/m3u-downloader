package disc

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

const makeMKVInfoFixture = `TCOUNT:1
CINFO:1,6206,"DVD"
CINFO:2,0,"TEST_DISC"
TINFO:0,9,0,"1:20:00"
TINFO:0,11,0,"4800000000"
TINFO:0,27,0,"Feature_t00.mkv"
TINFO:0,49,0,"Feature"
SINFO:0,1,4,0,"English"
SINFO:0,2,4,0,"German"
`

const makeMKVSelectiveInfoFixture = `TCOUNT:2
CINFO:1,6206,"DVD"
CINFO:2,0,"TEST_DISC"
TINFO:0,9,0,"0:10:00"
TINFO:0,11,0,"100"
TINFO:0,27,0,"Feature_t00.mkv"
TINFO:0,49,0,"Feature"
TINFO:1,9,0,"0:02:00"
TINFO:1,11,0,"20"
TINFO:1,27,0,"Extra_t01.mkv"
TINFO:1,49,0,"Extra"
`

func TestParseMakeMKVInfo(t *testing.T) {
	result, err := parseMakeMKVInfo([]byte(makeMKVInfoFixture))
	if err != nil {
		t.Fatal(err)
	}
	if result.MediaType != "dvd" || result.VolumeName != "TEST_DISC" || len(result.Titles) != 1 {
		t.Fatalf("parsed MakeMKV result = %+v", result)
	}
	title := result.Titles[0]
	if title.ID != "0" || title.Name != "Feature" || title.StagedFile != "Feature_t00.mkv" ||
		title.DurationSec != 4800 || title.SizeBytes != 4800000000 {
		t.Fatalf("parsed title = %+v", title)
	}
}

func TestParseMakeMKVInfoRejectsMissingOutputMetadata(t *testing.T) {
	_, err := parseMakeMKVInfo([]byte(`TCOUNT:1
TINFO:0,11,0,"100"
`))
	if err == nil {
		t.Fatal("expected incomplete title metadata to fail")
	}
}

func TestMakeMKVProgressWriterTracksRobotTotalProgress(t *testing.T) {
	writer := &makeMKVProgressWriter{output: &boundedBuffer{limit: 1024}}
	if _, err := writer.Write([]byte("MSG:1,0,1,message\nPRGV:20,40")); err != nil {
		t.Fatal(err)
	}
	if _, err := writer.Write([]byte(",100\r\n")); err != nil {
		t.Fatal(err)
	}
	if got := writer.BytesRead(10000); got != 4000 {
		t.Fatalf("progress bytes = %d, want 4000", got)
	}
	if _, err := writer.Write([]byte("PRGV:100,100,100\n")); err != nil {
		t.Fatal(err)
	}
	if got := writer.BytesRead(10000); got != 10000 {
		t.Fatalf("completed progress bytes = %d, want 10000", got)
	}
}

func TestStagedMkvProgressBytesUsesWrittenFilesAndCapsEstimates(t *testing.T) {
	dir := t.TempDir()
	for name, data := range map[string][]byte{
		"first_t00.mkv":  []byte("first"),
		"second_t01.mkv": []byte("second"),
		"poster.jpg":     []byte("ignored"),
	} {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	got, err := stagedMkvProgressBytes(dir, []Title{
		{StagedFile: "first_t00.mkv", SizeBytes: 3},
		{StagedFile: "second_t01.mkv", SizeBytes: 20},
		{StagedFile: "missing_t02.mkv", SizeBytes: 30},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got != 9 {
		t.Fatalf("staged progress bytes = %d, want 9", got)
	}
}

func TestMakeMKVSourceUsesOnlyConfiguredDrive(t *testing.T) {
	reader := &MakeMKVReader{Drive: "E:"}
	source, err := reader.sourceForDrive(Drive{ID: "E:", MediaPresent: true})
	if err != nil {
		t.Fatal(err)
	}
	if source != "dev:E:" {
		t.Fatalf("source = %q", source)
	}
	if _, err := reader.sourceForDrive(Drive{ID: "D:", MediaPresent: true}); err == nil {
		t.Fatal("expected a drive mismatch to fail")
	}
	if _, err := reader.sourceForDrive(Drive{ID: "E:"}); err == nil {
		t.Fatal("expected an empty drive to fail")
	}
}

func TestMakeMKVReadKeepsCompleteOutputWithoutLanguageFiltering(t *testing.T) {
	dir := t.TempDir()
	mkvCalled := false
	reader := &MakeMKVReader{
		Executable: `C:\MakeMKV\makemkvcon64.exe`,
		Drive:      "E:",
		runCommand: func(_ context.Context, _ string, args ...string) ([]byte, error) {
			if len(args) > 1 && args[1] == "mkv" {
				mkvCalled = true
				if err := os.WriteFile(filepath.Join(args[4], "Feature_t00.mkv"), []byte("synthetic"), 0o600); err != nil {
					return nil, err
				}
			}
			return []byte(makeMKVInfoFixture), nil
		},
	}
	drive := Drive{ID: "E:", MediaPresent: true}
	if _, err := reader.Inspect(context.Background(), drive); err != nil {
		t.Fatal(err)
	}
	result, err := reader.Read(context.Background(), drive, dir, nil)
	if err != nil {
		t.Fatalf("Read error = %v", err)
	}
	if !mkvCalled || len(result.Titles) != 1 {
		t.Fatalf("MakeMKV output was not retained: called=%t titles=%+v", mkvCalled, result.Titles)
	}
	if data, err := os.ReadFile(filepath.Join(dir, "Feature_t00.mkv")); err != nil || string(data) != "synthetic" {
		t.Fatalf("staged output = %q, err=%v", data, err)
	}
}

func TestMakeMKVReadSelectedExtractsOnlyChosenTitle(t *testing.T) {
	dir := t.TempDir()
	var extracted []string
	reader := &MakeMKVReader{
		Executable: `C:\MakeMKV\makemkvcon64.exe`,
		Drive:      "E:",
		runCommand: func(_ context.Context, _ string, args ...string) ([]byte, error) {
			if len(args) > 1 && args[1] == "info" {
				return []byte(makeMKVSelectiveInfoFixture), nil
			}
			if len(args) > 1 && args[1] == "mkv" {
				titleID := args[3]
				extracted = append(extracted, titleID)
				name := map[string]string{"0": "Feature_t00.mkv", "1": "Extra_t01.mkv"}[titleID]
				if err := os.WriteFile(filepath.Join(args[4], name), []byte("synthetic"), 0o600); err != nil {
					return nil, err
				}
			}
			return nil, nil
		},
	}
	drive := Drive{ID: "E:", MediaPresent: true}
	if _, err := reader.Inspect(context.Background(), drive); err != nil {
		t.Fatal(err)
	}
	result, err := reader.ReadSelected(context.Background(), drive, dir, nil, []string{"0"})
	if err != nil {
		t.Fatalf("ReadSelected error = %v", err)
	}
	if len(extracted) != 1 || extracted[0] != "0" {
		t.Fatalf("extracted title IDs = %v, want only title 0", extracted)
	}
	if len(result.Titles) != 1 || result.Titles[0].Name != "Feature" {
		t.Fatalf("selected result titles = %+v", result.Titles)
	}
	if _, err := os.Stat(filepath.Join(dir, "Feature_t00.mkv")); err != nil {
		t.Fatalf("selected title output missing: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "Extra_t01.mkv")); !os.IsNotExist(err) {
		t.Fatalf("unselected title output exists, stat error = %v", err)
	}
}

func TestMakeMKVReadHonorsProgressCancellation(t *testing.T) {
	reader := &MakeMKVReader{
		Executable: `C:\MakeMKV\makemkvcon64.exe`,
		Drive:      "E:",
		runCommand: func(context.Context, string, ...string) ([]byte, error) {
			return []byte(makeMKVInfoFixture), nil
		},
	}
	drive := Drive{ID: "E:", MediaPresent: true}
	if _, err := reader.Inspect(context.Background(), drive); err != nil {
		t.Fatal(err)
	}
	want := errors.New("cancelled by callback")
	_, err := reader.Read(context.Background(), drive, t.TempDir(), func(int64, int64) error {
		return want
	})
	if !errors.Is(err, want) {
		t.Fatalf("Read error = %v, want callback cancellation", err)
	}
}

func TestMakeMKVInstalledDriveInspection(t *testing.T) {
	executable := os.Getenv("MAKEMKV_TEST_EXECUTABLE")
	driveID := os.Getenv("MAKEMKV_TEST_DRIVE")
	if executable == "" || driveID == "" {
		t.Skip("set MAKEMKV_TEST_EXECUTABLE and MAKEMKV_TEST_DRIVE for a hardware metadata check")
	}
	if runtime.GOOS != "windows" {
		t.Skip("installed-drive integration test requires Windows")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	reader := &MakeMKVReader{Executable: executable, Drive: driveID}
	result, err := reader.Inspect(ctx, Drive{ID: driveID, MediaPresent: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Titles) == 0 {
		t.Fatal("MakeMKV returned no titles for the inserted disc")
	}
}
