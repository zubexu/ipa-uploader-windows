package ipa

import (
	"bytes"
	"compress/flate"
	"compress/zlib"
	"encoding/base64"
	"encoding/binary"
	"hash/crc32"
	"image"
	"image/color"
	"image/png"
	"io"
	"strings"
)

const maxIconBytes = 2 << 20
const maxIconDimension = 512

type iconPrimary struct {
	Files []string `plist:"CFBundleIconFiles"`
	Name  string   `plist:"CFBundleIconName"`
}
type iconGroup struct {
	Primary iconPrimary `plist:"CFBundlePrimaryIcon"`
}

// Icons are optional presentation data. Only inspect declared root PNGs,
// never extract an IPA or parse an arbitrary Assets.car on an untrusted file.
func (a *archive) appIcon(app appInfo) string {
	names := append([]string{}, app.Icons.Primary.Files...)
	names = append(names, app.Icons.Primary.Name)
	names = append(names, app.LegacyIconFiles...)
	names = append(names, app.LegacyIcon)
	names = append(names, app.IPadIcons.Primary.Files...)
	names = append(names, app.IPadIcons.Primary.Name)
	seen := map[string]bool{}
	attempts := 0
	for idx, name := range names {
		if idx >= 32 {
			break
		}
		if name == "" || !safeText(name, 192) || strings.ContainsAny(name, "/\\:") || name == "." || name == ".." {
			continue
		}
		base := strings.TrimSuffix(name, ".png")
		for _, suffix := range []string{"@3x.png", "@2x.png", ".png", "@2x~iphone.png", "~iphone.png", "@2x~ipad.png", "~ipad.png"} {
			n := base + suffix
			if seen[n] {
				continue
			}
			seen[n] = true
			f := a.find(n)
			if f == nil || f.UncompressedSize64 > maxIconBytes || f.CompressedSize64 > maxIconBytes {
				continue
			}
			attempts++
			if attempts > 8 {
				return ""
			}
			if b := normalizeIcon(readMeta(f)); len(b) > 0 {
				return base64.StdEncoding.EncodeToString(b)
			}
		}
	}
	return ""
}

var pngMagic = []byte{137, 80, 78, 71, 13, 10, 26, 10}

// Decode bounded PNG and re-encode it to strip arbitrary metadata. Apple uses
// CgBI PNGs with raw deflate and premultiplied BGR(A) samples in many IPAs.
func normalizeIcon(data []byte) []byte {
	if len(data) < 33 || len(data) > maxIconBytes || !bytes.HasPrefix(data, pngMagic) {
		return nil
	}
	cgbi := string(data[12:16]) == "CgBI"
	if cgbi {
		data = standardCgBI(data)
		if data == nil {
			return nil
		}
	}
	cfg, err := png.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width < 1 || cfg.Height < 1 || cfg.Width > maxIconDimension || cfg.Height > maxIconDimension {
		return nil
	}
	src, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		return nil
	}
	if cgbi {
		dst := image.NewNRGBA(image.Rect(0, 0, cfg.Width, cfg.Height))
		straight := func(c, a uint8) uint8 {
			if a == 0 {
				return 0
			}
			return uint8(min(255, (int(c)*255+int(a)/2)/int(a)))
		}
		for y := 0; y < cfg.Height; y++ {
			for x := 0; x < cfg.Width; x++ {
				c := color.NRGBAModel.Convert(src.At(x+src.Bounds().Min.X, y+src.Bounds().Min.Y)).(color.NRGBA)
				dst.SetNRGBA(x, y, color.NRGBA{straight(c.B, c.A), straight(c.G, c.A), straight(c.R, c.A), c.A})
			}
		}
		src = dst
	}
	var out bytes.Buffer
	if png.Encode(&out, src) != nil || out.Len() > maxIconBytes {
		return nil
	}
	return out.Bytes()
}

func iconChunk(out *bytes.Buffer, typ string, content []byte) {
	var n [4]byte
	binary.BigEndian.PutUint32(n[:], uint32(len(content)))
	out.Write(n[:])
	out.WriteString(typ)
	out.Write(content)
	h := crc32.NewIEEE()
	h.Write([]byte(typ))
	h.Write(content)
	binary.BigEndian.PutUint32(n[:], h.Sum32())
	out.Write(n[:])
}

// CgBI is a nonstandard PNG variant. Rewrap its filtered raw-deflate rows
// in a normal zlib stream, then let the standard PNG decoder handle filters.
// Reject unsupported or malformed variants; the UI falls back to its IPA badge.
func standardCgBI(data []byte) []byte {
	var header, compressed []byte
	ended := false
	marker := false
	for pos := 8; pos+12 <= len(data); {
		n := uint64(binary.BigEndian.Uint32(data[pos:]))
		if n > uint64(len(data)-pos-12) {
			return nil
		}
		end := pos + 8 + int(n)
		typ := string(data[pos+4 : pos+8])
		content := data[pos+8 : end]
		if crc32.ChecksumIEEE(data[pos+4:end]) != binary.BigEndian.Uint32(data[end:end+4]) {
			return nil
		}
		switch typ {
		case "CgBI":
			if pos != 8 || marker {
				return nil
			}
			marker = true
		case "IHDR":
			if !marker || header != nil || len(content) != 13 {
				return nil
			}
			header = content
		case "IDAT":
			if header == nil || ended || len(compressed)+len(content) > maxIconBytes {
				return nil
			}
			compressed = append(compressed, content...)
		case "IEND":
			if len(content) != 0 || end+4 != len(data) {
				return nil
			}
			ended = true
		}
		pos = end + 4
		if ended {
			break
		}
	}
	if !ended || header == nil || len(compressed) == 0 {
		return nil
	}
	w, h := binary.BigEndian.Uint32(header[:4]), binary.BigEndian.Uint32(header[4:8])
	if w < 1 || h < 1 || w > maxIconDimension || h > maxIconDimension || header[8] != 8 || header[10] != 0 || header[11] != 0 || header[12] != 0 {
		return nil
	}
	channels := 0
	switch header[9] {
	case 2:
		channels = 3
	case 6:
		channels = 4
	default:
		return nil
	}
	expected := int(h) * (1 + int(w)*channels)
	r := flate.NewReader(bytes.NewReader(compressed))
	raw, err := io.ReadAll(io.LimitReader(r, int64(expected+1)))
	closeErr := r.Close()
	if err != nil || closeErr != nil || len(raw) != expected {
		return nil
	}
	var z bytes.Buffer
	zw := zlib.NewWriter(&z)
	if _, err = zw.Write(raw); err != nil {
		return nil
	}
	if zw.Close() != nil {
		return nil
	}
	var out bytes.Buffer
	out.Write(pngMagic)
	iconChunk(&out, "IHDR", header)
	iconChunk(&out, "IDAT", z.Bytes())
	iconChunk(&out, "IEND", nil)
	return out.Bytes()
}
