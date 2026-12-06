package files

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type patchArgs struct {
	PatchText string `json:"patchText"`
}

type patchKind int

const (
	patchAdd patchKind = iota
	patchUpdate
	patchDelete
)

type patchFileOp struct {
	kind     patchKind
	path     string
	moveTo   string
	addLines []string
	hunks    []patchHunk
}

type patchHunk struct {
	header string
	lines  []patchHunkLine
}

type patchHunkLine struct {
	op   byte // ' ', '-', or '+'
	text string
}

type plannedPatchOp struct {
	op     patchFileOp
	path   string
	moveTo string
	data   []byte
	perm   fs.FileMode
}

// virtualEntry is the pre-flight (virtual filesystem) state of one path:
// whether it exists in the cumulative state after the operations validated
// so far, and its content/permissions when known. Content is loaded lazily
// from disk on first need (hasData=false until then).
type virtualEntry struct {
	path    string // first resolved path seen for this entry
	exists  bool
	isDir   bool
	perm    fs.FileMode
	data    []byte
	hasData bool
}

// patchVirtualFS simulates cumulative intra-patch state during pre-flight,
// seeded lazily from disk (existence + stat on first touch, content on first
// update). Keys honour the host platform's case sensitivity via
// pathCaseInsensitive, so on Windows Foo.txt and foo.txt share one entry
// while on Linux they are distinct.
type patchVirtualFS struct {
	entries map[string]*virtualEntry
}

func newPatchVirtualFS() *patchVirtualFS {
	return &patchVirtualFS{entries: make(map[string]*virtualEntry)}
}

func patchVirtualKey(path string) string {
	clean := filepath.Clean(path)
	if pathCaseInsensitive {
		return strings.ToLower(clean)
	}
	return clean
}

// load returns the virtual entry for path, seeding it from disk on first
// touch. A non-NotExist stat error is returned to the caller to wrap in its
// operation-specific message.
func (v *patchVirtualFS) load(path string) (*virtualEntry, error) {
	key := patchVirtualKey(path)
	if entry, ok := v.entries[key]; ok {
		return entry, nil
	}
	entry := &virtualEntry{path: filepath.Clean(path), perm: 0o644}
	info, err := os.Stat(entry.path)
	switch {
	case err == nil:
		entry.exists = true
		entry.isDir = info.IsDir()
		if perm := info.Mode().Perm(); perm != 0 {
			entry.perm = perm
		}
	case os.IsNotExist(err):
		entry.exists = false
	default:
		return nil, err
	}
	v.entries[key] = entry
	return entry, nil
}

// loadData fills entry.data from disk if it was not produced virtually.
func (v *patchVirtualFS) loadData(entry *virtualEntry) error {
	if entry.hasData {
		return nil
	}
	data, err := os.ReadFile(entry.path)
	if err != nil {
		return err
	}
	entry.data = data
	entry.hasData = true
	return nil
}

func (g *Group) patch(ctx context.Context, args patchArgs) *mcp.CallToolResult {
	_ = ctx

	ops, err := parsePatch(args.PatchText)
	if err != nil {
		return errorf("patch: %v", err)
	}
	if len(ops) == 0 {
		return errorf("patch: no file operations found")
	}

	// Pre-flight: resolve every path and compute every resulting file in
	// memory before touching the filesystem. A virtual filesystem seeded
	// lazily from disk tracks cumulative state, so intra-patch conflicts
	// (duplicate adds, add+move to same destination, update after delete,
	// ...) fail here with zero disk mutations, while valid sequences such
	// as delete-then-add or add-then-update validate against the virtual
	// content produced by earlier operations.
	vfs := newPatchVirtualFS()
	planned := make([]plannedPatchOp, 0, len(ops))
	for i, op := range ops {
		path, err := g.guard.Resolve(op.path)
		if err != nil {
			return errorf("patch: operation %d (%s): %v", i+1, op.path, err)
		}
		plan := plannedPatchOp{op: op, path: path, perm: 0o644}

		entry, err := vfs.load(path)
		if err != nil {
			switch op.kind {
			case patchAdd:
				return errorf("patch: add %q: %v", op.path, err)
			case patchUpdate:
				return errorf("patch: update %q: %v", op.path, err)
			default:
				return errorf("patch: delete %q: %v", op.path, err)
			}
		}

		switch op.kind {
		case patchAdd:
			if entry.exists {
				return errorf("patch: add %q: file already exists", op.path)
			}
			plan.data = []byte(strings.Join(op.addLines, "\n"))
			if len(op.addLines) > 0 {
				plan.data = append(plan.data, '\n')
			}
			entry.exists = true
			entry.isDir = false
			entry.perm = 0o644
			entry.data = plan.data
			entry.hasData = true
		case patchUpdate:
			if !entry.exists {
				return errorf("patch: update %q: file does not exist", op.path)
			}
			if entry.isDir {
				return errorf("patch: update %q: path is a directory", op.path)
			}
			if err := vfs.loadData(entry); err != nil {
				return errorf("patch: update %q: %v", op.path, err)
			}
			lines, trailing := patchSplit(entry.data)
			updated, err := applyPatchHunks(lines, op.hunks)
			if err != nil {
				return errorf("patch: update %q: %v", op.path, err)
			}
			plan.data = patchJoin(updated, trailing)
			plan.perm = entry.perm

			if op.moveTo != "" {
				movePath, err := g.guard.Resolve(op.moveTo)
				if err != nil {
					return errorf("patch: move %q to %q: %v", op.path, op.moveTo, err)
				}
				plan.moveTo = movePath
				if sameFilePath(movePath, path) {
					entry.data = plan.data
					entry.hasData = true
				} else {
					dest, err := vfs.load(movePath)
					if err != nil {
						return errorf("patch: move %q to %q: %v", op.path, op.moveTo, err)
					}
					if dest.exists {
						return errorf("patch: move %q to %q: destination already exists", op.path, op.moveTo)
					}
					dest.exists = true
					dest.isDir = false
					dest.perm = plan.perm
					dest.data = plan.data
					dest.hasData = true
					entry.exists = false
					entry.isDir = false
					entry.data = nil
					entry.hasData = false
				}
			} else {
				entry.data = plan.data
				entry.hasData = true
			}
		case patchDelete:
			if !entry.exists {
				return errorf("patch: delete %q: file does not exist", op.path)
			}
			if entry.isDir {
				return errorf("patch: delete %q: path is a directory (use the delete tool)", op.path)
			}
			entry.exists = false
			entry.data = nil
			entry.hasData = false
		}
		planned = append(planned, plan)
	}

	// Apply. Paths and contents are already validated, so failures here are
	// genuine I/O errors.
	var summary []string
	for _, plan := range planned {
		switch plan.op.kind {
		case patchAdd:
			if err := writeFileAtomic(plan.path, plan.data, 0o644); err != nil {
				return errorf("patch: add %q: %v", plan.op.path, err)
			}
			summary = append(summary, fmt.Sprintf("added: %s", plan.op.path))
		case patchUpdate:
			target := plan.path
			if plan.moveTo != "" {
				target = plan.moveTo
			}
			if err := writeFileAtomic(target, plan.data, plan.perm); err != nil {
				return errorf("patch: update %q: %v", plan.op.path, err)
			}
			if plan.moveTo != "" && !sameFilePath(plan.moveTo, plan.path) {
				if err := os.Remove(plan.path); err != nil && !os.IsNotExist(err) {
					return errorf("patch: move %q to %q: remove original: %v", plan.op.path, plan.op.moveTo, err)
				}
				summary = append(summary, fmt.Sprintf("moved: %s -> %s", plan.op.path, plan.op.moveTo))
			} else {
				summary = append(summary, fmt.Sprintf("updated: %s", plan.op.path))
			}
		case patchDelete:
			if err := os.Remove(plan.path); err != nil && !os.IsNotExist(err) {
				return errorf("patch: delete %q: %v", plan.op.path, err)
			}
			summary = append(summary, fmt.Sprintf("deleted: %s", plan.op.path))
		}
	}

	return textResult("patch applied: %d operation(s)\n%s\n", len(planned), strings.Join(summary, "\n"))
}

func parsePatch(text string) ([]patchFileOp, error) {
	normalized := strings.ReplaceAll(text, "\r\n", "\n")
	normalized = strings.ReplaceAll(normalized, "\r", "\n")
	lines := strings.Split(normalized, "\n")

	i := 0
	for i < len(lines) && strings.TrimSpace(lines[i]) == "" {
		i++
	}
	if i >= len(lines) || !strings.HasPrefix(strings.TrimSpace(lines[i]), "*** Begin Patch") {
		return nil, fmt.Errorf("patch must start with *** Begin Patch")
	}
	i++

	var ops []patchFileOp
	sawEnd := false
	for i < len(lines) {
		line := lines[i]
		trimmed := strings.TrimSpace(line)

		switch {
		case strings.HasPrefix(line, "*** End Patch"):
			sawEnd = true
			i++
			break

		case strings.HasPrefix(line, "*** Add File:"):
			op := patchFileOp{kind: patchAdd, path: strings.TrimSpace(strings.TrimPrefix(line, "*** Add File:"))}
			if op.path == "" {
				return nil, fmt.Errorf("line %d: add file path is empty", i+1)
			}
			i++
			for i < len(lines) && !isPatchDirective(lines[i]) {
				content := lines[i]
				if content == "" {
					op.addLines = append(op.addLines, "")
					i++
					continue
				}
				if content[0] != '+' {
					return nil, fmt.Errorf("line %d: added file content must start with '+'", i+1)
				}
				op.addLines = append(op.addLines, content[1:])
				i++
			}
			ops = append(ops, op)

		case strings.HasPrefix(line, "*** Update File:"):
			op := patchFileOp{kind: patchUpdate, path: strings.TrimSpace(strings.TrimPrefix(line, "*** Update File:"))}
			if op.path == "" {
				return nil, fmt.Errorf("line %d: update file path is empty", i+1)
			}
			i++
			if i < len(lines) && strings.HasPrefix(lines[i], "*** Move to:") {
				op.moveTo = strings.TrimSpace(strings.TrimPrefix(lines[i], "*** Move to:"))
				if op.moveTo == "" {
					return nil, fmt.Errorf("line %d: move destination is empty", i+1)
				}
				i++
			}
			for i < len(lines) && !isPatchDirective(lines[i]) {
				if strings.TrimSpace(lines[i]) == "" {
					i++
					continue
				}
				if !strings.HasPrefix(lines[i], "@@") {
					return nil, fmt.Errorf("line %d: expected @@ hunk or file directive, got %q", i+1, lines[i])
				}
				hunk := patchHunk{header: strings.TrimSpace(strings.TrimPrefix(lines[i], "@@"))}
				i++
				for i < len(lines) && !isPatchDirective(lines[i]) && !strings.HasPrefix(lines[i], "@@") {
					raw := lines[i]
					if raw == "" {
						hunk.lines = append(hunk.lines, patchHunkLine{op: ' ', text: ""})
						i++
						continue
					}
					switch raw[0] {
					case ' ', '-', '+':
						hunk.lines = append(hunk.lines, patchHunkLine{op: raw[0], text: raw[1:]})
					default:
						return nil, fmt.Errorf("line %d: hunk lines must start with ' ', '-', or '+': %q", i+1, raw)
					}
					i++
				}
				op.hunks = append(op.hunks, hunk)
			}
			ops = append(ops, op)

		case strings.HasPrefix(line, "*** Delete File:"):
			op := patchFileOp{kind: patchDelete, path: strings.TrimSpace(strings.TrimPrefix(line, "*** Delete File:"))}
			if op.path == "" {
				return nil, fmt.Errorf("line %d: delete file path is empty", i+1)
			}
			ops = append(ops, op)
			i++

		case trimmed == "":
			i++

		default:
			return nil, fmt.Errorf("line %d: unexpected patch line %q", i+1, line)
		}
		if sawEnd {
			break
		}
	}

	if !sawEnd {
		return nil, fmt.Errorf("patch is missing *** End Patch")
	}
	return ops, nil
}

func isPatchDirective(line string) bool {
	return strings.HasPrefix(line, "*** ")
}

func applyPatchHunks(original []string, hunks []patchHunk) ([]string, error) {
	current := append([]string(nil), original...)
	cursor := 0

	for hi, hunk := range hunks {
		var oldSeg, newSeg []string
		for _, line := range hunk.lines {
			switch line.op {
			case ' ':
				oldSeg = append(oldSeg, line.text)
				newSeg = append(newSeg, line.text)
			case '-':
				oldSeg = append(oldSeg, line.text)
			case '+':
				newSeg = append(newSeg, line.text)
			}
		}

		index := -1
		if len(oldSeg) == 0 {
			index = cursor
		} else {
			for j := cursor; j+len(oldSeg) <= len(current); j++ {
				if slicesEqual(current[j:j+len(oldSeg)], oldSeg) {
					index = j
					break
				}
			}
			if index < 0 {
				for j := 0; j+len(oldSeg) <= len(current); j++ {
					if slicesEqual(current[j:j+len(oldSeg)], oldSeg) {
						return nil, fmt.Errorf("hunk %d matches an earlier location; hunks must be in file order", hi+1)
					}
				}
				if hunk.header != "" {
					return nil, fmt.Errorf("hunk %d (%s) does not match the file contents", hi+1, hunk.header)
				}
				return nil, fmt.Errorf("hunk %d does not match the file contents", hi+1)
			}
		}

		if index > len(current) {
			return nil, fmt.Errorf("hunk %d is beyond the end of the file", hi+1)
		}
		oldLen := len(oldSeg)
		next := make([]string, 0, len(current)-oldLen+len(newSeg))
		next = append(next, current[:index]...)
		next = append(next, newSeg...)
		next = append(next, current[index+oldLen:]...)
		current = next
		cursor = index + len(newSeg)
	}
	return current, nil
}

func slicesEqual(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func patchSplit(data []byte) ([]string, bool) {
	text := string(data)
	trailingNewline := strings.HasSuffix(text, "\n")
	if trailingNewline {
		text = strings.TrimSuffix(text, "\n")
	}
	if text == "" {
		return nil, trailingNewline
	}
	lines := strings.Split(text, "\n")
	for i := range lines {
		lines[i] = strings.TrimSuffix(lines[i], "\r")
	}
	return lines, trailingNewline
}

func patchJoin(lines []string, trailingNewline bool) []byte {
	if len(lines) == 0 {
		if trailingNewline {
			return []byte("\n")
		}
		return nil
	}
	text := strings.Join(lines, "\n")
	if trailingNewline {
		text += "\n"
	}
	return []byte(text)
}
