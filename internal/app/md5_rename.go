package app

import (
	"fmt"
	"path/filepath"
	"strings"
)

type renameMD5 struct {
	path    string
	data    string
	entries []renameMD5Entry
}

type renameMD5Entry struct {
	source, sourceHash string
	nameStart, nameEnd int
	sumStart, sumEnd   int
}

// planRenameMD5 validates the whole manifest against approved source evidence.
// Only paths present in that evidence may be opened.
func planRenameMD5(item Item, path string) (*renameMD5, error) {
	sources := make(map[string]string, len(item.Evidence))
	aliases := make(map[string]int, len(item.Evidence))
	for _, ev := range item.Evidence {
		sources[ev.Path] = ev.SHA256
		aliases[renamePathKey(ev.Path)]++
	}
	data, _, err := readCompanion(path)
	if err != nil {
		return nil, err
	}
	if sources[path] == "" || hashBytes(data) != sources[path] {
		return nil, fmt.Errorf("manifest changed during validation: %s", path)
	}
	m := &renameMD5{path: path, data: string(data)}
	seen := make(map[string]bool)
	offset := 0
	for i, raw := range strings.Split(m.data, "\n") {
		line := strings.TrimSuffix(raw, "\r")
		n := offset
		offset += len(raw) + 1
		if trimmed := strings.TrimSpace(line); trimmed == "" || strings.HasPrefix(trimmed, ";") || strings.HasPrefix(trimmed, "#") {
			continue
		}
		nameStart, nameEnd, sumStart, sumEnd, parsed := md5EntrySpans(line)
		if !parsed {
			return nil, fmt.Errorf("%s line %d has an unrecognized MD5 entry", filepath.Base(path), i+1)
		}
		name := line[nameStart:nameEnd]
		source, valid := md5LocalPath(path, name)
		key := renamePathKey(source)
		if !valid || sources[source] == "" || aliases[key] != 1 || seen[key] || strings.EqualFold(filepath.Ext(source), ".md5") {
			return nil, fmt.Errorf("%s line %d has an unsupported, unresolved, or duplicate path %q", filepath.Base(path), i+1, name)
		}
		seen[key] = true
		sum, err := approvedMD5(source, sources[source])
		if err != nil {
			return nil, err
		}
		if !strings.EqualFold(sum, line[sumStart:sumEnd]) {
			return nil, fmt.Errorf("%s line %d has an incorrect checksum for %s", filepath.Base(path), i+1, name)
		}
		m.entries = append(m.entries, renameMD5Entry{
			source: source, sourceHash: sources[source],
			nameStart: n + nameStart, nameEnd: n + nameEnd,
			sumStart: n + sumStart, sumEnd: n + sumEnd,
		})
	}
	return m, nil
}

func md5EntrySpans(line string) (nameStart, nameEnd, sumStart, sumEnd int, ok bool) {
	if m := gnuMD5.FindStringSubmatchIndex(line); m != nil {
		return m[4], m[5], m[2], m[3], true
	}
	if m := bsdMD5.FindStringSubmatchIndex(line); m != nil {
		return m[2], m[3], m[4], m[5], true
	}
	return 0, 0, 0, 0, false
}

func md5LocalPath(manifest, name string) (string, bool) {
	// Backslashes and colons have distinct meanings on supported platforms.
	if strings.ContainsAny(name, "\\:\x00\r\n") || strings.Contains("/"+name+"/", "/../") {
		return "", false
	}
	local := filepath.FromSlash(name)
	if !filepath.IsLocal(local) {
		return "", false
	}
	return filepath.Join(filepath.Dir(manifest), local), true
}

func (m *renameMD5) replacement(outputs []renameOutput) ([]byte, error) {
	bySource := make(map[string]renameOutput, len(outputs))
	for _, o := range outputs {
		bySource[o.Source] = o
	}
	manifest := bySource[m.path]
	if manifest.Target == "" {
		return nil, fmt.Errorf("missing staged output for %s", m.path)
	}
	var result strings.Builder
	prev := 0
	seen := make(map[string]bool, len(m.entries))
	for _, entry := range m.entries {
		name := m.data[entry.nameStart:entry.nameEnd]
		sum := m.data[entry.sumStart:entry.sumEnd]
		o, staged := bySource[entry.source]
		path, want := entry.source, entry.sourceHash
		if staged {
			if o.Remove {
				return nil, fmt.Errorf("%s references a removed file: %s", m.path, entry.source)
			}
			path, want = o.Stage, o.After
			if path == "" {
				path, want = o.Prior, o.Before
			}
			if current, _ := md5LocalPath(manifest.Target, name); current != o.Target {
				prefix := name[:strings.LastIndexByte(name, '/')+1]
				name = prefix + filepath.Base(o.Target)
			}
		} else if manifest.Target != m.path {
			return nil, fmt.Errorf("%s references a file absent from the staged copy: %s", m.path, entry.source)
		}
		next, valid := md5LocalPath(manifest.Target, name)
		if want == "" || !valid || seen[renamePathKey(next)] || (staged && next != o.Target) {
			return nil, fmt.Errorf("%s cannot represent the output for %s unambiguously", m.path, entry.source)
		}
		seen[renamePathKey(next)] = true
		if want != entry.sourceHash {
			digest, err := approvedMD5(path, want)
			if err != nil {
				return nil, err
			}
			if !strings.EqualFold(digest, sum) {
				if sum == strings.ToUpper(sum) {
					digest = strings.ToUpper(digest)
				}
				sum = digest
			}
		}
		end := max(entry.nameEnd, entry.sumEnd)
		size := end - prev + len(name) - (entry.nameEnd - entry.nameStart)
		if result.Len()+size > maxCompanionBytes {
			return nil, errManifestTooLarge
		}
		if entry.sumStart < entry.nameStart {
			result.WriteString(m.data[prev:entry.sumStart])
			result.WriteString(sum)
			result.WriteString(m.data[entry.sumEnd:entry.nameStart])
			result.WriteString(name)
			prev = entry.nameEnd
		} else {
			result.WriteString(m.data[prev:entry.nameStart])
			result.WriteString(name)
			result.WriteString(m.data[entry.nameEnd:entry.sumStart])
			result.WriteString(sum)
			prev = entry.sumEnd
		}
	}
	if result.Len()+len(m.data)-prev > maxCompanionBytes {
		return nil, errManifestTooLarge
	}
	result.WriteString(m.data[prev:])
	return []byte(result.String()), nil
}
