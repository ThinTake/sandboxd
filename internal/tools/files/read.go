package files

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const (
	readDefaultLimit = 2000
	readMaxLines     = 2000
	readMaxPageBytes = 50 * 1024
	readMaxLineRunes = 2000
	readMaxMediaSize = 20 * 1024 * 1024
)

type readArgs struct {
	Path   string `json:"path"`
	Offset int    `json:"offset,omitempty"`
	Limit  int    `json:"limit,omitempty"`
}

var (
	inlineImageMIMETypes = map[string]bool{
		"image/png":  true,
		"image/jpeg": true,
		"image/gif":  true,
		"image/webp": true,
	}
	textExtensions = map[string]bool{
		".c": true, ".cc": true, ".cfg": true, ".conf": true, ".cpp": true,
		".css": true, ".csv": true, ".dockerfile": true, ".env": true,
		".go": true, ".h": true, ".hpp": true, ".htm": true, ".html": true,
		".ini": true, ".java": true, ".js": true, ".json": true, ".jsx": true,
		".kt": true, ".less": true, ".log": true, ".lua": true, ".md": true,
		".mod": true, ".php": true, ".pl": true, ".properties": true,
		".proto": true, ".ps1": true, ".py": true, ".rb": true, ".rs": true,
		".rst": true, ".sass": true, ".scala": true, ".scss": true, ".sh": true,
		".sql": true, ".sum": true, ".svg": true, ".svelte": true, ".swift": true,
		".toml": true, ".ts": true, ".tsx": true, ".txt": true, ".vue": true,
		".xml": true, ".yaml": true, ".yml": true, ".zsh": true,
	}
)

func (g *Group) read(ctx context.Context, args readArgs) *mcp.CallToolResult {
	_ = ctx

	path, err := g.guard.Resolve(args.Path)
	if err != nil {
		return errorf("read: %v", err)
	}

	info, err := os.Stat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return errorf("read: file or directory %q does not exist", path)
		}
		return errorf("read: stat %q: %v", path, err)
	}
	if info.IsDir() {
		return g.readDirectory(path)
	}
	if !info.Mode().IsRegular() {
		return errorf("read: %q is not a regular file or directory", path)
	}

	head := make([]byte, 512)
	f, err := os.Open(path)
	if err != nil {
		return errorf("read: open %q: %v", path, err)
	}
	n, readErr := io.ReadFull(f, head)
	if readErr != nil && readErr != io.EOF && readErr != io.ErrUnexpectedEOF {
		_ = f.Close()
		return errorf("read: read %q: %v", path, readErr)
	}
	_ = f.Close()
	head = head[:n]

	mimeType := classifyFile(path, head)
	switch {
	case inlineImageMIMETypes[mimeType]:
		if info.Size() > readMaxMediaSize {
			return errorf("read: image %q is %d bytes, exceeding the 20 MiB inline limit", path, info.Size())
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return errorf("read: read %q: %v", path, err)
		}
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.ImageContent{
			Data:     data,
			MIMEType: mimeType,
		}}}
	case mimeType == "application/pdf":
		if info.Size() > readMaxMediaSize {
			return errorf("read: PDF %q is %d bytes, exceeding the 20 MiB inline limit", path, info.Size())
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return errorf("read: read %q: %v", path, err)
		}
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.EmbeddedResource{
			Resource: &mcp.ResourceContents{
				URI:      fileURI(path),
				MIMEType: mimeType,
				Blob:     data,
			},
		}}}
	case isTextMIME(mimeType, path):
		data, err := os.ReadFile(path)
		if err != nil {
			return errorf("read: read %q: %v", path, err)
		}
		return readText(path, data, args.Offset, args.Limit)
	default:
		return errorf("read: %q is an unsupported binary file (detected %s); only text, PNG/JPEG/GIF/WebP images, and PDFs can be read inline", path, mimeType)
	}
}

func (g *Group) readDirectory(path string) *mcp.CallToolResult {
	entries, err := os.ReadDir(path)
	if err != nil {
		return errorf("read: list directory %q: %v", path, err)
	}

	var b strings.Builder
	fmt.Fprintf(&b, "Directory: %s\n", path)
	if len(entries) == 0 {
		b.WriteString("(empty)\n")
	}
	for _, entry := range entries {
		info, err := entry.Info()
		size := int64(0)
		if err == nil {
			size = info.Size()
		}
		if entry.IsDir() {
			fmt.Fprintf(&b, "%s/\t<directory>\n", entry.Name())
		} else {
			fmt.Fprintf(&b, "%s\t%d bytes\n", entry.Name(), size)
		}
	}
	return textResult("%s", b.String())
}

func readText(path string, data []byte, offset, limit int) *mcp.CallToolResult {
	lines := splitTextLines(string(data))
	total := len(lines)

	if offset <= 0 {
		offset = 1
	}
	if limit <= 0 {
		limit = readDefaultLimit
	}
	if limit > readMaxLines {
		limit = readMaxLines
	}

	if total == 0 {
		return textResult("")
	}
	if offset > total {
		return textResult("[no lines at offset %d; total lines: %d]", offset, total)
	}

	start := offset - 1
	end := start + limit
	if end > total {
		end = total
	}

	var b strings.Builder
	used := 0
	written := start
	for i := start; i < end; i++ {
		rendered := renderLine(lines[i])
		cost := len(rendered) + 1
		if used > 0 && used+cost > readMaxPageBytes {
			break
		}
		fmt.Fprintf(&b, "%d: %s\n", i+1, rendered)
		used += cost
		written = i + 1
	}

	if written < total {
		fmt.Fprintf(&b, "[showing lines %d-%d of %d total lines; next offset: %d]\n", start+1, written, total, written+1)
	}
	return textResult("%s", b.String())
}

func renderLine(line string) string {
	line = strings.TrimSuffix(line, "\r")
	if utf8.RuneCountInString(line) <= readMaxLineRunes {
		return line
	}
	runes := []rune(line)
	return string(runes[:readMaxLineRunes]) + "... [truncated]"
}

// splitTextLines splits text into lines without counting a trailing newline as
// an extra empty line.
func splitTextLines(text string) []string {
	if text == "" {
		return nil
	}
	lines := strings.Split(text, "\n")
	if len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	return lines
}

// classifyFile returns the MIME type used to decide between text, inline media,
// and unsupported binary. Magic bytes are authoritative; a text-ish extension
// is accepted when sniffing yields application/octet-stream.
func classifyFile(path string, head []byte) string {
	detected := http.DetectContentType(head)
	if detected != "application/octet-stream" {
		return detected
	}
	if textExtensions[strings.ToLower(filepath.Ext(path))] {
		return "text/plain"
	}
	return detected
}

func isTextMIME(mimeType, path string) bool {
	if strings.HasPrefix(mimeType, "text/") {
		return true
	}
	switch mimeType {
	case "application/json", "application/xml", "application/javascript",
		"application/x-yaml", "application/yaml", "application/toml":
		return true
	}
	if strings.HasSuffix(mimeType, "+json") || strings.HasSuffix(mimeType, "+xml") {
		return true
	}
	return textExtensions[strings.ToLower(filepath.Ext(path))]
}

func fileURI(path string) string {
	slashed := filepath.ToSlash(path)
	if !strings.HasPrefix(slashed, "/") {
		slashed = "/" + slashed
	}
	return (&url.URL{Scheme: "file", Path: slashed}).String()
}
