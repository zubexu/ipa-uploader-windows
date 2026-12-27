package ipa

import (
	"bytes"
	"encoding/binary"
	"encoding/xml"
	"io"
	"strings"
	"unicode/utf16"
)

const (
	maxDepth   = 64
	maxObjects = 100000
	maxMeta    = 4 << 20
)

func unsigned(b []byte) (v uint64) {
	for _, octet := range b {
		v = v<<8 | uint64(octet)
	}
	return v
}

type binaryObject struct {
	kind byte
	data []byte
}

// Bound every object before the vendor decoder allocates or recurses. Counts
// alone are insufficient: a small file can contain deep or cyclic references.
func boundedPlist(b []byte) bool {
	if len(b) < 42 || len(b) > maxMeta || (!bytes.HasPrefix(b, []byte("bplist00")) && !bytes.HasPrefix(b, []byte("bplist01"))) {
		return false
	}
	trailer := b[len(b)-32:]
	width, refWidth := int(trailer[6]), int(trailer[7])
	count := binary.BigEndian.Uint64(trailer[8:])
	top := binary.BigEndian.Uint64(trailer[16:])
	start := binary.BigEndian.Uint64(trailer[24:])
	if width < 1 || width > 8 || refWidth < 1 || refWidth > 8 || count > maxObjects || top >= count ||
		start < 9 || start > uint64(len(b)-32) || start+count*uint64(width) != uint64(len(b)-32) {
		return false
	}
	table := b[start : len(b)-32]
	objects := make([]binaryObject, count)
	var refs, chars uint64
	for index := range objects {
		off := unsigned(table[:width])
		table = table[width:]
		if off < 8 || off >= start {
			return false
		}
		tag := b[off]
		kind, size := tag>>4, uint64(tag&15)
		off++
		if size == 15 && (kind == 4 || kind == 5 || kind == 6 || kind == 10 || kind == 13) {
			if off >= start || b[off] < 0x10 || b[off] > 0x13 {
				return false
			}
			end := off + 1 + (1 << (b[off] & 15))
			if end > start {
				return false
			}
			size, off = unsigned(b[off+1:end]), end
		}
		if size > maxMeta {
			return false
		}
		switch kind {
		case 0:
			if tag != 8 && tag != 9 {
				return false
			}
			size = 0
		case 1, 2:
			if size > 4 || (kind == 2 && size != 2 && size != 3) {
				return false
			}
			size = 1 << size
		case 3:
			if tag != 0x33 {
				return false
			}
			size = 8
		case 8:
			size++
		case 4, 5, 6:
			if kind == 6 {
				size *= 2
			}
			chars += size
		case 10, 13:
			if kind == 13 {
				size *= 2
			}
			refs += size
			size *= uint64(refWidth)
		default:
			return false
		}
		if refs > 250000 || chars > 8<<20 || size > start-off {
			return false
		}
		objects[index] = binaryObject{kind, b[off : off+size]}
	}
	if objects[top].kind != 13 {
		return false
	}
	// Cache subtree heights to account for shared descendants at different
	// nesting levels without repeatedly walking the same subgraph.
	height := make([]int, count)
	keyBudget := 8 << 20
	var visit func(uint64, int) bool
	visit = func(id uint64, depth int) bool {
		if id >= count || depth > maxDepth || height[id] < 0 {
			return false
		}
		if height[id] > 0 {
			return depth+height[id]-1 <= maxDepth
		}
		o := objects[id]
		if o.kind != 10 && o.kind != 13 {
			height[id] = 1
			return true
		}
		height[id] = -1
		longest := 0
		var keys map[string]bool
		if o.kind == 13 {
			keys = make(map[string]bool)
		}
		for at := 0; at < len(o.data); at += refWidth {
			child := unsigned(o.data[at : at+refWidth])
			if !visit(child, depth+1) {
				return false
			}
			longest = max(longest, height[child])
			if o.kind == 13 && at < len(o.data)/2 {
				key := objects[child]
				keyBudget -= len(key.data)
				if keyBudget < 0 || len(key.data) > 2*maxName || (key.kind != 5 && key.kind != 6) {
					return false
				}
				s := string(key.data)
				if key.kind == 6 {
					words := make([]uint16, len(key.data)/2)
					for j := range words {
						words[j] = binary.BigEndian.Uint16(key.data[2*j:])
					}
					s = string(utf16.Decode(words))
				}
				if keys[s] {
					return false
				}
				keys[s] = true
			}
		}
		height[id] = longest + 1
		return true
	}
	return visit(top, 1)
}

type element struct {
	kind  string
	items int
	key   string
	seen  map[string]bool
}

// Validate the complete document including closing tags. For CodeResources
// only stream its structure: a large game can have many resource records.
func boundedXML(r io.Reader, resources bool) bool {
	// Keep a malformed single tag (for example, a very long attribute list)
	// from making the XML decoder buffer the entire resource manifest.
	source := &io.LimitedReader{R: r}
	d := xml.NewDecoder(source)
	var stack []element
	var key strings.Builder
	started, manifest := false, false
	nodeLimit, containers := maxObjects, 16000
	if resources {
		nodeLimit, containers = 2500000, 600000
	}
	for {
		source.N = 256 << 10
		token, err := d.Token()
		if source.N == 0 {
			return false
		}
		if err == io.EOF {
			return started && len(stack) == 0 && (!resources || manifest)
		}
		if err != nil {
			return false
		}
		depth := len(stack)
		switch t := token.(type) {
		case xml.StartElement:
			nodeLimit--
			name := t.Name.Local
			if depth >= maxDepth || nodeLimit < 0 || t.Name.Space != "" || len(t.Attr) > 8 {
				return false
			}
			switch name {
			case "dict", "array":
				containers--
				if containers < 0 {
					return false
				}
			case "plist", "key", "string", "integer", "real", "date", "data", "true", "false":
			default:
				return false
			}
			if depth == 0 {
				if started || name != "plist" {
					return false
				}
				started = true
			} else {
				parent := &stack[depth-1]
				if name == "plist" || (name == "key" && parent.kind != "dict") {
					return false
				}
				switch parent.kind {
				case "plist":
					if name != "dict" || parent.items != 0 {
						return false
					}
				case "array":
				case "dict":
					if (parent.items%2 == 0) != (name == "key") {
						return false
					}
					if depth == 2 && name == "dict" && (parent.key == "files" || parent.key == "files2") {
						manifest = true
					}
				default:
					return false
				}
				parent.items++
			}
			stack = append(stack, element{kind: name})
		case xml.CharData:
			if depth == 0 {
				if len(bytes.TrimSpace(bytes.TrimPrefix(t, []byte{0xef, 0xbb, 0xbf}))) != 0 {
					return false
				}
			} else {
				switch stack[depth-1].kind {
				case "key":
					if key.Len()+len(t) > maxName {
						return false
					}
					key.Write(t)
				case "plist", "dict", "array", "true", "false":
					if len(bytes.TrimSpace(t)) != 0 {
						return false
					}
				}
			}
		case xml.EndElement:
			if depth == 0 {
				return false
			}
			current := stack[depth-1]
			switch current.kind {
			case "key":
				parent := &stack[depth-2]
				parent.key = key.String()
				key.Reset()
				if !resources || depth == 3 {
					if parent.seen == nil {
						parent.seen = make(map[string]bool)
					}
					if parent.seen[parent.key] {
						return false
					}
					parent.seen[parent.key] = true
				}
			case "dict":
				if current.items%2 != 0 {
					return false
				}
			case "plist":
				if current.items != 1 {
					return false
				}
			}
			stack = stack[:depth-1]
		}
	}
}
