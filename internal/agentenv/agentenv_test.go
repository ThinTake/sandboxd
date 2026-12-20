package agentenv

import (
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
)

func TestNormalizeBasic(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix-style paths are not absolute on Windows")
	}
	got, err := Normalize([]string{"/home/agent/j2v-v0.1.17-linux-x64", " /opt/bin ", "/home/agent/j2v-v0.1.17-linux-x64/"})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"/home/agent/j2v-v0.1.17-linux-x64", "/opt/bin"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Normalize() = %v, want %v", got, want)
	}
}

func TestNormalizeSplitsAndExpands(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	if runtime.GOOS == "windows" {
		t.Setenv("USERPROFILE", home)
	}
	sep := string(os.PathListSeparator)
	input := []string{"~/bin" + sep + "$HOME/tools"}
	want := []string{
		filepath.Join(home, "bin"),
		filepath.Join(home, "tools"),
	}
	if runtime.GOOS != "windows" {
		input = append(input, "/usr/local/bin,\"/opt/quoted\"")
		want = append(want, "/usr/local/bin", "/opt/quoted")
	}
	got, err := Normalize(input)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Normalize() = %v, want %v", got, want)
	}
}

func TestNormalizeRejectsRelative(t *testing.T) {
	for _, input := range []string{"relative/bin", "./bin", "bin"} {
		if _, err := Normalize([]string{input}); err == nil {
			t.Errorf("Normalize(%q) succeeded, want error", input)
		}
	}
}

func TestNormalizeEmpty(t *testing.T) {
	got, err := Normalize(nil)
	if err != nil {
		t.Fatal(err)
	}
	if got == nil || len(got) != 0 {
		t.Errorf("Normalize(nil) = %#v, want empty non-nil slice", got)
	}
	if _, err := Normalize([]string{"", "  "}); err != nil {
		t.Errorf("Normalize(blanks) error = %v", err)
	}
}

func TestEffectivePathDedupesAndPrepends(t *testing.T) {
	sep := string(os.PathListSeparator)
	base := strings.Join([]string{"/usr/bin", "/opt/bin", "/bin"}, sep)
	got := EffectivePath([]string{"/opt/bin", "/home/agent/bin"}, base)
	want := strings.Join([]string{"/opt/bin", "/home/agent/bin", "/usr/bin", "/bin"}, sep)
	if got != want {
		t.Errorf("EffectivePath() = %q, want %q", got, want)
	}
	if got := EffectivePath(nil, ""); got != "" {
		t.Errorf("EffectivePath(nil, \"\") = %q, want empty", got)
	}
}

func TestStoreEnviron(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix PATH layout")
	}
	store, err := NewStore([]string{"/home/agent/j2v"}, "")
	if err != nil {
		t.Fatal(err)
	}
	sep := string(os.PathListSeparator)
	env := store.Environ([]string{"HOME=/home/agent", "PATH=/usr/bin:/bin", "OTHER=1"})
	wantPATH := "/home/agent/j2v" + sep + "/usr/bin:/bin"
	found := false
	for _, entry := range env {
		if entry == "PATH="+wantPATH {
			found = true
		}
	}
	if !found {
		t.Errorf("Environ() = %v, want PATH=%q", env, wantPATH)
	}

	// Missing PATH gets one created; empty store leaves base untouched.
	env = store.Environ([]string{"A=1"})
	if env[len(env)-1] != "PATH=/home/agent/j2v" {
		t.Errorf("Environ(no PATH) = %v", env)
	}
	empty, _ := NewStore(nil, "")
	base := []string{"PATH=/usr/bin"}
	if got := empty.Environ(base); !reflect.DeepEqual(got, base) {
		t.Errorf("empty store Environ() = %v, want unchanged %v", got, base)
	}
	var nilStore *Store
	if got := nilStore.Environ(base); !reflect.DeepEqual(got, base) {
		t.Errorf("nil store Environ() = %v, want unchanged %v", got, base)
	}
	if got := nilStore.Dirs(); len(got) != 0 {
		t.Errorf("nil store Dirs() = %v, want empty", got)
	}
}

func TestSanitizeEnvironStripsAPIKeys(t *testing.T) {
	base := []string{
		"HOME=/home/agent",
		"SANDBOX_API_KEY=secret-1",
		"sandbox_api_key=secret-lower",
		"SANDBOX_AUTH_API_KEYS=secret-2",
		"SANDBOX_AUTH_OIDC_CLIENT_SECRET=secret-3",
		"PATH=/usr/bin",
	}
	want := []string{"HOME=/home/agent", "PATH=/usr/bin"}

	if got := SanitizeEnviron(base); !reflect.DeepEqual(got, want) {
		t.Errorf("SanitizeEnviron() = %v, want %v", got, want)
	}
	var nilStore *Store
	if got := nilStore.Environ(base); !reflect.DeepEqual(got, want) {
		t.Errorf("nilStore.Environ() = %v, want %v", got, want)
	}
}

func TestStoreSetPersistsAndReloads(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sub", "agent-path.json")
	dirA := filepath.Join(t.TempDir(), "a")
	if runtime.GOOS == "windows" {
		// TempDir paths are absolute there too.
	}
	store, err := NewStore(nil, path)
	if err != nil {
		t.Fatal(err)
	}
	if store.PersistPath() != path {
		t.Errorf("PersistPath() = %q, want %q", store.PersistPath(), path)
	}
	saved, err := store.Set([]string{dirA})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(saved, []string{dirA}) {
		t.Errorf("Set() = %v, want [%s]", saved, dirA)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("persisted file missing: %v", err)
	}

	// A fresh store over the same file loads the persisted dirs, not the
	// configured initial ones.
	other := filepath.Join(t.TempDir(), "other")
	reloaded, err := NewStore([]string{other}, path)
	if err != nil {
		t.Fatal(err)
	}
	if got := reloaded.Dirs(); !reflect.DeepEqual(got, []string{dirA}) {
		t.Errorf("reloaded Dirs() = %v, want [%s]", got, dirA)
	}

	// Invalid input leaves the in-memory value unchanged.
	if _, err := store.Set([]string{"relative"}); err == nil {
		t.Fatal("Set(relative) succeeded, want error")
	}
	if got := store.Dirs(); !reflect.DeepEqual(got, []string{dirA}) {
		t.Errorf("Dirs() after failed Set = %v, want [%s]", got, dirA)
	}
}

func TestNewStoreCorruptPersistFileFallsBack(t *testing.T) {
	path := filepath.Join(t.TempDir(), "agent-path.json")
	if err := os.WriteFile(path, []byte("not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	initial := "/home/agent/bin"
	if runtime.GOOS == "windows" {
		initial = filepath.Join(t.TempDir(), "bin")
	}
	store, err := NewStore([]string{initial}, path)
	if err != nil {
		t.Fatal(err)
	}
	if got := store.Dirs(); !reflect.DeepEqual(got, []string{initial}) {
		t.Errorf("Dirs() = %v, want fallback [%s]", got, initial)
	}
}

func TestLookupFindsInExtraDir(t *testing.T) {
	dir := t.TempDir()
	name := "sandboxd-agentenv-test-binary"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	path := filepath.Join(dir, name)
	mode := os.FileMode(0o644)
	if runtime.GOOS != "windows" {
		mode = 0o755
	}
	if err := os.WriteFile(path, []byte("x"), mode); err != nil {
		t.Fatal(err)
	}
	bare := strings.TrimSuffix(name, ".exe")
	got, err := Lookup(bare, []string{dir})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.EqualFold(got, path) {
		t.Errorf("Lookup() = %q, want %q", got, path)
	}
	if _, err := Lookup("sandboxd-agentenv-no-such-binary-xyz", []string{dir}); err == nil {
		t.Error("Lookup(missing) succeeded, want error")
	}
}
