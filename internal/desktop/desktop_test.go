package desktop

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestLaunchURLBoundary(t *testing.T) {
	token := base64.RawURLEncoding.EncodeToString(make([]byte, 32))
	base := "http://127.0.0.1:65535/#"
	if !validPage(base + token) {
		t.Fatal("valid local session rejected")
	}
	for _, u := range []string{
		"http://127.0.0.1:0/#" + token, "http://127.0.0.1:65536/#" + token,
		"https://127.0.0.1:1234/#" + token, "http://127.0.0.1:1234@outside.invalid/#" + token,
		"http://127.0.0.1:1234/?session=" + token, base, base + token + "=", base + token + "\n",
		base + token[:42] + "B", base + token + " &command", "file:///local", "javascript:void(0)",
	} {
		if validPage(u) {
			t.Error("unsafe launch URL accepted")
		}
	}
	if _, err := Pick("exe"); err == nil {
		t.Error("unknown picker type accepted")
	}
}

func TestWindowsPathRules(t *testing.T) {
	for _, p := range []string{
		`C:\Users\张三\OneDrive - 工作\安装包 1.1.0.ipa`,
		`d:\🔑 密钥\AuthKey_A1B2C3D4E5.P8`, `E:\Test\NULsuffix.p8`, `F:\COM10.ipa`,
	} {
		if !windowsFileName(p) {
			t.Errorf("rejected %q", p)
		}
	}
	for _, p := range []string{
		"", "a.p8", `C:a.p8`, `1:\x.ipa`, `\\server\share\a.p8`, `\\?\C:\key.p8`,
		`\\.\pipe\key.p8`, `C:\dir\..\x.p8`, `D:\.\x.p8`, `C:\pub\key.txt:data.p8`,
		`C:\data\Nul.p8`, `C:\COM1.foo.ipa`, `C:\LPT¹.ipa`, `C:\AUX .p8`, `C:\CONOUT$.ipa`,
		`C:\PRN\x.p8`, `C:\a.\x.p8`, `C:\a \x.p8`, `C:\user\\x.p8`, `C:\*.p8`,
		`C:\App?.ipa`, "C:\\a\x00.p8", "C:\\a\t.ipa", "C:\\a\r\nb.p8",
	} {
		if windowsFileName(p) {
			t.Errorf("accepted %q", p)
		}
	}
}

func TestWindowsReparseBoundaries(t *testing.T) {
	for _, tc := range []struct {
		name       string
		attr, tag  uint32
		leaf, want bool
	}{
		{"plain", 0x80, 0, true, true},
		{"dir", 0x10, 0, false, true},
		{"directory-as-file", 0x10, 0, true, false},
		{"device", 0x40, 0, true, false},
		{"symlink", 0x400, 0xa000000c, true, false},
		{"junction", 0x410, 0xa0000003, false, false},
		{"cloud-dir", 0x410, 0x9000001a, false, true},
		{"cloud-local", 0x400, 0x9000f01a, true, true},
		{"cloud-offline", 0x1400, 0x9000001a, true, false},
		{"recall-on-open", 0x40400, 0x9000101a, true, false},
		{"recall-on-read", 0x400400, 0x9000101a, true, false},
		{"unknown", 0x400, 0x900000ff, true, false},
	} {
		if windowsEntry(tc.attr, tc.tag, tc.leaf) != tc.want {
			t.Error(tc.name)
		}
	}
}

func TestOpenLocal(t *testing.T) {
	root := t.TempDir()
	for _, ext := range []string{".p8", ".ipa"} {
		p := filepath.Join(root, "本机 合成样本"+strings.ToUpper(ext))
		if err := os.WriteFile(p, []byte("synthetic"), 0600); err != nil {
			t.Fatal(err)
		}
		if !LocalFile(p, ext) {
			t.Fatal("local path rejected")
		}
		f, err := OpenLocal(p, ext)
		if err != nil {
			t.Fatal(err)
		}
		st, err := f.Stat()
		if err != nil || !RegularFile(f, st) || st.Size() != 9 {
			t.Error("incorrect file handle")
		}
		if err = f.Close(); err != nil {
			t.Fatal(err)
		}
		if LocalFile(p, ".txt") {
			t.Fatal("wrong extension accepted")
		}
	}
	dir := filepath.Join(root, "directory.ipa")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{
		dir, "relative.ipa", `\\server\share\a.ipa`, "//server/share/a.ipa",
		filepath.Join(root, "DO_NOT_ECHO.ipa"), filepath.Join(root, "a.ipa") + "\x00.ipa",
	} {
		f, err := OpenLocal(p, ".ipa")
		if f != nil {
			f.Close()
			t.Error("invalid path opened")
		}
		if !errors.Is(err, errLocalFile) || strings.Contains(err.Error(), "DO_NOT_ECHO") {
			t.Error("unsanitized error")
		}
	}
}

func TestOpenLocalRejectsSymlink(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "original.p8")
	dest := filepath.Join(dir, "aliased.p8")
	if err := os.WriteFile(src, []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(src, dest); err != nil {
		t.Skip("symlinks unavailable")
	}
	if LocalFile(dest, ".p8") {
		t.Fatal("final symlink accepted")
	}
}

func randomName() string {
	var b [32]byte
	rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

func TestTaskLock(t *testing.T) {
	for _, name := range []string{"", strings.Repeat("a", 63), strings.Repeat("g", 64), strings.Repeat("A", 64), `Local\foo`} {
		if unlock, err := Lock(name); err == nil || unlock != nil {
			t.Fatal("invalid lock name accepted")
		}
	}
	const callers = 24
	name := randomName()
	got := make(chan func(), callers)
	var wg sync.WaitGroup
	for range callers {
		wg.Go(func() {
			release, err := Lock(name)
			switch {
			case err == nil:
				got <- release
			case !errors.Is(err, errLocked):
				t.Errorf("unexpected lock error: %v", err)
			}
		})
	}
	wg.Wait()
	if len(got) != 1 {
		t.Fatalf("got %d concurrent lock owners", len(got))
	}
	other, err := Lock(randomName())
	if err != nil {
		t.Fatal(err)
	}
	other()
	original := <-got
	original()
	next, err := Lock(name)
	if err != nil {
		t.Fatal(err)
	}
	defer next()
	original() // stale releases must not free a new owner's lock.
	if unlock, err := Lock(name); !errors.Is(err, errLocked) || unlock != nil {
		t.Fatal("stale release removed new lock")
	}
}
