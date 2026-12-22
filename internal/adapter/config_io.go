package adapter

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode/utf16"
)

// DefaultOverridesPath returns the default user adapter override config path.
func DefaultOverridesPath() (string, error) {
	if xdg := strings.TrimSpace(os.Getenv("XDG_CONFIG_HOME")); xdg != "" {
		return filepath.Join(xdg, "caliper", "adapters.toml"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolve home directory: %w", err)
	}
	return filepath.Join(home, ".config", "caliper", "adapters.toml"), nil
}

// BackupFile writes a copy of path to path+".bak" if path exists.
// It is a no-op when path does not exist.
func BackupFile(path string) error {
	info, err := os.Stat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("stat %s for backup: %w", path, err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("read %s for backup: %w", path, err)
	}
	bakPath := path + ".bak"
	if err := AtomicWriteFile(bakPath, data, info.Mode().Perm()); err != nil {
		return fmt.Errorf("write backup %s: %w", bakPath, err)
	}
	return nil
}

// AtomicWriteFile writes data to a temporary file in the same directory as path
// and renames it into place.
func AtomicWriteFile(path string, data []byte, perm os.FileMode) error {
	if perm == 0 {
		perm = 0o600
	}
	dir := filepath.Dir(path)
	dirPerm := os.FileMode(0o755)
	if perm&0o077 == 0 {
		dirPerm = 0o700
	}
	if err := os.MkdirAll(dir, dirPerm); err != nil {
		return fmt.Errorf("create directory %s: %w", dir, err)
	}

	tmp, err := os.CreateTemp(dir, ".caliper-tmp-*")
	if err != nil {
		return fmt.Errorf("create temp file in %s: %w", dir, err)
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write temp file %s: %w", tmpPath, err)
	}
	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("chmod temp file %s: %w", tmpPath, err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("sync temp file %s: %w", tmpPath, err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close temp file %s: %w", tmpPath, err)
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return fmt.Errorf("rename %s to %s: %w", tmpPath, path, err)
	}
	cleanup = false
	return nil
}

// MergeJSONServer inserts or updates serverName under keyPath in a JSON file,
// preserving all unrelated user keys. It backs up the existing file to .bak
// only when modifying disk contents.
func MergeJSONServer(path string, keyPath []string, serverName string, entry map[string]any, perm os.FileMode) error {
	return mergeJSONServer(path, keyPath, serverName, entry, perm, false)
}

func mergeJSONServer(path string, keyPath []string, serverName string, entry map[string]any, perm os.FileMode, dryRun bool) error {
	if len(keyPath) == 0 {
		return errors.New("json keyPath must not be empty")
	}
	if strings.TrimSpace(serverName) == "" {
		return errors.New("serverName must not be empty")
	}

	root, exists, filePerm, err := readJSONObject(path)
	if err != nil {
		return err
	}
	if perm == 0 {
		if exists {
			perm = filePerm
		} else {
			perm = 0o600
		}
	}

	container, err := ensureJSONObjectPath(root, keyPath)
	if err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}

	normEntry, err := normalizeJSONValue(entry)
	if err != nil {
		return fmt.Errorf("normalize server entry %q: %w", serverName, err)
	}
	if prev, ok := container[serverName]; ok && jsonEqual(prev, normEntry) {
		return nil
	}
	container[serverName] = normEntry

	if dryRun {
		return nil
	}
	out, err := marshalPrettyJSON(root)
	if err != nil {
		return fmt.Errorf("marshal %s: %w", path, err)
	}
	if exists {
		if err := BackupFile(path); err != nil {
			return err
		}
	}
	return AtomicWriteFile(path, out, perm)
}

// RemoveJSONServer removes serverName from keyPath in a JSON file while
// preserving all other keys. Missing files or keys are treated as no-ops.
func RemoveJSONServer(path string, keyPath []string, serverName string, perm os.FileMode) error {
	return removeJSONServer(path, keyPath, serverName, perm, false)
}

func removeJSONServer(path string, keyPath []string, serverName string, perm os.FileMode, dryRun bool) error {
	if len(keyPath) == 0 {
		return errors.New("json keyPath must not be empty")
	}
	if strings.TrimSpace(serverName) == "" {
		return errors.New("serverName must not be empty")
	}

	root, exists, filePerm, err := readJSONObject(path)
	if err != nil {
		return err
	}
	if !exists {
		return nil
	}
	if perm == 0 {
		perm = filePerm
	}

	container, found, err := lookupJSONObjectPath(root, keyPath)
	if err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	if !found {
		return nil
	}
	if _, ok := container[serverName]; !ok {
		return nil
	}
	delete(container, serverName)

	if dryRun {
		return nil
	}
	out, err := marshalPrettyJSON(root)
	if err != nil {
		return fmt.Errorf("marshal %s: %w", path, err)
	}
	if err := BackupFile(path); err != nil {
		return err
	}
	return AtomicWriteFile(path, out, perm)
}

func readJSONObject(path string) (map[string]any, bool, os.FileMode, error) {
	info, err := os.Stat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return map[string]any{}, false, 0, nil
		}
		return nil, false, 0, fmt.Errorf("stat %s: %w", path, err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, false, 0, fmt.Errorf("read %s: %w", path, err)
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		return map[string]any{}, true, info.Mode().Perm(), nil
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var parsed any
	if err := dec.Decode(&parsed); err != nil {
		return nil, false, 0, fmt.Errorf("parse JSON %s: %w", path, err)
	}
	obj, ok := parsed.(map[string]any)
	if !ok || obj == nil {
		return nil, false, 0, fmt.Errorf("parse JSON %s: root value must be an object", path)
	}
	return obj, true, info.Mode().Perm(), nil
}

func ensureJSONObjectPath(root map[string]any, keyPath []string) (map[string]any, error) {
	cur := root
	for _, key := range keyPath {
		next, exists := cur[key]
		if !exists || next == nil {
			child := map[string]any{}
			cur[key] = child
			cur = child
			continue
		}
		child, ok := next.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("key %q is not a JSON object", key)
		}
		cur = child
	}
	return cur, nil
}

func lookupJSONObjectPath(root map[string]any, keyPath []string) (map[string]any, bool, error) {
	cur := root
	for _, key := range keyPath {
		next, exists := cur[key]
		if !exists || next == nil {
			return nil, false, nil
		}
		child, ok := next.(map[string]any)
		if !ok {
			return nil, false, fmt.Errorf("key %q is not a JSON object", key)
		}
		cur = child
	}
	return cur, true, nil
}

func normalizeJSONValue(v any) (any, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var out any
	if err := dec.Decode(&out); err != nil {
		return nil, err
	}
	return out, nil
}

func jsonEqual(a, b any) bool {
	ab, errA := json.Marshal(a)
	bb, errB := json.Marshal(b)
	if errA != nil || errB != nil {
		return false
	}
	return bytes.Equal(ab, bb)
}

func marshalPrettyJSON(v any) ([]byte, error) {
	out, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(out, '\n'), nil
}

// UpsertMarkedBlock inserts or replaces a block delimited by startMarker and
// endMarker lines in path. It rejects unpaired, reversed, or duplicate markers
// instead of risking corruption of user config files.
func UpsertMarkedBlock(path, startMarker, endMarker, block string) error {
	return upsertMarkedBlock(path, startMarker, endMarker, block, false)
}

func upsertMarkedBlock(path, startMarker, endMarker, block string, dryRun bool) error {
	if err := validateMarkers(startMarker, endMarker); err != nil {
		return err
	}

	raw, exists, perm, err := readTextFile(path)
	if err != nil {
		return err
	}
	eol := detectEOL(raw)
	lines := splitLinesKeepEmpty(raw)

	startIdx, endIdx, found, err := locateMarkerBlock(path, lines, startMarker, endMarker)
	if err != nil {
		return err
	}

	blockBody := normalizeEOL(strings.TrimRight(block, "\r\n"), eol)
	var wrapped []string
	wrapped = append(wrapped, startMarker)
	if blockBody != "" {
		wrapped = append(wrapped, strings.Split(blockBody, eol)...)
	}
	wrapped = append(wrapped, endMarker)

	var updatedLines []string
	if found {
		updatedLines = make([]string, 0, len(lines)-(endIdx-startIdx+1)+len(wrapped))
		updatedLines = append(updatedLines, lines[:startIdx]...)
		updatedLines = append(updatedLines, wrapped...)
		updatedLines = append(updatedLines, lines[endIdx+1:]...)
	} else {
		updatedLines = append([]string(nil), lines...)
		// Trim trailing empty element introduced by trailing newline split.
		if len(updatedLines) > 0 && updatedLines[len(updatedLines)-1] == "" {
			updatedLines = updatedLines[:len(updatedLines)-1]
		}
		if len(updatedLines) > 0 && strings.TrimSpace(updatedLines[len(updatedLines)-1]) != "" {
			updatedLines = append(updatedLines, "")
		}
		updatedLines = append(updatedLines, wrapped...)
	}

	updated := strings.Join(updatedLines, eol)
	if !strings.HasSuffix(updated, eol) {
		updated += eol
	}
	if exists && updated == raw {
		return nil
	}
	if dryRun {
		return nil
	}
	if exists {
		if err := BackupFile(path); err != nil {
			return err
		}
	}
	if perm == 0 {
		perm = 0o600
	}
	return AtomicWriteFile(path, []byte(updated), perm)
}

// RemoveMarkedBlock deletes the block delimited by startMarker and endMarker
// lines from path. Missing files or missing blocks are no-ops; unpaired,
// reversed, or duplicate markers return an error.
func RemoveMarkedBlock(path, startMarker, endMarker string) error {
	return removeMarkedBlock(path, startMarker, endMarker, false)
}

func removeMarkedBlock(path, startMarker, endMarker string, dryRun bool) error {
	if err := validateMarkers(startMarker, endMarker); err != nil {
		return err
	}

	raw, exists, perm, err := readTextFile(path)
	if err != nil {
		return err
	}
	if !exists {
		return nil
	}
	eol := detectEOL(raw)
	lines := splitLinesKeepEmpty(raw)

	startIdx, endIdx, found, err := locateMarkerBlock(path, lines, startMarker, endMarker)
	if err != nil {
		return err
	}
	if !found {
		return nil
	}

	before := lines[:startIdx]
	after := lines[endIdx+1:]
	// Drop a single blank separator line inserted immediately before the block.
	if len(before) > 0 && strings.TrimSpace(before[len(before)-1]) == "" {
		before = before[:len(before)-1]
	} else if len(before) == 0 && len(after) > 0 && strings.TrimSpace(after[0]) == "" {
		after = after[1:]
	}

	remaining := make([]string, 0, len(before)+len(after))
	remaining = append(remaining, before...)
	remaining = append(remaining, after...)

	var updated string
	if len(remaining) == 0 || (len(remaining) == 1 && remaining[0] == "") {
		updated = ""
	} else {
		updated = strings.Join(remaining, eol)
		if !strings.HasSuffix(updated, eol) && strings.HasSuffix(raw, eol) {
			updated += eol
		}
	}

	if dryRun {
		return nil
	}
	if err := BackupFile(path); err != nil {
		return err
	}
	if perm == 0 {
		perm = 0o600
	}
	return AtomicWriteFile(path, []byte(updated), perm)
}

func validateMarkers(startMarker, endMarker string) error {
	if strings.TrimSpace(startMarker) == "" || strings.TrimSpace(endMarker) == "" {
		return errors.New("block markers must not be empty")
	}
	if startMarker == endMarker {
		return errors.New("start and end block markers must differ")
	}
	return nil
}

func readTextFile(path string) (string, bool, os.FileMode, error) {
	info, err := os.Stat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", false, 0, nil
		}
		return "", false, 0, fmt.Errorf("stat %s: %w", path, err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", false, 0, fmt.Errorf("read %s: %w", path, err)
	}
	return string(data), true, info.Mode().Perm(), nil
}

func detectEOL(s string) string {
	if strings.Contains(s, "\r\n") {
		return "\r\n"
	}
	return "\n"
}

func normalizeEOL(s, eol string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	if eol == "\r\n" {
		return strings.ReplaceAll(s, "\n", "\r\n")
	}
	return s
}

func splitLinesKeepEmpty(s string) []string {
	if s == "" {
		return nil
	}
	norm := strings.ReplaceAll(s, "\r\n", "\n")
	return strings.Split(norm, "\n")
}

func locateMarkerBlock(path string, lines []string, startMarker, endMarker string) (startIdx, endIdx int, found bool, err error) {
	startIdx = -1
	endIdx = -1
	startCount := 0
	endCount := 0

	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		switch trimmed {
		case startMarker:
			startCount++
			if startIdx == -1 {
				startIdx = i
			}
		case endMarker:
			endCount++
			if endIdx == -1 {
				endIdx = i
			}
		}
	}

	if startCount == 0 && endCount == 0 {
		return -1, -1, false, nil
	}
	if startCount != endCount {
		return -1, -1, false, fmt.Errorf("%s: unpaired markers (found %d %q and %d %q)", path, startCount, startMarker, endCount, endMarker)
	}
	if startCount > 1 {
		return -1, -1, false, fmt.Errorf("%s: duplicate marker blocks (%d occurrences)", path, startCount)
	}
	if endIdx <= startIdx {
		return -1, -1, false, fmt.Errorf("%s: end marker %q appears before start marker %q", path, endMarker, startMarker)
	}
	return startIdx, endIdx, true, nil
}

// WriteSkillFile writes a SKILL.md file atomically without a UTF-8 BOM.
// Identical existing contents are left untouched.
func WriteSkillFile(path, content string) error {
	clean := strings.TrimPrefix(content, "\xef\xbb\xbf")
	data := []byte(clean)
	if existing, err := os.ReadFile(path); err == nil && bytes.Equal(existing, data) {
		return nil
	}
	return AtomicWriteFile(path, data, 0o644)
}

// LoadOverrides parses a lightweight TOML subset for ~/.config/caliper/adapters.toml.
// Supported sections are [adapter_id] with keys: default_model, default_effort,
// binary, and extra_args (string array, single- or multi-line).
// Missing files return an empty map and nil error.
func LoadOverrides(configPath string) (map[string]Override, error) {
	result := map[string]Override{}
	if strings.TrimSpace(configPath) == "" {
		return result, nil
	}
	data, err := os.ReadFile(configPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return result, nil
		}
		return nil, fmt.Errorf("read overrides %s: %w", configPath, err)
	}

	text := strings.TrimPrefix(string(data), "\xef\xbb\xbf")
	text = strings.ReplaceAll(text, "\r\n", "\n")
	lines := strings.Split(text, "\n")

	var currentSection string
	for i := 0; i < len(lines); i++ {
		lineNum := i + 1
		stripped := stripTOMLComment(lines[i])
		trimmed := strings.TrimSpace(stripped)
		if trimmed == "" {
			continue
		}

		if strings.HasPrefix(trimmed, "[") {
			if !strings.HasSuffix(trimmed, "]") {
				return nil, fmt.Errorf("%s:%d: malformed section header %q", configPath, lineNum, trimmed)
			}
			sec := strings.ToLower(strings.TrimSpace(trimmed[1 : len(trimmed)-1]))
			if sec == "" || strings.ContainsAny(sec, "[] \t") {
				return nil, fmt.Errorf("%s:%d: invalid section name %q", configPath, lineNum, sec)
			}
			currentSection = sec
			if _, ok := result[currentSection]; !ok {
				result[currentSection] = Override{}
			}
			continue
		}

		if currentSection == "" {
			return nil, fmt.Errorf("%s:%d: key assignment outside any [adapter] section", configPath, lineNum)
		}

		eq := strings.IndexByte(trimmed, '=')
		if eq <= 0 {
			return nil, fmt.Errorf("%s:%d: expected key = value, got %q", configPath, lineNum, trimmed)
		}
		key := strings.TrimSpace(trimmed[:eq])
		val := strings.TrimSpace(trimmed[eq+1:])

		ov := result[currentSection]
		switch key {
		case "default_model":
			s, err := parseTOMLString(val)
			if err != nil {
				return nil, fmt.Errorf("%s:%d: default_model: %w", configPath, lineNum, err)
			}
			ov.DefaultModel = s
		case "default_effort":
			s, err := parseTOMLString(val)
			if err != nil {
				return nil, fmt.Errorf("%s:%d: default_effort: %w", configPath, lineNum, err)
			}
			ov.DefaultEffort = s
		case "binary":
			s, err := parseTOMLString(val)
			if err != nil {
				return nil, fmt.Errorf("%s:%d: binary: %w", configPath, lineNum, err)
			}
			ov.Binary = s
		case "extra_args":
			if !strings.HasPrefix(val, "[") {
				return nil, fmt.Errorf("%s:%d: extra_args must be a string array", configPath, lineNum)
			}
			arrText := val
			for !hasCompleteTOMLArray(arrText) {
				i++
				if i >= len(lines) {
					return nil, fmt.Errorf("%s:%d: unterminated extra_args array", configPath, lineNum)
				}
				arrText += "\n" + stripTOMLComment(lines[i])
			}
			arr, err := parseTOMLStringArray(arrText)
			if err != nil {
				return nil, fmt.Errorf("%s:%d: extra_args: %w", configPath, lineNum, err)
			}
			ov.ExtraArgs = arr
		default:
			return nil, fmt.Errorf("%s:%d: unknown override key %q", configPath, lineNum, key)
		}
		result[currentSection] = ov
	}

	return result, nil
}

func quoteTOMLBasicString(s string) string {
	return strconv.Quote(s)
}

func stripTOMLComment(line string) string {
	inBasic := false
	inLiteral := false
	escaped := false
	for i := 0; i < len(line); i++ {
		c := line[i]
		if inBasic {
			if escaped {
				escaped = false
				continue
			}
			if c == '\\' {
				escaped = true
			} else if c == '"' {
				inBasic = false
			}
			continue
		}
		if inLiteral {
			if c == '\'' {
				inLiteral = false
			}
			continue
		}
		switch c {
		case '"':
			inBasic = true
		case '\'':
			inLiteral = true
		case '#':
			return line[:i]
		}
	}
	return line
}

func parseTOMLString(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if len(s) < 2 {
		return "", fmt.Errorf("invalid string %q", raw)
	}
	if s[0] == '\'' && s[len(s)-1] == '\'' {
		inner := s[1 : len(s)-1]
		if strings.ContainsRune(inner, '\'') {
			return "", fmt.Errorf("unescaped single quote in literal string %q", raw)
		}
		return inner, nil
	}
	if s[0] != '"' || s[len(s)-1] != '"' {
		return "", fmt.Errorf("string must be quoted: %q", raw)
	}
	return unescapeTOMLBasicString(s[1 : len(s)-1])
}

func unescapeTOMLBasicString(inner string) (string, error) {
	var b strings.Builder
	b.Grow(len(inner))
	for i := 0; i < len(inner); i++ {
		c := inner[i]
		if c != '\\' {
			b.WriteByte(c)
			continue
		}
		i++
		if i >= len(inner) {
			return "", errors.New("trailing backslash in string")
		}
		switch inner[i] {
		case 'b':
			b.WriteByte('\b')
		case 't':
			b.WriteByte('\t')
		case 'n':
			b.WriteByte('\n')
		case 'f':
			b.WriteByte('\f')
		case 'r':
			b.WriteByte('\r')
		case '"':
			b.WriteByte('"')
		case '\\':
			b.WriteByte('\\')
		case 'u':
			if i+4 >= len(inner) {
				return "", errors.New("invalid \\u escape")
			}
			v, err := strconv.ParseUint(inner[i+1:i+5], 16, 32)
			if err != nil {
				return "", fmt.Errorf("invalid \\u escape: %w", err)
			}
			r := rune(v)
			if utf16.IsSurrogate(r) {
				return "", errors.New("surrogate code point not allowed in TOML string")
			}
			b.WriteRune(r)
			i += 4
		case 'U':
			if i+8 >= len(inner) {
				return "", errors.New("invalid \\U escape")
			}
			v, err := strconv.ParseUint(inner[i+1:i+9], 16, 32)
			if err != nil {
				return "", fmt.Errorf("invalid \\U escape: %w", err)
			}
			r := rune(v)
			if r > 0x10FFFF || utf16.IsSurrogate(r) {
				return "", errors.New("invalid unicode scalar value in \\U escape")
			}
			b.WriteRune(r)
			i += 8
		default:
			return "", fmt.Errorf("unsupported escape sequence \\%c", inner[i])
		}
	}
	return b.String(), nil
}

func hasCompleteTOMLArray(s string) bool {
	inBasic := false
	inLiteral := false
	escaped := false
	depth := 0
	for i := 0; i < len(s); i++ {
		c := s[i]
		if inBasic {
			if escaped {
				escaped = false
				continue
			}
			if c == '\\' {
				escaped = true
			} else if c == '"' {
				inBasic = false
			}
			continue
		}
		if inLiteral {
			if c == '\'' {
				inLiteral = false
			}
			continue
		}
		switch c {
		case '"':
			inBasic = true
		case '\'':
			inLiteral = true
		case '[':
			depth++
		case ']':
			depth--
			if depth == 0 {
				return true
			}
		}
	}
	return false
}

func parseTOMLStringArray(raw string) ([]string, error) {
	s := strings.TrimSpace(raw)
	if !strings.HasPrefix(s, "[") || !strings.HasSuffix(s, "]") {
		return nil, fmt.Errorf("malformed array %q", raw)
	}
	inner := strings.TrimSpace(s[1 : len(s)-1])
	if inner == "" {
		return nil, nil
	}

	var items []string
	var cur strings.Builder
	inBasic := false
	inLiteral := false
	escaped := false
	for i := 0; i < len(inner); i++ {
		c := inner[i]
		if inBasic {
			cur.WriteByte(c)
			if escaped {
				escaped = false
				continue
			}
			if c == '\\' {
				escaped = true
			} else if c == '"' {
				inBasic = false
			}
			continue
		}
		if inLiteral {
			cur.WriteByte(c)
			if c == '\'' {
				inLiteral = false
			}
			continue
		}
		switch c {
		case '"':
			inBasic = true
			cur.WriteByte(c)
		case '\'':
			inLiteral = true
			cur.WriteByte(c)
		case ',':
			item := strings.TrimSpace(cur.String())
			cur.Reset()
			if item == "" {
				return nil, errors.New("empty element before comma in array")
			}
			parsed, err := parseTOMLString(item)
			if err != nil {
				return nil, err
			}
			items = append(items, parsed)
		default:
			cur.WriteByte(c)
		}
	}
	if inBasic || inLiteral {
		return nil, errors.New("unterminated string inside array")
	}
	tail := strings.TrimSpace(cur.String())
	if tail != "" {
		parsed, err := parseTOMLString(tail)
		if err != nil {
			return nil, err
		}
		items = append(items, parsed)
	}
	return items, nil
}
