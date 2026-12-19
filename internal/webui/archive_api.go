package webui

import (
	"archive/tar"
	"archive/zip"
	"compress/bzip2"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/ThinTake/sandboxd/internal/tools/files"
)

const (
	maxArchiveEntries      = 100_000
	maxArchiveExtractBytes = 8 << 30
)

var (
	errArchiveInvalid    = errors.New("invalid archive")
	errArchiveUnsafePath = errors.New("archive contains an unsafe path")
	errArchiveTooLarge   = errors.New("archive exceeds extraction limits")
)

type archiveRequest struct {
	Path string `json:"path"`
}

type archiveFormat int

const (
	archiveFormatZip archiveFormat = iota + 1
	archiveFormatTar
	archiveFormatTarGz
	archiveFormatTarBz2
)

func detectArchiveFormat(name string) (archiveFormat, string, bool) {
	lower := strings.ToLower(name)
	for _, candidate := range []struct {
		suffix string
		format archiveFormat
	}{
		{".tar.gz", archiveFormatTarGz},
		{".tar.bz2", archiveFormatTarBz2},
		{".tgz", archiveFormatTarGz},
		{".tbz2", archiveFormatTarBz2},
		{".tar", archiveFormatTar},
		{".zip", archiveFormatZip},
	} {
		if strings.HasSuffix(lower, candidate.suffix) {
			return candidate.format, candidate.suffix, true
		}
	}
	return 0, "", false
}

func (a *API) handleFileCompress(w http.ResponseWriter, r *http.Request) {
	var req archiveRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body: "+err.Error())
		return
	}
	if strings.TrimSpace(req.Path) == "" {
		writeError(w, http.StatusBadRequest, "path is required")
		return
	}
	guard := a.activeGuard()
	source, err := guard.Resolve(req.Path)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if filepath.Dir(source) == source {
		writeError(w, http.StatusBadRequest, "cannot compress the filesystem root")
		return
	}
	// Follow a top-level symlink (PathGuard has already validated its target);
	// nested symlinks are skipped so archiving never leaves the workspace.
	info, err := os.Stat(source)
	if err != nil {
		writeFileError(w, err)
		return
	}
	if !info.IsDir() && !info.Mode().IsRegular() {
		writeError(w, http.StatusBadRequest, "only files and folders can be compressed")
		return
	}
	base := filepath.Base(source)
	parent := filepath.Dir(source)
	dest, err := guard.Resolve(uniqueDestination(parent, base+".zip"))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	tmp, err := os.CreateTemp(parent, ".sandboxd-compress-*.tmp")
	if err != nil {
		writeFileError(w, err)
		return
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)

	zw := zip.NewWriter(tmp)
	err = addZipTree(zw, source, base, info)
	if closeErr := zw.Close(); err == nil {
		err = closeErr
	}
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		writeArchiveError(w, err)
		return
	}
	if err := os.Rename(tmpName, dest); err != nil {
		writeFileError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"path": dest})
}

func addZipTree(zw *zip.Writer, fsPath, archivePath string, info os.FileInfo) error {
	if !info.IsDir() {
		if !info.Mode().IsRegular() {
			return nil
		}
		header, err := zip.FileInfoHeader(info)
		if err != nil {
			return err
		}
		header.Name = filepath.ToSlash(archivePath)
		header.Method = zip.Deflate
		dst, err := zw.CreateHeader(header)
		if err != nil {
			return err
		}
		src, err := os.Open(fsPath)
		if err != nil {
			return err
		}
		defer src.Close()
		_, err = io.Copy(dst, src)
		return err
	}

	header, err := zip.FileInfoHeader(info)
	if err != nil {
		return err
	}
	cleanArchivePath := strings.TrimSuffix(filepath.ToSlash(archivePath), "/")
	header.Name = cleanArchivePath + "/"
	header.Method = zip.Store
	if _, err := zw.CreateHeader(header); err != nil {
		return err
	}
	entries, err := os.ReadDir(fsPath)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if entry.Type()&os.ModeSymlink != 0 {
			continue
		}
		childInfo, err := entry.Info()
		if err != nil {
			return err
		}
		if !childInfo.IsDir() && !childInfo.Mode().IsRegular() {
			continue
		}
		childArchivePath := path.Join(cleanArchivePath, entry.Name())
		if err := addZipTree(zw, filepath.Join(fsPath, entry.Name()), childArchivePath, childInfo); err != nil {
			return err
		}
	}
	return nil
}

func (a *API) handleFileExtract(w http.ResponseWriter, r *http.Request) {
	var req archiveRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body: "+err.Error())
		return
	}
	if strings.TrimSpace(req.Path) == "" {
		writeError(w, http.StatusBadRequest, "path is required")
		return
	}
	guard := a.activeGuard()
	archivePath, err := guard.Resolve(req.Path)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	info, err := os.Stat(archivePath)
	if err != nil {
		writeFileError(w, err)
		return
	}
	if info.IsDir() {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("%q is a directory", archivePath))
		return
	}
	base := filepath.Base(archivePath)
	format, suffix, ok := detectArchiveFormat(base)
	if !ok {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("unsupported archive format %q", base))
		return
	}
	parent := filepath.Dir(archivePath)
	tmpDir, err := os.MkdirTemp(parent, ".sandboxd-extract-*.tmp")
	if err != nil {
		writeFileError(w, err)
		return
	}
	defer os.RemoveAll(tmpDir)

	if err := extractArchive(archivePath, format, tmpDir); err != nil {
		writeArchiveError(w, err)
		return
	}
	stem := base[:len(base)-len(suffix)]
	if stem == "" || stem == "." || stem == ".." {
		stem = "extracted"
	}
	dest, err := finalizeExtractedDir(guard, parent, stem, tmpDir)
	if err != nil {
		writeArchiveError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"path": dest})
}

func extractArchive(archivePath string, format archiveFormat, dest string) error {
	switch format {
	case archiveFormatZip:
		return extractZipArchive(archivePath, dest)
	case archiveFormatTar, archiveFormatTarGz, archiveFormatTarBz2:
		return extractTarArchive(archivePath, format, dest)
	default:
		return fmt.Errorf("%w: unsupported format", errArchiveInvalid)
	}
}

func extractZipArchive(archivePath, dest string) error {
	file, err := os.Open(archivePath)
	if err != nil {
		return err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return err
	}
	zr, err := zip.NewReader(file, info.Size())
	if err != nil {
		return fmt.Errorf("%w: %v", errArchiveInvalid, err)
	}
	budget := &extractBudget{remaining: maxArchiveExtractBytes}
	entries := 0
	for _, f := range zr.File {
		entries++
		if entries > maxArchiveEntries {
			return fmt.Errorf("%w: too many entries", errArchiveTooLarge)
		}
		if f.Mode()&os.ModeSymlink != 0 {
			// Skip links rather than creating filesystem links that could
			// point outside the extraction directory.
			continue
		}
		target, skip, err := archiveTarget(dest, f.Name)
		if err != nil {
			return err
		}
		if skip {
			continue
		}
		if f.FileInfo().IsDir() || strings.HasSuffix(strings.ReplaceAll(f.Name, "\\", "/"), "/") {
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
			continue
		}
		if err := extractZipFile(f, target, budget); err != nil {
			return err
		}
	}
	return nil
}

func extractZipFile(f *zip.File, target string, budget *extractBudget) error {
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return err
	}
	rc, err := f.Open()
	if err != nil {
		return fmt.Errorf("%w: %v", errArchiveInvalid, err)
	}
	defer rc.Close()
	out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(budget.writer(out), rc)
	closeErr := out.Close()
	if copyErr != nil {
		return copyErr
	}
	if closeErr != nil {
		return closeErr
	}
	perm := f.Mode().Perm()
	if perm == 0 {
		perm = 0o644
	}
	return os.Chmod(target, perm)
}

func extractTarArchive(archivePath string, format archiveFormat, dest string) error {
	file, err := os.Open(archivePath)
	if err != nil {
		return err
	}
	defer file.Close()

	var reader io.Reader = file
	switch format {
	case archiveFormatTarGz:
		gz, err := gzip.NewReader(file)
		if err != nil {
			return fmt.Errorf("%w: %v", errArchiveInvalid, err)
		}
		defer gz.Close()
		reader = gz
	case archiveFormatTarBz2:
		reader = bzip2.NewReader(file)
	}

	tr := tar.NewReader(reader)
	budget := &extractBudget{remaining: maxArchiveExtractBytes}
	entries := 0
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("%w: %v", errArchiveInvalid, err)
		}
		entries++
		if entries > maxArchiveEntries {
			return fmt.Errorf("%w: too many entries", errArchiveTooLarge)
		}
		if hdr.Typeflag == tar.TypeSymlink || hdr.Typeflag == tar.TypeLink {
			// Skip links rather than creating filesystem links that could
			// point outside the extraction directory.
			continue
		}
		target, skip, err := archiveTarget(dest, hdr.Name)
		if err != nil {
			return err
		}
		if skip {
			continue
		}
		switch hdr.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
		case tar.TypeReg, tar.TypeRegA:
			if hdr.Size < 0 {
				return fmt.Errorf("%w: negative file size", errArchiveInvalid)
			}
			if hdr.Size > budget.remaining {
				return fmt.Errorf("%w: size limit exceeded", errArchiveTooLarge)
			}
			if err := extractTarFile(tr, hdr, target, budget); err != nil {
				return err
			}
		default:
			// Device nodes, fifos, and other special entries are skipped.
		}
	}
}

func extractTarFile(tr io.Reader, hdr *tar.Header, target string, budget *extractBudget) error {
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return err
	}
	out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(budget.writer(out), tr)
	closeErr := out.Close()
	if copyErr != nil {
		return copyErr
	}
	if closeErr != nil {
		return closeErr
	}
	perm := os.FileMode(hdr.Mode).Perm()
	if perm == 0 {
		perm = 0o644
	}
	return os.Chmod(target, perm)
}

// archiveTarget maps an archive entry name to a path inside dest and rejects
// absolute paths and traversal. A skip result means the entry names the
// extraction root itself (for example ".").
func archiveTarget(dest, name string) (string, bool, error) {
	if name == "" || strings.ContainsRune(name, 0) {
		return "", false, fmt.Errorf("%w: %q", errArchiveUnsafePath, name)
	}
	normalized := strings.ReplaceAll(name, "\\", "/")
	if strings.HasPrefix(normalized, "/") {
		return "", false, fmt.Errorf("%w: %q", errArchiveUnsafePath, name)
	}
	clean := path.Clean(normalized)
	if clean == "." {
		return "", true, nil
	}
	if clean == ".." || strings.HasPrefix(clean, "../") {
		return "", false, fmt.Errorf("%w: %q", errArchiveUnsafePath, name)
	}
	rel := filepath.FromSlash(clean)
	if filepath.IsAbs(rel) || filepath.VolumeName(rel) != "" {
		return "", false, fmt.Errorf("%w: %q", errArchiveUnsafePath, name)
	}
	target := filepath.Join(dest, rel)
	relCheck, err := filepath.Rel(dest, target)
	if err != nil || relCheck == ".." || strings.HasPrefix(relCheck, ".."+string(filepath.Separator)) || filepath.IsAbs(relCheck) {
		return "", false, fmt.Errorf("%w: %q", errArchiveUnsafePath, name)
	}
	return target, false, nil
}

type extractBudget struct {
	remaining int64
}

func (b *extractBudget) writer(w io.Writer) io.Writer {
	return &budgetWriter{w: w, budget: b}
}

type budgetWriter struct {
	w      io.Writer
	budget *extractBudget
}

func (w *budgetWriter) Write(p []byte) (int, error) {
	if int64(len(p)) > w.budget.remaining {
		return 0, fmt.Errorf("%w: size limit exceeded", errArchiveTooLarge)
	}
	n, err := w.w.Write(p)
	w.budget.remaining -= int64(n)
	return n, err
}

func uniqueDestination(dir, name string) string {
	ext := filepath.Ext(name)
	stem := strings.TrimSuffix(name, ext)
	return uniquePath(dir, stem, ext)
}

func uniqueDirDestination(dir, name string) string {
	return uniquePath(dir, name, "")
}

func uniquePath(dir, stem, ext string) string {
	first := filepath.Join(dir, stem+ext)
	if _, err := os.Lstat(first); errors.Is(err, os.ErrNotExist) {
		return first
	}
	for i := 2; i <= 10_000; i++ {
		candidate := filepath.Join(dir, fmt.Sprintf("%s (%d)%s", stem, i, ext))
		if _, err := os.Lstat(candidate); errors.Is(err, os.ErrNotExist) {
			return candidate
		}
	}
	return filepath.Join(dir, fmt.Sprintf("%s (%d)%s", stem, os.Getpid(), ext))
}

func finalizeExtractedDir(guard *files.PathGuard, parent, stem, tmpDir string) (string, error) {
	for i := 0; i < 100; i++ {
		dest := uniqueDirDestination(parent, stem)
		resolved, err := guard.Resolve(dest)
		if err != nil {
			return "", fmt.Errorf("%w: %v", errArchiveUnsafePath, err)
		}
		if err := os.Rename(tmpDir, resolved); err != nil {
			if _, statErr := os.Lstat(resolved); statErr == nil {
				continue
			}
			return "", err
		}
		return resolved, nil
	}
	return "", errors.New("could not choose an extraction folder")
}

func writeArchiveError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, errArchiveTooLarge):
		writeError(w, http.StatusRequestEntityTooLarge, err.Error())
	case errors.Is(err, errArchiveInvalid), errors.Is(err, errArchiveUnsafePath):
		writeError(w, http.StatusBadRequest, err.Error())
	default:
		writeFileError(w, err)
	}
}
