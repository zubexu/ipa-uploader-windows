package ipa

import (
	"bytes"
	"compress/flate"
	"encoding/base64"
	"encoding/binary"
	"image"
	"image/color"
	"image/png"
	"os"
	"strings"
	"testing"

	"howett.net/plist"
)

func testIconPNG(t *testing.T, c color.NRGBA) []byte {
	t.Helper()
	im := image.NewNRGBA(image.Rect(0, 0, 2, 2))
	im.SetNRGBA(0, 0, c)
	var b bytes.Buffer
	if e := png.Encode(&b, im); e != nil {
		t.Fatal(e)
	}
	return b.Bytes()
}
func testCgBI(t *testing.T) []byte {
	t.Helper()
	var header [13]byte
	binary.BigEndian.PutUint32(header[:], 2)
	binary.BigEndian.PutUint32(header[4:], 1)
	header[8] = 8
	header[9] = 6
	// Filter 0, premultiplied BGRA: translucent orange, opaque blue.
	raw := []byte{0, 0, 64, 128, 128, 255, 0, 0, 255}
	var d, out bytes.Buffer
	w, e := flate.NewWriter(&d, flate.DefaultCompression)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = w.Write(raw); e != nil {
		t.Fatal(e)
	}
	if e = w.Close(); e != nil {
		t.Fatal(e)
	}
	out.Write(pngMagic)
	iconChunk(&out, "CgBI", []byte{80, 0, 32, 6})
	iconChunk(&out, "IHDR", header[:])
	iconChunk(&out, "IDAT", d.Bytes())
	iconChunk(&out, "IEND", nil)
	return out.Bytes()
}
func TestNormalizeIcon(t *testing.T) {
	for _, tc := range []struct {
		name  string
		input []byte
		want  color.NRGBA
	}{
		{"standard", testIconPNG(t, color.NRGBA{17, 80, 201, 128}), color.NRGBA{17, 80, 201, 128}},
		{"apple-cgbi", testCgBI(t), color.NRGBA{255, 128, 0, 128}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := normalizeIcon(tc.input)
			im, err := png.Decode(bytes.NewReader(b))
			if err != nil {
				t.Fatal(err)
			}
			got := color.NRGBAModel.Convert(im.At(0, 0)).(color.NRGBA)
			if got != tc.want {
				t.Fatalf("color got %v want %v", got, tc.want)
			}
			if bytes.Contains(b, []byte("CgBI")) {
				t.Fatal("nonstandard PNG marker escaped")
			}
		})
	}
	if normalizeIcon([]byte("not png")) != nil {
		t.Fatal("invalid data accepted")
	}
	b := testCgBI(t)
	b[30] ^= 1
	if normalizeIcon(b) != nil {
		t.Fatal("bad CRC accepted")
	}
	im := image.NewNRGBA(image.Rect(0, 0, maxIconDimension+1, 1))
	var large bytes.Buffer
	_ = png.Encode(&large, im)
	if normalizeIcon(large.Bytes()) != nil {
		t.Fatal("oversized image accepted")
	}
}
func withIcon(t *testing.T, names []string) map[string][]byte {
	files := sample(t)
	var m map[string]any
	if !decode(files["Info.plist"], &m) {
		t.Fatal("fixture plist")
	}
	m["CFBundleIcons"] = map[string]any{"CFBundlePrimaryIcon": map[string]any{"CFBundleIconFiles": names}}
	files["Info.plist"] = encodePlist(t, m, plist.BinaryFormat)
	return files
}
func TestInspectAppIcon(t *testing.T) {
	f := withIcon(t, []string{"AppIcon60x60"})
	f["AppIcon60x60@2x.png"] = testCgBI(t)
	i, e := inspectArchive(t, f)
	if e != nil || i.IconPNG == "" || len(i.Problems) != 0 {
		t.Fatalf("icon preflight failed: %v problems=%v", e, i.Problems)
	}
	b, e := base64.StdEncoding.DecodeString(i.IconPNG)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = png.Decode(bytes.NewReader(b)); e != nil {
		t.Fatal(e)
	}
	f["AppIcon60x60@2x.png"] = []byte("bad")
	i, e = inspectArchive(t, f)
	if e != nil || i.IconPNG != "" || len(i.Problems) != 0 {
		t.Fatalf("optional corrupt icon changed preflight")
	}
}
func TestIconRejectsNestedPaths(t *testing.T) {
	f := withIcon(t, []string{"../Other", "PlugIns/Share.appex/AppIcon", "invalid\\path", "AppIcon"})
	f["PlugIns/Share.appex/AppIcon@2x.png"] = testCgBI(t)
	f["Payload/Other.png"] = testCgBI(t)
	i, e := inspectArchive(t, f)
	if e != nil || i.IconPNG != "" {
		t.Fatalf("icon path accepted: %v", e)
	}
}

// Private owner-supplied IPA can be inspected locally; no actual IPA or icon
// is stored in the repository or CI. Runs only with explicit environment path.
func TestLocalOwnerIcon(t *testing.T) {
	path := os.Getenv("SHIPIPA_LOCAL_ICON_IPA")
	if path == "" {
		t.Skip("no local private IPA requested")
	}
	f, e := os.Open(path)
	if e != nil {
		t.Fatal("cannot open local fixture")
	}
	defer f.Close()
	i, e := Inspect(f)
	if e != nil || i.IconPNG == "" {
		t.Fatal("failed to extract local icon")
	}
	b, e := base64.StdEncoding.DecodeString(i.IconPNG)
	if e != nil {
		t.Fatal(e)
	}
	cfg, e := png.DecodeConfig(bytes.NewReader(b))
	if e != nil {
		t.Fatal(e)
	}
	if i.Profile == "Development" && !strings.Contains(strings.Join(i.Problems, ""), "开发") {
		t.Fatal("development upload blocker missing")
	}
	t.Logf("decoded local icon: %dx%d; signature type %s; blockers %d", cfg.Width, cfg.Height, i.Profile, len(i.Problems))
}
