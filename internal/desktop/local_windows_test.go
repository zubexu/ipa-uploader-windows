package desktop

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Run on a Windows host. A child that exits without releasing the lock must
// not leave a stale lock behind, and a live owner must exclude the child.
func TestWindowsLockProcessLifetime(t *testing.T) {
	if task := os.Getenv("SHIPIPA_TEST_LOCK_TASK"); task != "" {
		_, err := Lock(task)
		if os.Getenv("SHIPIPA_TEST_LOCK_MODE") == "busy" {
			if !errors.Is(err, errLocked) {
				t.Fatal("concurrent process acquired task")
			}
		} else if err != nil {
			t.Fatal(err)
		}
		return
	}
	task := randomName()
	child := func(mode string) {
		t.Helper()
		cmd := exec.Command(os.Args[0], "-test.run=^TestWindowsLockProcessLifetime$")
		cmd.Env = append(os.Environ(), "SHIPIPA_TEST_LOCK_TASK="+task, "SHIPIPA_TEST_LOCK_MODE="+mode)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("child %s: %v %s", mode, err, out)
		}
	}
	release, err := Lock(task)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	child("busy")
	release()
	child("acquire")
	again, err := Lock(task)
	if err != nil {
		t.Fatal(err)
	}
	again()
}

func TestWindowsStableReadAndLongPath(t *testing.T) {
	dir := filepath.Join(t.TempDir(), strings.Repeat("本机", 50), strings.Repeat("样本", 50), strings.Repeat("文件", 50))
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "本地合成样本.ipa")
	if err := os.WriteFile(path, []byte("synthetic"), 0600); err != nil {
		t.Fatal(err)
	}
	f, err := OpenLocal(filepath.ToSlash(path), ".ipa")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if writer, err := os.OpenFile(path, os.O_WRONLY, 0); err == nil {
		writer.Close()
		t.Fatal("concurrent writer permitted")
	}
	if os.Remove(path) == nil {
		t.Fatal("replacement during read permitted")
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
}
