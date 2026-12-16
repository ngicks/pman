package versioninfo

import (
	"runtime/debug"
	"slices"
	"strings"
	"testing"
)

func TestReadVersionInfo_versionPropagates(t *testing.T) {
	info := ReadVersionInfo("v1.2.3-test", "v4.5.6-lib")
	if info.Version != "v1.2.3-test" {
		t.Fatalf("Version = %q, want %q", info.Version, "v1.2.3-test")
	}
	if info.LibVersion != "v4.5.6-lib" {
		t.Fatalf("LibVersion = %q, want %q", info.LibVersion, "v4.5.6-lib")
	}
	bi, _ := debug.ReadBuildInfo()

	t.Logf("%#v", bi)

	t.Logf("%#v", info)
}

func TestReadVersionInfo_goVersionPopulated(t *testing.T) {
	info := ReadVersionInfo("v0.0.0", "v0.0.0")
	if info.GoVersion == "" {
		t.Fatal("GoVersion is empty; debug.ReadBuildInfo should populate it under `go test`")
	}
}

func TestReadVersionInfo_buildSettings(t *testing.T) {
	info := ReadVersionInfo("v0.0.0", "v0.0.0")
	// `go test` records at least -compiler and GOOS / GOARCH.
	if len(info.BuildSettings) == 0 {
		t.Fatal("BuildSettings is empty")
	}
	keys := make([]string, 0, len(info.BuildSettings))
	for _, s := range info.BuildSettings {
		if strings.HasPrefix(s.Key, "vcs") {
			t.Errorf("BuildSettings holds the vcs setting %q", s.Key)
		}
		keys = append(keys, s.Key)
	}
	if !slices.IsSorted(keys) {
		t.Errorf("BuildSettings keys are not sorted: %v", keys)
	}
}
