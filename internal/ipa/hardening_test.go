package ipa

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"howett.net/plist"
)

func tinyArchive(t *testing.T, names ...string) []byte {
	t.Helper()
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	for _, name := range names {
		f, err := z.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.Write([]byte("test")); err != nil {
			t.Fatal(err)
		}
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestArchiveBoundaries(t *testing.T) {
	const info = "Payload/App.app/Info.plist"
	for _, bad := range []string{"../other", "/abs", "C:/unsafe", "a\\b", "a/./b", "x//y", "a/../b", "nul\x00byte", "cr\r", info, "Payload/App.app/info.plist", strings.Repeat("x", maxName+1)} {
		b := tinyArchive(t, info, bad)
		if _, err := openArchive(bytes.NewReader(b), int64(len(b))); err == nil {
			t.Fatalf("accepted invalid archive entry %.32q", bad)
		}
	}
	b := tinyArchive(t, info, "Payload/App.app/资源/Data.pak")
	if _, err := openArchive(bytes.NewReader(b), int64(len(b))); err != nil {
		t.Fatal(err)
	}
	if _, err := openArchive(bytes.NewReader(b), maxArchive+1); !errors.Is(err, errBudget) {
		t.Fatalf("missing archive size limit: %v", err)
	}
	c := bytes.Index(b, []byte("PK\x01\x02"))
	for _, tc := range []struct {
		name   string
		mutate func([]byte)
	}{
		{"encrypted", func(b []byte) { b[c+8] |= 1 }},
		{"unknown compression", func(b []byte) { b[c+10] = 99 }},
		{"invalid size", func(b []byte) { binary.LittleEndian.PutUint32(b[c+20:], 0x7fffffff) }},
		{"incorrect entry count", func(b []byte) { b[len(b)-14] = 1; b[len(b)-12] = 1 }},
		{"oversized directory", func(b []byte) { binary.LittleEndian.PutUint32(b[len(b)-10:], maxDirectory+1) }},
		{"multi-disk", func(b []byte) { b[len(b)-18] = 1 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			copyB := bytes.Clone(b)
			tc.mutate(copyB)
			if _, err := openArchive(bytes.NewReader(copyB), int64(len(copyB))); err == nil {
				t.Fatal("damaged archive accepted")
			}
		})
	}
	if _, err := openArchive(bytes.NewReader(b), int64(len(b)-1)); err == nil {
		t.Fatal("truncation ignored")
	}
}

func TestZIP64Index(t *testing.T) {
	// A minimal ZIP64 end record tests compatibility and the preallocation
	// guard without making any large file or allocating many entries.
	b := tinyArchive(t, "Payload/App.app/Info.plist")
	old := bytes.Clone(b[len(b)-22:])
	p := len(b) - 22
	le := binary.LittleEndian
	var end [76]byte
	le.PutUint32(end[:], 0x06064b50)
	le.PutUint64(end[4:], 44)
	le.PutUint64(end[24:], 1)
	le.PutUint64(end[32:], 1)
	le.PutUint64(end[40:], uint64(le.Uint32(old[12:])))
	le.PutUint64(end[48:], uint64(le.Uint32(old[16:])))
	le.PutUint32(end[56:], 0x07064b50)
	le.PutUint64(end[64:], uint64(p))
	le.PutUint32(end[72:], 1)
	for i := 8; i < 20; i++ {
		old[i] = 0xff
	}
	b = append(append(b[:p], end[:]...), old...)
	if _, err := openArchive(bytes.NewReader(b), int64(len(b))); err != nil {
		t.Fatalf("valid ZIP64 rejected: %v", err)
	}
	le.PutUint64(b[p+24:], maxEntries+1)
	le.PutUint64(b[p+32:], maxEntries+1)
	if _, err := openArchive(bytes.NewReader(b), int64(len(b))); !errors.Is(err, errBudget) {
		t.Fatalf("bad ZIP64 limit: %v", err)
	}
}

func TestPlistDocumentBoundaries(t *testing.T) {
	const head = "<?xml version=\"1.0\"?><plist version=\"1.0\"><dict>"
	const tail = "</dict></plist>"
	for _, text := range []string{
		head, head + tail + "<plist><dict/></plist>",
		head + "<key>ID</key><string>x</string><key>ID</key><string>y</string>" + tail,
		head + "<key>missing</key>" + tail,
		head + "<key>x</key>" + strings.Repeat("<array>", maxDepth) + strings.Repeat("</array>", maxDepth) + tail,
		head + "<key>x</key><array>" + strings.Repeat("<dict/>", 16001) + "</array>" + tail,
		head + "<key>x</key><array>" + strings.Repeat("<true/>", maxObjects) + "</array>" + tail,
		head + "<key>x</key><string><dict/></string>" + tail,
	} {
		var app appInfo
		if decode([]byte(text), &app) {
			t.Fatalf("invalid XML accepted %.60q", text)
		}
	}
	// Construct a tiny binary dictionary whose sole value is an array.
	graph := func(ref byte) []byte {
		body := []byte{'b', 'p', 'l', 'i', 's', 't', '0', '0', 0xd1, 1, 2, 0x51, 'x', 0xa1, ref, 8, 11, 13}
		var trailer [32]byte
		trailer[6], trailer[7], trailer[15], trailer[31] = 1, 1, 3, 15
		return append(body, trailer[:]...)
	}
	if !boundedPlist(graph(1)) || boundedPlist(graph(0)) || boundedPlist(graph(2)) || boundedPlist(graph(3)) {
		t.Fatal("binary shared/cyclic/out-of-range reference check")
	}
	var value any = "leaf"
	for range maxDepth + 1 {
		value = []any{value}
	}
	if boundedPlist(encodePlist(t, map[string]any{"nested": value}, plist.BinaryFormat)) {
		t.Fatal("deep binary nesting accepted")
	}
}

func TestSignatureAndPlatform(t *testing.T) {
	for _, tc := range []struct {
		name      string
		offset    int
		word      uint32
		byteOrder binary.ByteOrder
	}{
		{"unrecognized", 0, 0, binary.LittleEndian},
		{"wrong cpu", 4, 0x01000007, binary.LittleEndian},
		{"not executable", 12, 6, binary.LittleEndian},
		{"extra command", 16, 2, binary.LittleEndian},
		{"oversized commands", 20, 4<<20 + 1, binary.LittleEndian},
		{"signature overlaps header", 40, 1, binary.LittleEndian},
		{"signature out of bounds", 44, 65, binary.LittleEndian},
		{"bad superblob", 48, 0, binary.BigEndian},
		{"bad code directory", 68, 0, binary.BigEndian},
		{"bad code directory length", 72, 1000, binary.BigEndian},
	} {
		t.Run(tc.name, func(t *testing.T) {
			entries := sample(t)
			tc.byteOrder.PutUint32(entries["Main"][tc.offset:], tc.word)
			i, err := inspectArchive(t, entries)
			if err != nil || len(i.Problems) == 0 {
				t.Fatalf("expected blocker: %+v %v", i, err)
			}
		})
	}
	for _, platform := range []uint32{2, 7} {
		entries := sample(t)
		exe := entries["Main"]
		out := make([]byte, len(exe)+24)
		copy(out, exe[:48])
		copy(out[72:], exe[48:])
		le := binary.LittleEndian
		le.PutUint32(out[16:], 2)
		le.PutUint32(out[20:], 40)
		le.PutUint32(out[40:], 72)
		le.PutUint32(out[48:], 0x32)
		le.PutUint32(out[52:], 24)
		le.PutUint32(out[56:], platform)
		entries["Main"] = out
		i, err := inspectArchive(t, entries)
		if err != nil || (len(i.Problems) == 0) != (platform == 2) {
			t.Fatalf("platform %d: %+v %v", platform, i, err)
		}
	}
}

func TestUniversalAndLargePrograms(t *testing.T) {
	entries := sample(t)
	exe := entries["Main"]
	fat := make([]byte, 4096+len(exe))
	for n, v := range []uint32{0xcafebabe, 1, cpuARM64, 0, 4096, uint32(len(exe)), 12} {
		binary.BigEndian.PutUint32(fat[4*n:], v)
	}
	copy(fat[4096:], exe)
	entries["Main"] = fat
	if i, err := inspectArchive(t, entries); err != nil || len(i.Problems) != 0 {
		t.Fatalf("valid universal: %+v %v", i, err)
	}
	binary.BigEndian.PutUint32(fat[16:], 0xffffffff)
	if i, err := inspectArchive(t, entries); err != nil || len(i.Problems) == 0 {
		t.Fatalf("bad universal: %+v %v", i, err)
	}
	// Model a large compressed program. The reader must stop at the load
	// commands, without expanding the body just to reach the signature.
	binary.LittleEndian.PutUint32(exe[40:], maxExecutableRead+1)
	r := executableReader{stream: bytes.NewReader(exe[:48])}
	var i Info
	if !i.checkMachO(&r, maxExecutableRead+65) || len(i.Warnings) == 0 || r.pos != 48 {
		t.Fatalf("unexpected bounded read: %+v", i)
	}
}

func TestProfileAndResources(t *testing.T) {
	entries := sample(t)
	delete(entries, "embedded.mobileprovision")
	if i, err := inspectArchive(t, entries); err != nil || len(i.Problems) != 0 || len(i.Warnings) == 0 {
		t.Fatalf("optional missing profile %+v %v", i, err)
	}
	for _, name := range []string{"embedded.mobileprovision", "_CodeSignature/CodeResources"} {
		entries := sample(t)
		entries[name] = []byte("unreadable")
		if i, err := inspectArchive(t, entries); err != nil || len(i.Problems) == 0 {
			t.Fatalf("bad %s: %+v %v", name, i, err)
		}
	}
	entries = sample(t)
	entries["_CodeSignature/CodeResources"] = encodePlist(t, map[string]any{"files2": map[string]any{"Assets.car": map[string]any{"hash2": []byte{1, 2}}}}, plist.BinaryFormat)
	if i, err := inspectArchive(t, entries); err != nil || len(i.Problems) > 0 {
		t.Fatalf("binary resources %+v %v", i, err)
	}
	// Large XML manifests must not inherit the small Info.plist limit.
	xml := io.MultiReader(strings.NewReader("<plist><dict><key>files2</key><dict>"), strings.NewReader(strings.Repeat("<key>x</key><data>AAAA</data>", 160000)), strings.NewReader("</dict></dict></plist>"))
	if !boundedXML(xml, true) {
		t.Fatal("large manifest failed")
	}
}

func TestMetadataAndSymlink(t *testing.T) {
	for field, value := range map[string]string{
		"CFBundleIdentifier": "org..example", "CFBundleVersion": "ABC",
		"CFBundleShortVersionString": "1.2/3", "CFBundleDisplayName": "abc\u202etxt",
		"CFBundleExecutable": "../Main", "DTPlatformName": "iphonesimulator",
	} {
		items := sample(t)
		md := map[string]string{"CFBundleIdentifier": "org.example.app", "CFBundleVersion": "42", "CFBundleShortVersionString": "1.2.3", "CFBundleExecutable": "Main"}
		md[field] = value
		items["Info.plist"] = encodePlist(t, md, plist.XMLFormat)
		if i, err := inspectArchive(t, items); err == nil && len(i.Problems) == 0 {
			t.Fatalf("invalid %s accepted", field)
		}
	}
	p := filepath.Join(t.TempDir(), "link.ipa")
	f, err := os.Create(p)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	z := zip.NewWriter(f)
	for name, data := range sample(t) {
		h := &zip.FileHeader{Name: "Payload/App.app/" + name}
		if name == "Main" {
			h.SetMode(os.ModeSymlink | 0777)
		}
		w, e := z.CreateHeader(h)
		if e != nil {
			t.Fatal(e)
		}
		if _, e = w.Write(data); e != nil {
			t.Fatal(e)
		}
	}
	if err = z.Close(); err != nil {
		t.Fatal(err)
	}
	i, err := Inspect(f)
	if err != nil || len(i.Problems) == 0 {
		t.Fatalf("executable symlink: %+v %v", i, err)
	}
}

func TestBoundedTokenAndCorruptMetadata(t *testing.T) {
	if boundedXML(strings.NewReader("<plist><dict><key>files2</key><dict><key>x</key><data>"+strings.Repeat("A", 300000)+"</data></dict></dict></plist>"), true) {
		t.Fatal("oversized XML token accepted")
	}
	const info = "Payload/App.app/Info.plist"
	b := tinyArchive(t, info)
	le := binary.LittleEndian
	c := bytes.Index(b, []byte("PK\x01\x02"))
	// Make the declared span of a critical member overlap the central index.
	le.PutUint32(b[c+20:], uint32(c))
	a, err := openArchive(bytes.NewReader(b), int64(len(b)))
	if err == nil && a.find("Info.plist") != nil {
		t.Fatal("metadata overlaps directory")
	}
	b = tinyArchive(t, info)
	c = bytes.Index(b, []byte("PK\x01\x02"))
	b[c+16] ^= 1 // Index CRC no longer matches the stream.
	a, err = openArchive(bytes.NewReader(b), int64(len(b)))
	if err == nil && readMeta(a.find("Info.plist")) != nil {
		t.Fatal("corrupt metadata CRC accepted")
	}
}
