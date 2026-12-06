package files

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestReadTextPagination(t *testing.T) {
	group, dir := newTestGroup(t, false)

	var manyLines strings.Builder
	for i := 1; i <= 2500; i++ {
		fmt.Fprintf(&manyLines, "line %d\n", i)
	}
	mustWrite(t, filepath.Join(dir, "many.txt"), manyLines.String())

	longLine := strings.Repeat("x", 3000)
	mustWrite(t, filepath.Join(dir, "long.txt"), longLine+"\n")

	var wide strings.Builder
	for i := 0; i < 1000; i++ {
		wide.WriteString(strings.Repeat("w", 100))
		wide.WriteByte('\n')
	}
	mustWrite(t, filepath.Join(dir, "wide.txt"), wide.String())

	tests := []struct {
		name       string
		args       readArgs
		wantIn     []string
		wantNotIn  []string
		maxLength  int
		wantErr    bool
		wantErrSub string
	}{
		{
			name:      "first 2000 lines of 2500",
			args:      readArgs{Path: "many.txt"},
			wantIn:    []string{"1: line 1", "2000: line 2000", "2500 total lines", "next offset: 2001"},
			wantNotIn: []string{"2001: line 2001"},
		},
		{
			name:      "second page starts at offset 2001",
			args:      readArgs{Path: "many.txt", Offset: 2001},
			wantIn:    []string{"2001: line 2001", "2500: line 2500"},
			wantNotIn: []string{"next offset:"},
		},
		{
			name:      "50 KiB page cap with line limit",
			args:      readArgs{Path: "wide.txt", Limit: 2000},
			wantIn:    []string{"next offset:"},
			maxLength: 60 * 1024,
		},
		{
			name:      "individual long line truncated",
			args:      readArgs{Path: "long.txt"},
			wantIn:    []string{"... [truncated]"},
			maxLength: 2100,
		},
		{
			name:      "offset past end",
			args:      readArgs{Path: "many.txt", Offset: 10000},
			wantIn:    []string{"total lines: 2500"},
			wantNotIn: []string{"2500: line 2500"},
		},
		{
			name:       "missing file",
			args:       readArgs{Path: "missing.txt"},
			wantErr:    true,
			wantErrSub: "does not exist",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := group.read(testCtx, tt.args)
			if tt.wantErr {
				requireToolError(t, result, tt.wantErrSub)
				return
			}
			text := requireNoToolError(t, result)
			for _, want := range tt.wantIn {
				if !strings.Contains(text, want) {
					t.Errorf("read result does not contain %q:\n%s", want, text)
				}
			}
			for _, want := range tt.wantNotIn {
				if strings.Contains(text, want) {
					t.Errorf("read result unexpectedly contains %q:\n%s", want, text)
				}
			}
			if tt.maxLength > 0 && len(text) > tt.maxLength {
				t.Errorf("read result length = %d, want <= %d", len(text), tt.maxLength)
			}
		})
	}
}

func TestReadDirectoryListing(t *testing.T) {
	group, dir := newTestGroup(t, false)
	if err := os.Mkdir(filepath.Join(dir, "a-subdir"), 0o755); err != nil {
		t.Fatal(err)
	}
	mustWrite(t, filepath.Join(dir, "b.txt"), "hello")

	result := group.read(testCtx, readArgs{Path: "."})
	text := requireNoToolError(t, result)

	if !strings.Contains(text, "a-subdir/") {
		t.Errorf("directory listing missing subdirectory marker: %s", text)
	}
	if !strings.Contains(text, "b.txt\t5 bytes") {
		t.Errorf("directory listing missing file size: %s", text)
	}
	if strings.Index(text, "a-subdir/") > strings.Index(text, "b.txt") {
		t.Errorf("directory listing is not sorted by name: %s", text)
	}
}

func TestReadMediaInline(t *testing.T) {
	group, dir := newTestGroup(t, false)

	pngData := append([]byte("\x89PNG\r\n\x1a\n"), []byte("fake png payload")...)
	mustWrite(t, filepath.Join(dir, "image.png"), string(pngData))
	pdfData := []byte("%PDF-1.7\n1 0 obj\n<<>>\nendobj\n%%EOF\n")
	mustWrite(t, filepath.Join(dir, "doc.pdf"), string(pdfData))

	t.Run("png returns image content", func(t *testing.T) {
		result := group.read(testCtx, readArgs{Path: "image.png"})
		if result.IsError {
			t.Fatalf("unexpected error: %s", resultText(t, result))
		}
		if len(result.Content) != 1 {
			t.Fatalf("content count = %d, want 1", len(result.Content))
		}
		image, ok := result.Content[0].(*mcp.ImageContent)
		if !ok {
			t.Fatalf("content = %T, want *mcp.ImageContent", result.Content[0])
		}
		if image.MIMEType != "image/png" {
			t.Errorf("MIMEType = %q, want image/png", image.MIMEType)
		}
		if string(image.Data) != string(pngData) {
			t.Errorf("image data = %q, want raw png bytes", image.Data)
		}
	})

	t.Run("pdf returns embedded resource", func(t *testing.T) {
		result := group.read(testCtx, readArgs{Path: "doc.pdf"})
		if result.IsError {
			t.Fatalf("unexpected error: %s", resultText(t, result))
		}
		if len(result.Content) != 1 {
			t.Fatalf("content count = %d, want 1", len(result.Content))
		}
		resource, ok := result.Content[0].(*mcp.EmbeddedResource)
		if !ok {
			t.Fatalf("content = %T, want *mcp.EmbeddedResource", result.Content[0])
		}
		if resource.Resource == nil || resource.Resource.MIMEType != "application/pdf" {
			t.Fatalf("resource = %#v, want application/pdf", resource.Resource)
		}
		if string(resource.Resource.Blob) != string(pdfData) {
			t.Errorf("pdf blob = %q, want raw pdf bytes", resource.Resource.Blob)
		}
	})
}

func TestReadRejectsBinaryAndOversizedMedia(t *testing.T) {
	group, dir := newTestGroup(t, false)

	mustWrite(t, filepath.Join(dir, "blob.bin"), string([]byte{0x00, 0x01, 0x02, 0xff, 0xfe, 0x10}))

	oversized := make([]byte, readMaxMediaSize+1)
	copy(oversized, "\x89PNG\r\n\x1a\n")
	if err := os.WriteFile(filepath.Join(dir, "huge.png"), oversized, 0o644); err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name string
		path string
		want string
	}{
		{name: "unsupported binary", path: "blob.bin", want: "unsupported binary"},
		{name: "oversized png", path: "huge.png", want: "20 MiB"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := group.read(testCtx, readArgs{Path: tt.path})
			requireToolError(t, result, tt.want)
		})
	}
}
