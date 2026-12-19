package webui

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/ThinTake/sandboxd/internal/tools/files"
)

const (
	maxInlineFileBytes = 10 << 20 // 10 MiB returned inline as text
	maxWriteBytes      = 32 << 20 // 32 MiB PUT body
	binaryProbeBytes   = 8192
)

type fileEntry struct {
	Name        string    `json:"name"`
	Path        string    `json:"path"`
	IsDir       bool      `json:"is_dir"`
	IsSymlink   bool      `json:"is_symlink"`
	Size        int64     `json:"size"`
	ModTime     time.Time `json:"mod_time"`
	Permissions string    `json:"permissions"`
}

type fileContentResponse struct {
	Path        string    `json:"path"`
	Size        int64     `json:"size"`
	ModTime     time.Time `json:"mod_time"`
	Permissions string    `json:"permissions"`
	Binary      bool      `json:"binary"`
	Content     string    `json:"content"`
}

func (a *API) handleFileList(w http.ResponseWriter, r *http.Request) {
	resolved, err := a.resolveQueryPath(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	info, err := os.Stat(resolved)
	if err != nil {
		writeFileError(w, err)
		return
	}
	if !info.IsDir() {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("%q is not a directory", resolved))
		return
	}

	dirEntries, err := os.ReadDir(resolved)
	if err != nil {
		writeFileError(w, err)
		return
	}

	entries := make([]fileEntry, 0, len(dirEntries))
	for _, entry := range dirEntries {
		info, err := entry.Info()
		if err != nil {
			continue // raced with a delete; skip the vanished entry
		}
		isSymlink := entry.Type()&os.ModeSymlink != 0
		isDir := entry.IsDir()
		if isSymlink {
			// DirEntry.IsDir uses lstat, so a symlink-to-directory would
			// show as a file and clicking it would 400 in the content
			// handler. Report the target's kind (os.Stat follows links);
			// broken symlinks are files. Size/mod_time/permissions stay
			// the lstat values to preserve existing listing metadata.
			if targetInfo, statErr := os.Stat(filepath.Join(resolved, entry.Name())); statErr == nil {
				isDir = targetInfo.IsDir()
			} else {
				isDir = false
			}
		}
		entries = append(entries, fileEntry{
			Name:        entry.Name(),
			Path:        filepath.Join(resolved, entry.Name()),
			IsDir:       isDir,
			IsSymlink:   isSymlink,
			Size:        info.Size(),
			ModTime:     info.ModTime().UTC(),
			Permissions: info.Mode().String(),
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"path": resolved, "entries": entries})
}

func (a *API) handleFileRead(w http.ResponseWriter, r *http.Request) {
	resolved, err := a.resolveQueryPath(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	info, err := os.Stat(resolved)
	if err != nil {
		writeFileError(w, err)
		return
	}
	if info.IsDir() {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("%q is a directory", resolved))
		return
	}

	if truthy(r.URL.Query().Get("download")) {
		file, err := os.Open(resolved)
		if err != nil {
			writeFileError(w, err)
			return
		}
		defer file.Close()
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", filepath.Base(resolved)))
		http.ServeContent(w, r, info.Name(), info.ModTime(), file)
		return
	}

	if info.Size() > maxInlineFileBytes {
		writeError(w, http.StatusRequestEntityTooLarge,
			fmt.Sprintf("file is %d bytes; inline limit is %d bytes (use ?download=1)", info.Size(), maxInlineFileBytes))
		return
	}
	data, err := os.ReadFile(resolved)
	if err != nil {
		writeFileError(w, err)
		return
	}

	response := fileContentResponse{
		Path:        resolved,
		Size:        info.Size(),
		ModTime:     info.ModTime().UTC(),
		Permissions: info.Mode().String(),
		Binary:      isBinary(data),
	}
	if !response.Binary {
		response.Content = string(data)
	}
	writeJSON(w, http.StatusOK, response)
}

func (a *API) handleFileWrite(w http.ResponseWriter, r *http.Request) {
	resolved, err := a.resolveQueryPath(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	info, statErr := os.Stat(resolved)
	// Any stat failure is treated as "target may not exist" here: a stat
	// through a file component fails with ENOTDIR (not ErrNotExist) on
	// Linux, and that case must surface as the 400 below from
	// mkdirAllDir, not as an error here. Other failures (permissions)
	// surface from mkdirAllDir / the write itself.
	targetExists := statErr == nil
	if targetExists && info.IsDir() {
		writeError(w, http.StatusConflict, fmt.Sprintf("%q is a directory", resolved))
		return
	}

	force := truthy(r.URL.Query().Get("force"))
	if targetExists && !force && info.Size() > 0 && existingFileIsBinary(resolved) {
		writeError(w, http.StatusConflict,
			"refusing to overwrite a binary file with text; pass ?force=1 to replace it")
		return
	}

	body, err := io.ReadAll(io.LimitReader(r.Body, maxWriteBytes+1))
	if err != nil {
		writeError(w, http.StatusBadRequest, "read body: "+err.Error())
		return
	}
	if len(body) > maxWriteBytes {
		writeError(w, http.StatusRequestEntityTooLarge, "request body too large")
		return
	}

	data, err := decodeWriteBody(r.Header.Get("Content-Type"), body)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	// Create missing parent directories (recursively) instead of
	// erroring, so PUT a/b/c/file.txt works in one call. `resolved` has
	// already passed PathGuard resolution above, so directories are only
	// ever created inside the guard-approved path.
	if parent := filepath.Dir(resolved); parent != resolved {
		notDir, err := mkdirAllDir(parent)
		if err != nil {
			writeFileError(w, err)
			return
		}
		if notDir {
			writeError(w, http.StatusBadRequest, "parent path is not a directory")
			return
		}
	}

	perm := os.FileMode(0o644)
	if targetExists {
		perm = info.Mode().Perm()
	}
	if err := os.WriteFile(resolved, data, perm); err != nil {
		writeFileError(w, err)
		return
	}
	writeFileMetadata(w, http.StatusOK, resolved)
}

func (a *API) handleFileMkdir(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Path string `json:"path"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body: "+err.Error())
		return
	}
	if strings.TrimSpace(req.Path) == "" {
		writeError(w, http.StatusBadRequest, "path is required")
		return
	}
	resolved, err := a.activeGuard().Resolve(req.Path)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	// Only an existing target conflicts (409). Any stat failure falls
	// through to mkdirAllDir, which classifies a file component in the
	// path as the 400 below rather than surfacing ENOTDIR as a 500.
	if _, err := os.Stat(resolved); err == nil {
		writeError(w, http.StatusConflict, fmt.Sprintf("%q already exists", resolved))
		return
	}
	// The target directory (and any missing parents) is created
	// recursively, so nested paths like a/b/c work in one call.
	notDir, err := mkdirAllDir(resolved)
	if err != nil {
		writeFileError(w, err)
		return
	}
	if notDir {
		writeError(w, http.StatusBadRequest, "parent path is not a directory")
		return
	}
	writeFileMetadata(w, http.StatusCreated, resolved)
}

func (a *API) handleFileUpload(w http.ResponseWriter, r *http.Request) {
	dir, err := a.resolveQueryPath(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	// Create the destination directory (and any missing parents) when it
	// does not exist yet; `dir` has already passed PathGuard resolution.
	notDir, err := mkdirAllDir(dir)
	if err != nil {
		writeFileError(w, err)
		return
	}
	if notDir {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("%q is not a directory", dir))
		return
	}

	// Uploads are streamed straight to disk below. There is deliberately
	// no total-body MaxBytesReader cap: the optional limit
	// (tools.web_ui.max_upload_bytes) is per file, so multipart overhead
	// never counts against it, and zero means unlimited. A multipart-body
	// limit would only break legitimately large uploads.
	reader, err := r.MultipartReader()
	if err != nil {
		writeError(w, http.StatusBadRequest, "multipart upload required: "+err.Error())
		return
	}

	saved := make([]fileEntry, 0, 1)
	for {
		part, err := reader.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			writeBodyReadError(w, err)
			return
		}
		if part.FileName() == "" {
			_ = part.Close()
			continue
		}

		name := sanitizeUploadName(part.FileName())
		if name == "" {
			_ = part.Close()
			writeError(w, http.StatusBadRequest, fmt.Sprintf("invalid upload filename %q", part.FileName()))
			return
		}
		destination, err := a.activeGuard().Resolve(filepath.Join(dir, name))
		if err != nil {
			_ = part.Close()
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		if existing, err := os.Stat(destination); err == nil && existing.IsDir() {
			_ = part.Close()
			writeError(w, http.StatusConflict, fmt.Sprintf("%q is a directory", destination))
			return
		}

		file, err := os.OpenFile(destination, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
		if err != nil {
			_ = part.Close()
			writeFileError(w, err)
			return
		}
		var written int64
		var copyErr error
		if a.maxUploadBytes > 0 {
			// Read one byte past the limit so an oversized part is detected
			// without buffering it: the extra byte only signals the overflow.
			written, copyErr = io.Copy(file, io.LimitReader(part, a.maxUploadBytes+1))
		} else {
			written, copyErr = io.Copy(file, part)
		}
		closeErr := file.Close()
		_ = part.Close()
		if copyErr != nil {
			// Never leave a truncated destination behind (client abort,
			// connection reset, malformed part, ...). No headers have
			// been written yet, so the JSON error response is still
			// delivered by writeBodyReadError.
			_ = os.Remove(destination)
			writeBodyReadError(w, copyErr)
			return
		}
		if a.maxUploadBytes > 0 && written > a.maxUploadBytes {
			_ = os.Remove(destination)
			writeError(w, http.StatusRequestEntityTooLarge,
				fmt.Sprintf("uploaded file exceeds max upload size (%d bytes)", a.maxUploadBytes))
			return
		}
		if closeErr != nil {
			writeFileError(w, closeErr)
			return
		}
		stat, err := os.Stat(destination)
		if err != nil {
			writeFileError(w, err)
			return
		}
		saved = append(saved, fileEntry{
			Name:        name,
			Path:        destination,
			Size:        stat.Size(),
			ModTime:     stat.ModTime().UTC(),
			Permissions: stat.Mode().String(),
		})
	}

	if len(saved) == 0 {
		writeError(w, http.StatusBadRequest, "no files in upload")
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"path": dir, "files": saved})
}

func (a *API) handleFileRename(w http.ResponseWriter, r *http.Request) {
	var req struct {
		From string `json:"from"`
		To   string `json:"to"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body: "+err.Error())
		return
	}
	if strings.TrimSpace(req.From) == "" || strings.TrimSpace(req.To) == "" {
		writeError(w, http.StatusBadRequest, "from and to are required")
		return
	}

	from, err := a.activeGuard().Resolve(req.From)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	to, err := a.activeGuard().Resolve(req.To)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if from == to {
		writeFileMetadata(w, http.StatusOK, from)
		return
	}

	if _, err := os.Lstat(from); err != nil {
		writeFileError(w, err)
		return
	}
	if _, err := os.Lstat(to); err == nil {
		writeError(w, http.StatusConflict, fmt.Sprintf("%q already exists", to))
		return
	} else if !errors.Is(err, os.ErrNotExist) {
		writeFileError(w, err)
		return
	}
	if rel, err := filepath.Rel(from, to); err == nil && rel != "." && !strings.HasPrefix(rel, "..") {
		writeError(w, http.StatusBadRequest, "cannot move a directory into itself")
		return
	}
	if parent := filepath.Dir(to); parent != to {
		info, err := os.Stat(parent)
		if err != nil {
			writeFileError(w, err)
			return
		}
		if !info.IsDir() {
			writeError(w, http.StatusBadRequest, "destination parent is not a directory")
			return
		}
	}
	if err := os.Rename(from, to); err != nil {
		writeFileError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"from": from, "to": to})
}

// handleFileCopy copies a file or directory tree to a new destination.
// Both paths pass through PathGuard. Without ?overwrite=true an existing
// destination is a 409; with it the destination is removed first, then
// copied. Missing destination parents are created. A top-level symlink
// source is followed (its target content is copied); symlinks inside a
// copied tree are recreated as symlinks and not descended into. On any
// mid-copy error the partial destination is removed.
func (a *API) handleFileCopy(w http.ResponseWriter, r *http.Request) {
	var req struct {
		From string `json:"from"`
		To   string `json:"to"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body: "+err.Error())
		return
	}
	if strings.TrimSpace(req.From) == "" || strings.TrimSpace(req.To) == "" {
		writeError(w, http.StatusBadRequest, "from and to are required")
		return
	}

	from, err := a.activeGuard().Resolve(req.From)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	to, err := a.activeGuard().Resolve(req.To)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if sameCopyPath(from, to) {
		writeError(w, http.StatusBadRequest, "source and destination are the same path")
		return
	}

	// os.Stat follows a top-level symlink, so a symlinked source copies
	// its target's content as a regular file/directory.
	srcInfo, err := os.Stat(from)
	if err != nil {
		writeFileError(w, err)
		return
	}
	if srcInfo.IsDir() {
		if rel, relErr := filepath.Rel(from, to); relErr == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			writeError(w, http.StatusBadRequest, "cannot copy a directory into itself")
			return
		}
	}

	overwrite := truthy(r.URL.Query().Get("overwrite"))
	if _, err := os.Lstat(to); err == nil {
		if !overwrite {
			writeError(w, http.StatusConflict, fmt.Sprintf("%q already exists", to))
			return
		}
		// Never let overwrite remove the workspace/filesystem root itself.
		if to == a.activeGuard().Workspace() || filepath.Dir(to) == to {
			writeError(w, http.StatusConflict, "refusing to overwrite the workspace or filesystem root")
			return
		}
		if err := os.RemoveAll(to); err != nil {
			writeFileError(w, err)
			return
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		writeFileError(w, err)
		return
	}

	if parent := filepath.Dir(to); parent != to {
		notDir, err := mkdirAllDir(parent)
		if err != nil {
			writeFileError(w, err)
			return
		}
		if notDir {
			writeError(w, http.StatusBadRequest, "destination parent is not a directory")
			return
		}
	}

	if err := copyPath(from, to, srcInfo); err != nil {
		// No half-copied tree left behind: with overwrite=false the
		// destination did not exist before this request, and with
		// overwrite=true it was already removed above.
		_ = os.RemoveAll(to)
		writeFileError(w, err)
		return
	}
	writeFileMetadata(w, http.StatusCreated, to)
}

// sameCopyPath compares cleaned absolute paths, honouring Windows case
// folding (sameFilePath in internal/tools/files is package-private).
func sameCopyPath(a, b string) bool {
	a = filepath.Clean(a)
	b = filepath.Clean(b)
	if a == b {
		return true
	}
	if filepath.Separator == '\\' {
		return strings.EqualFold(a, b)
	}
	return false
}

// copyPath streams a single file or recursively copies a directory tree
// from src (already stat'ed with os.Stat, so a top-level symlink source
// has been followed) to dst, which must not exist. Modes are preserved
// from the source (info.Mode().Perm()); a zero perm falls back to 0644
// for files and 0755 for directories.
func copyPath(src, dst string, srcInfo os.FileInfo) error {
	if !srcInfo.IsDir() {
		return copyFileContents(src, dst, srcInfo.Mode().Perm())
	}
	perm := srcInfo.Mode().Perm()
	if perm == 0 {
		perm = 0o755
	}
	if err := os.MkdirAll(dst, perm); err != nil {
		return err
	}
	// os.ReadDir follows the (possibly symlinked) source directory, while
	// the loop below handles each entry with Lstat semantics via
	// DirEntry.Info, so nested symlinks are recreated, not descended.
	entries, err := os.ReadDir(src)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		srcChild := filepath.Join(src, entry.Name())
		dstChild := filepath.Join(dst, entry.Name())
		info, err := entry.Info()
		if err != nil {
			return err
		}
		switch {
		case entry.Type()&os.ModeSymlink != 0:
			target, err := os.Readlink(srcChild)
			if err != nil {
				return err
			}
			if err := os.Symlink(target, dstChild); err != nil {
				return err
			}
		case entry.IsDir():
			if err := copyPath(srcChild, dstChild, info); err != nil {
				return err
			}
		case entry.Type().IsRegular():
			if err := copyFileContents(srcChild, dstChild, info.Mode().Perm()); err != nil {
				return err
			}
		default:
			return fmt.Errorf("unsupported file type %q", srcChild)
		}
	}
	return nil
}

func copyFileContents(src, dst string, perm os.FileMode) error {
	if perm == 0 {
		perm = 0o644
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, perm)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}

func (a *API) handleFileDelete(w http.ResponseWriter, r *http.Request) {
	guard := a.activeGuard()
	resolved, err := resolveQueryPathWithGuard(guard, r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if resolved == guard.Workspace() || filepath.Dir(resolved) == resolved {
		writeError(w, http.StatusConflict, "refusing to delete the workspace or filesystem root")
		return
	}

	info, err := os.Lstat(resolved)
	if err != nil {
		writeFileError(w, err)
		return
	}
	recursive := truthy(r.URL.Query().Get("recursive"))
	if info.IsDir() {
		if !recursive {
			writeError(w, http.StatusConflict, "directory delete requires ?recursive=true")
			return
		}
		if err := os.RemoveAll(resolved); err != nil {
			writeFileError(w, err)
			return
		}
	} else if err := os.Remove(resolved); err != nil {
		writeFileError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"path": resolved, "deleted": true})
}

func (a *API) resolveQueryPath(r *http.Request) (string, error) {
	return resolveQueryPathWithGuard(a.activeGuard(), r)
}

func resolveQueryPathWithGuard(guard *files.PathGuard, r *http.Request) (string, error) {
	value := r.URL.Query().Get("path")
	if strings.TrimSpace(value) == "" {
		value = "."
	}
	return guard.Resolve(value)
}

// mkdirAllDir creates dir and any missing parents (os.MkdirAll semantics),
// reporting notDir=true when dir itself or the nearest existing ancestor is
// a non-directory — callers map that to the historical 400 "parent path is
// not a directory" instead of a 500 from MkdirAll, and nothing is created.
// Other failures (permissions, races) are returned for writeFileError.
func mkdirAllDir(dir string) (notDir bool, err error) {
	dir = filepath.Clean(dir)
	if info, statErr := os.Stat(dir); statErr == nil {
		return !info.IsDir(), nil
	}
	// The directory does not (fully) exist. Walk up to the nearest
	// existing ancestor before creating anything: if it is a file,
	// MkdirAll would fail part-way (and could leave partial directories
	// behind on some paths). Walking on any stat error — not just
	// ErrNotExist — also classifies the ENOTDIR that a stat through a
	// file component returns on Linux (portable across hosts).
	if info, found := nearestExisting(filepath.Dir(dir)); found && !info.IsDir() {
		return true, nil
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		// A component may have become a non-directory since the check
		// above (race); re-walk to classify rather than surfacing a 500.
		if info, found := nearestExisting(dir); found && !info.IsDir() {
			return true, nil
		}
		return false, err
	}
	return false, nil
}

// nearestExisting returns the nearest existing ancestor of (or target
// itself) path, walking up on any stat error until the volume root.
func nearestExisting(path string) (os.FileInfo, bool) {
	for current := filepath.Clean(path); ; {
		if info, err := os.Stat(current); err == nil {
			return info, true
		}
		parent := filepath.Dir(current)
		if parent == current {
			return nil, false
		}
		current = parent
	}
}

func writeFileMetadata(w http.ResponseWriter, status int, path string) {
	info, err := os.Stat(path)
	if err != nil {
		writeFileError(w, err)
		return
	}
	writeJSON(w, status, map[string]any{
		"path":        path,
		"size":        info.Size(),
		"is_dir":      info.IsDir(),
		"mod_time":    info.ModTime().UTC(),
		"permissions": info.Mode().String(),
	})
}

func writeBodyReadError(w http.ResponseWriter, err error) {
	var maxErr *http.MaxBytesError
	if errors.As(err, &maxErr) {
		writeError(w, http.StatusRequestEntityTooLarge, "request body too large")
		return
	}
	writeError(w, http.StatusBadRequest, "read request body: "+err.Error())
}

func writeFileError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, os.ErrNotExist):
		writeError(w, http.StatusNotFound, err.Error())
	case errors.Is(err, os.ErrPermission):
		writeError(w, http.StatusForbidden, err.Error())
	default:
		writeError(w, http.StatusInternalServerError, err.Error())
	}
}

// decodeWriteBody accepts a raw body or {"content":"...","encoding":"base64"}.
// The JSON form makes it possible to save arbitrary bytes safely from the UI.
func decodeWriteBody(contentType string, body []byte) ([]byte, error) {
	if !strings.Contains(strings.ToLower(contentType), "application/json") {
		return body, nil
	}
	var payload struct {
		Content  string `json:"content"`
		Encoding string `json:"encoding"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, fmt.Errorf("invalid JSON body: %w", err)
	}
	if strings.EqualFold(payload.Encoding, "base64") {
		data, err := base64.StdEncoding.DecodeString(payload.Content)
		if err != nil {
			return nil, fmt.Errorf("invalid base64 content: %w", err)
		}
		return data, nil
	}
	return []byte(payload.Content), nil
}

func sanitizeUploadName(name string) string {
	name = strings.ReplaceAll(name, "\\", "/")
	name = strings.TrimSpace(name)
	if slash := strings.LastIndex(name, "/"); slash >= 0 {
		name = name[slash+1:]
	}
	if name == "" || name == "." || name == ".." || strings.ContainsRune(name, 0) {
		return ""
	}
	return name
}

func isBinary(data []byte) bool {
	if len(data) == 0 {
		return false
	}
	probe := data
	if len(probe) > binaryProbeBytes {
		probe = probe[:binaryProbeBytes]
	}
	if bytes.IndexByte(probe, 0) >= 0 {
		return true
	}
	return !utf8.Valid(data)
}

func existingFileIsBinary(path string) bool {
	file, err := os.Open(path)
	if err != nil {
		return false
	}
	defer file.Close()

	probe := make([]byte, binaryProbeBytes)
	n, err := io.ReadFull(file, probe)
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
		return false
	}
	// For a whole-file probe, run the full UTF-8 check. For a truncated probe,
	// rely on NUL bytes only: cutting at 8 KiB can split a multi-byte rune and
	// falsely mark a large text file as binary.
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return isBinary(probe[:n])
	}
	return bytes.IndexByte(probe[:n], 0) >= 0
}

func truthy(value string) bool {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}
