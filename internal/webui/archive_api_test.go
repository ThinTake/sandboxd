package webui

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type archiveTestResponse struct {
	Path string `json:"path"`
}

func TestFileCompressAndExtractRoundTrip(t *testing.T) {
	env := newTestEnv(t, 1, false)
	writeWorkspaceFile(t, filepath.Join(env.workspace, "folder", "sub.txt"), "sub content\n")
	writeWorkspaceFile(t, filepath.Join(env.workspace, "folder", "nested", "deep.txt"), "deep\n")
	if err := os.MkdirAll(filepath.Join(env.workspace, "folder", "empty"), 0o755); err != nil {
		t.Fatal(err)
	}

	resp := env.requestJSON(t, http.MethodPost, "/api/v1/files/compress", map[string]string{"path": "folder"})
	if resp.StatusCode != http.StatusCreated {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("compress status = %d: %s", resp.StatusCode, body)
	}
	created := decodeResponse[archiveTestResponse](t, resp)
	if filepath.Base(created.Path) != "folder.zip" {
		t.Fatalf("compressed path = %q, want folder.zip", created.Path)
	}

	zr, err := zip.OpenReader(created.Path)
	if err != nil {
		t.Fatalf("open compressed zip: %v", err)
	}
	names := make(map[string]bool)
	for _, f := range zr.File {
		names[f.Name] = true
	}
	if err := zr.Close(); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"folder/", "folder/sub.txt", "folder/nested/deep.txt", "folder/empty/"} {
		if !names[want] {
			t.Fatalf("zip entries = %v, missing %q", names, want)
		}
	}

	// A second compress picks a unique name instead of overwriting.
	resp = env.requestJSON(t, http.MethodPost, "/api/v1/files/compress", map[string]string{"path": "folder"})
	if resp.StatusCode != http.StatusCreated {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("second compress status = %d: %s", resp.StatusCode, body)
	}
	second := decodeResponse[archiveTestResponse](t, resp)
	if filepath.Base(second.Path) != "folder (2).zip" {
		t.Fatalf("second compressed path = %q, want folder (2).zip", second.Path)
	}

	// Because "folder" still exists, extraction goes into "folder (2)".
	resp = env.requestJSON(t, http.MethodPost, "/api/v1/files/extract", map[string]string{"path": "folder.zip"})
	if resp.StatusCode != http.StatusCreated {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("extract status = %d: %s", resp.StatusCode, body)
	}
	extracted := decodeResponse[archiveTestResponse](t, resp)
	if filepath.Base(extracted.Path) != "folder (2)" {
		t.Fatalf("extracted path = %q, want folder (2)", extracted.Path)
	}
	for rel, want := range map[string]string{
		filepath.Join("folder", "sub.txt"):            "sub content\n",
		filepath.Join("folder", "nested", "deep.txt"): "deep\n",
	} {
		data, err := os.ReadFile(filepath.Join(extracted.Path, rel))
		if err != nil {
			t.Fatalf("read extracted %s: %v", rel, err)
		}
		if string(data) != want {
			t.Fatalf("extracted %s = %q, want %q", rel, data, want)
		}
	}
	if info, err := os.Stat(filepath.Join(extracted.Path, "folder", "empty")); err != nil || !info.IsDir() {
		t.Fatalf("extracted empty directory missing: info=%v err=%v", info, err)
	}

	// Compressing a single file names the archive after the file.
	writeWorkspaceFile(t, filepath.Join(env.workspace, "notes.txt"), "hello zip\n")
	resp = env.requestJSON(t, http.MethodPost, "/api/v1/files/compress", map[string]string{"path": "notes.txt"})
	if resp.StatusCode != http.StatusCreated {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("compress file status = %d: %s", resp.StatusCode, body)
	}
	fileArchive := decodeResponse[archiveTestResponse](t, resp)
	if filepath.Base(fileArchive.Path) != "notes.txt.zip" {
		t.Fatalf("file archive = %q, want notes.txt.zip", fileArchive.Path)
	}
}

func TestFileExtractTarGz(t *testing.T) {
	env := newTestEnv(t, 1, false)
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	if err := tw.WriteHeader(&tar.Header{Name: "inner/", Typeflag: tar.TypeDir, Mode: 0o755}); err != nil {
		t.Fatal(err)
	}
	content := "tar hello\n"
	if err := tw.WriteHeader(&tar.Header{Name: "inner/hello.txt", Typeflag: tar.TypeReg, Mode: 0o640, Size: int64(len(content))}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write([]byte(content)); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	archivePath := filepath.Join(env.workspace, "bundle.tar.gz")
	if err := os.WriteFile(archivePath, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}

	resp := env.requestJSON(t, http.MethodPost, "/api/v1/files/extract", map[string]string{"path": "bundle.tar.gz"})
	if resp.StatusCode != http.StatusCreated {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("extract tar.gz status = %d: %s", resp.StatusCode, body)
	}
	extracted := decodeResponse[archiveTestResponse](t, resp)
	if filepath.Base(extracted.Path) != "bundle" {
		t.Fatalf("extracted dir = %q, want bundle", extracted.Path)
	}
	data, err := os.ReadFile(filepath.Join(extracted.Path, "inner", "hello.txt"))
	if err != nil {
		t.Fatalf("read extracted tar file: %v", err)
	}
	if string(data) != content {
		t.Fatalf("extracted content = %q, want %q", data, content)
	}
}

func TestFileExtractRejectsTraversalAndInvalidArchives(t *testing.T) {
	env := newTestEnv(t, 1, false)

	// A zip that tries to write outside its extraction directory.
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	safe, err := zw.Create("safe.txt")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := safe.Write([]byte("safe")); err != nil {
		t.Fatal(err)
	}
	evil, err := zw.Create("../escaped.txt")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := evil.Write([]byte("evil")); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(env.workspace, "evil.zip"), buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}

	resp := env.requestJSON(t, http.MethodPost, "/api/v1/files/extract", map[string]string{"path": "evil.zip"})
	if resp.StatusCode != http.StatusBadRequest {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("traversal extract status = %d: %s", resp.StatusCode, body)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(env.workspace), "escaped.txt")); !os.IsNotExist(err) {
		t.Fatalf("traversal wrote outside workspace: %v", err)
	}
	entries, err := os.ReadDir(env.workspace)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".sandboxd-extract-") || entry.Name() == "evil" {
			t.Fatalf("failed extraction left %q behind", entry.Name())
		}
	}

	// Symlink entries are skipped rather than recreated.
	var symBuf bytes.Buffer
	zw = zip.NewWriter(&symBuf)
	link := &zip.FileHeader{Name: "link"}
	link.SetMode(os.ModeSymlink | 0o777)
	w, err := zw.CreateHeader(link)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write([]byte("../../outside")); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(env.workspace, "link.zip"), symBuf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	resp = env.requestJSON(t, http.MethodPost, "/api/v1/files/extract", map[string]string{"path": "link.zip"})
	if resp.StatusCode != http.StatusCreated {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("symlink zip extract status = %d: %s", resp.StatusCode, body)
	}
	linkExtracted := decodeResponse[archiveTestResponse](t, resp)
	if _, err := os.Lstat(filepath.Join(linkExtracted.Path, "link")); !os.IsNotExist(err) {
		t.Fatalf("symlink entry was extracted: %v", err)
	}

	writeWorkspaceFile(t, filepath.Join(env.workspace, "broken.zip"), "not a zip")
	resp = env.requestJSON(t, http.MethodPost, "/api/v1/files/extract", map[string]string{"path": "broken.zip"})
	if resp.StatusCode != http.StatusBadRequest {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("broken zip status = %d: %s", resp.StatusCode, body)
	}
	writeWorkspaceFile(t, filepath.Join(env.workspace, "file.rar"), "rar")
	resp = env.requestJSON(t, http.MethodPost, "/api/v1/files/extract", map[string]string{"path": "file.rar"})
	if resp.StatusCode != http.StatusBadRequest {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("unsupported archive status = %d: %s", resp.StatusCode, body)
	}
	writeWorkspaceFile(t, filepath.Join(env.workspace, "plain.txt"), "plain")
	resp = env.requestJSON(t, http.MethodPost, "/api/v1/files/extract", map[string]string{"path": "plain.txt"})
	if resp.StatusCode != http.StatusBadRequest {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("non-archive extract status = %d: %s", resp.StatusCode, body)
	}
	resp = env.requestJSON(t, http.MethodPost, "/api/v1/files/compress", map[string]string{"path": "../outside"})
	if resp.StatusCode != http.StatusBadRequest {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("traversal compress status = %d: %s", resp.StatusCode, body)
	}
	resp = env.requestJSON(t, http.MethodPost, "/api/v1/files/compress", map[string]string{"path": "missing"})
	if resp.StatusCode != http.StatusNotFound {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("missing compress status = %d: %s", resp.StatusCode, body)
	}
}
