package ipa

import (
	"archive/zip"
	"encoding/asn1"
	"encoding/binary"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"howett.net/plist"
)

func encodePlist(t *testing.T, v any, format int) []byte {
	t.Helper()
	b, err := plist.Marshal(v, format)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// Synthetic SignedData containing only the fields examined by the reader.
func profile(t *testing.T, change func(map[string]any, map[string]any)) []byte {
	t.Helper()
	e := map[string]any{"application-identifier": "LEGACY.org.example.app", "get-task-allow": false, "beta-reports-active": true, "com.apple.developer.team-identifier": "TEAM"}
	p := map[string]any{"TeamIdentifier": []string{"TEAM"}, "ApplicationIdentifierPrefix": []string{"LEGACY"}, "ExpirationDate": time.Date(2099, 1, 2, 3, 4, 5, 0, time.UTC), "Entitlements": e}
	if change != nil {
		change(p, e)
	}
	type content struct {
		Type asn1.ObjectIdentifier
		Body []byte `asn1:"explicit,tag:0"`
	}
	type signed struct {
		Version int
		Digests []int `asn1:"set"`
		Content content
		Signers []int `asn1:"set"`
	}
	type envelope struct {
		Type asn1.ObjectIdentifier
		Body signed `asn1:"explicit,tag:0"`
	}
	b, err := asn1.Marshal(envelope{asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 7, 2}, signed{1, nil, content{asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 7, 1}, encodePlist(t, p, plist.XMLFormat)}, nil}})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestProfile(t *testing.T) {
	for _, tc := range []struct {
		name          string
		change        func(map[string]any, map[string]any)
		kind, problem string
		warning       bool
	}{
		{"store", nil, "App Store", "", false},
		{"dev", func(p, e map[string]any) { e["get-task-allow"] = true; p["ProvisionedDevices"] = []string{"device"} }, "Development", "开发签名", false},
		{"adhoc", func(p, e map[string]any) { p["ProvisionedDevices"] = []string{"device"} }, "Ad Hoc", "Ad Hoc", false},
		{"enterprise", func(p, e map[string]any) { p["ProvisionsAllDevices"] = true }, "Enterprise", "企业", false},
		{"expired", func(p, e map[string]any) { p["ExpirationDate"] = time.Unix(5, 0).UTC() }, "App Store", "过期", false},
		{"other app", func(p, e map[string]any) { e["application-identifier"] = "LEGACY.org.example.other" }, "App Store", "包名", false},
		{"other team", func(p, e map[string]any) { e["com.apple.developer.team-identifier"] = "OTHER" }, "App Store", "团队", false},
		{"wildcard", func(p, e map[string]any) { e["application-identifier"] = "LEGACY.org.example.*" }, "App Store", "", false},
		{"unspecified", func(p, e map[string]any) { delete(e, "beta-reports-active") }, "未确定", "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			i := Info{BundleID: "org.example.app", Profile: "未确定"}
			i.checkProfile(profile(t, tc.change), time.Unix(5, 0))
			if i.Profile != tc.kind || (len(i.Problems) > 0) != (tc.problem != "") || !strings.Contains(strings.Join(i.Problems, " "), tc.problem) || (len(i.Warnings) > 0) != tc.warning {
				t.Fatalf("unexpected result %+v", i)
			}
		})
	}
}

func sample(t *testing.T) map[string][]byte {
	t.Helper()
	exe := make([]byte, 112)
	for index, n := range []uint32{0xfeedfacf, 0x0100000c, 0, 2, 1, 16, 0, 0, 0x1d, 16, 48, 64} {
		binary.LittleEndian.PutUint32(exe[index*4:], n)
	}
	// Structural placeholder only. No certificate, private key or Apple signature.
	for idx, n := range []uint32{0xfade0cc0, 64, 1, 0, 20, 0xfade0c02, 44} {
		binary.BigEndian.PutUint32(exe[48+idx*4:], n)
	}

	app := map[string]string{"CFBundleIdentifier": "org.example.app", "CFBundleVersion": "42", "CFBundleShortVersionString": "1.2.3", "CFBundleDisplayName": "示例", "CFBundleExecutable": "Main"}
	return map[string][]byte{
		"Info.plist":                   encodePlist(t, app, plist.BinaryFormat),
		"Main":                         exe,
		"_CodeSignature/CodeResources": encodePlist(t, map[string]any{"files2": map[string]any{}}, plist.XMLFormat),
		"embedded.mobileprovision":     profile(t, nil),
		"Watch/Sub.app/Info.plist":     []byte("ignored"),
		"PlugIns/Share.appex/embedded.mobileprovision": []byte("ignored"),
	}
}

func inspectArchive(t *testing.T, entries map[string][]byte) (Info, error) {
	t.Helper()
	f, err := os.Create(filepath.Join(t.TempDir(), "test.ipa"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	w := zip.NewWriter(f)
	for key, data := range entries {
		dir := "Payload/Example.app/"
		if strings.HasPrefix(key, "Payload/") {
			dir = ""
		}
		entry, err := w.Create(dir + key)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = entry.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	if err = w.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err = f.Seek(7, io.SeekStart); err != nil {
		t.Fatal(err)
	}
	i, err := Inspect(f)
	pos, seekErr := f.Seek(0, io.SeekCurrent)
	if seekErr != nil || pos != 7 {
		t.Fatal("file position changed")
	}
	return i, err
}

func TestInspect(t *testing.T) {
	i, err := inspectArchive(t, sample(t))
	if err != nil || i.Name != "示例" || i.BundleID != "org.example.app" || i.Version != "1.2.3" || i.Build != "42" || i.Profile != "App Store" || i.Team != "TEAM" || i.Expires != "2099-01-02T03:04:05Z" || i.Size == 0 || len(i.Problems)+len(i.Warnings) != 0 {
		t.Fatalf("unexpected result %+v %v", i, err)
	}
	for _, field := range []string{"_CodeSignature/CodeResources", "Main"} {
		files := sample(t)
		delete(files, field)
		i, err = inspectArchive(t, files)
		if err != nil || len(i.Problems) != 1 {
			t.Errorf("missing %s %+v %v", field, i, err)
		}
	}
	files := sample(t)
	clear(files["Main"][32:48])
	i, err = inspectArchive(t, files)
	if err != nil || len(i.Problems) != 1 {
		t.Errorf("missing signature %+v %v", i, err)
	}
}

func TestInvalidIPA(t *testing.T) {
	for _, entries := range []map[string][]byte{
		{},
		{"Info.plist": []byte("broken")},
		{"Info.plist": []byte("bplist00")},
		{"Info.plist": make([]byte, (4<<20)+1)},
		{"Info.plist": []byte("1"), "Payload/Other.app/Info.plist": []byte("2")},
	} {
		if _, err := inspectArchive(t, entries); err == nil {
			t.Error("invalid IPA accepted")
		}
	}
}

func TestBinaryPlistLimits(t *testing.T) {
	b := encodePlist(t, map[string]any{"key": strings.Repeat("好", 5000)}, plist.BinaryFormat)
	if !boundedPlist(b) {
		t.Fatal("valid binary plist rejected")
	}
	clear(b[len(b)-24 : len(b)-16])
	if boundedPlist(b) {
		t.Fatal("invalid offset count accepted")
	}
}

func TestUnknownProfile(t *testing.T) {
	i := Info{BundleID: "org.example.app"}
	i.checkProfile([]byte("unreadable"), time.Now())
	if len(i.Problems) == 0 {
		t.Fatalf("%+v", i)
	}
}

func TestArchiveBudget(t *testing.T) {
	index := archiveIndex{ReaderAt: strings.NewReader("1234"), remaining: 2}
	var buf [2]byte
	if _, err := index.ReadAt(buf[:], 2); err != nil {
		t.Fatal(err)
	}
	if _, err := index.ReadAt(buf[:], 0); err == nil || !index.exceeded {
		t.Fatal("budget not enforced")
	}
}
